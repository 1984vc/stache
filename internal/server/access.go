package server

import (
	"net/http"
	"path"
	"strings"

	"github.com/1984vc/1984-stache/internal/auth"
	"github.com/1984vc/1984-stache/internal/config"
	"github.com/1984vc/1984-stache/internal/store"
)

type Identity struct {
	Email string   `json:"email"`
	Name  string   `json:"name"`
	Sub   string   `json:"sub"`
	Roles []string `json:"roles"`
	Via   string   `json:"via"` // "cookie", "bearer", "dev", "view"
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
		Email: p.Email,
		Name:  p.Name,
		Sub:   p.Sub,
		Roles: p.Roles,
		Via:   p.Via,
	}
}

func (s *Server) isAdmin(id *Identity) bool {
	if id == nil {
		return false
	}
	if id.Via == "admin-token" {
		return true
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

func (s *Server) canReadShare(sh *store.Share, id *Identity) bool {
	if s.isAdmin(id) {
		return true
	}
	return accessAllows(sh.Access, id)
}

func (s *Server) canWriteState(sh *store.Share, id *Identity) bool {
	if s.isAdmin(id) {
		return true
	}
	if sh.State.Write == nil {
		return false
	}
	return accessAllows(*sh.State.Write, id)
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
			"message": "Only stache admins can use this endpoint.",
		})
		return nil, false
	}
	return id, true
}

func (s *Server) requireAdminMutation(w http.ResponseWriter, r *http.Request) (*Identity, bool) {
	id, ok := s.requireAdmin(w, r)
	if !ok {
		return nil, false
	}
	if id.Via == "cookie" || id.Via == "dev" {
		origin := strings.TrimSpace(r.Header.Get("Origin"))
		if origin != "" && !strings.EqualFold(origin, s.cfg.PublicOrigin) {
			writeJSON(w, http.StatusForbidden, map[string]string{
				"error":   "forbidden",
				"message": "Cross-origin writes are not allowed.",
			})
			return nil, false
		}
		if r.Header.Get("X-Stache-CSRF") != "1" {
			writeJSON(w, http.StatusForbidden, map[string]string{
				"error":   "csrf",
				"message": "Missing X-Stache-CSRF header.",
			})
			return nil, false
		}
	}
	return id, true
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
