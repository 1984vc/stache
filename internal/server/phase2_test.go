package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/1984vc/1984-stache/internal/buckets"
	"github.com/1984vc/1984-stache/internal/config"
	"github.com/1984vc/1984-stache/internal/state"
)

func newTestServer(t *testing.T, authFn Authenticator) *Server {
	t.Helper()
	cfg := config.Config{
		Listen:        "127.0.0.1:8080",
		DataDir:       t.TempDir(),
		PublicOrigin:  "https://stache.example.com",
		ContentOrigin: "https://staches.example.com",
		AdminEmails:   []string{"admin@1984.vc"},
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	bm, err := buckets.New(cfg.DataDir, false)
	if err != nil {
		t.Fatalf("buckets.New: %v", err)
	}
	if _, err := bm.Create(buckets.CreateInput{Slug: "main", Title: "Main", Admins: &buckets.Admins{Emails: []string{"admin@1984.vc"}}}, ""); err != nil {
		t.Fatalf("create bucket: %v", err)
	}
	srv := New(cfg, bm, state.NewCache())
	srv.SetAuthenticator(authFn)
	t.Cleanup(srv.Close)
	return srv
}

func doReq(srv *Server, method, host, path string, body []byte, headers map[string]string) *httptest.ResponseRecorder {
	var r *http.Request
	if body != nil {
		r = httptest.NewRequest(method, "http://"+host+path, bytes.NewReader(body))
	} else {
		r = httptest.NewRequest(method, "http://"+host+path, nil)
	}
	r.Host = host
	for k, v := range headers {
		r.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, r)
	return rec
}

func TestPhase2FailClosedAndCSRF(t *testing.T) {
	srv := newTestServer(t, func(r *http.Request) *Identity {
		switch r.Header.Get("X-Test-User") {
		case "admin-bearer":
			return &Identity{Email: "admin@1984.vc", Via: "bearer"}
		case "admin-cookie":
			return &Identity{Email: "admin@1984.vc", Via: "cookie"}
		case "member":
			return &Identity{Email: "member@1984.vc", Via: "bearer"}
		default:
			return nil
		}
	})

	// Unauthenticated -> 401
	if rec := doReq(srv, "GET", "stache.example.com", "/api/fs/list?bucket=main&path=/", nil, nil); rec.Code != 401 {
		t.Fatalf("expected 401, got %d", rec.Code)
	}
	// Non-admin -> 403
	if rec := doReq(srv, "GET", "stache.example.com", "/api/fs/list?bucket=main&path=/", nil, map[string]string{"X-Test-User": "member"}); rec.Code != 403 {
		t.Fatalf("expected 403, got %d", rec.Code)
	}
	// Cookie mutation without CSRF header -> 403
	if rec := doReq(srv, "POST", "stache.example.com", "/api/fs/dir", []byte(`{"bucket":"main","path":"/a"}`), map[string]string{"X-Test-User": "admin-cookie"}); rec.Code != 403 {
		t.Fatalf("expected 403 for missing CSRF, got %d", rec.Code)
	}
	// Cookie mutation with CSRF header -> 201
	if rec := doReq(srv, "POST", "stache.example.com", "/api/fs/dir", []byte(`{"bucket":"main","path":"/a"}`), map[string]string{
		"X-Test-User":   "admin-cookie",
		"X-Stache-CSRF": "1",
	}); rec.Code != 201 {
		t.Fatalf("expected 201 with CSRF, got %d: %s", rec.Code, rec.Body.String())
	}
	// Content host cannot reach shell-only admin APIs (/api/buckets, /api/shares) -> 404
	if rec := doReq(srv, "GET", "staches.example.com", "/api/buckets", nil, map[string]string{"X-Test-User": "admin-bearer"}); rec.Code != 404 {
		t.Fatalf("expected 404 on content host for /api/buckets, got %d", rec.Code)
	}
	if rec := doReq(srv, "GET", "staches.example.com", "/api/shares?bucket=main", nil, map[string]string{"X-Test-User": "admin-bearer"}); rec.Code != 404 {
		t.Fatalf("expected 404 on content host for /api/shares, got %d", rec.Code)
	}
}

func TestPhase2FSAndSharesAndPublicServing(t *testing.T) {
	srv := newTestServer(t, func(r *http.Request) *Identity {
		switch r.Header.Get("X-Test-User") {
		case "admin":
			return &Identity{Email: "admin@1984.vc", Name: "Admin", Via: "bearer"}
		case "member":
			return &Identity{Email: "member@1984.vc", Name: "Member", Via: "bearer"}
		case "outsider":
			return &Identity{Email: "other@example.org", Name: "Outsider", Via: "bearer"}
		default:
			return nil
		}
	})
	adminHdr := map[string]string{"X-Test-User": "admin"}

	// Create directory & upload markdown + binary file.
	if rec := doReq(srv, "POST", "stache.example.com", "/api/fs/dir", []byte(`{"bucket":"main","path":"/docs/q4"}`), adminHdr); rec.Code != 201 {
		t.Fatalf("mkdir: %d %s", rec.Code, rec.Body.String())
	}
	mdBody := []byte("---\ntitle: Q4 Notes\n---\n# Hello Q4\n")
	if rec := doReq(srv, "PUT", "stache.example.com", "/api/fs/file?bucket=main&path=/docs/q4/index.md", mdBody, adminHdr); rec.Code != 200 {
		t.Fatalf("put index.md: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(srv, "PUT", "stache.example.com", "/api/fs/file?bucket=main&path=/docs/q4/data.txt", []byte("0123456789"), adminHdr); rec.Code != 200 {
		t.Fatalf("put data.txt: %d %s", rec.Code, rec.Body.String())
	}

	// Share directory as public.
	shareReq := []byte(`{"bucket":"main","path":"/docs/q4","slug":"q4","public":true}`)
	rec := doReq(srv, "POST", "stache.example.com", "/api/shares", shareReq, adminHdr)
	if rec.Code != 201 {
		t.Fatalf("share: %d %s", rec.Code, rec.Body.String())
	}
	q4Token := shareTokenFromResponse(t, rec.Body.String())

	// Path-based web view URL: /s/<bucket>/<path>. Trailing slash redirects.
	if rec := doReq(srv, "GET", "staches.example.com", "/s/main", nil, nil); rec.Code != 302 || rec.Header().Get("Location") != "/s/main/" {
		t.Fatalf("expected 302 to /s/main/, got %d %q", rec.Code, rec.Header().Get("Location"))
	}
	if rec := doReq(srv, "GET", "staches.example.com", withShareToken("/s/main/docs/q4", q4Token), nil, nil); rec.Code != 302 || rec.Header().Get("Location") != withShareToken("/s/main/docs/q4/", q4Token) {
		t.Fatalf("expected 302 to /s/main/docs/q4/?share=..., got %d %q", rec.Code, rec.Header().Get("Location"))
	}

	// Public markdown index rendered on the fly with CSP frame-ancestors.
	rec = doReq(srv, "GET", "staches.example.com", withShareToken("/s/main/docs/q4/", q4Token), nil, nil)
	if rec.Code != 200 {
		t.Fatalf("serve /s/main/docs/q4/: %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "<title>Q4 Notes</title>") || !strings.Contains(rec.Body.String(), "Hello Q4") {
		t.Fatalf("unexpected rendered markdown: %s", rec.Body.String())
	}
	if csp := rec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "frame-ancestors https://stache.example.com") {
		t.Fatalf("unexpected CSP: %q", csp)
	}
	// Bucket segment matching is case-insensitive (e.g. /s/Main/...).
	if rec := doReq(srv, "GET", "staches.example.com", withShareToken("/s/Main/docs/q4/", q4Token), nil, nil); rec.Code != 200 || !strings.Contains(rec.Body.String(), "Hello Q4") {
		t.Fatalf("expected case-insensitive bucket view, got %d", rec.Code)
	}

	// ?raw=1 returns raw markdown (raw file views also remain on /api/fs/file).
	rec = doReq(srv, "GET", "staches.example.com", withShareToken("/s/main/docs/q4/index.md?raw=1", q4Token), nil, nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "# Hello Q4") {
		t.Fatalf("raw markdown failed: %d %s", rec.Code, rec.Body.String())
	}

	// Range request on data.txt.
	rec = doReq(srv, "GET", "staches.example.com", withShareToken("/s/main/docs/q4/data.txt", q4Token), nil, map[string]string{"Range": "bytes=2-5"})
	if rec.Code != 206 || rec.Body.String() != "2345" {
		t.Fatalf("range request failed: %d %q", rec.Code, rec.Body.String())
	}

	// ?view=files lists files and hides .stache.
	rec = doReq(srv, "GET", "staches.example.com", withShareToken("/s/main/docs/q4/?view=files", q4Token), nil, nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "index.md") || strings.Contains(rec.Body.String(), ".stache") {
		t.Fatalf("listing failed: %d %s", rec.Code, rec.Body.String())
	}

	// .stache internal metadata must return 404.
	if rec := doReq(srv, "GET", "staches.example.com", withShareToken("/s/main/docs/q4/.stache/share.json", q4Token), nil, nil); rec.Code != 404 {
		t.Fatalf("expected 404 for .stache/share.json, got %d", rec.Code)
	}

	// Make share restricted to a domain glob and verify public/member/outsider.
	if rec := doReq(srv, "PATCH", "stache.example.com", "/api/shares/q4", []byte(`{"access":{"public":false,"members":false,"emails":["*@1984.vc"],"roles":[]}}`), adminHdr); rec.Code != 200 {
		t.Fatalf("patch share: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(srv, "GET", "staches.example.com", "/s/main/docs/q4/", nil, nil); rec.Code != 401 {
		t.Fatalf("expected 401 for anonymous on private share, got %d", rec.Code)
	}
	if rec := doReq(srv, "GET", "staches.example.com", "/s/main/docs/q4/", nil, map[string]string{"X-Test-User": "outsider"}); rec.Code != 403 {
		t.Fatalf("expected 403 for outsider on restricted share, got %d", rec.Code)
	}
	if rec := doReq(srv, "GET", "staches.example.com", "/s/main/docs/q4/", nil, map[string]string{"X-Test-User": "member"}); rec.Code != 200 {
		t.Fatalf("expected 200 for member on private share, got %d", rec.Code)
	}

	// State API + CAS + comments on /api/stashes/q4/...
	rec = doReq(srv, "PUT", "stache.example.com", "/api/stashes/q4/state", []byte(`{"step":1}`), map[string]string{
		"X-Test-User": "admin",
		"If-Match":    "0",
	})
	if rec.Code != 200 {
		t.Fatalf("state PUT: %d %s", rec.Code, rec.Body.String())
	}
	var doc struct {
		Version int `json:"version"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &doc)
	if doc.Version != 1 {
		t.Fatalf("expected state version 1, got %d", doc.Version)
	}
	// Stale If-Match -> 412
	rec = doReq(srv, "PATCH", "stache.example.com", "/api/stashes/q4/state", []byte(`{"step":2}`), map[string]string{
		"X-Test-User": "admin",
		"If-Match":    "0",
	})
	if rec.Code != 412 {
		t.Fatalf("expected 412 on stale If-Match, got %d", rec.Code)
	}
	// Comments create + list
	rec = doReq(srv, "POST", "stache.example.com", "/api/stashes/q4/comments", []byte(`{"file":"index.md","body":"Nice!"}`), adminHdr)
	if rec.Code != 201 {
		t.Fatalf("comment create: %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq(srv, "GET", "stache.example.com", "/api/stashes/q4/comments", nil, map[string]string{"X-Test-User": "member"})
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Nice!") {
		t.Fatalf("comments list: %d %s", rec.Code, rec.Body.String())
	}
}
