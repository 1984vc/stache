package server

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/1984vc/1984-stache/internal/buckets"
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
	b, _, ok := s.requireBucketAdmin(w, r, bucketFromQuery(r))
	if !ok {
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
	entries, err := b.Store.ListAdmin(rel)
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
		sum := toShareSummary(b, *found)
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
	b, _, ok := s.requireBucketAdmin(w, r, bucketFromQuery(r))
	if !ok {
		return
	}
	raw := r.URL.Query().Get("path")
	if raw == "" {
		raw = "/"
	}
	st, err := b.Store.StatAdmin(raw)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	var shareInfo *shareSummary
	if st.Type == "dir" && st.Share != "" {
		if found := b.Store.ResolveShare(st.Share); found != nil {
			sum := toShareSummary(b, *found)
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
	b, _, ok := s.requireBucketAdmin(w, r, bucketFromQuery(r))
	if !ok {
		return
	}
	rel := r.URL.Query().Get("path")
	f, info, err := b.Store.OpenFileAdmin(rel)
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
	b, _, ok := s.requireBucketAdminMutation(w, r, bucketFromQuery(r))
	if !ok {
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
	st, err := b.Store.WriteFileCAS(rel, data, r.Header.Get("Content-Type"), expectedSHA, createOnly)
	if err != nil {
		writeStoreError(w, err)
		return
	}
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
	b, _, ok := s.requireBucketAdminMutation(w, r, body.Bucket)
	if !ok {
		return
	}
	rel, err := store.CleanPath(body.Path, false)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	if err := b.Store.MkdirAll(rel); err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"bucket": b.Slug, "created": true, "path": apiPath(rel)})
}

func (s *Server) requireMoveCopyBuckets(w http.ResponseWriter, r *http.Request, bodyBucket, fromBucket, toBucket string) (*buckets.Bucket, *buckets.Bucket, bool) {
	fb, tb := strings.TrimSpace(fromBucket), strings.TrimSpace(toBucket)
	if fb == "" {
		fb = strings.TrimSpace(bodyBucket)
	}
	if tb == "" {
		tb = strings.TrimSpace(bodyBucket)
	}
	if fb == "" || tb == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bucket_required", "message": "bucket (or from_bucket/to_bucket) is required."})
		return nil, nil, false
	}
	src, _, ok := s.requireBucketAdminMutation(w, r, fb)
	if !ok {
		return nil, nil, false
	}
	if fb == tb {
		return src, src, true
	}
	dst, _, ok := s.requireBucketAdminMutation(w, r, tb)
	if !ok {
		return nil, nil, false
	}
	return src, dst, true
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
	src, dst, ok := s.requireMoveCopyBuckets(w, r, body.Bucket, body.FromBucket, body.ToBucket)
	if !ok {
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
	if src == dst {
		err = src.Store.Move(from, to)
	} else {
		err = dst.Store.MoveFromStore(src.Store, from, to)
	}
	if err != nil {
		writeStoreError(w, err)
		return
	}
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
	src, dst, ok := s.requireMoveCopyBuckets(w, r, body.Bucket, body.FromBucket, body.ToBucket)
	if !ok {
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
	if src == dst {
		err = src.Store.Copy(from, to, body.Recursive)
	} else {
		err = dst.Store.CopyFromStore(src.Store, from, to, body.Recursive)
	}
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "from_bucket": src.Slug, "to_bucket": dst.Slug, "from": apiPath(from), "to": apiPath(to)})
}

func (s *Server) handleFSDelete(w http.ResponseWriter, r *http.Request) {
	b, _, ok := s.requireBucketAdminMutation(w, r, bucketFromQuery(r))
	if !ok {
		return
	}
	rel, err := store.CleanPath(r.URL.Query().Get("path"), false)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	rec := r.URL.Query().Get("recursive")
	recursive := rec == "1" || strings.EqualFold(rec, "true")
	if err := b.Store.Delete(rel, recursive); err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"bucket": b.Slug, "deleted": true, "path": apiPath(rel)})
}
