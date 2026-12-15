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
	s.shellMux.HandleFunc("GET /health", s.handleHealth)
	s.contentMux.HandleFunc("GET /health", s.handleHealth)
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
