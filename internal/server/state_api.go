package server

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/1984vc/1984-stache/internal/buckets"
	"github.com/1984vc/1984-stache/internal/state"
	"github.com/1984vc/1984-stache/internal/store"
)

func parseIfMatchVersion(r *http.Request) (*int, error) {
	raw := strings.TrimSpace(r.Header.Get("If-Match"))
	if raw == "" {
		raw = strings.TrimSpace(r.URL.Query().Get("ifMatch"))
	}
	if raw == "" {
		return nil, nil
	}
	raw = strings.Trim(raw, `"`)
	raw = strings.TrimPrefix(raw, "W/")
	raw = strings.Trim(raw, `"`)
	v, err := strconv.Atoi(raw)
	if err != nil || v < 0 {
		return nil, errors.New("invalid If-Match version")
	}
	return &v, nil
}

func (s *Server) resolveStateStore(w http.ResponseWriter, slug string) (*buckets.Bucket, *store.Share, *state.Store, bool) {
	b, sh := s.resolveShare(slug)
	if sh == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not_found"})
		return nil, nil, nil, false
	}
	if !sh.State.Enabled {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "state_disabled"})
		return nil, nil, nil, false
	}
	st, err := s.stateCache.Get(b.Store.StateDBPath(sh))
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "state_open_failed", "message": err.Error()})
		return nil, nil, nil, false
	}
	return b, sh, st, true
}

func (s *Server) handleStateGet(w http.ResponseWriter, r *http.Request) {
	b, sh, st, ok := s.resolveStateStore(w, r.PathValue("slug"))
	if !ok {
		return
	}
	id := s.authenticate(r)
	if !s.canReadShareRequest(r, b, sh, id) {
		s.writeAccessDenied(w, id)
		return
	}
	doc, err := st.Get(r.Context())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal", "message": err.Error()})
		return
	}
	w.Header().Set("ETag", `"`+strconv.Itoa(doc.Version)+`"`)
	writeJSON(w, http.StatusOK, doc)
}

func (s *Server) handleStatePut(w http.ResponseWriter, r *http.Request) {
	b, sh, st, ok := s.resolveStateStore(w, r.PathValue("slug"))
	if !ok {
		return
	}
	id := s.authenticate(r)
	if !s.canWriteStateRequest(r, b, sh, id) {
		s.writeAccessDenied(w, id)
		return
	}
	if !checkMutationAllowed(w, r, id, s.mutationOriginFor(r, id)) {
		return
	}
	ifMatch, err := parseIfMatchVersion(r)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_request", "message": err.Error()})
		return
	}
	maxBytes := sh.State.MaxBytes
	if maxBytes <= 0 {
		maxBytes = 256 * 1024
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, int64(maxBytes)+1))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_request", "message": err.Error()})
		return
	}
	if len(body) > maxBytes {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]any{"error": "too_large", "maxBytes": maxBytes})
		return
	}
	actor := actorEmail(id)
	doc, err := st.Put(r.Context(), string(body), actor, ifMatch)
	if errors.Is(err, state.ErrConflict) {
		writeJSON(w, http.StatusPreconditionFailed, map[string]string{"error": "conflict", "message": "state version mismatch"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_request", "message": err.Error()})
		return
	}
	w.Header().Set("ETag", `"`+strconv.Itoa(doc.Version)+`"`)
	writeJSON(w, http.StatusOK, doc)
}

func (s *Server) handleStatePatch(w http.ResponseWriter, r *http.Request) {
	b, sh, st, ok := s.resolveStateStore(w, r.PathValue("slug"))
	if !ok {
		return
	}
	id := s.authenticate(r)
	if !s.canWriteStateRequest(r, b, sh, id) {
		s.writeAccessDenied(w, id)
		return
	}
	if !checkMutationAllowed(w, r, id, s.mutationOriginFor(r, id)) {
		return
	}
	ifMatch, err := parseIfMatchVersion(r)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_request", "message": err.Error()})
		return
	}
	maxBytes := sh.State.MaxBytes
	if maxBytes <= 0 {
		maxBytes = 256 * 1024
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, int64(maxBytes)+1))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_request", "message": err.Error()})
		return
	}
	if len(body) > maxBytes {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]any{"error": "too_large", "maxBytes": maxBytes})
		return
	}
	doc, err := st.Patch(r.Context(), string(body), actorEmail(id), ifMatch)
	if errors.Is(err, state.ErrConflict) {
		writeJSON(w, http.StatusPreconditionFailed, map[string]string{"error": "conflict", "message": "state version mismatch"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_request", "message": err.Error()})
		return
	}
	w.Header().Set("ETag", `"`+strconv.Itoa(doc.Version)+`"`)
	writeJSON(w, http.StatusOK, doc)
}

func (s *Server) handleStateDelete(w http.ResponseWriter, r *http.Request) {
	b, sh, st, ok := s.resolveStateStore(w, r.PathValue("slug"))
	if !ok {
		return
	}
	id := s.authenticate(r)
	if !s.canWriteStateRequest(r, b, sh, id) {
		s.writeAccessDenied(w, id)
		return
	}
	if !checkMutationAllowed(w, r, id, s.mutationOriginFor(r, id)) {
		return
	}
	doc, err := st.Reset(r.Context(), actorEmail(id))
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal", "message": err.Error()})
		return
	}
	w.Header().Set("ETag", `"`+strconv.Itoa(doc.Version)+`"`)
	writeJSON(w, http.StatusOK, doc)
}

func (s *Server) handleCommentsList(w http.ResponseWriter, r *http.Request) {
	b, sh := s.resolveShare(r.PathValue("slug"))
	if sh == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not_found"})
		return
	}
	id := s.authenticate(r)
	if !s.canReadShareRequest(r, b, sh, id) {
		s.writeAccessDenied(w, id)
		return
	}
	st, err := s.stateCache.Get(b.Store.StateDBPath(sh))
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal", "message": err.Error()})
		return
	}
	comments, err := st.ListComments(r.Context())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal", "message": err.Error()})
		return
	}
	if comments == nil {
		comments = []state.Comment{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"comments": comments})
}

func (s *Server) handleCommentsCreate(w http.ResponseWriter, r *http.Request) {
	b, sh := s.resolveShare(r.PathValue("slug"))
	if sh == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not_found"})
		return
	}
	id := s.authenticate(r)
	if id == nil || !s.canReadShareRequest(r, b, sh, id) {
		s.writeAccessDenied(w, id)
		return
	}
	if !checkMutationAllowed(w, r, id, s.mutationOriginFor(r, id)) {
		return
	}
	var body struct {
		File   string `json:"file"`
		Anchor string `json:"anchor"`
		Body   string `json:"body"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_request", "message": "invalid json"})
		return
	}
	body.Body = strings.TrimSpace(body.Body)
	if body.Body == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_request", "message": "body is required"})
		return
	}
	st, err := s.stateCache.Get(b.Store.StateDBPath(sh))
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal", "message": err.Error()})
		return
	}
	c, err := st.AddComment(r.Context(), state.Comment{
		ID:          newRandomID(8),
		File:        strings.TrimPrefix(body.File, "/"),
		Anchor:      body.Anchor,
		Body:        body.Body,
		AuthorEmail: id.Email,
		AuthorName:  id.Name,
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal", "message": err.Error()})
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"comment": c})
}

func (s *Server) handleCommentPatch(w http.ResponseWriter, r *http.Request) {
	b, sh := s.resolveShare(r.PathValue("slug"))
	if sh == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not_found"})
		return
	}
	id := s.authenticate(r)
	if id == nil || !s.canReadShareRequest(r, b, sh, id) {
		s.writeAccessDenied(w, id)
		return
	}
	if !checkMutationAllowed(w, r, id, s.mutationOriginFor(r, id)) {
		return
	}
	var body struct {
		Resolved bool `json:"resolved"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_request", "message": "invalid json"})
		return
	}
	st, err := s.stateCache.Get(b.Store.StateDBPath(sh))
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal", "message": err.Error()})
		return
	}
	c, err := st.SetCommentResolved(r.Context(), r.PathValue("id"), body.Resolved, id.Email)
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not_found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal", "message": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"comment": c})
}

func newRandomID(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
