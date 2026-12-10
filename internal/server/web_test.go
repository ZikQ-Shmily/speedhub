package server

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

func TestWebFileServerAssetVersioningAndHeaders(t *testing.T) {
	h := webFileServer()

	// 1. Root HTML must be uncached and carry path-versioned CSS/JS/favicon URLs
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("GET / status=%d, want 200", rec.Code)
	}
	if cc := rec.Header().Get("Cache-Control"); !strings.Contains(cc, "no-store") {
		t.Fatalf("GET / Cache-Control=%q, want no-store", cc)
	}
	body := rec.Body.String()
	reVer := regexp.MustCompile(`/assets/([0-9a-f]{12})/style\.css`)
	m := reVer.FindStringSubmatch(body)
	if len(m) != 2 {
		t.Fatalf("expected path-versioned /assets/<hash>/style.css link in index.html")
	}
	ver := m[1]
	if !strings.Contains(body, `/assets/`+ver+`/app.js`) {
		t.Fatalf("expected /assets/%s/app.js in index.html", ver)
	}
	if !strings.Contains(body, `content="/assets/`+ver+`"`) {
		t.Fatalf("expected speedhub-asset-prefix meta in index.html")
	}
	if !strings.Contains(body, `width="34" height="34"`) {
		t.Fatalf("expected explicit width/height attributes on brand logo")
	}

	// 2. Path-versioned static assets return 200 with immutable cache headers
	for _, path := range []string{
		"/assets/" + ver + "/style.css",
		"/assets/" + ver + "/app.js",
		"/assets/" + ver + "/favicon.svg",
		"/assets/" + ver + "/icons/isp-ct.png",
		"/assets/" + ver + "/icons/isp-os.svg",
		"/assets/" + ver + "/icons/isp-cht.png",
		"/assets/" + ver + "/icons/isp-singtel.png",
		"/assets/" + ver + "/icons/isp-verizon.png",
		"/assets/" + ver + "/icons/isp-orange.png",
		"/assets/" + ver + "/icons/isp-telstra.png",
		"/assets/" + ver + "/icons/isp-att.png",
		"/assets/" + ver + "/icons/isp-ntt.png",
		"/assets/" + ver + "/icons/isp-aliyun.png",
		"/assets/" + ver + "/icons/isp-dmit.png",
		"/assets/" + ver + "/icons/isp-oracle.png",
		"/assets/" + ver + "/icons/isp-netlab.png",
	} {
		reqAsset := httptest.NewRequest(http.MethodGet, path, nil)
		recAsset := httptest.NewRecorder()
		h.ServeHTTP(recAsset, reqAsset)
		if recAsset.Code != http.StatusOK {
			t.Fatalf("GET %s status=%d, want 200", path, recAsset.Code)
		}
		if cc := recAsset.Header().Get("Cache-Control"); !strings.Contains(cc, "immutable") {
			t.Fatalf("GET %s Cache-Control=%q, want immutable", path, cc)
		}
	}

	// 3. Unversioned static asset still works with no-cache header
	reqRaw := httptest.NewRequest(http.MethodGet, "/app.js", nil)
	recRaw := httptest.NewRecorder()
	h.ServeHTTP(recRaw, reqRaw)
	if recRaw.Code != http.StatusOK {
		t.Fatalf("GET /app.js status=%d, want 200", recRaw.Code)
	}
	if cc := recRaw.Header().Get("Cache-Control"); !strings.Contains(cc, "no-cache") {
		t.Fatalf("unversioned app.js Cache-Control=%q, want no-cache", cc)
	}
}
