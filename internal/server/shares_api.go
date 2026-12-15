package server

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/1984vc/1984-stache/internal/store"
)

type shareSummary struct {
	Slug          string            `json:"slug"`
	Path          string            `json:"path"`
	Title         string            `json:"title"`
	Description   string            `json:"description"`
	Kind          string            `json:"kind"`
	Entry         string            `json:"entry"`
	EntryMode     string            `json:"entryMode"`
	Tags          []string          `json:"tags"`
	Access        store.Access      `json:"access"`
	AccessSummary string            `json:"accessSummary"`
	State         store.StateConfig `json:"state"`
	CSP           store.CSP         `json:"csp"`
	URL           string            `json:"url"`
	CreatedAt     string            `json:"createdAt"`
	UpdatedAt     string            `json:"updatedAt"`
}

func describeAccess(a store.Access) string {
	if a.Public {
		return "Public"
	}
	var parts []string
	if a.Members {
		parts = append(parts, "Signed-in members")
	}
	if len(a.Roles) > 0 {
		parts = append(parts, "Roles: "+strings.Join(a.Roles, ", "))
	}
	if len(a.Emails) > 0 {
		parts = append(parts, "Emails: "+strings.Join(a.Emails, ", "))
	}
	if len(parts) == 0 {
		return "Admins only"
	}
	return strings.Join(parts, "; ")
}

func toShareSummary(sh store.Share) shareSummary {
	tags := sh.Tags
	if tags == nil {
		tags = []string{}
	}
	return shareSummary{
		Slug:          sh.Slug,
		Path:          apiPath(sh.Path),
		Title:         sh.Title,
		Description:   sh.Description,
		Kind:          sh.Kind,
		Entry:         sh.Entry,
		EntryMode:     sh.EntryMode,
		Tags:          tags,
		Access:        sh.Access,
		AccessSummary: describeAccess(sh.Access),
		State:         sh.State,
		CSP:           sh.CSP,
		URL:           "/s/" + sh.Slug + "/",
		CreatedAt:     sh.CreatedAt,
		UpdatedAt:     sh.UpdatedAt,
	}
}

func (s *Server) handleSharesList(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	shares := s.store.Shares()
	out := make([]shareSummary, 0, len(shares))
	for _, sh := range shares {
		out = append(out, toShareSummary(*sh))
	}
	writeJSON(w, http.StatusOK, map[string]any{"shares": out})
}

func (s *Server) handleSharesCreate(w http.ResponseWriter, r *http.Request) {
	id, ok := s.requireAdminMutation(w, r)
	if !ok {
		return
	}
	var body struct {
		Path *string `json:"path"`
		store.ShareInput
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_request", "message": "invalid json"})
		return
	}
	if body.Path == nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_request", "message": "path is required"})
		return
	}
	sh, created, err := s.store.ShareDirectory(*body.Path, body.ShareInput, id.Email)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	writeJSON(w, status, map[string]any{"share": toShareSummary(sh), "created": created})
}

func (s *Server) handleShareGet(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	slug := r.PathValue("slug")
	sh := s.store.ResolveShare(slug)
	if sh == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not_found"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"share": toShareSummary(*sh)})
}

func (s *Server) handleSharePatch(w http.ResponseWriter, r *http.Request) {
	id, ok := s.requireAdminMutation(w, r)
	if !ok {
		return
	}
	slug := r.PathValue("slug")
	var input store.ShareInput
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_request", "message": "invalid json"})
		return
	}
	sh, err := s.store.UpdateShare(slug, input, id.Email)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"share": toShareSummary(sh)})
}

func (s *Server) handleShareDelete(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdminMutation(w, r); !ok {
		return
	}
	slug := r.PathValue("slug")
	sh, err := s.store.Unshare(slug)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"unshared": true, "share": toShareSummary(sh)})
}
