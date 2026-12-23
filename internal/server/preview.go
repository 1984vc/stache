package server

import (
	"bytes"
	"fmt"
	"hash/fnv"
	stdhtml "html"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strings"
	"sync"

	"github.com/1984vc/1984-stache/internal/buckets"
	"github.com/1984vc/1984-stache/internal/ogcard"
	"github.com/1984vc/1984-stache/internal/store"
)

type sharePreview struct {
	Title       string
	Description string
	Image       string
	ImageBase   string
	Kind        string
}

var ogImageCache = struct {
	sync.Mutex
	items map[string][]byte
}{items: map[string][]byte{}}

func shareDefaultTitle(sh *store.Share) string {
	if sh == nil {
		return ""
	}
	if sh.Path == "" {
		return "Files"
	}
	return path.Base(sh.Path)
}

func bucketLabel(b *buckets.Bucket) string {
	if b == nil {
		return "stache"
	}
	if strings.TrimSpace(b.Title) != "" {
		return b.Title
	}
	return b.Slug
}

func baseWithoutExt(rel string) string {
	base := path.Base(rel)
	if base == "." || base == "/" || base == "" {
		return ""
	}
	if idx := strings.LastIndexByte(base, '.'); idx > 0 {
		return base[:idx]
	}
	return base
}

func trimPreviewText(s string, maxRunes int) string {
	s = strings.Join(strings.Fields(strings.TrimSpace(s)), " ")
	if maxRunes <= 0 {
		return s
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return strings.TrimSpace(string(runes[:maxRunes-1])) + "…"
}

func folderDefaultTitle(rel, bucketName string) string {
	if base := path.Base(rel); rel != "" && base != "." && base != "/" {
		return base
	}
	return bucketName
}

func isShareIndexRel(sh *store.Share, rel string) bool {
	if sh == nil || sh.IsFile() {
		return false
	}
	dir := path.Dir(rel)
	if dir == "." {
		dir = ""
	}
	if dir != sh.Path {
		return false
	}
	switch strings.ToLower(path.Base(rel)) {
	case "index.html", "index.md", "index.markdown", "readme.md":
		return true
	}
	return false
}

func resolveSharePreview(b *buckets.Bucket, sh *store.Share, rel string, isDir bool) sharePreview {
	rel = strings.Trim(rel, "/")
	preview := sharePreview{}
	bucketName := bucketLabel(b)

	defaultTitle := baseWithoutExt(rel)
	if strings.EqualFold(defaultTitle, "index") && path.Dir(rel) != "." && path.Dir(rel) != "/" {
		defaultTitle = path.Base(path.Dir(rel))
	}
	if defaultTitle == "" {
		defaultTitle = bucketName
	}
	if sh != nil && (sh.Path == rel || isShareIndexRel(sh, rel)) {
		shareTitle := strings.TrimSpace(sh.Title)
		if shareTitle != "" && shareTitle != shareDefaultTitle(sh) {
			preview.Title = shareTitle
		}
		if desc := strings.TrimSpace(sh.Description); desc != "" {
			preview.Description = desc
		}
	}

	if isDir {
		if preview.Title == "" {
			preview.Title = folderDefaultTitle(rel, bucketName)
		}
		// If the directory renders an index document, preview that document
		// instead of the bare folder name.
		for _, idx := range []string{"index.html", "index.md", "index.markdown", "README.md"} {
			childRel := idx
			if rel != "" {
				childRel = rel + "/" + idx
			}
			if !b.Store.Exists(childRel) || b.Store.IsDir(childRel) {
				continue
			}
			child := resolveSharePreview(b, nil, childRel, false)
			if strings.TrimSpace(preview.Title) == "" || preview.Title == folderDefaultTitle(rel, bucketName) {
				if child.Title != "" {
					preview.Title = child.Title
				}
			}
			if preview.Description == "" && child.Description != "" {
				preview.Description = child.Description
			}
			if preview.Image == "" && child.Image != "" {
				preview.Image = child.Image
				preview.ImageBase = childRel
			}
			preview.Kind = child.Kind
			break
		}
		if preview.Description == "" {
			preview.Description = "Shared folder in " + bucketName
		}
		if preview.Kind == "" {
			preview.Kind = "Folder"
		}
		preview.Title = trimPreviewText(preview.Title, 110)
		preview.Description = trimPreviewText(preview.Description, 180)
		return preview
	}

	ext := strings.ToLower(path.Ext(rel))
	preview.Kind = "File"
	switch {
	case store.IsMarkdown(rel):
		preview.Kind = "Document"
		if data, err := b.Store.ReadFile(rel); err == nil {
			md := store.ExtractMarkdownPreview(string(data))
			if preview.Title == "" {
				if md.FrontmatterTitle != "" {
					preview.Title = md.FrontmatterTitle
				} else if md.HeadingTitle != "" {
					preview.Title = md.HeadingTitle
				}
			}
			if preview.Description == "" && md.Description != "" {
				preview.Description = md.Description
			}
			if md.Image != "" {
				preview.Image = md.Image
				preview.ImageBase = rel
			}
		}
	case ext == ".html" || ext == ".htm":
		preview.Kind = "App"
		if data, err := b.Store.ReadFile(rel); err == nil && len(data) <= 2<<20 {
			if preview.Title == "" {
				preview.Title = extractHTMLTitle(data)
			}
			if preview.Description == "" {
				preview.Description = extractHTMLDescription(data)
			}
		}
	}
	if preview.Title == "" {
		preview.Title = defaultTitle
	}
	if preview.Description == "" {
		if preview.Kind == "App" {
			preview.Description = "Shared app in " + bucketName
		} else {
			preview.Description = "Shared file in " + bucketName
		}
	}
	preview.Title = trimPreviewText(preview.Title, 110)
	preview.Description = trimPreviewText(preview.Description, 180)
	return preview
}

func sharePathURL(bucketSlug, rel string, isDir bool) string {
	out := "/s/" + url.PathEscape(bucketSlug) + "/"
	if rel != "" {
		out += encodePathSegments(rel)
		if isDir {
			out += "/"
		}
	}
	return out
}

func (s *Server) canonicalShareURL(b *buckets.Bucket, sh *store.Share, rel string, isDir bool) string {
	origin := strings.TrimRight(s.cfg.PublicOrigin, "/")
	cleanRel := strings.Trim(rel, "/")
	if sh != nil && sh.Access.Public {
		if code := strings.TrimSpace(sh.TokenValue()); code != "" {
			if sh.IsFile() {
				return origin + publicSharePathURL(code, "", false)
			}
			return origin + publicSharePathURL(code, relWithinShare(sh.Path, cleanRel), isDir)
		}
	}
	return origin + sharePathURL(b.Slug, cleanRel, isDir)
}

func shareCoversPath(sh *store.Share, rel string) bool {
	if sh == nil {
		return false
	}
	if sh.IsFile() {
		return rel == sh.Path
	}
	if sh.Path == "" {
		return true
	}
	return rel == sh.Path || strings.HasPrefix(rel, sh.Path+"/")
}

func (s *Server) resolvePreviewImageURL(b *buckets.Bucket, sh *store.Share, baseRel, raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	lower := strings.ToLower(raw)
	if strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "http://") {
		return raw
	}
	raw = strings.TrimPrefix(raw, "/")
	clean, err := store.CleanPath(path.Join(path.Dir(baseRel), raw), false)
	if err != nil {
		return ""
	}
	if !shareCoversPath(sh, clean) {
		return ""
	}
	if !b.Store.Exists(clean) || b.Store.IsDir(clean) {
		return ""
	}
	origin := strings.TrimRight(s.cfg.ContentOrigin, "/")
	if origin == "" {
		origin = strings.TrimRight(s.cfg.PublicOrigin, "/")
	}
	if sh != nil && sh.Access.Public {
		if code := strings.TrimSpace(sh.TokenValue()); code != "" {
			if sh.IsFile() {
				return origin + publicSharePathURL(code, "", false)
			}
			return origin + publicSharePathURL(code, relWithinShare(sh.Path, clean), false)
		}
	}
	return origin + sharePathURL(b.Slug, clean, false)
}

func previewVersion(preview sharePreview, sh *store.Share, rel string) string {
	h := fnv.New32a()
	_, _ = h.Write([]byte(preview.Title + "\x00" + preview.Description + "\x00" + preview.Image + "\x00" + rel))
	if sh != nil {
		_, _ = h.Write([]byte("\x00" + sh.UpdatedAt + "\x00" + sh.Title + "\x00" + sh.Description))
	}
	return fmt.Sprintf("%x", h.Sum32())
}

func (s *Server) previewImageURL(b *buckets.Bucket, sh *store.Share, rel string, isDir bool, preview sharePreview) string {
	baseRel := preview.ImageBase
	if baseRel == "" {
		baseRel = rel
	}
	if img := s.resolvePreviewImageURL(b, sh, baseRel, preview.Image); img != "" {
		return img
	}
	if sh == nil || !sh.Access.Public || sh.TokenValue() == "" {
		return ""
	}
	version := previewVersion(preview, sh, rel)
	q := url.Values{}
	q.Set("path", "/"+strings.Trim(rel, "/"))
	if isDir {
		q.Set("dir", "1")
	}
	q.Set("share", sh.TokenValue())
	q.Set("v", version)
	return strings.TrimRight(s.cfg.PublicOrigin, "/") + "/og/" + url.PathEscape(b.Slug) + "?" + q.Encode()
}

func metaTag(attr, key, value string) string {
	return `<meta ` + attr + `="` + stdhtml.EscapeString(key) + `" content="` + stdhtml.EscapeString(value) + `">`
}

// sharePreviewMetaHTML returns Open Graph / Twitter card metadata for public
// shares only. Restricted or admin-only pages get no rich metadata.
func (s *Server) sharePreviewMetaHTML(b *buckets.Bucket, sh *store.Share, rel string, isDir bool) string {
	if b == nil || sh == nil || !sh.Access.Public || strings.TrimSpace(sh.TokenValue()) == "" {
		return ""
	}
	rel = strings.Trim(rel, "/")
	preview := resolveSharePreview(b, sh, rel, isDir)
	pageURL := s.canonicalShareURL(b, sh, rel, isDir)
	imageURL := s.previewImageURL(b, sh, rel, isDir, preview)
	ogType := "website"
	if !isDir && store.IsMarkdown(rel) {
		ogType = "article"
	}
	var sb strings.Builder
	sb.WriteString(metaTag("name", "description", preview.Description))
	sb.WriteString("\n")
	sb.WriteString(metaTag("property", "og:site_name", "stache"))
	sb.WriteString("\n")
	sb.WriteString(metaTag("property", "og:type", ogType))
	sb.WriteString("\n")
	sb.WriteString(metaTag("property", "og:title", preview.Title))
	sb.WriteString("\n")
	sb.WriteString(metaTag("property", "og:description", preview.Description))
	sb.WriteString("\n")
	sb.WriteString(metaTag("property", "og:url", pageURL))
	sb.WriteString("\n")
	if imageURL != "" {
		sb.WriteString(metaTag("property", "og:image", imageURL))
		sb.WriteString("\n")
		sb.WriteString(metaTag("property", "og:image:width", "1200"))
		sb.WriteString("\n")
		sb.WriteString(metaTag("property", "og:image:height", "630"))
		sb.WriteString("\n")
		sb.WriteString(metaTag("property", "og:image:alt", preview.Title))
		sb.WriteString("\n")
	}
	sb.WriteString(metaTag("name", "twitter:card", "summary_large_image"))
	sb.WriteString("\n")
	sb.WriteString(metaTag("name", "twitter:title", preview.Title))
	sb.WriteString("\n")
	sb.WriteString(metaTag("name", "twitter:description", preview.Description))
	sb.WriteString("\n")
	if imageURL != "" {
		sb.WriteString(metaTag("name", "twitter:image", imageURL))
		sb.WriteString("\n")
	}
	return strings.TrimSpace(sb.String())
}

func (s *Server) handleOGImage(w http.ResponseWriter, r *http.Request) {
	bucketSeg := r.PathValue("bucket")
	b := s.findBucketBySegment(bucketSeg)
	if b == nil {
		http.NotFound(w, r)
		return
	}
	rawPath := r.URL.Query().Get("path")
	if strings.TrimSpace(rawPath) == "" {
		rawPath = "/"
	}
	rel, err := store.CleanPath(rawPath, true)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	shares := b.Store.SharesForPath(rel)
	id := s.authenticate(r)
	if id != nil && (!tokenScopeAllowsPath(id, b, rel) || (id.Via == "view" && !viewScopeAllows(b, id, rel))) {
		http.NotFound(w, r)
		return
	}
	chosen, allowed := s.canReadAnyShare(r, b, shares, id)
	if !allowed {
		http.NotFound(w, r)
		return
	}
	isDir := b.Store.IsDir(rel) || r.URL.Query().Get("dir") == "1"
	preview := resolveSharePreview(b, chosen, rel, isDir)
	footer := bucketLabel(b)
	if rel != "" {
		footer += " · /" + rel
	}
	cacheKey := preview.Title + "\x00" + preview.Description + "\x00" + footer + "\x00" + preview.Kind
	ogImageCache.Lock()
	pngData := ogImageCache.items[cacheKey]
	ogImageCache.Unlock()
	if pngData == nil {
		pngData, err = ogcard.Render(ogcard.Card{
			Title:       preview.Title,
			Description: preview.Description,
			Footer:      footer,
			Kind:        preview.Kind,
		})
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "preview_render_failed"})
			return
		}
		ogImageCache.Lock()
		if len(ogImageCache.items) > 256 {
			ogImageCache.items = map[string][]byte{}
		}
		ogImageCache.items[cacheKey] = pngData
		ogImageCache.Unlock()
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if r.URL.Query().Get("v") != "" {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	}
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(pngData)
	}
}

var (
	htmlTitleRe = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)
	htmlDescRe  = regexp.MustCompile(`(?is)<meta[^>]+name=["']description["'][^>]*content=["']([^"']*)["']`)
	htmlDescRe2 = regexp.MustCompile(`(?is)<meta[^>]+content=["']([^"']*)["'][^>]*name=["']description["']`)
)

func extractHTMLTitle(data []byte) string {
	if m := htmlTitleRe.FindSubmatch(data); len(m) > 1 {
		return strings.TrimSpace(stdhtml.UnescapeString(string(m[1])))
	}
	return ""
}

func extractHTMLDescription(data []byte) string {
	if m := htmlDescRe.FindSubmatch(data); len(m) > 1 {
		return strings.TrimSpace(stdhtml.UnescapeString(string(m[1])))
	}
	if m := htmlDescRe2.FindSubmatch(data); len(m) > 1 {
		return strings.TrimSpace(stdhtml.UnescapeString(string(m[1])))
	}
	return ""
}

func injectHTMLMeta(data []byte, metaHTML string) []byte {
	if strings.TrimSpace(metaHTML) == "" {
		return data
	}
	lower := bytes.ToLower(data)
	if bytes.Contains(lower, []byte(`property="og:`)) || bytes.Contains(lower, []byte(`property='og:`)) {
		return data
	}
	idx := bytes.Index(lower, []byte("</head>"))
	if idx < 0 {
		return data
	}
	out := make([]byte, 0, len(data)+len(metaHTML)+1)
	out = append(out, data[:idx]...)
	out = append(out, []byte(metaHTML+"\n")...)
	out = append(out, data[idx:]...)
	return out
}
