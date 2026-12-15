package server

import (
	"encoding/json"
	"net/http"

	"github.com/1984vc/1984-stache/internal/config"
	"github.com/1984vc/1984-stache/internal/state"
	"github.com/1984vc/1984-stache/internal/store"
)

type Server struct {
	cfg        config.Config
	store      *store.Store
	stateCache *state.StoreCache
	authFn     Authenticator

	shellMux   *http.ServeMux
	contentMux *http.ServeMux
}

func New(cfg config.Config, st *store.Store, stateCache *state.StoreCache) *Server {
	s := &Server{
		cfg:        cfg,
		store:      st,
		stateCache: stateCache,
		shellMux:   http.NewServeMux(),
		contentMux: http.NewServeMux(),
	}
	st.SetEvictHook(stateCache.ClosePrefix)
	s.registerRoutes()
	return s
}

func (s *Server) registerRoutes() {
	// Health
	s.shellMux.HandleFunc("GET /health", s.handleHealth)
	s.contentMux.HandleFunc("GET /health", s.handleHealth)

	// Admin filesystem API (shell host only)
	s.shellMux.HandleFunc("GET /api/fs/list", s.handleFSList)
	s.shellMux.HandleFunc("GET /api/fs/stat", s.handleFSStat)
	s.shellMux.HandleFunc("GET /api/fs/file", s.handleFSFileGet)
	s.shellMux.HandleFunc("HEAD /api/fs/file", s.handleFSFileGet)
	s.shellMux.HandleFunc("PUT /api/fs/file", s.handleFSFilePut)
	s.shellMux.HandleFunc("POST /api/fs/dir", s.handleFSMkdir)
	s.shellMux.HandleFunc("POST /api/fs/move", s.handleFSMove)
	s.shellMux.HandleFunc("POST /api/fs/copy", s.handleFSCopy)
	s.shellMux.HandleFunc("DELETE /api/fs", s.handleFSDelete)

	// Shares API (shell host only)
	s.shellMux.HandleFunc("GET /api/shares", s.handleSharesList)
	s.shellMux.HandleFunc("POST /api/shares", s.handleSharesCreate)
	s.shellMux.HandleFunc("GET /api/shares/{slug}", s.handleShareGet)
	s.shellMux.HandleFunc("PATCH /api/shares/{slug}", s.handleSharePatch)
	s.shellMux.HandleFunc("DELETE /api/shares/{slug}", s.handleShareDelete)

	// Per-stache state & comments API (shell host only)
	s.shellMux.HandleFunc("GET /api/stashes/{slug}/state", s.handleStateGet)
	s.shellMux.HandleFunc("PUT /api/stashes/{slug}/state", s.handleStatePut)
	s.shellMux.HandleFunc("PATCH /api/stashes/{slug}/state", s.handleStatePatch)
	s.shellMux.HandleFunc("DELETE /api/stashes/{slug}/state", s.handleStateDelete)
	s.shellMux.HandleFunc("GET /api/stashes/{slug}/comments", s.handleCommentsList)
	s.shellMux.HandleFunc("POST /api/stashes/{slug}/comments", s.handleCommentsCreate)
	s.shellMux.HandleFunc("PATCH /api/stashes/{slug}/comments/{id}", s.handleCommentPatch)

	// Content host routes
	s.contentMux.HandleFunc("GET /_assets/location.js", s.handleLocationJS)
	s.contentMux.HandleFunc("/s/", s.handleServeShare)

	// In single-origin mode (local dev), expose content routes on shellMux as well.
	if !s.cfg.SeparateContentHost() {
		s.shellMux.HandleFunc("GET /_assets/location.js", s.handleLocationJS)
		s.shellMux.HandleFunc("/s/", s.handleServeShare)
	}
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if s.cfg.SeparateContentHost() {
		if config.MatchHost(r.Host, s.cfg.PublicHost(), s.cfg.PublicScheme()) {
			s.shellMux.ServeHTTP(w, r)
			return
		}
		if config.MatchHost(r.Host, s.cfg.ContentHost(), s.cfg.ContentScheme()) {
			s.contentMux.ServeHTTP(w, r)
			return
		}
		writeJSON(w, http.StatusMisdirectedRequest, map[string]string{
			"error": "unknown host",
		})
		return
	}

	// Single-origin mode (local dev): accept configured host.
	if r.Host != "" && !config.MatchHost(r.Host, s.cfg.PublicHost(), s.cfg.PublicScheme()) {
		writeJSON(w, http.StatusMisdirectedRequest, map[string]string{
			"error": "unknown host",
		})
		return
	}
	s.shellMux.ServeHTTP(w, r)
}

func (s *Server) Close() {
	s.stateCache.CloseAll()
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
