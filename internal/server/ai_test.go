package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/1984vc/1984-stache/internal/buckets"
	"github.com/1984vc/1984-stache/internal/config"
	"github.com/1984vc/1984-stache/internal/state"
)

func newAITestServer(t *testing.T, upstreamURL, apiKey string, authFn Authenticator) *Server {
	t.Helper()
	cfg := config.Config{
		Listen:              "127.0.0.1:8080",
		DataDir:             t.TempDir(),
		PublicOrigin:        "https://stache.example.com",
		ContentOrigin:       "https://staches.example.com",
		AdminEmails:         []string{"admin@1984.vc"},
		OpenRouterAPIKey:    apiKey,
		OpenRouterModel:     "deepseek/deepseek-chat",
		OpenRouterBaseURL:   upstreamURL,
		OpenRouterMaxTokens: 2048,
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	bm, err := buckets.New(cfg.DataDir, false)
	if err != nil {
		t.Fatalf("buckets.New: %v", err)
	}
	if _, err := bm.Create(buckets.CreateInput{
		Slug:  "main",
		Title: "Main",
		Admins: &buckets.Admins{
			Emails: []string{"admin@1984.vc", "bucketadmin@example.com"},
		},
	}, ""); err != nil {
		t.Fatalf("create bucket: %v", err)
	}
	srv := New(cfg, bm, state.NewCache())
	srv.SetAuthenticator(authFn)
	t.Cleanup(srv.Close)
	return srv
}

func aiTestAuth(r *http.Request) *Identity {
	switch r.Header.Get("X-Test-User") {
	case "admin":
		return &Identity{Email: "admin@1984.vc", Name: "Admin", Via: "bearer"}
	case "admin-cookie":
		return &Identity{Email: "admin@1984.vc", Name: "Admin", Via: "cookie"}
	case "admin-read":
		return &Identity{Email: "admin@1984.vc", Name: "Admin", Scope: "read", Via: "bearer"}
	case "bucketadmin":
		return &Identity{Email: "bucketadmin@example.com", Name: "Bucket Admin", Via: "bearer"}
	case "member":
		return &Identity{Email: "member@1984.vc", Name: "Member", Via: "bearer"}
	default:
		return nil
	}
}

func TestAIStatusAndChatRequireInstanceAdmin(t *testing.T) {
	var captured map[string]any
	var capturedAuth, capturedReferer, capturedTitle string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/completions" {
			http.NotFound(w, r)
			return
		}
		capturedAuth = r.Header.Get("Authorization")
		capturedReferer = r.Header.Get("HTTP-Referer")
		capturedTitle = r.Header.Get("X-Title")
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &captured)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Hello\"}}]}\n\n")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\" world\"}}]}\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer upstream.Close()

	srv := newAITestServer(t, upstream.URL, "test-key", aiTestAuth)

	// Status is fail-closed for anonymous, non-admin, and bucket-only admin.
	for name, hdr := range map[string]map[string]string{
		"anonymous":   nil,
		"member":      {"X-Test-User": "member"},
		"bucketadmin": {"X-Test-User": "bucketadmin"},
	} {
		rec := doReq(srv, "GET", "stache.example.com", "/api/ai/status", nil, hdr)
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"enabled":false`) {
			t.Fatalf("%s status: %d %s", name, rec.Code, rec.Body.String())
		}
	}
	rec := doReq(srv, "GET", "stache.example.com", "/api/ai/status", nil, map[string]string{"X-Test-User": "admin"})
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"enabled":true`) || !strings.Contains(rec.Body.String(), `"model":"deepseek/deepseek-chat"`) {
		t.Fatalf("admin status: %d %s", rec.Code, rec.Body.String())
	}

	chatBody := []byte(`{"model":"evil/expensive-model","max_tokens":99999,"messages":[{"role":"user","content":"hi"}]}`)

	// Unauthenticated -> 401.
	if rec := doReq(srv, "POST", "stache.example.com", "/api/ai/chat", chatBody, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous chat: %d %s", rec.Code, rec.Body.String())
	}
	// Non-admin and bucket-only admin -> 403.
	for _, user := range []string{"member", "bucketadmin"} {
		if rec := doReq(srv, "POST", "stache.example.com", "/api/ai/chat", chatBody, map[string]string{"X-Test-User": user}); rec.Code != http.StatusForbidden {
			t.Fatalf("%s chat should be 403: %d %s", user, rec.Code, rec.Body.String())
		}
	}
	// Read-only admin token -> 403.
	if rec := doReq(srv, "POST", "stache.example.com", "/api/ai/chat", chatBody, map[string]string{"X-Test-User": "admin-read"}); rec.Code != http.StatusForbidden {
		t.Fatalf("read-only admin chat should be 403: %d %s", rec.Code, rec.Body.String())
	}
	// Cookie mutation without CSRF -> 403.
	if rec := doReq(srv, "POST", "stache.example.com", "/api/ai/chat", chatBody, map[string]string{"X-Test-User": "admin-cookie"}); rec.Code != http.StatusForbidden {
		t.Fatalf("cookie chat without CSRF should be 403: %d %s", rec.Code, rec.Body.String())
	}
	// Empty messages -> 400.
	if rec := doReq(srv, "POST", "stache.example.com", "/api/ai/chat", []byte(`{"messages":[]}`), map[string]string{"X-Test-User": "admin"}); rec.Code != http.StatusBadRequest {
		t.Fatalf("empty messages should be 400: %d %s", rec.Code, rec.Body.String())
	}
	// Content origin cannot reach the AI proxy.
	if rec := doReq(srv, "POST", "staches.example.com", "/api/ai/chat", chatBody, map[string]string{"X-Test-User": "admin"}); rec.Code != http.StatusNotFound {
		t.Fatalf("content host chat should be 404: %d %s", rec.Code, rec.Body.String())
	}

	// Admin bearer succeeds, streams SSE, and gets hardened upstream payload.
	rec = doReq(srv, "POST", "stache.example.com", "/api/ai/chat", chatBody, map[string]string{"X-Test-User": "admin"})
	if rec.Code != 200 || !strings.Contains(rec.Header().Get("Content-Type"), "text/event-stream") {
		t.Fatalf("admin chat: %d %q %s", rec.Code, rec.Header().Get("Content-Type"), rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"Hello"`) || !strings.Contains(rec.Body.String(), `" world"`) {
		t.Fatalf("admin chat SSE body missing chunks: %s", rec.Body.String())
	}
	if capturedAuth != "Bearer test-key" {
		t.Fatalf("upstream Authorization = %q", capturedAuth)
	}
	if capturedReferer != "https://stache.example.com" || capturedTitle != "Stache" {
		t.Fatalf("upstream referer/title = %q %q", capturedReferer, capturedTitle)
	}
	if captured["model"] != "deepseek/deepseek-chat" {
		t.Fatalf("client model override was not replaced: %v", captured["model"])
	}
	if captured["stream"] != true {
		t.Fatalf("upstream stream = %v", captured["stream"])
	}
	if captured["max_tokens"] != float64(2048) {
		t.Fatalf("max_tokens = %v, want clamp 2048", captured["max_tokens"])
	}

	// Admin cookie with CSRF also succeeds.
	rec = doReq(srv, "POST", "stache.example.com", "/api/ai/chat", chatBody, map[string]string{
		"X-Test-User":   "admin-cookie",
		"X-Stache-CSRF": "1",
	})
	if rec.Code != 200 {
		t.Fatalf("admin cookie chat with CSRF: %d %s", rec.Code, rec.Body.String())
	}

	// Concurrent request limiter returns 429 once a key is saturated.
	if !srv.aiLimiter.acquire("admin@1984.vc") || !srv.aiLimiter.acquire("admin@1984.vc") {
		t.Fatalf("failed to preset limiter")
	}
	if rec := doReq(srv, "POST", "stache.example.com", "/api/ai/chat", chatBody, map[string]string{"X-Test-User": "admin"}); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("rate limited chat should be 429: %d %s", rec.Code, rec.Body.String())
	}
	srv.aiLimiter.release("admin@1984.vc")
	srv.aiLimiter.release("admin@1984.vc")
}

func TestAIUnconfiguredFailsClosed(t *testing.T) {
	srv := newAITestServer(t, "https://openrouter.ai/api/v1", "", aiTestAuth)
	rec := doReq(srv, "GET", "stache.example.com", "/api/ai/status", nil, map[string]string{"X-Test-User": "admin"})
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"enabled":false`) {
		t.Fatalf("unconfigured status: %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq(srv, "POST", "stache.example.com", "/api/ai/chat", []byte(`{"messages":[{"role":"user","content":"hi"}]}`), map[string]string{"X-Test-User": "admin"})
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("unconfigured chat should be 503: %d %s", rec.Code, rec.Body.String())
	}
}
