package auth

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"html/template"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/1984vc/1984-stache/internal/config"
)

const (
	sessionCookieName = "stache_session"
	viewCookieName    = "stache_view"
	stateCookieName   = "stache_oauth_state"
	sessionTTL        = 30 * 24 * time.Hour
	viewCookieTTL     = time.Hour
)

type Handler struct {
	cfg      config.Config
	store    *Store
	verifier *OIDCVerifier

	regMu     sync.Mutex
	regWindow time.Time
	regCount  int
}

func NewHandler(cfg config.Config, store *Store) *Handler {
	return &Handler{
		cfg:      cfg,
		store:    store,
		verifier: NewOIDCVerifier(),
	}
}

func (h *Handler) Verifier() *OIDCVerifier { return h.verifier }
func (h *Handler) Store() *Store           { return h.store }

func (h *Handler) RegisterShellRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /auth/login", h.handleLogin)
	mux.HandleFunc("GET /auth/callback", h.handleCallback)
	mux.HandleFunc("POST /auth/logout", h.handleLogout)
	if h.cfg.DevMode {
		mux.HandleFunc("GET /dev/login", h.handleDevLogin)
		mux.HandleFunc("POST /dev/login", h.handleDevLogin)
	}

	mux.HandleFunc("GET /api/auth/me", h.handleMe)
	mux.HandleFunc("GET /api/tokens", h.handleTokensList)
	mux.HandleFunc("POST /api/tokens", h.handleTokensCreate)
	mux.HandleFunc("DELETE /api/tokens/{id}", h.handleTokenRevoke)

	// Device flow
	mux.HandleFunc("POST /api/device/start", h.handleDeviceStart)
	mux.HandleFunc("POST /api/device/poll", h.handleDevicePoll)
	mux.HandleFunc("POST /api/device/approve", h.handleDeviceApprove)

	// OAuth 2.1 AS (for remote MCP clients)
	mux.HandleFunc("GET /.well-known/oauth-protected-resource", h.handleOAuthProtectedResource)
	mux.HandleFunc("GET /.well-known/oauth-authorization-server", h.handleOAuthASMetadata)
	mux.HandleFunc("POST /oauth/register", h.handleOAuthRegister)
	mux.HandleFunc("GET /oauth/authorize", h.handleOAuthAuthorizeGet)
	mux.HandleFunc("POST /oauth/authorize", h.handleOAuthAuthorizePost)
	mux.HandleFunc("POST /oauth/token", h.handleOAuthToken)
	mux.HandleFunc("POST /oauth/revoke", h.handleOAuthRevoke)
}

func (h *Handler) RegisterContentRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /_open", h.handleContentOpen)
}

// AuthenticateShell accepts either a Bearer token or the shell session cookie.
func (h *Handler) AuthenticateShell(r *http.Request) *Principal {
	if p := h.AuthenticateBearer(r); p != nil {
		return p
	}
	c, err := r.Cookie(sessionCookieName)
	if err != nil || c.Value == "" {
		return nil
	}
	p, err := h.store.GetSession(r.Context(), c.Value)
	if err != nil {
		return nil
	}
	return p
}

// AuthenticateBearer strictly accepts Authorization: Bearer <token>.
// Used by /mcp so browser cookies are never accepted there.
func (h *Handler) AuthenticateBearer(r *http.Request) *Principal {
	authz := strings.TrimSpace(r.Header.Get("Authorization"))
	if !strings.HasPrefix(strings.ToLower(authz), "bearer ") {
		return nil
	}
	return h.verifyRawToken(r, strings.TrimSpace(authz[7:]))
}

// AuthenticateBasicToken accepts Authorization: Basic with a Stache bearer
// token as the password (or as the username when password is empty), for Git
// Smart HTTP clients (git clone / git push over HTTPS).
func (h *Handler) AuthenticateBasicToken(r *http.Request) *Principal {
	user, pass, ok := r.BasicAuth()
	if !ok {
		return nil
	}
	raw := strings.TrimSpace(pass)
	if raw == "" {
		raw = strings.TrimSpace(user)
	}
	if raw == "" {
		return nil
	}
	return h.verifyRawToken(r, raw)
}

func (h *Handler) verifyRawToken(r *http.Request, raw string) *Principal {
	if raw == "" {
		return nil
	}
	if h.cfg.AdminToken != "" && subtle.ConstantTimeCompare([]byte(raw), []byte(h.cfg.AdminToken)) == 1 {
		return &Principal{
			Email: "admin@local",
			Name:  "Local Admin",
			Sub:   "static-admin-token",
			Roles: []string{"admin"},
			Scope: "full",
			Via:   "admin-token",
		}
	}
	p, err := h.store.VerifyBearerToken(r.Context(), raw)
	if err != nil {
		return nil
	}
	return p
}

// AuthenticateContent accepts a Bearer token or the content-origin signed view cookie.
// In single-origin mode it also falls back to the shell session cookie.
func (h *Handler) AuthenticateContent(r *http.Request) *Principal {
	if p := h.AuthenticateBearer(r); p != nil {
		return p
	}
	if c, err := r.Cookie(viewCookieName); err == nil && c.Value != "" {
		if g, err := h.store.VerifyViewGrant(c.Value); err == nil {
			return &Principal{
				Email:      g.Email,
				Name:       g.Name,
				Sub:        g.Sub,
				Roles:      g.Roles,
				Via:        "view",
				ViewBucket: g.Bucket,
				ViewPath:   g.PathPrefix,
			}
		}
	}
	if !h.cfg.SeparateContentHost() {
		return h.AuthenticateShell(r)
	}
	return nil
}

// --- Login / Callback / Logout ---

type loginState struct {
	Nonce        string `json:"nonce"`
	Next         string `json:"next"`
	Exp          int64  `json:"exp"`
	CodeVerifier string `json:"codeVerifier,omitempty"`
}

func (h *Handler) handleLogin(w http.ResponseWriter, r *http.Request) {
	next := sanitizeNext(r.URL.Query().Get("next"))
	codeVerifier := randomToken(32)
	stateTok, err := h.store.SignJSON(loginState{
		Nonce:        randomHex(12),
		Next:         next,
		Exp:          time.Now().Add(10 * time.Minute).Unix(),
		CodeVerifier: codeVerifier,
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "state_sign_failed"})
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     stateCookieName,
		Value:    stateTok,
		Path:     "/auth",
		HttpOnly: true,
		Secure:   h.cfg.PublicScheme() == "https",
		SameSite: http.SameSiteLaxMode,
		MaxAge:   600,
	})

	redirectURI := h.cfg.PublicOrigin + "/auth/callback"
	// Broker mode takes precedence if configured.
	if h.cfg.AuthBrokerURL != "" {
		u, err := url.Parse(strings.TrimRight(h.cfg.AuthBrokerURL, "/") + "/oauth/authorize")
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "invalid_broker_url"})
			return
		}
		q := u.Query()
		if h.cfg.AuthBrokerClientID != "" {
			q.Set("client_id", h.cfg.AuthBrokerClientID)
		}
		q.Set("redirect_uri", redirectURI)
		q.Set("response_type", "code")
		q.Set("state", stateTok)
		q.Set("code_challenge", pkceChallenge(codeVerifier))
		q.Set("code_challenge_method", "S256")
		u.RawQuery = q.Encode()
		http.Redirect(w, r, u.String(), http.StatusFound)
		return
	}

	if h.cfg.GoogleClientID == "" || h.cfg.GoogleClientSecret == "" {
		if h.cfg.DevMode {
			http.Redirect(w, r, "/dev/login?next="+url.QueryEscape(next), http.StatusFound)
			return
		}
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "auth_not_configured"})
		return
	}

	u, _ := url.Parse(h.verifier.AuthURL)
	q := u.Query()
	q.Set("client_id", h.cfg.GoogleClientID)
	q.Set("redirect_uri", redirectURI)
	q.Set("response_type", "code")
	q.Set("scope", "openid email profile")
	q.Set("state", stateTok)
	if h.cfg.GoogleHostedDomain != "" {
		q.Set("hd", h.cfg.GoogleHostedDomain)
	}
	u.RawQuery = q.Encode()
	http.Redirect(w, r, u.String(), http.StatusFound)
}

func (h *Handler) handleCallback(w http.ResponseWriter, r *http.Request) {
	code := r.URL.Query().Get("code")
	stateParam := r.URL.Query().Get("state")
	c, err := r.Cookie(stateCookieName)
	if err != nil || c.Value == "" || c.Value != stateParam || code == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_oauth_state"})
		return
	}
	var st loginState
	if err := h.store.VerifyJSON(stateParam, &st); err != nil || time.Now().Unix() > st.Exp {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "expired_oauth_state"})
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     stateCookieName,
		Value:    "",
		Path:     "/auth",
		HttpOnly: true,
		MaxAge:   -1,
	})

	redirectURI := h.cfg.PublicOrigin + "/auth/callback"
	var principal Principal
	if h.cfg.AuthBrokerURL != "" {
		accessToken, err := h.verifier.ExchangeBrokerCode(r.Context(), h.cfg.AuthBrokerURL, h.cfg.AuthBrokerClientID, h.cfg.AuthBrokerSecret, code, redirectURI, st.CodeVerifier)
		if err != nil {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "broker_exchange_failed", "message": err.Error()})
			return
		}
		jwksURL := strings.TrimRight(h.cfg.AuthBrokerURL, "/") + "/.well-known/jwks.json"
		issuer := h.cfg.AuthBrokerIssuer
		if issuer == "" {
			issuer = strings.TrimRight(h.cfg.AuthBrokerURL, "/")
		}
		claims, err := h.verifier.VerifyBrokerToken(r.Context(), accessToken, jwksURL, issuer, h.cfg.PublicOrigin)
		if err != nil {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "broker_verify_failed", "message": err.Error()})
			return
		}
		principal = Principal{Email: claims.Email, Name: claims.Name, Sub: claims.Sub, Roles: claims.RoleList(), Via: "cookie"}
	} else {
		idToken, err := h.verifier.ExchangeCode(r.Context(), "", h.cfg.GoogleClientID, h.cfg.GoogleClientSecret, code, redirectURI)
		if err != nil {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "google_exchange_failed", "message": err.Error()})
			return
		}
		claims, err := h.verifier.VerifyIDToken(r.Context(), idToken, h.cfg.GoogleClientID, h.cfg.GoogleHostedDomain)
		if err != nil {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "google_verify_failed", "message": err.Error()})
			return
		}
		principal = Principal{Email: claims.Email, Name: claims.Name, Sub: claims.Sub, Roles: claims.Roles, Via: "cookie"}
	}

	sessID, err := h.store.CreateSession(r.Context(), principal, sessionTTL)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "session_create_failed"})
		return
	}
	h.setSessionCookie(w, sessID)
	http.Redirect(w, r, sanitizeNext(st.Next), http.StatusFound)
}

func (h *Handler) handleDevLogin(w http.ResponseWriter, r *http.Request) {
	email := strings.TrimSpace(r.URL.Query().Get("email"))
	if email == "" && len(h.cfg.AdminEmails) > 0 && !strings.Contains(h.cfg.AdminEmails[0], "*") {
		email = h.cfg.AdminEmails[0]
	}
	if email == "" {
		email = "dev@localhost"
	}
	sessID, err := h.store.CreateSession(r.Context(), Principal{
		Email: email,
		Name:  "Dev User",
		Sub:   "dev:" + email,
		Roles: []string{"dev"},
		Via:   "dev",
	}, sessionTTL)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "session_create_failed"})
		return
	}
	h.setSessionCookie(w, sessID)
	http.Redirect(w, r, sanitizeNext(r.URL.Query().Get("next")), http.StatusFound)
}

func (h *Handler) handleLogout(w http.ResponseWriter, r *http.Request) {
	if !h.originAllowed(r) || r.Header.Get("X-Stache-CSRF") != "1" {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "csrf", "message": "Missing or invalid CSRF protection."})
		return
	}
	if c, err := r.Cookie(sessionCookieName); err == nil && c.Value != "" {
		_ = h.store.DeleteSession(r.Context(), c.Value)
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   h.cfg.PublicScheme() == "https",
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (h *Handler) setSessionCookie(w http.ResponseWriter, sessID string) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    sessID,
		Path:     "/",
		HttpOnly: true,
		Secure:   h.cfg.PublicScheme() == "https",
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(sessionTTL.Seconds()),
	})
}

// --- Content-origin /_open handshake ---

func (h *Handler) handleContentOpen(w http.ResponseWriter, r *http.Request) {
	grantTok := r.URL.Query().Get("grant")
	next := sanitizeNext(r.URL.Query().Get("next"))
	g, err := h.store.VerifyViewGrant(grantTok)
	if err != nil || g.Bucket == "" {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid_view_grant"})
		return
	}
	cookieTok, err := h.store.SignViewGrant(g.Slug, g.Bucket, g.PathPrefix, Principal{
		Email: g.Email,
		Name:  g.Name,
		Sub:   g.Sub,
		Roles: g.Roles,
	}, viewCookieTTL)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "sign_failed"})
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     viewCookieName,
		Value:    cookieTok,
		Path:     "/",
		HttpOnly: true,
		Secure:   h.cfg.ContentScheme() == "https",
		SameSite: http.SameSiteNoneMode,
		MaxAge:   int(viewCookieTTL.Seconds()),
	})
	if next == "/" {
		next = "/s/" + url.PathEscape(g.Slug) + "/"
	}
	http.Redirect(w, r, next, http.StatusFound)
}

// --- /api/auth/me & /api/tokens ---

func (h *Handler) handleMe(w http.ResponseWriter, r *http.Request) {
	p := h.AuthenticateShell(r)
	if p == nil {
		writeJSON(w, http.StatusOK, map[string]any{"authenticated": false, "user": nil})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"authenticated": true, "user": p})
}

func (h *Handler) handleTokensList(w http.ResponseWriter, r *http.Request) {
	p := h.AuthenticateShell(r)
	if p == nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	tokens, err := h.store.ListTokens(r.Context(), p.Email)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tokens": tokens})
}

func (h *Handler) handleTokensCreate(w http.ResponseWriter, r *http.Request) {
	p := h.AuthenticateShell(r)
	if p == nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	if !h.checkCookieCSRF(w, r, p) {
		return
	}
	if isReadOnlyScope(p.Scope) || p.TokenBucket != "" || p.TokenPath != "" {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden", "message": "This token cannot create tokens."})
		return
	}
	var body struct {
		Name       string `json:"name"`
		Scope      string `json:"scope"`
		DaysValid  int    `json:"daysValid"`
		Bucket     string `json:"bucket"`
		PathPrefix string `json:"path_prefix"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_request"})
		return
	}
	if strings.TrimSpace(body.Name) == "" {
		body.Name = "Personal token"
	}
	if body.Scope == "" {
		body.Scope = "full"
	}
	var ttl time.Duration
	if body.DaysValid > 0 {
		ttl = time.Duration(body.DaysValid) * 24 * time.Hour
	}
	raw, rec, err := h.store.CreateTokenScoped(r.Context(), body.Name, *p, body.Scope, body.Bucket, body.PathPrefix, ttl)
	if err != nil {
		if errors.Is(err, ErrBadRequest) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_request", "message": err.Error()})
			return
		}
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal"})
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"token": raw, "record": rec})
}

func (h *Handler) handleTokenRevoke(w http.ResponseWriter, r *http.Request) {
	p := h.AuthenticateShell(r)
	if p == nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	if !h.checkCookieCSRF(w, r, p) {
		return
	}
	if isReadOnlyScope(p.Scope) || p.TokenBucket != "" || p.TokenPath != "" {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden", "message": "This token cannot revoke tokens."})
		return
	}
	if err := h.store.RevokeToken(r.Context(), r.PathValue("id"), p.Email); errors.Is(err, ErrNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not_found"})
		return
	} else if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"revoked": true})
}

// --- Device Flow ---

func (h *Handler) handleDeviceStart(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_request", "message": "invalid json"})
		return
	}
	if strings.TrimSpace(body.Name) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_request", "message": "name is required"})
		return
	}
	start, err := h.store.StartDeviceFlow(r.Context(), body.Name)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"device_code":      start.DeviceCode,
		"user_code":        start.UserCode,
		"verification_uri": h.cfg.PublicOrigin + "/activate?code=" + url.QueryEscape(start.UserCode),
		"expires_in":       start.ExpiresIn,
		"interval":         start.Interval,
	})
}

func (h *Handler) handleDeviceApprove(w http.ResponseWriter, r *http.Request) {
	p := h.AuthenticateShell(r)
	if p == nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	if !h.checkCookieCSRF(w, r, p) {
		return
	}
	if isReadOnlyScope(p.Scope) || isScopedPrincipal(p) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden", "message": "This token cannot approve devices."})
		return
	}
	var body struct {
		UserCode string `json:"user_code"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_request"})
		return
	}
	if err := h.store.ApproveDeviceFlow(r.Context(), body.UserCode, *p); errors.Is(err, ErrNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not_found"})
		return
	} else if errors.Is(err, ErrExpired) {
		writeJSON(w, http.StatusGone, map[string]string{"error": "expired"})
		return
	} else if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"approved": true})
}

func (h *Handler) handleDevicePoll(w http.ResponseWriter, r *http.Request) {
	var body struct {
		DeviceCode string `json:"device_code"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_request"})
		return
	}
	tok, pending, err := h.store.PollDeviceFlow(r.Context(), body.DeviceCode)
	if errors.Is(err, ErrNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "invalid_grant"})
		return
	}
	if errors.Is(err, ErrExpired) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "expired_token"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal"})
		return
	}
	if pending {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "authorization_pending"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"access_token": tok, "token_type": "Bearer"})
}

// --- OAuth 2.1 AS ---

func (h *Handler) handleOAuthProtectedResource(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"resource":                 h.cfg.PublicOrigin + "/mcp",
		"authorization_servers":    []string{h.cfg.PublicOrigin},
		"bearer_methods_supported": []string{"header"},
	})
}

func (h *Handler) handleOAuthASMetadata(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"issuer":                                h.cfg.PublicOrigin,
		"authorization_endpoint":                h.cfg.PublicOrigin + "/oauth/authorize",
		"token_endpoint":                        h.cfg.PublicOrigin + "/oauth/token",
		"registration_endpoint":                 h.cfg.PublicOrigin + "/oauth/register",
		"revocation_endpoint":                   h.cfg.PublicOrigin + "/oauth/revoke",
		"response_types_supported":              []string{"code"},
		"grant_types_supported":                 []string{"authorization_code", "refresh_token"},
		"code_challenge_methods_supported":      []string{"S256"},
		"token_endpoint_auth_methods_supported": []string{"none"},
	})
}

func (h *Handler) allowOAuthRegister() bool {
	h.regMu.Lock()
	defer h.regMu.Unlock()
	now := time.Now()
	if h.regWindow.IsZero() || now.Sub(h.regWindow) > time.Minute {
		h.regWindow = now
		h.regCount = 0
	}
	if h.regCount >= 60 {
		return false
	}
	h.regCount++
	return true
}

func (h *Handler) handleOAuthRegister(w http.ResponseWriter, r *http.Request) {
	if !h.allowOAuthRegister() {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "slow_down", "message": "Too many client registrations; try again later."})
		return
	}
	var body struct {
		ClientName   string   `json:"client_name"`
		RedirectURIs []string `json:"redirect_uris"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_client_metadata"})
		return
	}
	if body.ClientName == "" {
		body.ClientName = "MCP Client"
	}
	cli, err := h.store.RegisterOAuthClient(r.Context(), body.ClientName, body.RedirectURIs)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_client_metadata", "message": err.Error()})
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"client_id":                  cli.ClientID,
		"client_name":                cli.ClientName,
		"redirect_uris":              cli.RedirectURIs,
		"token_endpoint_auth_method": "none",
	})
}

var consentTmpl = template.Must(template.New("consent").Parse(`<!doctype html>
<html lang="en">
<head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Authorize {{.ClientName}}</title>
<style>body{background:#08080b;color:#ececf1;font-family:system-ui,sans-serif;display:flex;align-items:center;justify-content:center;min-height:100vh;margin:0}.card{background:#101015;border:1px solid #26262f;border-radius:12px;padding:28px;max-width:420px;width:100%}h1{font-size:18px;margin:0 0 8px}p{color:#9a9aa8;font-size:14px;line-height:1.5}button{background:#7c7bf7;color:#fff;border:0;border-radius:8px;padding:10px 16px;font:inherit;font-weight:600;cursor:pointer;margin-right:8px}button.deny{background:transparent;border:1px solid #26262f;color:#ececf1}</style>
</head>
<body><div class="card">
<h1>Authorize {{.ClientName}}</h1>
<p>Signed in as <strong>{{.EmailOffStart}}{{.Email}}{{.EmailOffEnd}}</strong>. Allow this application to access Stache on your behalf?</p>
<form method="POST" action="/oauth/authorize">
<input type="hidden" name="csrf_token" value="{{.CSRFToken}}">
<input type="hidden" name="client_id" value="{{.ClientID}}">
<input type="hidden" name="redirect_uri" value="{{.RedirectURI}}">
<input type="hidden" name="code_challenge" value="{{.CodeChallenge}}">
<input type="hidden" name="state" value="{{.State}}">
<input type="hidden" name="scope" value="{{.Scope}}">
<input type="hidden" name="resource" value="{{.Resource}}">
<button type="submit" name="decision" value="allow">Allow</button>
<button type="submit" name="decision" value="deny" class="deny">Deny</button>
</form></div></body></html>`))

type consentState struct {
	Email         string `json:"email"`
	Sub           string `json:"sub"`
	ClientID      string `json:"clientId"`
	RedirectURI   string `json:"redirectUri"`
	CodeChallenge string `json:"codeChallenge"`
	State         string `json:"state"`
	Scope         string `json:"scope"`
	Resource      string `json:"resource"`
	Exp           int64  `json:"exp"`
}

func (h *Handler) handleOAuthAuthorizeGet(w http.ResponseWriter, r *http.Request) {
	p := h.AuthenticateShell(r)
	if p == nil {
		http.Redirect(w, r, "/auth/login?next="+url.QueryEscape(r.URL.RequestURI()), http.StatusFound)
		return
	}
	if isScopedPrincipal(p) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden", "message": "Scoped tokens cannot authorize applications."})
		return
	}
	q := r.URL.Query()
	clientID := q.Get("client_id")
	redirectURI := q.Get("redirect_uri")
	challenge := q.Get("code_challenge")
	if clientID == "" || redirectURI == "" || challenge == "" || q.Get("code_challenge_method") != "S256" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_request"})
		return
	}
	cli, err := h.store.GetOAuthClient(r.Context(), clientID)
	if err != nil || !containsString(cli.RedirectURIs, redirectURI) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_client"})
		return
	}
	consentTok, err := h.store.SignJSON(consentState{
		Email:         strings.ToLower(p.Email),
		Sub:           p.Sub,
		ClientID:      clientID,
		RedirectURI:   redirectURI,
		CodeChallenge: challenge,
		State:         q.Get("state"),
		Scope:         q.Get("scope"),
		Resource:      q.Get("resource"),
		Exp:           time.Now().Add(10 * time.Minute).Unix(),
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "server_error"})
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "same-origin")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'")
	_ = consentTmpl.Execute(w, map[string]any{
		"ClientName":    cli.ClientName,
		"Email":         p.Email,
		"EmailOffStart": template.HTML("<!--email_off-->"),
		"EmailOffEnd":   template.HTML("<!--/email_off-->"),
		"ClientID":      clientID,
		"RedirectURI":   redirectURI,
		"CodeChallenge": challenge,
		"State":         q.Get("state"),
		"Scope":         q.Get("scope"),
		"Resource":      q.Get("resource"),
		"CSRFToken":     consentTok,
	})
}

func (h *Handler) handleOAuthAuthorizePost(w http.ResponseWriter, r *http.Request) {
	p := h.AuthenticateShell(r)
	if p == nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	if !h.originAllowed(r) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden", "message": "Cross-origin requests are not allowed."})
		return
	}
	if isReadOnlyScope(p.Scope) || isScopedPrincipal(p) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden", "message": "This token cannot authorize applications."})
		return
	}
	_ = r.ParseForm()
	clientID := r.FormValue("client_id")
	redirectURI := r.FormValue("redirect_uri")
	stateVal := r.FormValue("state")
	challenge := r.FormValue("code_challenge")
	scope := r.FormValue("scope")
	resource := r.FormValue("resource")
	var cs consentState
	if err := h.store.VerifyJSON(r.FormValue("csrf_token"), &cs); err != nil || time.Now().Unix() > cs.Exp {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "csrf", "message": "Invalid or expired authorization form. Reload and try again."})
		return
	}
	if !strings.EqualFold(cs.Email, p.Email) || cs.Sub != p.Sub ||
		cs.ClientID != clientID || cs.RedirectURI != redirectURI ||
		cs.CodeChallenge != challenge || cs.State != stateVal ||
		cs.Scope != scope || cs.Resource != resource {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "csrf", "message": "Authorization form parameters do not match."})
		return
	}
	if challenge == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_request"})
		return
	}
	cli, err := h.store.GetOAuthClient(r.Context(), clientID)
	if err != nil || !containsString(cli.RedirectURIs, redirectURI) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_client"})
		return
	}
	target, err := url.Parse(redirectURI)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_redirect_uri"})
		return
	}
	q := target.Query()
	if stateVal != "" {
		q.Set("state", stateVal)
	}
	if r.FormValue("decision") != "allow" {
		q.Set("error", "access_denied")
		target.RawQuery = q.Encode()
		http.Redirect(w, r, target.String(), http.StatusFound)
		return
	}
	code, err := h.store.CreateOAuthCode(r.Context(), clientID, redirectURI, challenge, scope, resource, *p)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "server_error"})
		return
	}
	q.Set("code", code)
	target.RawQuery = q.Encode()
	http.Redirect(w, r, target.String(), http.StatusFound)
}

func (h *Handler) handleOAuthToken(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	grantType := r.FormValue("grant_type")
	switch grantType {
	case "authorization_code":
		pair, err := h.store.ExchangeOAuthCode(r.Context(),
			r.FormValue("code"),
			r.FormValue("client_id"),
			r.FormValue("redirect_uri"),
			r.FormValue("code_verifier"),
		)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant"})
			return
		}
		writeJSON(w, http.StatusOK, pair)
	case "refresh_token":
		pair, err := h.store.RotateOAuthRefreshToken(r.Context(), r.FormValue("refresh_token"), r.FormValue("client_id"))
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant"})
			return
		}
		writeJSON(w, http.StatusOK, pair)
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unsupported_grant_type"})
	}
}

func (h *Handler) handleOAuthRevoke(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	if tok := r.FormValue("token"); tok != "" {
		_ = h.store.RevokeOAuthToken(r.Context(), tok)
	}
	w.WriteHeader(http.StatusOK)
}

func sanitizeNext(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || !strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "//") ||
		strings.HasPrefix(raw, "/\\") || strings.ContainsAny(raw, "\\\r\n") {
		return "/"
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "" || u.Host != "" {
		return "/"
	}
	return raw
}

func containsString(list []string, target string) bool {
	for _, s := range list {
		if s == target {
			return true
		}
	}
	return false
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (h *Handler) checkCookieCSRF(w http.ResponseWriter, r *http.Request, p *Principal) bool {
	if p == nil || p.Via != "cookie" {
		return true
	}
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin != "" && !strings.EqualFold(origin, h.cfg.PublicOrigin) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden", "message": "Cross-origin requests are not allowed."})
		return false
	}
	if r.Header.Get("X-Stache-CSRF") != "1" {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "csrf", "message": "Missing X-Stache-CSRF header."})
		return false
	}
	return true
}

func (h *Handler) originAllowed(r *http.Request) bool {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	return origin == "" || strings.EqualFold(origin, h.cfg.PublicOrigin)
}

func pkceChallenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func isScopedPrincipal(p *Principal) bool {
	return p != nil && (strings.TrimSpace(p.TokenBucket) != "" || strings.TrimSpace(p.TokenPath) != "")
}

func isReadOnlyScope(scope string) bool {
	switch strings.ToLower(strings.TrimSpace(scope)) {
	case "read", "readonly", "read-only", "read_only":
		return true
	}
	return false
}
