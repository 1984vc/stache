package server

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"

	"github.com/1984vc/1984-stache/internal/buckets"
	"github.com/1984vc/1984-stache/internal/search"
	"github.com/1984vc/1984-stache/internal/store"
	"github.com/1984vc/1984-stache/internal/textedit"
)

const maxUploadBytes = 50 << 20 // 50 MiB

func apiPath(rel string) string {
	if rel == "" {
		return "/"
	}
	return "/" + rel
}

func encodeRelSegments(rel string) string {
	clean := strings.Trim(strings.TrimSpace(rel), "/")
	if clean == "" {
		return ""
	}
	parts := strings.Split(clean, "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return strings.Join(parts, "/")
}

func (s *Server) workspaceURL(bucketSlug, rel string) string {
	base := strings.TrimRight(s.cfg.PublicOrigin, "/") + "/" + url.PathEscape(bucketSlug)
	if enc := encodeRelSegments(rel); enc != "" {
		return base + "/" + enc
	}
	return base
}

func (s *Server) shareURLForPath(b *buckets.Bucket, rel string, isDir bool) string {
	if b == nil {
		return ""
	}
	sh := s.urlShareForPath(b, rel)
	if sh == nil {
		return ""
	}
	base := strings.TrimRight(s.cfg.PublicOrigin, "/") + "/s/" + url.PathEscape(b.Slug)
	if enc := encodeRelSegments(rel); enc != "" {
		base += "/" + enc
	}
	if isDir && !strings.HasSuffix(base, "/") {
		base += "/"
	}
	if token := publicShareToken(sh); token != "" {
		base = appendShareQuery(base, token)
	}
	return base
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
	case errors.Is(err, store.ErrCaseCollision):
		var cce *store.CaseCollisionError
		if errors.As(err, &cce) {
			writeJSON(w, http.StatusConflict, map[string]any{
				"error":     "case_collision",
				"message":   cce.Error(),
				"requested": cce.Requested,
				"existing":  cce.Existing,
			})
			return
		}
		writeJSON(w, http.StatusConflict, map[string]string{"error": "case_collision", "message": err.Error()})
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
		Shared    bool `json:"shared"`
		HasShares bool `json:"hasShares,omitempty"`
	}
	allShares := b.Store.Shares()
	out := make([]entryOut, 0, len(entries))
	for _, e := range entries {
		rawEntryPath := strings.TrimPrefix(e.Path, "/")
		hasShares := e.Share != ""
		for _, candidate := range allShares {
			if candidate.Path == rawEntryPath || strings.HasPrefix(candidate.Path, rawEntryPath+"/") {
				hasShares = true
				break
			}
		}
		e.Path = apiPath(e.Path)
		out = append(out, entryOut{
			Entry:     e,
			Shared:    e.Share != "",
			HasShares: hasShares,
		})
	}
	var sh *shareSummary
	if found := b.Store.ShareAtPath(rel); found != nil {
		sum := toShareSummaryForViewer(b, *found, isAdmin)
		sh = &sum
	}
	resp := map[string]any{
		"bucket":  b.Slug,
		"path":    apiPath(rel),
		"url":     s.workspaceURL(b.Slug, rel),
		"parent":  parentAPIPath(rel),
		"share":   sh,
		"entries": out,
	}
	if shareURL := s.shareURLForPath(b, rel, true); shareURL != "" {
		resp["shareUrl"] = shareURL
	}
	writeJSON(w, http.StatusOK, resp)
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
	if st.Share != "" {
		if found := b.Store.ResolveShare(st.Share); found != nil {
			sum := toShareSummaryForViewer(b, *found, isAdmin)
			shareInfo = &sum
		}
	}
	resp := map[string]any{
		"bucket":      b.Slug,
		"name":        st.Name,
		"path":        st.Path,
		"url":         s.workspaceURL(b.Slug, rel),
		"type":        st.Type,
		"size":        st.Size,
		"contentType": st.ContentType,
		"sha256":      st.SHA256,
		"updatedAt":   st.ModTime,
		"share":       st.Share,
		"shareInfo":   shareInfo,
	}
	if shareURL := s.shareURLForPath(b, rel, st.Type == "dir"); shareURL != "" {
		resp["shareUrl"] = shareURL
	}
	writeJSON(w, http.StatusOK, resp)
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
	if s.collab != nil {
		s.collab.NotifyPath(b.Path, rel)
	}
	w.Header().Set("ETag", `"`+st.SHA256+`"`)
	resp := map[string]any{
		"bucket": b.Slug,
		"url":    s.workspaceURL(b.Slug, rel),
		"file": map[string]any{
			"path":        st.Path,
			"size":        st.Size,
			"sha256":      st.SHA256,
			"contentType": st.ContentType,
		},
	}
	if shareURL := s.shareURLForPath(b, rel, false); shareURL != "" {
		resp["shareUrl"] = shareURL
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleFSRead(w http.ResponseWriter, r *http.Request) {
	b, _, rel, isAdmin, ok := s.requirePathRead(w, r, bucketFromQuery(r), r.URL.Query().Get("path"), false)
	if !ok {
		return
	}
	var (
		data []byte
		err  error
	)
	if isAdmin {
		data, err = b.Store.ReadFileAdmin(rel)
	} else {
		data, err = b.Store.ReadFile(rel)
	}
	if err != nil {
		writeStoreError(w, err)
		return
	}
	q := r.URL.Query()
	offset, _ := strconv.Atoi(q.Get("offset"))
	limit, _ := strconv.Atoi(q.Get("limit"))
	lineNumbers := q.Get("line_numbers") == "1" || strings.EqualFold(q.Get("line_numbers"), "true")
	outline := q.Get("outline") == "1" || strings.EqualFold(q.Get("outline"), "true")

	res := textedit.ReadWindow(data, textedit.ReadOptions{
		Offset:      offset,
		Limit:       limit,
		LineNumbers: lineNumbers,
		AutoOutline: textedit.IsMarkdownPath(rel),
		Outline:     outline,
	})
	resp := map[string]any{
		"bucket":      b.Slug,
		"path":        "/" + rel,
		"url":         s.workspaceURL(b.Slug, rel),
		"sha256":      res.SHA256,
		"size":        res.Size,
		"contentType": store.ContentTypeFor(rel),
	}
	if shareURL := s.shareURLForPath(b, rel, false); shareURL != "" {
		resp["shareUrl"] = shareURL
	}
	if res.Binary {
		resp["binary"] = true
		resp["message"] = "Binary file; use GET /api/fs/file?bucket=" + b.Slug + "&path=/" + rel + " to download raw bytes."
		writeJSON(w, http.StatusOK, resp)
		return
	}
	resp["totalLines"] = res.TotalLines
	resp["offset"] = res.Offset
	resp["endLine"] = res.EndLine
	resp["truncated"] = res.Truncated
	if res.NextOffset > 0 {
		resp["nextOffset"] = res.NextOffset
	}
	resp["content"] = res.Content
	if len(res.Headings) > 0 {
		resp["headings"] = res.Headings
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleFSEdit(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Bucket         string          `json:"bucket"`
		Path           string          `json:"path"`
		OldText        string          `json:"old_text"`
		NewText        string          `json:"new_text"`
		ReplaceAll     bool            `json:"replace_all"`
		Edits          []textedit.Edit `json:"edits"`
		ExpectedSHA256 *string         `json:"expected_sha256"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_request", "message": "invalid json"})
		return
	}
	b, id, rel, _, ok := s.requirePathWrite(w, r, body.Bucket, body.Path, false)
	if !ok {
		return
	}

	edits := body.Edits
	if len(edits) == 0 && body.OldText != "" {
		edits = []textedit.Edit{{
			OldText:    body.OldText,
			NewText:    body.NewText,
			ReplaceAll: body.ReplaceAll,
		}}
	}
	if len(edits) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{
			"error":   "bad_request",
			"message": "provide old_text/new_text or edits[]",
		})
		return
	}

	tx := b.Store.BeginTx()
	if body.ExpectedSHA256 != nil {
		if err := tx.ExpectSHA256(rel, *body.ExpectedSHA256); err != nil {
			writeStoreError(w, err)
			return
		}
	}
	raw, err := tx.ReadFile(rel)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	if len(raw) > textedit.MaxTextEditBytes {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]any{
			"error":    "too_large",
			"message":  "File exceeds text edit limit; use PUT /api/fs/file for large files.",
			"maxBytes": textedit.MaxTextEditBytes,
		})
		return
	}
	if textedit.IsBinary(raw) {
		writeJSON(w, http.StatusBadRequest, map[string]string{
			"error":   "binary_file",
			"message": "Cannot run text edits on a binary file; use PUT /api/fs/file.",
		})
		return
	}
	if body.ExpectedSHA256 != nil {
		if st, err := b.Store.Stat(rel); err == nil && st.SHA256 != *body.ExpectedSHA256 {
			writeStoreError(w, &store.ConflictError{Path: rel, Expected: *body.ExpectedSHA256, Actual: st.SHA256})
			return
		}
	}

	before := string(raw)
	applied, err := textedit.ApplyEdits(before, edits)
	if err != nil {
		if ee, ok := textedit.IsEditError(err); ok {
			status := http.StatusBadRequest
			if ee.Code == "not_found" {
				status = http.StatusUnprocessableEntity
			} else if ee.Code == "ambiguous" {
				status = http.StatusConflict
			}
			payload := map[string]any{
				"error":   ee.Code,
				"message": ee.Message,
			}
			if ee.Hint != "" {
				payload["hint"] = ee.Hint
			}
			if len(ee.Lines) > 0 {
				payload["lines"] = ee.Lines
			}
			writeJSON(w, status, payload)
			return
		}
		writeStoreError(w, err)
		return
	}

	diff := textedit.UnifiedDiff("/"+rel, before, applied.Content, 3)
	if err := tx.WriteFile(rel, []byte(applied.Content)); err != nil {
		writeStoreError(w, err)
		return
	}
	stats, err := tx.Commit()
	if err != nil {
		writeStoreError(w, err)
		return
	}
	st := stats[0]
	s.publishWatch(b.Slug, rel, "edit", st.SHA256, actorFromIdentity(id))
	if s.collab != nil {
		s.collab.NotifyPath(b.Path, rel)
	}
	w.Header().Set("ETag", `"`+st.SHA256+`"`)
	resp := map[string]any{
		"bucket":       b.Slug,
		"path":         "/" + rel,
		"url":          s.workspaceURL(b.Slug, rel),
		"sha256":       st.SHA256,
		"size":         st.Size,
		"totalLines":   applied.TotalLines,
		"applied":      applied.Applied,
		"replacements": applied.Replacements,
		"matchMode":    applied.MatchMode,
		"diff":         diff,
		"file":         st,
	}
	if shareURL := s.shareURLForPath(b, rel, false); shareURL != "" {
		resp["shareUrl"] = shareURL
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleFSGlob(w http.ResponseWriter, r *http.Request) {
	basePath := r.URL.Query().Get("path")
	if basePath == "" {
		basePath = "/"
	}
	b, _, rel, _, ok := s.requirePathRead(w, r, bucketFromQuery(r), basePath, true)
	if !ok {
		return
	}
	pattern := strings.TrimSpace(r.URL.Query().Get("pattern"))
	if pattern == "" {
		pattern = "**/*"
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	entries, truncated, err := search.GlobWithOptions(b.Store, search.GlobOptions{
		BasePath: rel,
		Pattern:  pattern,
		Limit:    limit,
		Sort:     r.URL.Query().Get("sort"),
	})
	if err != nil {
		writeStoreError(w, err)
		return
	}
	files := make([]map[string]any, 0, len(entries))
	for _, e := range entries {
		files = append(files, map[string]any{
			"path":      e.Path,
			"size":      e.Size,
			"updatedAt": e.UpdatedAt,
			"url":       s.workspaceURL(b.Slug, strings.TrimPrefix(e.Path, "/")),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"bucket":    b.Slug,
		"path":      apiPath(rel),
		"pattern":   pattern,
		"files":     files,
		"truncated": truncated,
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
	writeJSON(w, http.StatusCreated, map[string]any{"bucket": b.Slug, "created": true, "path": apiPath(rel), "url": s.workspaceURL(b.Slug, rel)})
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
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "from_bucket": src.Slug, "to_bucket": dst.Slug, "from": apiPath(from), "to": apiPath(to), "url": s.workspaceURL(dst.Slug, to)})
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
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "from_bucket": src.Slug, "to_bucket": dst.Slug, "from": apiPath(from), "to": apiPath(to), "url": s.workspaceURL(dst.Slug, to)})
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
