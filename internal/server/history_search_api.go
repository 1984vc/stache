package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/1984vc/1984-stache/internal/history"
	"github.com/1984vc/1984-stache/internal/search"
	"github.com/1984vc/1984-stache/internal/store"
	"github.com/1984vc/1984-stache/internal/textedit"
)

func (s *Server) handleSearchAPI(w http.ResponseWriter, r *http.Request) {
	basePath := r.URL.Query().Get("path")
	if basePath == "" {
		basePath = "/"
	}
	b, _, rel, _, ok := s.requirePathRead(w, r, bucketFromQuery(r), basePath, true)
	if !ok {
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		writeJSON(w, http.StatusOK, map[string]any{"bucket": b.Slug, "query": "", "matches": []search.GrepMatch{}, "truncated": false})
		return
	}
	include := r.URL.Query().Get("include")
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	contextLines, _ := strconv.Atoi(r.URL.Query().Get("context"))
	filesOnly := r.URL.Query().Get("files_only") == "1" || strings.EqualFold(r.URL.Query().Get("files_only"), "true")
	matches, truncated, err := search.Grep(r.Context(), b.Store, search.GrepOptions{
		Pattern:       q,
		BasePath:      rel,
		Include:       include,
		CaseSensitive: r.URL.Query().Get("case") == "1",
		Literal:       r.URL.Query().Get("regex") != "1",
		Limit:         limit,
		Context:       contextLines,
		FilesOnly:     filesOnly,
	})
	if err != nil {
		writeStoreError(w, err)
		return
	}
	if matches == nil {
		matches = []search.GrepMatch{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"bucket":    b.Slug,
		"query":     q,
		"matches":   matches,
		"truncated": truncated,
	})
}

func (s *Server) handleHistoryLog(w http.ResponseWriter, r *http.Request) {
	b, _, ok := s.requireBucketAdminManagement(w, r, bucketFromQuery(r))
	if !ok {
		return
	}
	if b.History == nil || !b.History.Enabled() {
		writeJSON(w, http.StatusOK, map[string]any{"bucket": b.Slug, "enabled": false, "entries": []history.Entry{}})
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	entries, err := b.History.Log(r.Context(), r.URL.Query().Get("path"), limit)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"bucket": b.Slug, "enabled": true, "entries": entries})
}

func (s *Server) handleHistoryCommit(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Bucket  string `json:"bucket"`
		Message string `json:"message"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	b, _, ok := s.requireBucketAdminManagementMutation(w, r, body.Bucket)
	if !ok {
		return
	}
	if b.History == nil || !b.History.Enabled() {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "history_disabled"})
		return
	}
	sha, committed, err := b.History.Commit(r.Context(), body.Message)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "commit_failed", "message": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"bucket": b.Slug, "committed": committed, "sha": sha})
}

func (s *Server) handleHistoryShow(w http.ResponseWriter, r *http.Request) {
	b, _, ok := s.requireBucketAdminManagement(w, r, bucketFromQuery(r))
	if !ok {
		return
	}
	if b.History == nil || !b.History.Enabled() {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "history_disabled"})
		return
	}
	data, err := b.History.Show(r.Context(), r.URL.Query().Get("sha"), r.URL.Query().Get("path"))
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

func (s *Server) handleHistoryDiff(w http.ResponseWriter, r *http.Request) {
	b, _, ok := s.requireBucketAdminManagement(w, r, bucketFromQuery(r))
	if !ok {
		return
	}
	if b.History == nil || !b.History.Enabled() {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "history_disabled"})
		return
	}
	rel, err := store.CleanPath(r.URL.Query().Get("path"), false)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	fromSHA := strings.TrimSpace(r.URL.Query().Get("from_sha"))
	toSHA := strings.TrimSpace(r.URL.Query().Get("to_sha"))
	ctx := r.Context()

	var before, after []byte
	var fromLabel, toLabel string
	if toSHA == "" {
		data, rerr := b.Store.ReadFileAdmin(rel)
		if rerr != nil {
			writeStoreError(w, rerr)
			return
		}
		after = data
		toLabel = "working"
		if fromSHA != "" {
			sha, rerr := b.History.ResolveCommit(ctx, fromSHA)
			if rerr != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_request", "message": rerr.Error()})
				return
			}
			fromLabel = sha
			if old, found, rerr := b.History.ShowOptional(ctx, sha, rel); rerr != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_request", "message": rerr.Error()})
				return
			} else if found {
				before = old
			}
		} else {
			sha, rerr := b.History.LatestCommitForPath(ctx, rel)
			if rerr != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal", "message": rerr.Error()})
				return
			}
			if sha != "" {
				fromLabel = sha
				if old, found, rerr := b.History.ShowOptional(ctx, sha, rel); rerr != nil {
					writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal", "message": rerr.Error()})
					return
				} else if found {
					before = old
				}
			}
		}
	} else {
		toCommit, rerr := b.History.ResolveCommit(ctx, toSHA)
		if rerr != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_request", "message": rerr.Error()})
			return
		}
		toLabel = toCommit
		data, found, rerr := b.History.ShowOptional(ctx, toCommit, rel)
		if rerr != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_request", "message": rerr.Error()})
			return
		}
		if !found {
			writeStoreError(w, store.ErrNotFound)
			return
		}
		after = data
		if fromSHA != "" {
			fromCommit, rerr := b.History.ResolveCommit(ctx, fromSHA)
			if rerr != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_request", "message": rerr.Error()})
				return
			}
			fromLabel = fromCommit
			if old, found, rerr := b.History.ShowOptional(ctx, fromCommit, rel); rerr != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_request", "message": rerr.Error()})
				return
			} else if found {
				before = old
			}
		} else {
			parent, has, rerr := b.History.ParentCommit(ctx, toCommit)
			if rerr != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal", "message": rerr.Error()})
				return
			}
			if has {
				fromLabel = parent
				if old, found, rerr := b.History.ShowOptional(ctx, parent, rel); rerr != nil {
					writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal", "message": rerr.Error()})
					return
				} else if found {
					before = old
				}
			}
		}
	}
	if textedit.IsBinary(before) || textedit.IsBinary(after) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "binary_file", "message": "Text diff is not available for binary files."})
		return
	}
	diff := textedit.UnifiedDiff("/"+rel, string(before), string(after), 3)
	writeJSON(w, http.StatusOK, map[string]any{
		"bucket":  b.Slug,
		"path":    "/" + rel,
		"url":     s.workspaceURL(b.Slug, rel),
		"fromSha": fromLabel,
		"toSha":   toLabel,
		"diff":    diff,
	})
}

func (s *Server) handleHistoryRestore(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Bucket string `json:"bucket"`
		SHA    string `json:"sha"`
		Path   string `json:"path"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_request"})
		return
	}
	b, id, ok := s.requireBucketAdminManagementMutation(w, r, body.Bucket)
	if !ok {
		return
	}
	if b.History == nil || !b.History.Enabled() {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "history_disabled"})
		return
	}
	newSHA, err := b.History.Restore(r.Context(), body.SHA, body.Path)
	if errors.Is(err, history.ErrBadSHA) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_request", "message": err.Error()})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "restore_failed", "message": err.Error()})
		return
	}
	_ = b.Store.RefreshShares()
	if rel, cleanErr := store.CleanPath(body.Path, false); cleanErr == nil {
		s.publishWatch(b.Slug, rel, "history_restore", "", actorFromIdentity(id))
	}
	writeJSON(w, http.StatusOK, map[string]any{"bucket": b.Slug, "restored": true, "sha": newSHA})
}
