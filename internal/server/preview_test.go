package server

import (
	"bytes"
	stdhtml "html"
	"image/png"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestPublicShareLinkPreviewMetaAndOGImage(t *testing.T) {
	srv := newTestServer(t, func(r *http.Request) *Identity {
		if r.Header.Get("X-Test-User") == "admin" {
			return &Identity{Email: "admin@1984.vc", Name: "Admin", Via: "bearer"}
		}
		return nil
	})
	admin := map[string]string{"X-Test-User": "admin"}
	if rec := doReq(srv, "PUT", "stache.example.com", "/api/fs/file?bucket=main&path=/reports/strix/index.md",
		[]byte("# Strix Q4 Report\n\nThis is the **first paragraph** with [a link](https://example.com) and more detail.\n"), admin); rec.Code != 200 {
		t.Fatalf("seed markdown: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(srv, "PUT", "stache.example.com", "/api/fs/file?bucket=main&path=/reports/strix/note.md",
		[]byte("---\ntitle: Front Matter Title\ndescription: Front matter description.\n---\n# Ignored Heading\n\nIgnored paragraph.\n"), admin); rec.Code != 200 {
		t.Fatalf("seed note: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(srv, "PUT", "stache.example.com", "/api/fs/file?bucket=main&path=/site/index.html",
		[]byte("<!doctype html><html><head><title>Site Preview</title><meta name=\"description\" content=\"HTML app description.\"></head><body><h1>Hi</h1></body></html>"), admin); rec.Code != 200 {
		t.Fatalf("seed html: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(srv, "PUT", "stache.example.com", "/api/fs/file?bucket=main&path=/private/doc.md",
		[]byte("# Secret Title\n\nSecret paragraph.\n"), admin); rec.Code != 200 {
		t.Fatalf("seed private: %d %s", rec.Code, rec.Body.String())
	}

	recShare := doReq(srv, "POST", "stache.example.com", "/api/shares",
		[]byte(`{"bucket":"main","path":"/reports/strix","public":true}`), admin)
	if recShare.Code != 201 {
		t.Fatalf("share reports: %d %s", recShare.Code, recShare.Body.String())
	}
	token := shareTokenFromResponse(t, recShare.Body.String())
	recSite := doReq(srv, "POST", "stache.example.com", "/api/shares",
		[]byte(`{"bucket":"main","path":"/site","public":true}`), admin)
	if recSite.Code != 201 {
		t.Fatalf("share site: %d %s", recSite.Code, recSite.Body.String())
	}
	siteToken := shareTokenFromResponse(t, recSite.Body.String())
	recPrivate := doReq(srv, "POST", "stache.example.com", "/api/shares",
		[]byte(`{"bucket":"main","path":"/private","access":{"emails":["admin@1984.vc"]}}`), admin)
	if recPrivate.Code != 201 {
		t.Fatalf("share private: %d %s", recPrivate.Code, recPrivate.Body.String())
	}

	// Markdown title/description come from the first heading/paragraph.
	rec := doReq(srv, "GET", "staches.example.com", withShareToken("/s/main/reports/strix/", token), nil, nil)
	if rec.Code != 200 {
		t.Fatalf("view markdown index: %d %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{
		"<title>Strix Q4 Report</title>",
		`property="og:title" content="Strix Q4 Report"`,
		`property="og:description" content="This is the first paragraph with a link and more detail."`,
		`name="twitter:card" content="summary_large_image"`,
		`property="og:image" content="https://stache.example.com/og/main?`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("markdown preview missing %q:\n%s", want, body)
		}
	}

	// Frontmatter title/description still take precedence over body content.
	rec = doReq(srv, "GET", "staches.example.com", withShareToken("/s/main/reports/strix/note.md", token), nil, nil)
	if rec.Code != 200 {
		t.Fatalf("view note: %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `property="og:title" content="Front Matter Title"`) ||
		!strings.Contains(rec.Body.String(), `property="og:description" content="Front matter description."`) {
		t.Fatalf("frontmatter preview meta missing: %s", rec.Body.String())
	}

	// Split-origin shell SPA route also carries metadata for unfurlers.
	rec = doReq(srv, "GET", "stache.example.com", withShareToken("/s/main/reports/strix/", token), nil, nil)
	if rec.Code != 200 {
		t.Fatalf("shell viewer route: %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `property="og:title" content="Strix Q4 Report"`) || !strings.Contains(rec.Body.String(), "/assets/app.js") {
		t.Fatalf("shell share HTML missing preview meta or app shell: %s", rec.Body.String())
	}

	// HTML app preview reads <title>/meta description and injects meta tags.
	rec = doReq(srv, "GET", "staches.example.com", withShareToken("/s/main/site/", siteToken), nil, nil)
	if rec.Code != 200 {
		t.Fatalf("view html app: %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `property="og:title" content="Site Preview"`) ||
		!strings.Contains(rec.Body.String(), `property="og:description" content="HTML app description."`) {
		t.Fatalf("html preview meta missing: %s", rec.Body.String())
	}

	// Missing token and restricted pages must not leak preview metadata.
	rec = doReq(srv, "GET", "staches.example.com", "/s/main/reports/strix/", nil, nil)
	if rec.Code != http.StatusNotFound || strings.Contains(rec.Body.String(), "property=\"og:") || strings.Contains(rec.Body.String(), "Strix Q4 Report") {
		t.Fatalf("missing-token preview leaked metadata: %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq(srv, "GET", "staches.example.com", "/s/main/private/doc.md", nil, admin)
	if rec.Code != 200 || strings.Contains(rec.Body.String(), "property=\"og:") {
		t.Fatalf("restricted share should not emit og metadata: %d %s", rec.Code, rec.Body.String())
	}

	// The HTML points at an anonymously accessible 1200x630 PNG card.
	idx := strings.Index(body, `property="og:image" content="`)
	if idx < 0 {
		t.Fatalf("missing og:image: %s", body)
	}
	rest := body[idx+len(`property="og:image" content="`):]
	end := strings.IndexByte(rest, '"')
	if end < 0 {
		t.Fatalf("unterminated og:image: %s", body)
	}
	imageURL, err := url.Parse(stdhtml.UnescapeString(rest[:end]))
	if err != nil {
		t.Fatalf("parse og:image: %v", err)
	}
	if imageURL.Host != "stache.example.com" {
		t.Fatalf("og:image host = %q", imageURL.Host)
	}
	rec = doReq(srv, "GET", imageURL.Host, imageURL.RequestURI(), nil, nil)
	if rec.Code != 200 || !strings.HasPrefix(rec.Header().Get("Content-Type"), "image/png") {
		t.Fatalf("og image fetch: %d %q %s", rec.Code, rec.Header().Get("Content-Type"), rec.Body.String())
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(rec.Body.Bytes()))
	if err != nil || cfg.Width != 1200 || cfg.Height != 630 {
		t.Fatalf("og image dimensions: %+v err=%v", cfg, err)
	}
	// Without the share token the card endpoint is hidden.
	noToken := *imageURL
	q := noToken.Query()
	q.Del("share")
	noToken.RawQuery = q.Encode()
	if rec := doReq(srv, "GET", noToken.Host, noToken.RequestURI(), nil, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("og image without token: expected 404, got %d", rec.Code)
	}
}
