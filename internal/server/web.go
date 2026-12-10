package server

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"io/fs"
	"net/http"
	"strings"
)

//go:embed web
var embeddedWebFS embed.FS

func computeWebAssetVersion(sub fs.FS) string {
	h := sha256.New()
	_, _ = h.Write([]byte(ServerVersion))
	for _, name := range []string{
		"index.html",
		"style.css",
		"app.js",
		"favicon.svg",
		"icons/isp-ct.png",
		"icons/isp-cm.png",
		"icons/isp-cu.png",
		"icons/isp-os.svg",
		"icons/isp-cht.png",
		"icons/isp-singtel.png",
		"icons/isp-verizon.png",
		"icons/isp-orange.png",
		"icons/isp-telstra.png",
		"icons/isp-att.png",
		"icons/isp-ntt.png",
		"icons/isp-aliyun.png",
		"icons/isp-dmit.png",
		"icons/isp-oracle.png",
		"icons/isp-netlab.png",
	} {
		if b, err := fs.ReadFile(sub, name); err == nil {
			_, _ = h.Write([]byte(name))
			_, _ = h.Write(b)
		}
	}
	return hex.EncodeToString(h.Sum(nil))[:12]
}

func webFileServer() http.Handler {
	sub, err := fs.Sub(embeddedWebFS, "web")
	if err != nil {
		panic(err)
	}

	assetVer := computeWebAssetVersion(sub)
	assetPrefix := "/assets/" + assetVer

	rawIndex, err := fs.ReadFile(sub, "index.html")
	if err != nil {
		panic(err)
	}

	// Rewrite asset URLs to content-hashed immutable paths (/assets/<hash>/...)
	// so Cloudflare / reverse proxies / browsers never serve mismatched stale CSS/JS.
	renderedIndex := string(rawIndex)
	renderedIndex = strings.ReplaceAll(renderedIndex, `content="__ASSET_PREFIX__"`, `content="`+assetPrefix+`"`)
	renderedIndex = strings.ReplaceAll(renderedIndex, `href="/style.css"`, `href="`+assetPrefix+`/style.css"`)
	renderedIndex = strings.ReplaceAll(renderedIndex, `src="/app.js"`, `src="`+assetPrefix+`/app.js"`)
	renderedIndex = strings.ReplaceAll(renderedIndex, `href="/favicon.svg"`, `href="`+assetPrefix+`/favicon.svg"`)
	renderedIndex = strings.ReplaceAll(renderedIndex, `src="/favicon.svg"`, `src="`+assetPrefix+`/favicon.svg"`)
	indexBytes := []byte(renderedIndex)

	fileServer := http.FileServer(http.FS(sub))
	versionedServer := http.StripPrefix(assetPrefix, fileServer)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" || r.URL.Path == "/index.html" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate")
			w.Header().Set("Pragma", "no-cache")
			w.Header().Set("Expires", "0")
			w.WriteHeader(http.StatusOK)
			if r.Method != http.MethodHead {
				_, _ = w.Write(indexBytes)
			}
			return
		}

		if strings.HasPrefix(r.URL.Path, assetPrefix+"/") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			versionedServer.ServeHTTP(w, r)
			return
		}

		w.Header().Set("Cache-Control", "no-cache, must-revalidate")
		fileServer.ServeHTTP(w, r)
	})
}
