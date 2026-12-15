package server

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/1984vc/1984-stache/internal/store"
)

const maxUploadBytes = 50 << 20 // 50 MiB

func apiPath(rel string) string {
	if rel == "" {
		return "/"
	}
	return "/" + rel
}

func parentAPIPath(rel string) *string {
	if rel == "" {
		return nil
	}
	if i := strings.LastIndex(rel, "/"); i >= 0 {
		p := "/" + rel[:i]
		return &p
	}
	root := "/"
	return &root
}

func writeStoreError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrInvalidPath), errors.Is(err, store.ErrBadRequest):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_request", "message": err.Error()})
	case errors.Is(err, store.ErrNotFound):
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not_found", "message": err.Error()})
	case errors.Is(err, store.ErrExists):
		writeJSON(w, http.StatusConflict, map[string]string{"error": "already_exists", "message": err.Error()})
	case errors.Is(err, store.ErrNotEmpty):
		writeJSON(w, http.StatusConflict, map[string]string{"error": "not_empty", "message": err.Error()})
	case errors.Is(err, store.ErrNestedShare):
		writeJSON(w, http.StatusConflict, map[string]string{"error": "nested_share", "message": err.Error()})
	case errors.Is(err, store.ErrConflict):
		var ce *store.ConflictError
		if errors.As(err, &ce) {
			writeJSON(w, http.StatusConflict, map[string]any{
				"error":    "conflict",
				"message":  ce.Error(),
				"path":     "/" + ce.Path,
				"expected": ce.Expected,
				"actual":   ce.Actual,
			})
			return
		}
		writeJSON(w, http.StatusConflict, map[string]string{"error": "conflict", "message": err.Error()})
	default:
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal", "message": err.Error()})
	}
}

func (s *Server) handleFSList(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	raw := r.URL.Query().Get("path")
	if raw == "" {
		raw = "/"
	}
	rel, err := store.CleanPath(raw, true)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	entries, err := s.store.ListAdmin(rel)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	type entryOut struct {
		store.Entry
		Shared bool `json:"shared"`
	}
	out := make([]entryOut, 0, len(entries))
	for _, e := range entries {
		e.Path = apiPath(e.Path)
		out = append(out, entryOut{
			Entry:  e,
			Shared: e.Type == "dir" && e.Share != "",
		})
	}
	var sh *shareSummary
	if found := s.store.ShareAtPath(rel); found != nil {
		sum := toShareSummary(*found)
		sh = &sum
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"path":    apiPath(rel),
		"parent":  parentAPIPath(rel),
		"share":   sh,
		"entries": out,
	})
}

func (s *Server) handleFSStat(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	raw := r.URL.Query().Get("path")
	if raw == "" {
		raw = "/"
	}
	st, err := s.store.StatAdmin(raw)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	var shareInfo *shareSummary
	if st.Type == "dir" && st.Share != "" {
		if found := s.store.ResolveShare(st.Share); found != nil {
			sum := toShareSummary(*found)
			shareInfo = &sum
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"name":        st.Name,
		"path":        st.Path,
		"type":        st.Type,
		"size":        st.Size,
		"contentType": st.ContentType,
		"sha256":      st.SHA256,
		"updatedAt":   st.ModTime,
		"share":       st.Share,
		"shareInfo":   shareInfo,
	})
}

func (s *Server) handleFSFileGet(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	rel := r.URL.Query().Get("path")
	f, info, err := s.store.OpenFileAdmin(rel)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	defer f.Close()
	if info.IsDir() {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not_found", "message": "path is a directory"})
		return
	}
	w.Header().Set("Content-Type", store.ContentTypeFor(info.Name()))
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, info.Name(), info.ModTime(), f)
}

func (s *Server) handleFSFilePut(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdminMutation(w, r); !ok {
		return
	}
	rel := r.URL.Query().Get("path")
	r.Body = http.MaxBytesReader(w, r.Body, maxUploadBytes+1)
	data, err := io.ReadAll(r.Body)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeJSON(w, http.StatusRequestEntityTooLarge, map[string]any{"error": "too_large", "maxBytes": maxUploadBytes})
			return
		}
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_request", "message": err.Error()})
		return
	}
	if len(data) > maxUploadBytes {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]any{"error": "too_large", "maxBytes": maxUploadBytes})
		return
	}
	var expectedSHA *string
	if ifMatch := strings.TrimSpace(r.Header.Get("If-Match")); ifMatch != "" {
		clean := strings.Trim(strings.TrimPrefix(ifMatch, "W/"), `"`)
		expectedSHA = &clean
	}
	createOnly := strings.TrimSpace(r.Header.Get("If-None-Match")) == "*"
	st, err := s.store.WriteFileCAS(rel, data, r.Header.Get("Content-Type"), expectedSHA, createOnly)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	w.Header().Set("ETag", `"`+st.SHA256+`"`)
	writeJSON(w, http.StatusOK, map[string]any{
		"file": map[string]any{
			"path":        st.Path,
			"size":        st.Size,
			"sha256":      st.SHA256,
			"contentType": st.ContentType,
		},
	})
}

func (s *Server) handleFSMkdir(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdminMutation(w, r); !ok {
		return
	}
	var body struct {
		Path string `json:"path"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_request", "message": "invalid json"})
		return
	}
	rel, err := store.CleanPath(body.Path, false)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	if err := s.store.MkdirAll(rel); err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"created": true, "path": apiPath(rel)})
}

func (s *Server) handleFSMove(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdminMutation(w, r); !ok {
		return
	}
	var body struct {
		From string `json:"from"`
		To   string `json:"to"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_request", "message": "invalid json"})
		return
	}
	from, err := store.CleanPath(body.From, false)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	to, err := store.CleanPath(body.To, false)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	if err := s.store.Move(from, to); err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "from": apiPath(from), "to": apiPath(to)})
}

func (s *Server) handleFSCopy(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdminMutation(w, r); !ok {
		return
	}
	var body struct {
		From      string `json:"from"`
		To        string `json:"to"`
		Recursive bool   `json:"recursive"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_request", "message": "invalid json"})
		return
	}
	from, err := store.CleanPath(body.From, false)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	to, err := store.CleanPath(body.To, false)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	if err := s.store.Copy(from, to, body.Recursive); err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "from": apiPath(from), "to": apiPath(to)})
}

func (s *Server) handleFSDelete(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdminMutation(w, r); !ok {
		return
	}
	rel, err := store.CleanPath(r.URL.Query().Get("path"), false)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	rec := r.URL.Query().Get("recursive")
	recursive := rec == "1" || strings.EqualFold(rec, "true")
	if err := s.store.Delete(rel, recursive); err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "path": apiPath(rel)})
}
