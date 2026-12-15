package server

import (
	"bytes"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"path"
	"path/filepath"
	"strings"

	"github.com/1984vc/1984-stache/internal/buckets"
	"github.com/1984vc/1984-stache/internal/store"
)

const locationJS = `(function(){var l=false;try{var s=document.getElementsByTagName("script");for(var i=0;i<s.length;i++){if(/[?&]listing=1(&|$)/.test(s[i].src||"")){l=true;break;}}}catch(e){}function send(){try{parent.postMessage({type:"stache:location",path:location.pathname,listing:l},"*");}catch(e){}}function end(){if(!l)return;try{parent.postMessage({type:"stache:listing-end"},"*");}catch(e){}}if(document.readyState==="loading"){document.addEventListener("DOMContentLoaded",send);}else{send();}window.addEventListener("pageshow",send);window.addEventListener("pagehide",end);window.addEventListener("message",function(e){if(e.data&&e.data.type==="stache:request-location")send();});})();`

var listingTmpl = template.Must(template.New("listing").Parse(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<meta name="robots" content="noindex,nofollow">
<title>{{.Title}}</title>
<style>
:root{color-scheme:dark;--bg:#08080b;--panel:#101015;--line:#26262f;--text:#ececf1;--muted:#9a9aa8;--accent:#7c7bf7;--mono:ui-monospace,SFMono-Regular,Menlo,Consolas,monospace;--sans:ui-sans-serif,system-ui,-apple-system,sans-serif}
*{box-sizing:border-box}
body{margin:0;padding:32px 24px;background:var(--bg);color:var(--text);font-family:var(--sans)}
main{max-width:860px;margin:0 auto}
h1{font-size:20px;margin:0 0 6px}
.path{font-family:var(--mono);font-size:13px;color:var(--muted);margin-bottom:20px}
table{width:100%;border-collapse:collapse;background:var(--panel);border:1px solid var(--line);border-radius:10px;overflow:hidden}
th,td{text-align:left;padding:10px 14px;border-bottom:1px solid var(--line);font-size:14px}
th{color:var(--muted);font-weight:500;font-size:12px;text-transform:uppercase;letter-spacing:.04em}
tr:last-child td{border-bottom:0}
a{color:var(--text);text-decoration:none}
a:hover{color:var(--accent);text-decoration:underline}
.size{font-family:var(--mono);color:var(--muted);text-align:right;white-space:nowrap}
.empty{padding:24px;color:var(--muted);text-align:center}
</style>
</head>
<body>
<main>
<h1>{{.Title}}</h1>
<div class="path">{{.Subpath}}</div>
<table>
<thead><tr><th>Name</th><th style="text-align:right">Size</th></tr></thead>
<tbody>
{{if .ParentHref}}<tr><td><a href="{{.ParentHref}}">..</a></td><td class="size"></td></tr>{{end}}
{{range .Entries}}
<tr><td><a href="{{.Href}}">{{.Name}}{{if .IsDir}}/{{end}}</a></td><td class="size">{{.SizeText}}</td></tr>
{{else}}
<tr><td colspan="2" class="empty">Empty directory</td></tr>
{{end}}
</tbody>
</table>
</main>
<script src="/_assets/location.js?listing=1"></script>
</body>
</html>
`))

func (s *Server) handleLocationJS(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write([]byte(locationJS))
}

func (s *Server) handleServeShare(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method_not_allowed"})
		return
	}

	// Path format: /s/<slug> or /s/<slug>/<remainder...>
	rest := strings.TrimPrefix(r.URL.Path, "/s/")
	if rest == "" {
		http.NotFound(w, r)
		return
	}
	var slug, sub string
	if i := strings.IndexByte(rest, '/'); i >= 0 {
		slug = rest[:i]
		sub = rest[i+1:]
	} else {
		// Redirect /s/<slug> -> /s/<slug>/
		target := "/s/" + rest + "/"
		if r.URL.RawQuery != "" {
			target += "?" + r.URL.RawQuery
		}
		http.Redirect(w, r, target, http.StatusFound)
		return
	}

	b, sh := s.resolveShare(slug)
	if sh == nil {
		http.NotFound(w, r)
		return
	}

	id := s.authenticate(r)
	if !s.canReadShare(b, sh, id) {
		s.writeAccessDenied(w, id)
		return
	}

	cleanSub, err := store.CleanPath(sub, true)
	if err != nil {
		http.NotFound(w, r)
		return
	}

	// Explicit folder listing view.
	if r.URL.Query().Get("view") == "files" {
		dirRel := joinShareRel(sh.Path, cleanSub)
		if !b.Store.IsDir(dirRel) {
			http.NotFound(w, r)
			return
		}
		s.serveDirectoryListing(w, r, b, sh, cleanSub, dirRel)
		return
	}

	// Resolve candidate file within the share subtree.
	if targetRel, ok := s.resolveShareFile(b, sh, cleanSub); ok {
		s.serveShareFile(w, r, b, sh, targetRel)
		return
	}

	// Directory without an index file -> folder listing.
	dirRel := joinShareRel(sh.Path, cleanSub)
	if b.Store.IsDir(dirRel) {
		if cleanSub != "" && !strings.HasSuffix(r.URL.Path, "/") {
			http.Redirect(w, r, r.URL.Path+"/", http.StatusFound)
			return
		}
		s.serveDirectoryListing(w, r, b, sh, cleanSub, dirRel)
		return
	}

	// SPA fallback for app staches.
	if sh.Kind == "app" {
		idx := joinShareRel(sh.Path, "index.html")
		if b.Store.Exists(idx) && !b.Store.IsDir(idx) {
			s.serveShareFile(w, r, b, sh, idx)
			return
		}
	}

	// Custom 404.html if present at share root.
	notFoundRel := joinShareRel(sh.Path, "404.html")
	if b.Store.Exists(notFoundRel) && !b.Store.IsDir(notFoundRel) {
		data, err := b.Store.ReadFile(notFoundRel)
		if err == nil {
			s.setDocHeaders(w, sh, "text/html; charset=utf-8")
			w.WriteHeader(http.StatusNotFound)
			if r.Method != http.MethodHead {
				_, _ = w.Write(data)
			}
			return
		}
	}

	http.NotFound(w, r)
}

func joinShareRel(sharePath, sub string) string {
	if sharePath == "" {
		return sub
	}
	if sub == "" {
		return sharePath
	}
	return sharePath + "/" + sub
}

func (s *Server) resolveShareFile(b *buckets.Bucket, sh *store.Share, cleanSub string) (string, bool) {
	var candidates []string
	if cleanSub == "" {
		if sh.Entry != "" {
			if c, err := store.CleanPath(sh.Entry, false); err == nil {
				candidates = append(candidates, c)
			}
		}
		if sh.EntryMode == "" || sh.EntryMode == "auto" {
			candidates = append(candidates, "index.html", "index.md", "README.md", "readme.md")
		}
	} else {
		candidates = []string{
			cleanSub,
			cleanSub + "/index.html",
			cleanSub + "/index.md",
			cleanSub + ".html",
			cleanSub + ".md",
		}
	}

	for _, c := range candidates {
		rel := joinShareRel(sh.Path, c)
		if b.Store.Exists(rel) && !b.Store.IsDir(rel) {
			return rel, true
		}
	}
	return "", false
}

func (s *Server) serveShareFile(w http.ResponseWriter, r *http.Request, b *buckets.Bucket, sh *store.Share, rel string) {
	// Render markdown on the fly unless ?raw=1 is requested.
	if store.IsMarkdown(rel) && r.URL.Query().Get("raw") != "1" {
		data, err := b.Store.ReadFile(rel)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		rendered, err := store.RenderMarkdownHTML(filepath.Base(rel), string(data))
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "markdown_render_failed"})
			return
		}
		s.setDocHeaders(w, sh, "text/html; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		if r.Method != http.MethodHead {
			_, _ = w.Write([]byte(rendered))
		}
		return
	}

	f, info, err := b.Store.OpenFile(rel)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	if info.IsDir() {
		http.NotFound(w, r)
		return
	}

	ct := store.ContentTypeFor(info.Name())
	if isDocContentType(ct) {
		s.setDocHeaders(w, sh, ct)
	} else {
		w.Header().Set("Content-Type", ct)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
	}
	http.ServeContent(w, r, info.Name(), info.ModTime(), f)
}

func (s *Server) serveDirectoryListing(w http.ResponseWriter, r *http.Request, b *buckets.Bucket, sh *store.Share, cleanSub, dirRel string) {
	entries, err := b.Store.List(dirRel)
	if err != nil {
		http.NotFound(w, r)
		return
	}

	type row struct {
		Name     string
		Href     string
		IsDir    bool
		SizeText string
	}
	base := "/s/" + url.PathEscape(sh.Slug) + "/"
	if cleanSub != "" {
		base += encodePathSegments(cleanSub) + "/"
	}
	rows := make([]row, 0, len(entries))
	for _, e := range entries {
		href := base + url.PathEscape(e.Name)
		if e.Type == "dir" {
			href += "/"
		}
		rows = append(rows, row{
			Name:     e.Name,
			Href:     href,
			IsDir:    e.Type == "dir",
			SizeText: formatBytes(e.Size, e.Type == "dir"),
		})
	}

	var parentHref string
	if cleanSub != "" {
		parent := path.Dir(cleanSub)
		if parent == "." || parent == "/" {
			parentHref = "/s/" + url.PathEscape(sh.Slug) + "/?view=files"
		} else {
			parentHref = "/s/" + url.PathEscape(sh.Slug) + "/" + encodePathSegments(parent) + "/?view=files"
		}
	}

	var buf bytes.Buffer
	_ = listingTmpl.Execute(&buf, map[string]any{
		"Title":      sh.Title,
		"Subpath":    "/" + cleanSub,
		"ParentHref": parentHref,
		"Entries":    rows,
	})

	s.setDocHeaders(w, sh, "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(buf.Bytes())
	}
}

func (s *Server) setDocHeaders(w http.ResponseWriter, sh *store.Share, contentType string) {
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	ancestor := "'self'"
	if s.cfg.SeparateContentHost() {
		ancestor = s.cfg.PublicOrigin
	}
	if csp := cspFor(sh.CSP, ancestor); csp != "" {
		w.Header().Set("Content-Security-Policy", csp)
	}
}

func isDocContentType(ct string) bool {
	return strings.HasPrefix(ct, "text/html") ||
		ct == "image/svg+xml" ||
		strings.HasPrefix(ct, "application/xhtml+xml")
}

func encodePathSegments(rel string) string {
	parts := strings.Split(rel, "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return strings.Join(parts, "/")
}

func formatBytes(size int64, isDir bool) string {
	if isDir {
		return ""
	}
	if size < 1024 {
		return fmt.Sprintf("%d B", size)
	}
	if size < 1024*1024 {
		return fmt.Sprintf("%.1f KiB", float64(size)/1024)
	}
	return fmt.Sprintf("%.1f MiB", float64(size)/(1024*1024))
}
