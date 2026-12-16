package server

import (
	"net/http"
	"path"
	"strings"

	"github.com/1984vc/1984-stache/internal/auth"
	"github.com/1984vc/1984-stache/internal/buckets"
	"github.com/1984vc/1984-stache/internal/config"
	"github.com/1984vc/1984-stache/internal/store"
)

type Identity struct {
	Email       string   `json:"email"`
	Name        string   `json:"name"`
	Sub         string   `json:"sub"`
	Roles       []string `json:"roles"`
	Scope       string   `json:"scope,omitempty"`
	Via         string   `json:"via"` // "cookie", "bearer", "dev", "view", "admin-token"
	ViewBucket  string   `json:"viewBucket,omitempty"`
	ViewPath    string   `json:"viewPath,omitempty"`
	TokenBucket string   `json:"tokenBucket,omitempty"`
	TokenPath   string   `json:"tokenPath,omitempty"`
}

type Authenticator func(r *http.Request) *Identity

func (s *Server) SetAuthenticator(fn Authenticator) {
	s.authFn = fn
}

func (s *Server) authenticate(r *http.Request) *Identity {
	if s.authFn != nil {
		return s.authFn(r)
	}
	if s.auth == nil {
		return nil
	}
	if s.cfg.SeparateContentHost() && config.MatchHost(r.Host, s.cfg.ContentHost(), s.cfg.ContentScheme()) {
		return principalToIdentity(s.auth.AuthenticateContent(r))
	}
	return principalToIdentity(s.auth.AuthenticateShell(r))
}

func principalToIdentity(p *auth.Principal) *Identity {
	if p == nil {
		return nil
	}
	return &Identity{
		Email:       p.Email,
		Name:        p.Name,
		Sub:         p.Sub,
		Roles:       p.Roles,
		Scope:       p.Scope,
		Via:         p.Via,
		ViewBucket:  p.ViewBucket,
		ViewPath:    p.ViewPath,
		TokenBucket: p.TokenBucket,
		TokenPath:   p.TokenPath,
	}
}

// viewScopeAllows enforces the signed bucket/path boundary carried by a
// content-origin stache_view grant. View identities may only touch paths
// inside their granted share (or previewed directory), regardless of whether
// their email is a bucket admin.
func viewScopeAllows(b *buckets.Bucket, id *Identity, rel string) bool {
	if id == nil || id.Via != "view" {
		return true
	}
	if b == nil || id.ViewBucket == "" || b.Slug != id.ViewBucket {
		return false
	}
	prefix := strings.TrimPrefix(id.ViewPath, "/")
	if prefix == "" {
		return true
	}
	return rel == prefix || strings.HasPrefix(rel, prefix+"/")
}

func isScopedToken(id *Identity) bool {
	return id != nil && (strings.TrimSpace(id.TokenBucket) != "" || strings.TrimSpace(id.TokenPath) != "")
}

func pathPrefixAllows(prefix, rel string) bool {
	prefix = strings.Trim(strings.TrimSpace(prefix), "/")
	if prefix == "" {
		return true
	}
	rel = strings.Trim(strings.TrimSpace(rel), "/")
	if rel == "" {
		return false
	}
	return rel == prefix || strings.HasPrefix(rel, prefix+"/")
}

// tokenBucketAllows enforces a bucket-scoped token's bucket boundary.
func tokenBucketAllows(id *Identity, b *buckets.Bucket) bool {
	if id == nil || strings.TrimSpace(id.TokenBucket) == "" {
		return true
	}
	if b == nil {
		return false
	}
	return strings.EqualFold(id.TokenBucket, b.Slug)
}

// tokenPathAllows enforces a path-scoped token's folder boundary.
func tokenPathAllows(id *Identity, rel string) bool {
	if id == nil || strings.TrimSpace(id.TokenPath) == "" {
		return true
	}
	return pathPrefixAllows(id.TokenPath, rel)
}

func tokenScopeAllowsPath(id *Identity, b *buckets.Bucket, rel string) bool {
	return tokenBucketAllows(id, b) && tokenPathAllows(id, rel)
}

func scopeIsReadOnly(scope string) bool {
	switch strings.ToLower(strings.TrimSpace(scope)) {
	case "read", "readonly", "read-only", "read_only":
		return true
	}
	return false
}

// isAdmin reports instance-level administration: creating buckets and managing
// tokens/device flow. It does not by itself grant access to bucket contents.
func (s *Server) isAdmin(id *Identity) bool {
	if id == nil {
		return false
	}
	if id.Via == "admin-token" {
		return true
	}
	if isScopedToken(id) {
		return false
	}
	if id.Email == "" || len(s.cfg.AdminEmails) == 0 {
		return false
	}
	email := strings.ToLower(strings.TrimSpace(id.Email))
	for _, pattern := range s.cfg.AdminEmails {
		if matchGlob(strings.ToLower(pattern), email) {
			return true
		}
	}
	return false
}

// isBucketAdmin checks membership in a bucket's own admin list. The static
// local-testing admin token is a superuser for every bucket.
func (s *Server) isBucketAdmin(b *buckets.Bucket, id *Identity) bool {
	if b == nil || id == nil {
		return false
	}
	if !tokenBucketAllows(id, b) {
		return false
	}
	if id.Via == "admin-token" {
		return true
	}
	return b.IsAdmin(id.Email, id.Roles)
}

func (s *Server) resolveShare(slug string) (*buckets.Bucket, *store.Share) {
	if s.buckets == nil {
		return nil, nil
	}
	return s.buckets.FindShare(slug)
}

func matchGlob(pattern, value string) bool {
	if pattern == value {
		return true
	}
	matched, err := path.Match(pattern, value)
	return err == nil && matched
}

func accessAllows(a store.Access, id *Identity) bool {
	if a.Public {
		return true
	}
	if id == nil {
		return false
	}
	if a.Members && id.Email != "" {
		return true
	}
	email := strings.ToLower(strings.TrimSpace(id.Email))
	for _, pat := range a.Emails {
		if matchGlob(strings.ToLower(strings.TrimSpace(pat)), email) {
			return true
		}
	}
	if len(a.Roles) > 0 && len(id.Roles) > 0 {
		roleSet := make(map[string]bool, len(id.Roles))
		for _, r := range id.Roles {
			roleSet[strings.ToLower(strings.TrimSpace(r))] = true
		}
		for _, want := range a.Roles {
			if roleSet[strings.ToLower(strings.TrimSpace(want))] {
				return true
			}
		}
	}
	return false
}

func (s *Server) canReadShare(b *buckets.Bucket, sh *store.Share, id *Identity) bool {
	if sh == nil || !tokenScopeAllowsPath(id, b, sh.Path) {
		return false
	}
	if s.isBucketAdmin(b, id) {
		return true
	}
	return accessAllows(sh.Access, id)
}

func (s *Server) canWriteShare(b *buckets.Bucket, sh *store.Share, id *Identity) bool {
	if sh == nil || !tokenScopeAllowsPath(id, b, sh.Path) {
		return false
	}
	if s.isBucketAdmin(b, id) {
		return true
	}
	return sh.Access.Write && accessAllows(sh.Access, id)
}

func (s *Server) canWriteState(b *buckets.Bucket, sh *store.Share, id *Identity) bool {
	if sh == nil || !tokenScopeAllowsPath(id, b, sh.Path) {
		return false
	}
	if s.canWriteShare(b, sh, id) {
		return true
	}
	if sh.State.Write == nil {
		return false
	}
	return accessAllows(*sh.State.Write, id)
}

func (s *Server) resolveBucketForAPI(w http.ResponseWriter, bucketSlug string) (*buckets.Bucket, bool) {
	bucketSlug = strings.TrimSpace(bucketSlug)
	if bucketSlug == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bucket_required", "message": "A bucket is required for this operation."})
		return nil, false
	}
	b := s.findBucketBySegment(bucketSlug)
	if b == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "bucket_not_found", "message": "Bucket not found."})
		return nil, false
	}
	return b, true
}

// requirePathRead authorizes reading a path in a bucket: allowed for bucket
// admins (including .stache metadata) or any caller allowed by a share covering
// the path (never .stache metadata).
func (s *Server) requirePathRead(w http.ResponseWriter, r *http.Request, bucketSlug, rawPath string, allowRoot bool) (*buckets.Bucket, *Identity, string, bool, bool) {
	b, ok := s.resolveBucketForAPI(w, bucketSlug)
	if !ok {
		return nil, nil, "", false, false
	}
	id := s.authenticate(r)
	if id != nil && id.Via == "view" {
		rel, err := store.CleanPath(rawPath, allowRoot)
		if err != nil {
			writeStoreError(w, err)
			return nil, nil, "", false, false
		}
		if !viewScopeAllows(b, id, rel) || !tokenScopeAllowsPath(id, b, rel) {
			s.writeAccessDenied(w, id)
			return nil, nil, "", false, false
		}
		sh := b.Store.ShareForPath(rel)
		if s.isBucketAdmin(b, id) || (sh != nil && accessAllows(sh.Access, id)) {
			return b, id, rel, false, true
		}
		s.writeAccessDenied(w, id)
		return nil, nil, "", false, false
	}
	if s.isBucketAdmin(b, id) {
		rel, err := store.CleanPathMeta(rawPath, allowRoot)
		if err != nil {
			writeStoreError(w, err)
			return nil, nil, "", false, false
		}
		if !tokenPathAllows(id, rel) {
			s.writeAccessDenied(w, id)
			return nil, nil, "", false, false
		}
		return b, id, rel, true, true
	}
	rel, err := store.CleanPath(rawPath, allowRoot)
	if err != nil {
		writeStoreError(w, err)
		return nil, nil, "", false, false
	}
	if !tokenScopeAllowsPath(id, b, rel) {
		s.writeAccessDenied(w, id)
		return nil, nil, "", false, false
	}
	sh := b.Store.ShareForPath(rel)
	if sh != nil && accessAllows(sh.Access, id) {
		return b, id, rel, false, true
	}
	s.writeAccessDenied(w, id)
	return nil, nil, "", false, false
}

// requirePathWrite authorizes mutating a path in a bucket: allowed for bucket
// admins or any caller allowed by a share covering the path with Access.Write.
func (s *Server) requirePathWrite(w http.ResponseWriter, r *http.Request, bucketSlug, rawPath string, allowRoot bool) (*buckets.Bucket, *Identity, string, bool, bool) {
	b, ok := s.resolveBucketForAPI(w, bucketSlug)
	if !ok {
		return nil, nil, "", false, false
	}
	id := s.authenticate(r)
	if id != nil && id.Via == "view" {
		if !checkMutationAllowed(w, r, id, s.mutationOriginFor(r, id)) {
			return nil, nil, "", false, false
		}
		rel, err := store.CleanPath(rawPath, allowRoot)
		if err != nil {
			writeStoreError(w, err)
			return nil, nil, "", false, false
		}
		if !viewScopeAllows(b, id, rel) || !tokenScopeAllowsPath(id, b, rel) {
			s.writeAccessDenied(w, id)
			return nil, nil, "", false, false
		}
		sh := b.Store.ShareForPath(rel)
		if s.isBucketAdmin(b, id) || (sh != nil && sh.Access.Write && accessAllows(sh.Access, id)) {
			return b, id, rel, false, true
		}
		s.writeAccessDenied(w, id)
		return nil, nil, "", false, false
	}
	if s.isBucketAdmin(b, id) {
		if !checkMutationAllowed(w, r, id, s.mutationOriginFor(r, id)) {
			return nil, nil, "", false, false
		}
		rel, err := store.CleanPath(rawPath, allowRoot)
		if err != nil {
			writeStoreError(w, err)
			return nil, nil, "", false, false
		}
		if !tokenPathAllows(id, rel) {
			s.writeAccessDenied(w, id)
			return nil, nil, "", false, false
		}
		return b, id, rel, true, true
	}
	rel, err := store.CleanPath(rawPath, allowRoot)
	if err != nil {
		writeStoreError(w, err)
		return nil, nil, "", false, false
	}
	if !tokenScopeAllowsPath(id, b, rel) {
		s.writeAccessDenied(w, id)
		return nil, nil, "", false, false
	}
	sh := b.Store.ShareForPath(rel)
	if sh != nil && sh.Access.Write && accessAllows(sh.Access, id) {
		if id != nil && !checkMutationAllowed(w, r, id, s.mutationOriginFor(r, id)) {
			return nil, nil, "", false, false
		}
		return b, id, rel, false, true
	}
	s.writeAccessDenied(w, id)
	return nil, nil, "", false, false
}

func (s *Server) requireAdmin(w http.ResponseWriter, r *http.Request) (*Identity, bool) {
	id := s.authenticate(r)
	if id == nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{
			"error":   "unauthorized",
			"message": "Sign in as an admin to use this endpoint.",
		})
		return nil, false
	}
	if !s.isAdmin(id) {
		writeJSON(w, http.StatusForbidden, map[string]string{
			"error":   "forbidden",
			"message": "Admin access required for this endpoint.",
		})
		return nil, false
	}
	return id, true
}

func checkMutationAllowed(w http.ResponseWriter, r *http.Request, id *Identity, expectedOrigin string) bool {
	if id == nil {
		return true
	}
	if scopeIsReadOnly(id.Scope) {
		writeJSON(w, http.StatusForbidden, map[string]string{
			"error":   "forbidden",
			"message": "This token is read-only.",
		})
		return false
	}
	if id.Via == "cookie" || id.Via == "dev" || id.Via == "view" {
		origin := strings.TrimSpace(r.Header.Get("Origin"))
		if origin != "" && !strings.EqualFold(origin, expectedOrigin) {
			writeJSON(w, http.StatusForbidden, map[string]string{
				"error":   "forbidden",
				"message": "Cross-origin writes are not allowed.",
			})
			return false
		}
		if r.Header.Get("X-Stache-CSRF") != "1" {
			writeJSON(w, http.StatusForbidden, map[string]string{
				"error":   "csrf",
				"message": "Missing X-Stache-CSRF header.",
			})
			return false
		}
	}
	return true
}

func (s *Server) mutationOriginFor(r *http.Request, id *Identity) string {
	if s.cfg.SeparateContentHost() && (id.Via == "view" || config.MatchHost(r.Host, s.cfg.ContentHost(), s.cfg.ContentScheme())) {
		return s.cfg.ContentOrigin
	}
	return s.cfg.PublicOrigin
}

func (s *Server) requireAdminMutation(w http.ResponseWriter, r *http.Request) (*Identity, bool) {
	id, ok := s.requireAdmin(w, r)
	if !ok {
		return nil, false
	}
	if !checkMutationAllowed(w, r, id, s.cfg.PublicOrigin) {
		return nil, false
	}
	return id, true
}

// requireBucketAdmin resolves the bucket and requires the caller to be an
// admin of that bucket.
func (s *Server) requireBucketAdmin(w http.ResponseWriter, r *http.Request, bucketSlug string) (*buckets.Bucket, *Identity, bool) {
	id := s.authenticate(r)
	if id == nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized", "message": "Sign in as a bucket admin."})
		return nil, nil, false
	}
	bucketSlug = strings.TrimSpace(bucketSlug)
	if bucketSlug == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bucket_required", "message": "A bucket is required for this operation."})
		return nil, nil, false
	}
	b := s.buckets.Get(bucketSlug)
	if b == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "bucket_not_found", "message": "Bucket not found."})
		return nil, nil, false
	}
	if !s.isBucketAdmin(b, id) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden", "message": "Bucket admin access required."})
		return nil, nil, false
	}
	return b, id, true
}

func (s *Server) requireBucketAdminMutation(w http.ResponseWriter, r *http.Request, bucketSlug string) (*buckets.Bucket, *Identity, bool) {
	b, id, ok := s.requireBucketAdmin(w, r, bucketSlug)
	if !ok {
		return nil, nil, false
	}
	if !checkMutationAllowed(w, r, id, s.cfg.PublicOrigin) {
		return nil, nil, false
	}
	return b, id, true
}

// requireBucketAdminManagement rejects scoped tokens from bucket-level
// administration endpoints (shares, history, scripts, bucket metadata).
func (s *Server) requireBucketAdminManagement(w http.ResponseWriter, r *http.Request, bucketSlug string) (*buckets.Bucket, *Identity, bool) {
	b, id, ok := s.requireBucketAdmin(w, r, bucketSlug)
	if !ok {
		return nil, nil, false
	}
	if isScopedToken(id) || id.Via == "view" {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden", "message": "Scoped tokens and view grants cannot manage bucket-level settings."})
		return nil, nil, false
	}
	return b, id, true
}

func (s *Server) requireBucketAdminManagementMutation(w http.ResponseWriter, r *http.Request, bucketSlug string) (*buckets.Bucket, *Identity, bool) {
	b, id, ok := s.requireBucketAdminMutation(w, r, bucketSlug)
	if !ok {
		return nil, nil, false
	}
	if isScopedToken(id) || id.Via == "view" {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden", "message": "Scoped tokens and view grants cannot manage bucket-level settings."})
		return nil, nil, false
	}
	return b, id, true
}

// requireBucketManager allows either the bucket's own admins or instance admins
// (for bucket metadata and admin-list management).
func (s *Server) requireBucketManager(w http.ResponseWriter, r *http.Request, bucketSlug string, mutation bool) (*buckets.Bucket, *Identity, bool) {
	id := s.authenticate(r)
	if id == nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return nil, nil, false
	}
	b := s.buckets.Get(bucketSlug)
	if b == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "bucket_not_found", "message": "Bucket not found."})
		return nil, nil, false
	}
	if !s.isBucketAdmin(b, id) || isScopedToken(id) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden", "message": "Bucket admin access required."})
		return nil, nil, false
	}
	if mutation && !checkMutationAllowed(w, r, id, s.cfg.PublicOrigin) {
		return nil, nil, false
	}
	return b, id, true
}

func (s *Server) writeAccessDenied(w http.ResponseWriter, id *Identity) {
	if id == nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
}

func actorEmail(id *Identity) string {
	if id != nil && id.Email != "" {
		return id.Email
	}
	return "anonymous"
}
