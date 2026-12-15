package server

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/1984vc/1984-stache/internal/buckets"
	"github.com/1984vc/1984-stache/internal/config"
	"github.com/1984vc/1984-stache/internal/state"
)

func TestHostRouting(t *testing.T) {
	cfg := config.Config{
		Listen:        "127.0.0.1:8080",
		DataDir:       t.TempDir(),
		PublicOrigin:  "https://stache.example.com",
		ContentOrigin: "https://staches.example.com",
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	bm, err := buckets.New(cfg.DataDir, false)
	if err != nil {
		t.Fatalf("buckets.New: %v", err)
	}
	srv := New(cfg, bm, state.NewCache())
	defer srv.Close()

	// Register a shell-only route to verify content host cannot reach it.
	srv.shellMux.HandleFunc("GET /api/ping", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"pong": "shell"})
	})

	cases := []struct {
		host   string
		path   string
		status int
	}{
		{"stache.example.com", "/health", http.StatusOK},
		{"staches.example.com", "/health", http.StatusOK},
		{"stache.example.com", "/api/ping", http.StatusOK},
		{"staches.example.com", "/api/ping", http.StatusNotFound},
		{"evil.example.com", "/health", http.StatusMisdirectedRequest},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(http.MethodGet, "http://"+tc.host+tc.path, nil)
		req.Host = tc.host
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != tc.status {
			t.Errorf("GET %s (Host: %s) = %d, want %d", tc.path, tc.host, rec.Code, tc.status)
		}
	}
}
