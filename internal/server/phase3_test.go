package server

import (
	"context"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/1984vc/1984-stache/internal/auth"
	"github.com/1984vc/1984-stache/internal/buckets"
	"github.com/1984vc/1984-stache/internal/config"
	"github.com/1984vc/1984-stache/internal/state"
)

func TestPhase3AuthMCPAndContentOpenHandshake(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Config{
		Listen:        "127.0.0.1:8080",
		DataDir:       dir,
		PublicOrigin:  "https://stache.example.com",
		ContentOrigin: "https://staches.example.com",
		AdminEmails:   []string{"admin@1984.vc"},
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	bm, err := buckets.New(dir, false)
	if err != nil {
		t.Fatalf("buckets.New: %v", err)
	}
	if _, err := bm.Create(buckets.CreateInput{Slug: "main", Title: "Main", Admins: &buckets.Admins{Emails: []string{"admin@1984.vc"}}}, ""); err != nil {
		t.Fatalf("create bucket: %v", err)
	}
	authStore, err := auth.Open(filepath.Join(dir, ".stache", "app.db"), "")
	if err != nil {
		t.Fatalf("auth.Open: %v", err)
	}
	defer authStore.Close()

	srv := New(cfg, bm, state.NewCache(), auth.NewHandler(cfg, authStore))
	defer srv.Close()

	adminPrincipal := auth.Principal{Email: "admin@1984.vc", Name: "Admin", Sub: "sub-1"}
	sessID, err := authStore.CreateSession(context.Background(), adminPrincipal, time.Hour)
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	bearerTok, _, err := authStore.CreateToken(context.Background(), "mcp", adminPrincipal, "full", time.Hour)
	if err != nil {
		t.Fatalf("CreateToken: %v", err)
	}

	// /mcp rejects shell session cookie (Bearer-only!)
	rec := doReq(srv, "POST", "stache.example.com", "/mcp", []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`), map[string]string{
		"Cookie": "stache_session=" + sessID,
	})
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected /mcp to reject cookie with 401, got %d", rec.Code)
	}

	// /mcp accepts Bearer token and can call run_lua + share_directory
	rec = doReq(srv, "POST", "stache.example.com", "/mcp", []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"run_lua","arguments":{"bucket":"main","code":"assert(fs.write('/priv/index.md', '# Secret')); assert(fs.write('/outside.md', '# Outside'))"}}}`), map[string]string{
		"Authorization": "Bearer " + bearerTok,
	})
	if rec.Code != 200 || strings.Contains(rec.Body.String(), `"isError":true`) {
		t.Fatalf("MCP run_lua failed: %d %s", rec.Code, rec.Body.String())
	}

	// Share /priv privately (members/admin only)
	rec = doReq(srv, "POST", "stache.example.com", "/api/shares", []byte(`{"bucket":"main","path":"/priv","slug":"priv","public":false}`), map[string]string{
		"Authorization": "Bearer " + bearerTok,
	})
	if rec.Code != 201 {
		t.Fatalf("share /priv failed: %d %s", rec.Code, rec.Body.String())
	}

	// Shell session cookie mints content-origin view grant via /api/open?next=/s/main/priv/
	rec = doReq(srv, "GET", "stache.example.com", "/api/open?next="+url.QueryEscape("/s/main/priv/"), nil, map[string]string{
		"Cookie": "stache_session=" + sessID,
	})
	if rec.Code != http.StatusFound {
		t.Fatalf("expected 302 from /open, got %d %s", rec.Code, rec.Body.String())
	}
	loc, err := url.Parse(rec.Header().Get("Location"))
	if err != nil || loc.Host != "staches.example.com" || loc.Path != "/_open" {
		t.Fatalf("unexpected /open redirect: %q", rec.Header().Get("Location"))
	}

	// Content host /_open verifies grant and sets stache_view cookie
	rec = doReq(srv, "GET", "staches.example.com", loc.RequestURI(), nil, nil)
	if rec.Code != http.StatusFound {
		t.Fatalf("expected 302 from content /_open, got %d %s", rec.Code, rec.Body.String())
	}
	var viewCookie string
	for _, c := range rec.Result().Cookies() {
		if c.Name == "stache_view" {
			viewCookie = c.Value
		}
	}
	if viewCookie == "" {
		t.Fatalf("expected stache_view cookie from /_open")
	}

	// Content host serves private share using stache_view cookie
	rec = doReq(srv, "GET", "staches.example.com", "/s/main/priv/", nil, map[string]string{
		"Cookie": "stache_view=" + viewCookie,
	})
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Secret") {
		t.Fatalf("expected private share content via stache_view cookie, got %d %s", rec.Code, rec.Body.String())
	}
	// The view grant is scoped to the share (/priv): it can read the shared
	// file but cannot escape to sibling paths or .stache metadata even as admin.
	rec = doReq(srv, "GET", "staches.example.com", "/api/fs/file?bucket=main&path=/priv/index.md", nil, map[string]string{
		"Cookie": "stache_view=" + viewCookie,
	})
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Secret") {
		t.Fatalf("scoped view grant file read: %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq(srv, "GET", "staches.example.com", "/api/fs/file?bucket=main&path=/outside.md", nil, map[string]string{
		"Cookie": "stache_view=" + viewCookie,
	})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for out-of-scope read via view grant, got %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq(srv, "GET", "staches.example.com", "/api/fs/file?bucket=main&path=/priv/.stache/share.json", nil, map[string]string{
		"Cookie": "stache_view=" + viewCookie,
	})
	if rec.Code == 200 {
		t.Fatalf("view grant leaked .stache metadata: %d %s", rec.Code, rec.Body.String())
	}

	// /llms.txt and /cli work on shell host and 404 on content host
	if rec := doReq(srv, "GET", "stache.example.com", "/llms.txt", nil, nil); rec.Code != 200 || !strings.Contains(rec.Body.String(), "run_lua") {
		t.Fatalf("/llms.txt failed: %d", rec.Code)
	}
	if rec := doReq(srv, "GET", "staches.example.com", "/llms.txt", nil, nil); rec.Code != 404 {
		t.Fatalf("expected 404 on content host for /llms.txt, got %d", rec.Code)
	}
}
