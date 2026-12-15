package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/1984vc/1984-stache/internal/history"
	"github.com/1984vc/1984-stache/internal/search"
)

func (s *Server) handleSearchAPI(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		writeJSON(w, http.StatusOK, map[string]any{"query": "", "matches": []search.GrepMatch{}, "truncated": false})
		return
	}
	basePath := r.URL.Query().Get("path")
	include := r.URL.Query().Get("include")
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	matches, truncated, err := search.Grep(r.Context(), s.store, search.GrepOptions{
		Pattern:       q,
		BasePath:      basePath,
		Include:       include,
		CaseSensitive: r.URL.Query().Get("case") == "1",
		Literal:       r.URL.Query().Get("regex") != "1",
		Limit:         limit,
	})
	if err != nil {
		writeStoreError(w, err)
		return
	}
	if matches == nil {
		matches = []search.GrepMatch{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"query":     q,
		"matches":   matches,
		"truncated": truncated,
	})
}

func (s *Server) handleHistoryLog(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	if s.history == nil || !s.history.Enabled() {
		writeJSON(w, http.StatusOK, map[string]any{"enabled": false, "entries": []history.Entry{}})
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	entries, err := s.history.Log(r.Context(), r.URL.Query().Get("path"), limit)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"enabled": true, "entries": entries})
}

func (s *Server) handleHistoryCommit(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdminMutation(w, r); !ok {
		return
	}
	if s.history == nil || !s.history.Enabled() {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "history_disabled"})
		return
	}
	var body struct {
		Message string `json:"message"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	sha, committed, err := s.history.Commit(r.Context(), body.Message)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "commit_failed", "message": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"committed": committed, "sha": sha})
}

func (s *Server) handleHistoryShow(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	if s.history == nil || !s.history.Enabled() {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "history_disabled"})
		return
	}
	data, err := s.history.Show(r.Context(), r.URL.Query().Get("sha"), r.URL.Query().Get("path"))
	if errors.Is(err, history.ErrBadSHA) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_request", "message": err.Error()})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not_found", "message": err.Error()})
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write(data)
}

func (s *Server) handleHistoryRestore(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdminMutation(w, r); !ok {
		return
	}
	if s.history == nil || !s.history.Enabled() {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "history_disabled"})
		return
	}
	var body struct {
		SHA  string `json:"sha"`
		Path string `json:"path"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_request"})
		return
	}
	newSHA, err := s.history.Restore(r.Context(), body.SHA, body.Path)
	if errors.Is(err, history.ErrBadSHA) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_request", "message": err.Error()})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "restore_failed", "message": err.Error()})
		return
	}
	_ = s.store.RefreshShares()
	writeJSON(w, http.StatusOK, map[string]any{"restored": true, "sha": newSHA})
}
