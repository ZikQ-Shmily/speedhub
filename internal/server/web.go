package server

import (
	"embed"
	"io/fs"
	"net/http"
)

//go:embed web/*
var embeddedWebFS embed.FS

func webFileServer() http.Handler {
	sub, err := fs.Sub(embeddedWebFS, "web")
	if err != nil {
		panic(err)
	}
	return http.FileServer(http.FS(sub))
}
