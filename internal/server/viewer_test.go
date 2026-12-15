package server

import (
	"net/http"
	"strings"
	"testing"
)

func TestPathBasedViewerRenderingAndSluglessShareAPI(t *testing.T) {
	srv := newTestServer(t, func(r *http.Request) *Identity {
		switch r.Header.Get("X-Test-User") {
		case "admin":
			return &Identity{Email: "admin@1984.vc", Name: "Admin", Via: "bearer"}
		case "member":
			return &Identity{Email: "member@1984.vc", Name: "Member", Via: "bearer"}
		}
		return nil
	})
	admin := map[string]string{"X-Test-User": "admin"}
	member := map[string]string{"X-Test-User": "member"}

	// Admin previews unshared content via /s/<bucket>/<path>.
	if rec := doReq(srv, "PUT", "stache.example.com", "/api/fs/file?bucket=main&path=/notes/readme.md", []byte("# Hello Viewer\n\nSome **bold** text.\n"), admin); rec.Code != 200 {
		t.Fatalf("put markdown: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(srv, "PUT", "stache.example.com", "/api/fs/file?bucket=main&path=/notes/other.txt", []byte("plain"), admin); rec.Code != 200 {
		t.Fatalf("put txt: %d %s", rec.Code, rec.Body.String())
	}
	rec := doReq(srv, "GET", "staches.example.com", "/s/main/notes/", nil, admin)
	if rec.Code != 200 || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/html") || !strings.Contains(rec.Body.String(), "readme.md") || !strings.Contains(rec.Body.String(), "other.txt") {
		t.Fatalf("directory listing: %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq(srv, "GET", "staches.example.com", "/s/main/notes/readme.md", nil, admin)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "<article>") || !strings.Contains(rec.Body.String(), "<h1>Hello Viewer</h1>") || strings.Contains(rec.Body.String(), "**bold**") {
		t.Fatalf("markdown rendered view failed: %d %s", rec.Code, rec.Body.String())
	}
	// /api/fs/file remains the raw view.
	rec = doReq(srv, "GET", "stache.example.com", "/api/fs/file?bucket=main&path=/notes/readme.md", nil, admin)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "# Hello Viewer") {
		t.Fatalf("raw API view failed: %d %s", rec.Code, rec.Body.String())
	}

	// Anonymous cannot preview unshared content.
	if rec := doReq(srv, "GET", "staches.example.com", "/s/main/notes/", nil, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 anonymous unshared, got %d", rec.Code)
	}

	// Slugless share: just bucket + path + access. URL is path-based.
	rec = doReq(srv, "POST", "stache.example.com", "/api/shares",
		[]byte(`{"bucket":"main","path":"/notes","access":{"public":false,"members":false,"emails":["*@1984.vc"],"roles":[]}}`), admin)
	if rec.Code != 201 {
		t.Fatalf("create slugless share: %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"url":"/s/main/notes/"`) {
		t.Fatalf("share url should be path-based: %s", rec.Body.String())
	}
	if rec := doReq(srv, "GET", "staches.example.com", "/s/main/notes/", nil, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 anonymous restricted share, got %d", rec.Code)
	}
	rec = doReq(srv, "GET", "staches.example.com", "/s/main/notes/", nil, member)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "readme.md") {
		t.Fatalf("member restricted listing: %d %s", rec.Code, rec.Body.String())
	}
	// Share modal editing access in place (same bucket+path, new access).
	rec = doReq(srv, "POST", "stache.example.com", "/api/shares",
		[]byte(`{"bucket":"main","path":"/notes","access":{"public":true,"members":false,"emails":[],"roles":[]}}`), admin)
	if rec.Code != 200 {
		t.Fatalf("update slugless share: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(srv, "GET", "staches.example.com", "/s/main/notes/readme.md", nil, nil); rec.Code != 200 || !strings.Contains(rec.Body.String(), "<h1>Hello Viewer</h1>") {
		t.Fatalf("public markdown after update: %d %s", rec.Code, rec.Body.String())
	}
	// Directory with index.md renders index instead of a listing.
	if rec := doReq(srv, "PUT", "stache.example.com", "/api/fs/file?bucket=main&path=/docs/index.md", []byte("# Docs Home\n"), admin); rec.Code != 200 {
		t.Fatalf("put index: %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq(srv, "GET", "staches.example.com", "/s/main/docs/", nil, admin)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "<h1>Docs Home</h1>") || strings.Contains(rec.Body.String(), "role=\"list\"") {
		t.Fatalf("index.md should render: %d %s", rec.Code, rec.Body.String())
	}
}

func TestCleanWorkspaceURLsAndFrameChrome(t *testing.T) {
	srv := newTestServer(t, func(r *http.Request) *Identity {
		if r.Header.Get("X-Test-User") == "admin" {
			return &Identity{Email: "admin@1984.vc", Name: "Admin", Via: "bearer"}
		}
		return nil
	})
	admin := map[string]string{"X-Test-User": "admin"}

	if rec := doReq(srv, "PUT", "stache.example.com", "/api/fs/file?bucket=main&path=/notes/post.md", []byte("# Post\n"), admin); rec.Code != 200 {
		t.Fatalf("put markdown: %d %s", rec.Code, rec.Body.String())
	}

	// Clean workspace URLs serve the shell HTML for known buckets.
	for _, p := range []string{"/main", "/main/notes", "/main/notes/post.md", "/Main/notes/post.md"} {
		rec := doReq(srv, "GET", "stache.example.com", p, nil, nil)
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), `<div id="app">`) || !strings.Contains(rec.Body.String(), "__STACHE_EDITOR__") {
			t.Fatalf("expected shell HTML for %s, got %d", p, rec.Code)
		}
	}

	// Unknown top-level path returns 404.
	if rec := doReq(srv, "GET", "stache.example.com", "/nonexistent-bucket/foo", nil, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown bucket path, got %d", rec.Code)
	}
	// Unknown /api/* path returns JSON 404.
	if rec := doReq(srv, "GET", "stache.example.com", "/api/does-not-exist", nil, nil); rec.Code != http.StatusNotFound || !strings.Contains(rec.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("expected JSON 404 for unknown /api path, got %d %q", rec.Code, rec.Header().Get("Content-Type"))
	}

	// Embedded frame chrome suppression is present in both markdown and directory templates.
	rec := doReq(srv, "GET", "staches.example.com", "/s/main/notes/post.md", nil, admin)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), ".in-frame .top{display:none}") {
		t.Fatalf("markdown missing in-frame rule: %d", rec.Code)
	}
	rec = doReq(srv, "GET", "staches.example.com", "/s/main/notes/", nil, admin)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), ".in-frame .top{display:none}") {
		t.Fatalf("listing missing in-frame rule: %d", rec.Code)
	}
}
