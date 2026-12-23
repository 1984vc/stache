package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/1984vc/1984-stache/internal/buckets"
	"github.com/1984vc/1984-stache/internal/store"
)

type shareSummary struct {
	Bucket        string            `json:"bucket"`
	BucketTitle   string            `json:"bucketTitle,omitempty"`
	Slug          string            `json:"slug"`
	Token         string            `json:"token,omitempty"`
	Path          string            `json:"path"`
	File          string            `json:"file,omitempty"`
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
	suffix := ""
	if a.Write {
		suffix = " · write"
	}
	if a.Public {
		return "Public" + suffix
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
	return strings.Join(parts, "; ") + suffix
}

func describeAccessPublic(a store.Access) string {
	suffix := ""
	if a.Write {
		suffix = " · write"
	}
	if a.Public {
		return "Public" + suffix
	}
	if a.Members {
		return "Signed-in members" + suffix
	}
	return "Restricted" + suffix
}

// toShareSummaryForViewer returns a share summary with ACL details (email
// globs and roles) redacted for non-admin callers.
func toShareSummaryForViewer(b *buckets.Bucket, sh store.Share, isAdmin bool) shareSummary {
	sum := toShareSummary(b, sh)
	if !isAdmin {
		sum.Token = ""
		sum.Access.Emails = nil
		sum.Access.Roles = nil
		sum.AccessSummary = describeAccessPublic(sh.Access)
	}
	return sum
}

func toShareSummary(b *buckets.Bucket, sh store.Share) shareSummary {
	tags := sh.Tags
	if tags == nil {
		tags = []string{}
	}
	bucketSlug := ""
	bucketTitle := ""
	if b != nil {
		bucketSlug = b.Slug
		bucketTitle = b.Title
	}
	token := ""
	if sh.Access.Public {
		token = sh.TokenValue()
	}
	return shareSummary{
		Bucket:        bucketSlug,
		BucketTitle:   bucketTitle,
		Slug:          sh.Slug,
		Token:         token,
		Path:          apiPath(sh.Path),
		File:          sh.File,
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
		URL:           publicShareURL(bucketSlug, sh),
		CreatedAt:     sh.CreatedAt,
		UpdatedAt:     sh.UpdatedAt,
	}
}

// publicPathURL builds the canonical web view URL for a bucket directory.
// Bucket slugs and paths are used directly; there is no share slug in URLs.
func publicPathURL(bucketSlug, rel string) string {
	out := "/s/" + url.PathEscape(bucketSlug) + "/"
	if rel != "" {
		out += encodePathSegments(rel) + "/"
	}
	return out
}

func publicFilePathURL(bucketSlug, rel string) string {
	out := "/s/" + url.PathEscape(bucketSlug) + "/"
	if rel != "" {
		out += encodePathSegments(rel)
	}
	return out
}

// relWithinShare strips shareRoot from fullRel, returning the path relative to
// the share root (without leading or trailing slashes).
func relWithinShare(shareRoot, fullRel string) string {
	shareRoot = strings.Trim(shareRoot, "/")
	fullRel = strings.Trim(fullRel, "/")
	if shareRoot == "" {
		return fullRel
	}
	if fullRel == shareRoot {
		return ""
	}
	if strings.HasPrefix(fullRel, shareRoot+"/") {
		return strings.TrimPrefix(fullRel, shareRoot+"/")
	}
	return fullRel
}

// publicSharePathURL builds a capability URL under /share/<code>/... rooted at
// the shared folder (or file).
func publicSharePathURL(code, relWithin string, isDir bool) string {
	out := "/share/" + url.PathEscape(strings.TrimSpace(code))
	relWithin = strings.Trim(relWithin, "/")
	if relWithin == "" {
		if isDir {
			return out + "/"
		}
		return out
	}
	out += "/" + encodePathSegments(relWithin)
	if isDir {
		out += "/"
	}
	return out
}

func publicShareURL(bucketSlug string, sh store.Share) string {
	if sh.Access.Public {
		if code := strings.TrimSpace(sh.TokenValue()); code != "" {
			return publicSharePathURL(code, "", !sh.IsFile())
		}
	}
	if sh.IsFile() {
		return publicFilePathURL(bucketSlug, sh.Path)
	}
	return publicPathURL(bucketSlug, sh.Path)
}

func (s *Server) slugForShare(b *buckets.Bucket, cleanPath string, forceNew bool) string {
	if !forceNew {
		if existing := b.Store.ShareAtPath(cleanPath); existing != nil {
			return existing.Slug
		}
	}
	for i := 0; i < 10; i++ {
		candidate := store.AutoShareSlug(b.Slug, cleanPath)
		if !s.buckets.SlugInUse(candidate) {
			return candidate
		}
	}
	return store.AutoShareSlug(b.Slug, cleanPath)
}

func (s *Server) handleSharesList(w http.ResponseWriter, r *http.Request) {
	bucketSlug := bucketFromQuery(r)
	if bucketSlug != "" {
		b, _, ok := s.requireBucketAdminManagement(w, r, bucketSlug)
		if !ok {
			return
		}
		shares := b.Store.Shares()
		out := make([]shareSummary, 0, len(shares))
		for _, sh := range shares {
			out = append(out, toShareSummary(b, *sh))
		}
		writeJSON(w, http.StatusOK, map[string]any{"bucket": b.Slug, "shares": out})
		return
	}
	id := s.authenticate(r)
	if id == nil {
		s.writeUnauthorized(w, r, "Sign in to list shares.")
		return
	}
	list := s.buckets.AdminBuckets(id.Email, id.Roles)
	if id.Via == "admin-token" {
		list = s.buckets.List()
	}
	out := make([]shareSummary, 0)
	for _, b := range list {
		if strings.TrimSpace(id.TokenBucket) != "" && !strings.EqualFold(b.Slug, id.TokenBucket) {
			continue
		}
		if !s.isBucketAdmin(b, id) {
			continue
		}
		for _, sh := range b.Store.Shares() {
			out = append(out, toShareSummary(b, *sh))
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"shares": out})
}

func (s *Server) handleSharesCreate(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Bucket string  `json:"bucket"`
		Path   *string `json:"path"`
		store.ShareInput
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_request", "message": "invalid json"})
		return
	}
	b, id, ok := s.requireBucketAdminManagementMutation(w, r, body.Bucket)
	if !ok {
		return
	}
	if body.Path == nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_request", "message": "path is required"})
		return
	}
	if body.Slug == nil || strings.TrimSpace(*body.Slug) == "" {
		cleanPath, err := store.ResolveShareTarget(*body.Path, body.File)
		if err != nil {
			writeStoreError(w, err)
			return
		}
		slug := s.slugForShare(b, cleanPath, body.New)
		body.Slug = &slug
	} else if otherBucket, existing := s.resolveShare(strings.TrimSpace(*body.Slug)); existing != nil && otherBucket != nil && otherBucket.Slug != b.Slug {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "already_exists", "message": fmt.Sprintf("share slug %q already exists in bucket %q", *body.Slug, otherBucket.Slug)})
		return
	}
	sh, created, err := b.Store.SharePath(*body.Path, body.ShareInput, id.Email)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	if otherBucket, existing := s.resolveShare(sh.Slug); existing != nil && otherBucket != nil && otherBucket.Slug != b.Slug {
		_, _ = b.Store.Unshare(sh.Slug)
		writeJSON(w, http.StatusConflict, map[string]string{"error": "already_exists", "message": fmt.Sprintf("share slug %q already exists in bucket %q", sh.Slug, otherBucket.Slug)})
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	writeJSON(w, status, map[string]any{"share": toShareSummary(b, sh), "created": created})
}

func (s *Server) handleShareGet(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	b, sh := s.resolveShare(slug)
	if sh == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not_found"})
		return
	}
	if _, _, ok := s.requireBucketAdminManagement(w, r, b.Slug); !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"share": toShareSummary(b, *sh)})
}

func (s *Server) handleSharePatch(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	b, _ := s.resolveShare(slug)
	if b == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not_found"})
		return
	}
	_, id, ok := s.requireBucketAdminManagementMutation(w, r, b.Slug)
	if !ok {
		return
	}
	var input store.ShareInput
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_request", "message": "invalid json"})
		return
	}
	if input.Slug != nil && strings.TrimSpace(*input.Slug) != "" && strings.TrimSpace(*input.Slug) != slug {
		newSlug := strings.TrimSpace(*input.Slug)
		if otherBucket, existing := s.resolveShare(newSlug); existing != nil && otherBucket != nil {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "already_exists", "message": fmt.Sprintf("share slug %q already exists in bucket %q", newSlug, otherBucket.Slug)})
			return
		}
	}
	sh, err := b.Store.UpdateShare(slug, input, id.Email)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"share": toShareSummary(b, sh)})
}

func (s *Server) handleShareDelete(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	b, sh := s.resolveShare(slug)
	if sh == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not_found"})
		return
	}
	if _, _, ok := s.requireBucketAdminManagementMutation(w, r, b.Slug); !ok {
		return
	}
	removed, err := b.Store.Unshare(slug)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"unshared": true, "share": toShareSummary(b, removed)})
}

func (s *Server) handleShareExpand(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	b, sh := s.resolveShare(slug)
	if sh == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not_found"})
		return
	}
	_, id, ok := s.requireBucketAdminManagementMutation(w, r, b.Slug)
	if !ok {
		return
	}
	expanded, err := b.Store.ExpandShare(slug, id.Email)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"share": toShareSummary(b, expanded)})
}
