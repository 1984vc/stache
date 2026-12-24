package store

import (
	"bytes"
	"html/template"
	"regexp"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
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

var mdRenderer = goldmark.New(
	goldmark.WithExtensions(extension.GFM),
	goldmark.WithParserOptions(parser.WithAutoHeadingID()),
)

var externalAnchorRe = regexp.MustCompile(`<a\s+href="https?://[^"]*"[^>]*>`)
var markdownTableRe = regexp.MustCompile(`(?s)<table>(.*?)</table>`)
var headingTagRes = [6]*regexp.Regexp{
	regexp.MustCompile(`(?s)<h1\s+id="([^"]+)">(.*?)</h1>`),
	regexp.MustCompile(`(?s)<h2\s+id="([^"]+)">(.*?)</h2>`),
	regexp.MustCompile(`(?s)<h3\s+id="([^"]+)">(.*?)</h3>`),
	regexp.MustCompile(`(?s)<h4\s+id="([^"]+)">(.*?)</h4>`),
	regexp.MustCompile(`(?s)<h5\s+id="([^"]+)">(.*?)</h5>`),
	regexp.MustCompile(`(?s)<h6\s+id="([^"]+)">(.*?)</h6>`),
}

// addHeadingAnchors makes every auto-ID'd Markdown heading clickable with a
// GitHub-style hover "#" anchor link so readers can jump to and copy section
// URLs. Headings that already contain an inline link get a leading "#" anchor
// instead of nesting <a> elements.
func addHeadingAnchors(rendered string) string {
	out := rendered
	for i, re := range headingTagRes {
		tag := string(rune('1' + i))
		out = re.ReplaceAllStringFunc(out, func(match string) string {
			sub := re.FindStringSubmatch(match)
			if len(sub) != 3 {
				return match
			}
			id, inner := sub[1], sub[2]
			if strings.Contains(strings.ToLower(inner), "<a ") {
				return `<h` + tag + ` id="` + id + `"><a class="heading-anchor" href="#` + id + `" aria-label="Link to this section">#</a>` + inner + `</h` + tag + `>`
			}
			return `<h` + tag + ` id="` + id + `"><a class="heading-link" href="#` + id + `"><span class="heading-hash" aria-hidden="true">#</span>` + inner + `</a></h` + tag + `>`
		})
	}
	return out
}

// addExternalLinkTargets ensures external http(s) links rendered by goldmark
// (including GFM autolinks) open in a new tab rather than navigating the
// content-origin preview iframe.
func addExternalLinkTargets(rendered string) string {
	return externalAnchorRe.ReplaceAllStringFunc(rendered, func(tag string) string {
		if strings.Contains(strings.ToLower(tag), "target=") {
			return tag
		}
		return tag[:len(tag)-1] + ` target="_blank" rel="noopener noreferrer">`
	})
}

// wrapMarkdownTables puts each GFM table in a horizontal scroll container so
// narrow screens scroll sideways instead of squeezing columns into unreadable
// strips.
func wrapMarkdownTables(rendered string) string {
	return markdownTableRe.ReplaceAllString(rendered, `<div class="table-scroll"><table>$1</table></div>`)
}

var markdownPage = template.Must(template.New("md").Parse(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<meta name="color-scheme" content="light dark">
<meta name="robots" content="noindex,nofollow">
<title>{{.Title}}</title>
{{if .Head}}{{.Head}}{{end}}
<link rel="icon" type="image/svg+xml" href="/favicon.svg">
<script>if(window!==window.top)document.documentElement.classList.add("in-frame");</script>
<style>
.in-frame .top{display:none}
:root{color-scheme:light dark;--bg:#f6f6fa;--panel:#ffffff;--text:#1b1b24;--muted:#6b6b7b;--line:#e7e7ef;--accent:#5553d9;--code:#f2f2f7;--quote:#f7f7fb}
@media (prefers-color-scheme:dark){:root{--bg:#0b0b10;--panel:#121219;--text:#ececf1;--muted:#9a9aa8;--line:#26262f;--accent:#9b99ff;--code:#181821;--quote:#15151d}}
*{box-sizing:border-box}
html,body{margin:0;padding:0;background:var(--bg);color:var(--text);font-family:ui-sans-serif,system-ui,-apple-system,"Segoe UI",Roboto,sans-serif;-webkit-font-smoothing:antialiased}
.top{max-width:860px;margin:0 auto;padding:20px 24px 0;display:flex;align-items:center;justify-content:space-between;gap:14px;flex-wrap:wrap}
.crumbs{display:flex;align-items:center;gap:6px;flex-wrap:wrap;font:13px/1.5 ui-monospace,SFMono-Regular,Menlo,Consolas,monospace;color:var(--muted)}
.crumbs a{color:var(--muted);text-decoration:none;padding:2px 6px;border-radius:6px}
.crumbs a:hover{color:var(--accent);background:var(--quote)}
.crumbs .sep{opacity:.45}
.crumbs .here{color:var(--text);padding:2px 6px}
.actions{display:flex;align-items:center;gap:8px;font-size:13px}
.actions a{color:var(--text);text-decoration:none;border:1px solid var(--line);background:var(--panel);padding:5px 10px;border-radius:7px}
.actions a:hover{border-color:var(--accent);color:var(--accent)}
main{max-width:860px;margin:18px auto 64px;padding:0 24px}
article{background:var(--panel);border:1px solid var(--line);border-radius:14px;padding:40px 44px;box-shadow:0 1px 2px rgba(0,0,0,.03),0 12px 32px rgba(20,20,50,.05);font-size:16.5px;line-height:1.72;overflow-wrap:anywhere}
article>:first-child{margin-top:0}
article>:last-child{margin-bottom:0}
h1,h2,h3,h4,h5,h6{position:relative;scroll-margin-top:20px;line-height:1.25;letter-spacing:-.015em;margin:1.7em 0 .55em;font-weight:650}
h1{font-size:2.05em;margin-top:0;letter-spacing:-.025em}
h2{font-size:1.45em;padding-bottom:.28em;border-bottom:1px solid var(--line)}
h3{font-size:1.18em}
.heading-link{color:inherit;text-decoration:none}
.heading-link:hover{text-decoration:none}
.heading-hash,.heading-anchor{position:absolute;left:-1.1em;width:1.1em;padding-right:.22em;text-align:right;color:var(--muted);opacity:0;font-weight:500;text-decoration:none;transition:opacity .12s ease,color .12s ease;user-select:none}
h1:hover .heading-hash,h2:hover .heading-hash,h3:hover .heading-hash,h4:hover .heading-hash,h5:hover .heading-hash,h6:hover .heading-hash,.heading-link:focus-visible .heading-hash,h1:hover .heading-anchor,h2:hover .heading-anchor,h3:hover .heading-anchor,h4:hover .heading-anchor,h5:hover .heading-anchor,h6:hover .heading-anchor,.heading-anchor:focus-visible{opacity:1}
.heading-link:hover .heading-hash,.heading-anchor:hover{color:var(--accent);text-decoration:none}
p{margin:0 0 1.05em}
a{color:var(--accent);text-decoration:none;text-underline-offset:2px}
a:hover{text-decoration:underline}
ul,ol{padding-left:1.35em;margin:0 0 1.05em}
li{margin:.28em 0}
li>ul,li>ol{margin:.2em 0}
blockquote{margin:1.2em 0;padding:.65em 1.1em;border-left:3px solid var(--accent);background:var(--quote);border-radius:0 8px 8px 0;color:var(--muted)}
blockquote p:last-child{margin-bottom:0}
code{font-family:ui-monospace,SFMono-Regular,Menlo,Consolas,monospace;font-size:.88em;background:var(--code);padding:.16em .38em;border-radius:5px}
pre{background:var(--code);border:1px solid var(--line);border-radius:10px;padding:14px 16px;overflow:auto;line-height:1.55}
pre code{background:transparent;padding:0;font-size:.86em}
img{max-width:100%;height:auto;border-radius:10px}
hr{border:0;border-top:1px solid var(--line);margin:2em 0}
.table-scroll{margin:1.2em 0;max-width:100%;overflow-x:auto;-webkit-overflow-scrolling:touch;overscroll-behavior-x:contain;scrollbar-width:thin;border:1px solid var(--line);border-radius:10px;background:var(--panel)}
.table-scroll table{width:max-content;min-width:100%;border-collapse:collapse;margin:0;font-size:.94em}
th,td{border:0;border-right:1px solid var(--line);border-bottom:1px solid var(--line);padding:8px 12px;text-align:left;vertical-align:top;min-width:7rem;max-width:20rem;white-space:normal;overflow-wrap:break-word}
th:last-child,td:last-child{border-right:0}
tbody tr:last-child td{border-bottom:0}
th{background:var(--quote);font-weight:600}
tr:nth-child(even) td{background:color-mix(in srgb,var(--quote) 55%,transparent)}
input[type=checkbox]{margin-right:.4em}
@media (max-width:720px){main{padding:0 14px}.top{padding:14px 14px 0}article{padding:24px 20px;border-radius:12px;font-size:16px}h1{font-size:1.7em}.heading-hash,.heading-anchor{position:static;display:inline;width:auto;padding-right:.32em;opacity:.45}}
@media (max-width:480px){article{padding:20px 14px}}
</style>
</head>
<body>
{{if .Nav}}<div class="top"><nav class="crumbs">{{.Nav}}</nav><div class="actions">{{.Actions}}</div></div>{{end}}
<main>
<article>
{{.Body}}
</article>
</main>
<script src="/_assets/location.js"></script>
</body>
</html>
`))

// MarkdownPreview holds lightweight metadata extracted from a Markdown
// document for titles, link preview cards, and descriptions.
type MarkdownPreview struct {
	FrontmatterTitle string
	HeadingTitle     string
	Description      string
	Image            string
}

func splitMarkdownFrontmatter(source string) (map[string]string, string) {
	meta := map[string]string{}
	body := source
	if !strings.HasPrefix(source, "---") {
		return meta, body
	}
	end := strings.Index(source, "\n---")
	if end <= 3 {
		return meta, body
	}
	front := strings.TrimSpace(source[3:end])
	rest := source[end+4:]
	if nl := strings.IndexByte(rest, '\n'); nl >= 0 {
		body = rest[nl+1:]
	} else {
		body = ""
	}
	for _, line := range strings.Split(front, "\n") {
		line = strings.TrimSpace(line)
		idx := strings.IndexByte(line, ':')
		if idx <= 0 {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(line[:idx]))
		val := strings.TrimSpace(line[idx+1:])
		val = strings.Trim(val, `"'`)
		if val != "" {
			meta[key] = val
		}
	}
	return meta, body
}

// ExtractMarkdownPreview parses Markdown (after optional frontmatter) using
// Goldmark's AST to find the first heading, first paragraph, and first image.
func ExtractMarkdownPreview(source string) MarkdownPreview {
	meta, body := splitMarkdownFrontmatter(source)
	out := MarkdownPreview{
		FrontmatterTitle: meta["title"],
		Description:      firstNonEmpty(meta["description"], meta["excerpt"]),
		Image:            meta["image"],
	}
	doc := mdRenderer.Parser().Parse(text.NewReader([]byte(body)))
	var firstHeading *ast.Heading
	var fallbackHeading *ast.Heading
	var firstParagraph *ast.Paragraph
	for n := doc.FirstChild(); n != nil; n = n.NextSibling() {
		switch v := n.(type) {
		case *ast.Heading:
			if fallbackHeading == nil {
				fallbackHeading = v
			}
			if firstHeading == nil && v.Level <= 3 {
				firstHeading = v
			}
		case *ast.Paragraph:
			if firstParagraph == nil {
				firstParagraph = v
			}
		}
	}
	if firstHeading == nil {
		firstHeading = fallbackHeading
	}
	if firstHeading != nil {
		out.HeadingTitle = strings.TrimSpace(inlinePlainText(firstHeading, []byte(body)))
	}
	if firstParagraph != nil && out.Description == "" {
		out.Description = strings.TrimSpace(collapseWhitespace(inlinePlainText(firstParagraph, []byte(body))))
	}
	if out.Image == "" {
		_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
			if !entering {
				return ast.WalkContinue, nil
			}
			if img, ok := n.(*ast.Image); ok {
				dest := strings.TrimSpace(string(img.Destination))
				if dest != "" {
					out.Image = dest
					return ast.WalkStop, nil
				}
			}
			return ast.WalkContinue, nil
		})
	}
	return out
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func inlinePlainText(n ast.Node, source []byte) string {
	var b strings.Builder
	collectInlineText(n, source, &b)
	return b.String()
}

func collectInlineText(n ast.Node, source []byte, b *strings.Builder) {
	switch v := n.(type) {
	case *ast.Text:
		b.Write(v.Segment.Value(source))
		if v.SoftLineBreak() || v.HardLineBreak() {
			b.WriteByte(' ')
		}
		return
	case *ast.String:
		b.Write(v.Value)
		return
	case *ast.AutoLink:
		b.Write(v.Label(source))
		return
	case *ast.RawHTML:
		return
	}
	for c := n.FirstChild(); c != nil; c = c.NextSibling() {
		collectInlineText(c, source, b)
	}
}

func collapseWhitespace(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// MarkdownRenderOptions configures Markdown page rendering.
type MarkdownRenderOptions struct {
	FallbackTitle string
	TitleOverride string
	Source        string
	NavHTML       string
	ActionsHTML   string
	HeadHTML      string
}

func RenderMarkdownHTML(fallbackTitle, source string) (string, error) {
	return RenderMarkdownHTMLWithNav(fallbackTitle, source, "", "")
}

// RenderMarkdownHTMLWithNav renders markdown with optional trusted header
// breadcrumb/action HTML supplied by the viewer.
func RenderMarkdownHTMLWithNav(fallbackTitle, source, navHTML, actionsHTML string) (string, error) {
	return RenderMarkdownHTMLWithOptions(MarkdownRenderOptions{
		FallbackTitle: fallbackTitle,
		Source:        source,
		NavHTML:       navHTML,
		ActionsHTML:   actionsHTML,
	})
}

// RenderMarkdownHTMLWithOptions renders markdown with optional trusted header
// HTML and extra <head> metadata supplied by the viewer.
func RenderMarkdownHTMLWithOptions(opts MarkdownRenderOptions) (string, error) {
	source := opts.Source
	preview := ExtractMarkdownPreview(source)
	_, body := splitMarkdownFrontmatter(source)
	title := strings.TrimSuffix(opts.FallbackTitle, filepathExt(opts.FallbackTitle))
	if preview.FrontmatterTitle != "" {
		title = preview.FrontmatterTitle
	} else if preview.HeadingTitle != "" {
		title = preview.HeadingTitle
	}
	if opts.TitleOverride != "" {
		title = opts.TitleOverride
	}
	var htmlBody bytes.Buffer
	if err := mdRenderer.Convert([]byte(body), &htmlBody); err != nil {
		return "", err
	}
	var out bytes.Buffer
	err := markdownPage.Execute(&out, map[string]any{
		"Title":   title,
		"Head":    template.HTML(opts.HeadHTML),                                                                    //nolint:gosec // escaped by caller
		"Body":    template.HTML(wrapMarkdownTables(addHeadingAnchors(addExternalLinkTargets(htmlBody.String())))), //nolint:gosec // goldmark sanitized rendering
		"Nav":     template.HTML(opts.NavHTML),                                                                     //nolint:gosec // escaped by caller
		"Actions": template.HTML(opts.ActionsHTML),                                                                 //nolint:gosec // escaped by caller
	})
	return out.String(), err
}

func filepathExt(name string) string {
	if i := strings.LastIndex(name, "."); i >= 0 {
		return name[i:]
	}
	return ""
}
