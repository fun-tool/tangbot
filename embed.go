package main

import (
	"embed"
	"io/fs"
	"net/http"
)

//go:embed public/index.html public/app.css public/app.js public/forecast.js public/sects.js public/robots.txt
var embeddedUI embed.FS

func uiHandler() http.Handler {
	sub, err := fs.Sub(embeddedUI, "public")
	if err != nil {
		panic(err)
	}
	return http.FileServer(http.FS(sub))
}
