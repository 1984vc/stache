package server

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/1984vc/1984-stache/internal/buckets"
)

type bucketSummary struct {
	Slug        string         `json:"slug"`
	Title       string         `json:"title"`
	Description string         `json:"description"`
	Admins      buckets.Admins `json:"admins"`
	CreatedAt   string         `json:"createdAt"`
	UpdatedAt   string         `json:"updatedAt"`
	IsAdmin     bool           `json:"isAdmin"`
}

func bucketToSummary(b *buckets.Bucket, id *Identity, s *Server) bucketSummary {
	admins := b.Admins
	if admins.Emails == nil {
		admins.Emails = []string{}
	}
	if admins.Roles == nil {
		admins.Roles = []string{}
	}
	return bucketSummary{
		Slug:        b.Slug,
		Title:       b.Title,
		Description: b.Description,
		Admins:      admins,
		CreatedAt:   b.CreatedAt,
		UpdatedAt:   b.UpdatedAt,
		IsAdmin:     s.isBucketAdmin(b, id),
	}
}

func (s *Server) handleBucketsList(w http.ResponseWriter, r *http.Request) {
	id := s.authenticate(r)
	if id == nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	list := s.buckets.AdminBuckets(id.Email, id.Roles)
	if id.Via == "admin-token" {
		list = s.buckets.List()
	}
	out := make([]bucketSummary, 0, len(list))
	for _, b := range list {
		if strings.TrimSpace(id.TokenBucket) != "" && !strings.EqualFold(b.Slug, id.TokenBucket) {
			continue
		}
		out = append(out, bucketToSummary(b, id, s))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"buckets":   out,
		"canCreate": s.isAdmin(id),
	})
}

func (s *Server) handleBucketGet(w http.ResponseWriter, r *http.Request) {
	b, id, ok := s.requireBucketManager(w, r, r.PathValue("bucket"), false)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"bucket":    bucketToSummary(b, id, s),
		"canDelete": s.isAdmin(id),
	})
}

func (s *Server) handleBucketCreate(w http.ResponseWriter, r *http.Request) {
	id, ok := s.requireAdminMutation(w, r)
	if !ok {
		return
	}
	var input buckets.CreateInput
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_request", "message": "invalid json"})
		return
	}
	b, err := s.buckets.Create(input, id.Email)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"bucket": bucketToSummary(b, id, s)})
}

func (s *Server) handleBucketUpdate(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("bucket")
	if _, _, ok := s.requireBucketManager(w, r, slug, true); !ok {
		return
	}
	var input buckets.UpdateInput
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_request", "message": "invalid json"})
		return
	}
	b, err := s.buckets.Update(slug, input)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	id := s.authenticate(r)
	writeJSON(w, http.StatusOK, map[string]any{"bucket": bucketToSummary(b, id, s)})
}

func (s *Server) handleBucketDelete(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdminMutation(w, r); !ok {
		return
	}
	slug := strings.ToLower(strings.TrimSpace(r.PathValue("bucket")))
	if err := s.buckets.Delete(slug); err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": slug})
}

// bucketFromQuery extracts the required bucket parameter for scoped operations.
func bucketFromQuery(r *http.Request) string {
	return strings.TrimSpace(r.URL.Query().Get("bucket"))
}
