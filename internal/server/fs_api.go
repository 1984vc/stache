package server

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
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
	raw := r.URL.Query().Get("path")
	if raw == "" {
		raw = "/"
	}
	b, _, rel, isAdmin, ok := s.requirePathRead(w, r, bucketFromQuery(r), raw, true)
	if !ok {
		return
	}
	var (
		entries []store.Entry
		err     error
	)
	if isAdmin {
		entries, err = b.Store.ListAdmin(rel)
	} else {
		entries, err = b.Store.List(rel)
	}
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
	if found := b.Store.ShareAtPath(rel); found != nil {
		sum := toShareSummaryForViewer(b, *found, isAdmin)
		sh = &sum
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"bucket":  b.Slug,
		"path":    apiPath(rel),
		"parent":  parentAPIPath(rel),
		"share":   sh,
		"entries": out,
	})
}

func (s *Server) handleFSStat(w http.ResponseWriter, r *http.Request) {
	raw := r.URL.Query().Get("path")
	if raw == "" {
		raw = "/"
	}
	b, _, rel, isAdmin, ok := s.requirePathRead(w, r, bucketFromQuery(r), raw, true)
	if !ok {
		return
	}
	var (
		st  store.Stat
		err error
	)
	if isAdmin {
		st, err = b.Store.StatAdmin(rel)
	} else {
		st, err = b.Store.Stat(rel)
	}
	if err != nil {
		writeStoreError(w, err)
		return
	}
	var shareInfo *shareSummary
	if st.Type == "dir" && st.Share != "" {
		if found := b.Store.ResolveShare(st.Share); found != nil {
			sum := toShareSummaryForViewer(b, *found, isAdmin)
			shareInfo = &sum
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"bucket":      b.Slug,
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
	b, _, rel, isAdmin, ok := s.requirePathRead(w, r, bucketFromQuery(r), r.URL.Query().Get("path"), false)
	if !ok {
		return
	}
	var (
		f    *os.File
		info os.FileInfo
		err  error
	)
	if isAdmin {
		f, info, err = b.Store.OpenFileAdmin(rel)
	} else {
		f, info, err = b.Store.OpenFile(rel)
	}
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
	b, id, rel, _, ok := s.requirePathWrite(w, r, bucketFromQuery(r), r.URL.Query().Get("path"), false)
	if !ok {
		return
	}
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
	st, err := b.Store.WriteFileCAS(rel, data, r.Header.Get("Content-Type"), expectedSHA, createOnly)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	s.publishWatch(b.Slug, rel, "write", st.SHA256, actorFromIdentity(id))
	w.Header().Set("ETag", `"`+st.SHA256+`"`)
	writeJSON(w, http.StatusOK, map[string]any{
		"bucket": b.Slug,
		"file": map[string]any{
			"path":        st.Path,
			"size":        st.Size,
			"sha256":      st.SHA256,
			"contentType": st.ContentType,
		},
	})
}

func (s *Server) handleFSMkdir(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Bucket string `json:"bucket"`
		Path   string `json:"path"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_request", "message": "invalid json"})
		return
	}
	b, id, rel, _, ok := s.requirePathWrite(w, r, body.Bucket, body.Path, false)
	if !ok {
		return
	}
	if err := b.Store.MkdirAll(rel); err != nil {
		writeStoreError(w, err)
		return
	}
	s.publishWatch(b.Slug, rel, "mkdir", "", actorFromIdentity(id))
	writeJSON(w, http.StatusCreated, map[string]any{"bucket": b.Slug, "created": true, "path": apiPath(rel)})
}

func (s *Server) handleFSMove(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Bucket     string `json:"bucket"`
		FromBucket string `json:"from_bucket"`
		ToBucket   string `json:"to_bucket"`
		From       string `json:"from"`
		To         string `json:"to"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_request", "message": "invalid json"})
		return
	}
	fb, tb := strings.TrimSpace(body.FromBucket), strings.TrimSpace(body.ToBucket)
	if fb == "" {
		fb = strings.TrimSpace(body.Bucket)
	}
	if tb == "" {
		tb = strings.TrimSpace(body.Bucket)
	}
	src, _, from, srcAdmin, ok := s.requirePathWrite(w, r, fb, body.From, false)
	if !ok {
		return
	}
	dst, dstID, to, _, ok := s.requirePathWrite(w, r, tb, body.To, false)
	if !ok {
		return
	}
	if !srcAdmin {
		if sh := src.Store.ShareForPath(from); sh != nil && sh.Path == from {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden", "message": "Cannot move the shared root directory."})
			return
		}
	}
	var err error
	if src == dst {
		err = src.Store.Move(from, to)
	} else {
		err = dst.Store.MoveFromStore(src.Store, from, to)
	}
	if err != nil {
		writeStoreError(w, err)
		return
	}
	s.publishWatch(src.Slug, from, "delete", "", actorFromIdentity(dstID))
	s.publishWatch(dst.Slug, to, "move", "", actorFromIdentity(dstID))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "from_bucket": src.Slug, "to_bucket": dst.Slug, "from": apiPath(from), "to": apiPath(to)})
}

func (s *Server) handleFSCopy(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Bucket     string `json:"bucket"`
		FromBucket string `json:"from_bucket"`
		ToBucket   string `json:"to_bucket"`
		From       string `json:"from"`
		To         string `json:"to"`
		Recursive  bool   `json:"recursive"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_request", "message": "invalid json"})
		return
	}
	fb, tb := strings.TrimSpace(body.FromBucket), strings.TrimSpace(body.ToBucket)
	if fb == "" {
		fb = strings.TrimSpace(body.Bucket)
	}
	if tb == "" {
		tb = strings.TrimSpace(body.Bucket)
	}
	src, _, from, _, ok := s.requirePathRead(w, r, fb, body.From, false)
	if !ok {
		return
	}
	dst, dstID, to, _, ok := s.requirePathWrite(w, r, tb, body.To, false)
	if !ok {
		return
	}
	var err error
	if src == dst {
		err = src.Store.Copy(from, to, body.Recursive)
	} else {
		err = dst.Store.CopyFromStore(src.Store, from, to, body.Recursive)
	}
	if err != nil {
		writeStoreError(w, err)
		return
	}
	s.publishWatch(dst.Slug, to, "copy", "", actorFromIdentity(dstID))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "from_bucket": src.Slug, "to_bucket": dst.Slug, "from": apiPath(from), "to": apiPath(to)})
}

func (s *Server) handleFSDelete(w http.ResponseWriter, r *http.Request) {
	b, id, rel, isAdmin, ok := s.requirePathWrite(w, r, bucketFromQuery(r), r.URL.Query().Get("path"), false)
	if !ok {
		return
	}
	if !isAdmin {
		if sh := b.Store.ShareForPath(rel); sh != nil && sh.Path == rel {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden", "message": "Cannot delete the shared root directory."})
			return
		}
	}
	rec := r.URL.Query().Get("recursive")
	recursive := rec == "1" || strings.EqualFold(rec, "true")
	if err := b.Store.Delete(rel, recursive); err != nil {
		writeStoreError(w, err)
		return
	}
	s.publishWatch(b.Slug, rel, "delete", "", actorFromIdentity(id))
	writeJSON(w, http.StatusOK, map[string]any{"bucket": b.Slug, "deleted": true, "path": apiPath(rel)})
}
