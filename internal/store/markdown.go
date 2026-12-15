package store

import (
	"bytes"
	"html/template"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"
)

var contentTypes = map[string]string{
	".avif":        "image/avif",
	".bin":         "application/octet-stream",
	".bmp":         "image/bmp",
	".css":         "text/css; charset=utf-8",
	".csv":         "text/csv; charset=utf-8",
	".eot":         "application/vnd.ms-fontobject",
	".gif":         "image/gif",
	".htm":         "text/html; charset=utf-8",
	".html":        "text/html; charset=utf-8",
	".ico":         "image/x-icon",
	".jpeg":        "image/jpeg",
	".jpg":         "image/jpeg",
	".js":          "application/javascript; charset=utf-8",
	".json":        "application/json; charset=utf-8",
	".mjs":         "application/javascript; charset=utf-8",
	".md":          "text/markdown; charset=utf-8",
	".markdown":    "text/markdown; charset=utf-8",
	".mp3":         "audio/mpeg",
	".mp4":         "video/mp4",
	".ogg":         "audio/ogg",
	".otf":         "font/otf",
	".pdf":         "application/pdf",
	".png":         "image/png",
	".svg":         "image/svg+xml",
	".tsv":         "text/tab-separated-values; charset=utf-8",
	".ttf":         "font/ttf",
	".txt":         "text/plain; charset=utf-8",
	".wasm":        "application/wasm",
	".wav":         "audio/wav",
	".webm":        "video/webm",
	".webmanifest": "application/manifest+json",
	".webp":        "image/webp",
	".woff":        "font/woff",
	".woff2":       "font/woff2",
	".xml":         "application/xml; charset=utf-8",
	".yaml":        "application/yaml; charset=utf-8",
	".yml":         "application/yaml; charset=utf-8",
	".zip":         "application/zip",
}

func ContentTypeFor(path string) string {
	lower := strings.ToLower(path)
	for ext, typ := range contentTypes {
		if strings.HasSuffix(lower, ext) {
			return typ
		}
	}
	if idx := strings.LastIndex(lower, "."); idx >= 0 {
		if typ := mimeTypeByExt(lower[idx:]); typ != "" {
			return typ
		}
	}
	return "application/octet-stream"
}

func mimeTypeByExt(ext string) string {
	switch ext {
	case ".html", ".htm":
		return "text/html; charset=utf-8"
	case ".css":
		return "text/css; charset=utf-8"
	case ".js":
		return "application/javascript; charset=utf-8"
	case ".json":
		return "application/json; charset=utf-8"
	case ".txt":
		return "text/plain; charset=utf-8"
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".svg":
		return "image/svg+xml"
	case ".pdf":
		return "application/pdf"
	case ".sqlite", ".sqlite3", ".db":
		return "application/vnd.sqlite3"
	}
	return ""
}

func IsMarkdown(path string) bool {
	lower := strings.ToLower(path)
	return strings.HasSuffix(lower, ".md") || strings.HasSuffix(lower, ".markdown")
}

var mdRenderer = goldmark.New(goldmark.WithExtensions(extension.GFM))

var markdownPage = template.Must(template.New("md").Parse(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<meta name="robots" content="noindex,nofollow">
<title>{{.Title}}</title>
<style>body{max-width:860px;margin:0 auto;padding:42px 24px;font:16px/1.65 system-ui,-apple-system,sans-serif;color:#1a1a22;background:#fff}pre{background:#f5f5f8;padding:14px;border-radius:8px;overflow:auto}code{font-family:ui-monospace,SFMono-Regular,Menlo,monospace}img{max-width:100%}table{border-collapse:collapse}th,td{border:1px solid #ddd;padding:6px 10px}</style>
</head>
<body>
<article>
{{.Body}}
</article>
</body>
</html>
`))

func RenderMarkdownHTML(fallbackTitle, source string) (string, error) {
	body := source
	title := strings.TrimSuffix(fallbackTitle, filepathExt(fallbackTitle))
	if strings.HasPrefix(source, "---") {
		if end := strings.Index(source, "\n---"); end > 3 {
			front := source[3:end]
			body = strings.TrimPrefix(source[end+4:], "\n")
			for _, line := range strings.Split(front, "\n") {
				if strings.HasPrefix(strings.ToLower(strings.TrimSpace(line)), "title:") {
					if t := strings.TrimSpace(strings.TrimPrefix(line, line[:strings.Index(line, ":")+1])); t != "" {
						title = strings.Trim(t, `"'`)
					}
				}
			}
		}
	}
	var htmlBody bytes.Buffer
	if err := mdRenderer.Convert([]byte(body), &htmlBody); err != nil {
		return "", err
	}
	var out bytes.Buffer
	err := markdownPage.Execute(&out, map[string]any{
		"Title": title,
		"Body":  template.HTML(htmlBody.String()), //nolint:gosec // goldmark sanitized rendering
	})
	return out.String(), err
}

func filepathExt(name string) string {
	if i := strings.LastIndex(name, "."); i >= 0 {
		return name[i:]
	}
	return ""
}
