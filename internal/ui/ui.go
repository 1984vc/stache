package ui

import (
	"bytes"
	"embed"
	"io/fs"
	"net/http"
)

//go:embed dist/*
var distFS embed.FS

func AssetsHandler() http.Handler {
	sub, err := fs.Sub(distFS, "dist")
	if err != nil {
		panic(err)
	}
	fileServer := http.StripPrefix("/assets/", http.FileServer(http.FS(sub)))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("v") != "" {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "no-store")
		}
		fileServer.ServeHTTP(w, r)
	})
}

func ServeShellHTML(w http.ResponseWriter, r *http.Request) {
	ServeShellHTMLWithHead(w, r, "")
}

// ServeShellHTMLWithHead serves the SPA shell with optional trusted metadata
// HTML injected before </head> (used for public share link previews).
func ServeShellHTMLWithHead(w http.ResponseWriter, r *http.Request, headHTML string) {
	data, err := distFS.ReadFile("dist/index.html")
	if err != nil {
		http.Error(w, "UI assets not built (run npm run build:ui)", http.StatusServiceUnavailable)
		return
	}
	if headHTML != "" {
		if idx := bytes.Index(bytes.ToLower(data), []byte("</head>")); idx >= 0 {
			out := make([]byte, 0, len(data)+len(headHTML)+1)
			out = append(out, data[:idx]...)
			out = append(out, []byte(headHTML+"\n")...)
			out = append(out, data[idx:]...)
			data = out
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Referrer-Policy", "no-referrer")
	_, _ = w.Write(data)
}
