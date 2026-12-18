package auth

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/1984vc/1984-stache/internal/config"
)

func TestSessionsTokensDeviceAndOAuth21(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), ".stache", "app.db"), "")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	p := Principal{Email: "alice@1984.vc", Name: "Alice", Sub: "sub-1", Roles: []string{"eng"}}

	// Sessions
	sid, err := st.CreateSession(ctx, p, time.Hour)
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	got, err := st.GetSession(ctx, sid)
	if err != nil || got.Email != "alice@1984.vc" || got.Via != "cookie" {
		t.Fatalf("GetSession: %+v %v", got, err)
	}
	_ = st.DeleteSession(ctx, sid)
	if _, err := st.GetSession(ctx, sid); err == nil {
		t.Fatalf("expected error after DeleteSession")
	}

	// Personal tokens
	rawTok, rec, err := st.CreateToken(ctx, "cli", p, "full", time.Hour)
	if err != nil {
		t.Fatalf("CreateToken: %v", err)
	}
	verified, err := st.VerifyBearerToken(ctx, rawTok)
	if err != nil || verified.Email != "alice@1984.vc" || verified.Via != "bearer" {
		t.Fatalf("VerifyBearerToken: %+v %v", verified, err)
	}
	if err := st.RevokeToken(ctx, rec.ID, p.Email); err != nil {
		t.Fatalf("RevokeToken: %v", err)
	}
	if _, err := st.VerifyBearerToken(ctx, rawTok); err == nil {
		t.Fatalf("revoked token should not verify")
	}

	// Device flow
	dev, err := st.StartDeviceFlow(ctx, "laptop")
	if err != nil {
		t.Fatalf("StartDeviceFlow: %v", err)
	}
	if _, pending, err := st.PollDeviceFlow(ctx, dev.DeviceCode); err != nil || !pending {
		t.Fatalf("expected pending before approval: pending=%v err=%v", pending, err)
	}
	if err := st.ApproveDeviceFlow(ctx, dev.UserCode, p); err != nil {
		t.Fatalf("ApproveDeviceFlow: %v", err)
	}
	devTok, pending, err := st.PollDeviceFlow(ctx, dev.DeviceCode)
	if err != nil || pending || devTok == "" {
		t.Fatalf("PollDeviceFlow after approval: tok=%q pending=%v err=%v", devTok, pending, err)
	}
	if _, err := st.VerifyBearerToken(ctx, devTok); err != nil {
		t.Fatalf("device token should verify: %v", err)
	}

	// OAuth 2.1 + PKCE + refresh rotation + reuse revocation
	cli, err := st.RegisterOAuthClient(ctx, "Claude", []string{"http://localhost:9999/cb"})
	if err != nil {
		t.Fatalf("RegisterOAuthClient: %v", err)
	}
	verifier := "test-pkce-verifier-string-1234567890"
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])

	code, err := st.CreateOAuthCode(ctx, cli.ClientID, "http://localhost:9999/cb", challenge, "mcp", "https://stache.example.com/mcp", p)
	if err != nil {
		t.Fatalf("CreateOAuthCode: %v", err)
	}
	pair1, err := st.ExchangeOAuthCode(ctx, code, cli.ClientID, "http://localhost:9999/cb", verifier)
	if err != nil || pair1.AccessToken == "" || pair1.RefreshToken == "" {
		t.Fatalf("ExchangeOAuthCode: %+v %v", pair1, err)
	}
	if _, err := st.VerifyBearerToken(ctx, pair1.AccessToken); err != nil {
		t.Fatalf("OAuth access token should verify: %v", err)
	}
	pair2, err := st.RotateOAuthRefreshToken(ctx, pair1.RefreshToken, cli.ClientID)
	if err != nil || pair2.RefreshToken == pair1.RefreshToken {
		t.Fatalf("RotateOAuthRefreshToken: %+v %v", pair2, err)
	}
	// Reusing old refresh token must fail and revoke family!
	if _, err := st.RotateOAuthRefreshToken(ctx, pair1.RefreshToken, cli.ClientID); err == nil {
		t.Fatalf("expected error on reused refresh token")
	}
	if _, err := st.VerifyBearerToken(ctx, pair2.AccessToken); err == nil {
		t.Fatalf("expected family revocation to invalidate pair2 access token")
	}
}

func TestGoogleOIDCWithFakeJWKS(t *testing.T) {
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("rsa.GenerateKey: %v", err)
	}
	kid := "test-key-1"

	jwksSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"keys": []map[string]any{{
				"kid": kid,
				"kty": "RSA",
				"n":   base64.RawURLEncoding.EncodeToString(priv.PublicKey.N.Bytes()),
				"e":   base64.RawURLEncoding.EncodeToString(big.NewInt(int64(priv.PublicKey.E)).Bytes()),
			}},
		})
	}))
	defer jwksSrv.Close()

	signJWT := func(claims IDTokenClaims) string {
		h, _ := json.Marshal(map[string]string{"alg": "RS256", "kid": kid})
		c, _ := json.Marshal(claims)
		body := base64.RawURLEncoding.EncodeToString(h) + "." + base64.RawURLEncoding.EncodeToString(c)
		digest := sha256.Sum256([]byte(body))
		sig, err := rsa.SignPKCS1v15(rand.Reader, priv, crypto.SHA256, digest[:])
		if err != nil {
			t.Fatalf("rsa.SignPKCS1v15: %v", err)
		}
		return body + "." + base64.RawURLEncoding.EncodeToString(sig)
	}

	v := NewOIDCVerifier()
	v.JWKSURL = jwksSrv.URL
	tok := signJWT(IDTokenClaims{
		Sub:           "google-123",
		Aud:           "client-id",
		Email:         "alice@1984.vc",
		EmailVerified: true,
		Name:          "Alice",
		HD:            "1984.vc",
		Exp:           time.Now().Add(time.Hour).Unix(),
	})

	claims, err := v.VerifyIDToken(context.Background(), tok, "client-id", "1984.vc")
	if err != nil {
		t.Fatalf("VerifyIDToken: %v", err)
	}
	if claims.Email != "alice@1984.vc" || claims.Sub != "google-123" {
		t.Fatalf("unexpected claims: %+v", claims)
	}
	if _, err := v.VerifyIDToken(context.Background(), tok, "wrong-aud", "1984.vc"); err == nil {
		t.Fatalf("expected error for wrong aud")
	}
}

func TestStaticAdminToken(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), ".stache", "app.db"), "")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	cfg := config.Config{AdminToken: "test-admin-token"}
	h := NewHandler(cfg, st)
	req := httptest.NewRequest("GET", "/", nil)
	req.Header.Set("Authorization", "Bearer test-admin-token")
	p := h.AuthenticateBearer(req)
	if p == nil || p.Via != "admin-token" || p.Email != "admin@local" {
		t.Fatalf("expected admin token principal, got %+v", p)
	}
	req.Header.Set("Authorization", "Bearer wrong")
	if p := h.AuthenticateBearer(req); p != nil {
		t.Fatalf("wrong token should not authenticate: %+v", p)
	}
}

func TestBrokerES256LoginFlow(t *testing.T) {
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("ecdsa.GenerateKey: %v", err)
	}
	kid := "broker-key-1"
	pad := func(n *big.Int) []byte {
		b := n.Bytes()
		out := make([]byte, 32)
		copy(out[32-len(b):], b)
		return out
	}
	signES256 := func(claims map[string]any) string {
		h, _ := json.Marshal(map[string]string{"alg": "ES256", "kid": kid})
		c, _ := json.Marshal(claims)
		body := base64.RawURLEncoding.EncodeToString(h) + "." + base64.RawURLEncoding.EncodeToString(c)
		digest := sha256.Sum256([]byte(body))
		r, s, err := ecdsa.Sign(rand.Reader, priv, digest[:])
		if err != nil {
			t.Fatalf("ecdsa.Sign: %v", err)
		}
		return body + "." + base64.RawURLEncoding.EncodeToString(append(pad(r), pad(s)...))
	}

	var gotChallenge, gotVerifier string
	var brokerSrv *httptest.Server
	brokerSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/jwks.json":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"keys": []map[string]any{{
					"kid": kid,
					"kty": "EC",
					"crv": "P-256",
					"alg": "ES256",
					"x":   base64.RawURLEncoding.EncodeToString(pad(priv.PublicKey.X)),
					"y":   base64.RawURLEncoding.EncodeToString(pad(priv.PublicKey.Y)),
				}},
			})
		case "/oauth/token":
			_ = r.ParseForm()
			gotVerifier = r.Form.Get("code_verifier")
			if r.Form.Get("code") != "broker-code" || r.Form.Get("redirect_uri") != "https://stache.example.com/auth/callback" {
				http.Error(w, "bad exchange", http.StatusBadRequest)
				return
			}
			aud := "https://stache.example.com"
			tok := signES256(map[string]any{
				"iss":            brokerSrv.URL,
				"aud":            aud,
				"sub":            "user-1",
				"email":          "alice@1984.vc",
				"email_verified": true,
				"name":           "Alice",
				"roles":          map[string]bool{"isAdmin": true, "isLp": false},
				"exp":            time.Now().Add(time.Hour).Unix(),
			})
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": tok, "token_type": "Bearer"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer brokerSrv.Close()

	st, err := Open(filepath.Join(t.TempDir(), ".stache", "app.db"), "")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	cfg := config.Config{
		Listen:           "127.0.0.1:8080",
		DataDir:          t.TempDir(),
		PublicOrigin:     "https://stache.example.com",
		AuthBrokerURL:    brokerSrv.URL,
		AuthBrokerIssuer: brokerSrv.URL,
		AdminEmails:      []string{"alice@1984.vc"},
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	h := NewHandler(cfg, st)
	mux := http.NewServeMux()
	h.RegisterShellRoutes(mux)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "https://stache.example.com/auth/login?next=/", nil)
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusFound {
		t.Fatalf("login status = %d", rec.Code)
	}
	loc, err := url.Parse(rec.Header().Get("Location"))
	if err != nil || loc.Path != "/oauth/authorize" || loc.Query().Get("response_type") != "code" || loc.Query().Get("code_challenge_method") != "S256" {
		t.Fatalf("unexpected broker authorize redirect: %q %v", rec.Header().Get("Location"), err)
	}
	gotChallenge = loc.Query().Get("code_challenge")
	state := loc.Query().Get("state")
	var stateCookie *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if c.Name == stateCookieName {
			stateCookie = c
		}
	}
	if stateCookie == nil {
		t.Fatalf("missing oauth state cookie")
	}

	rec = httptest.NewRecorder()
	req = httptest.NewRequest("GET", "https://stache.example.com/auth/callback?code=broker-code&state="+url.QueryEscape(state), nil)
	req.AddCookie(stateCookie)
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusFound {
		t.Fatalf("callback status = %d body=%s", rec.Code, rec.Body.String())
	}
	if gotVerifier == "" {
		t.Fatalf("broker did not receive code_verifier")
	}
	sum := sha256.Sum256([]byte(gotVerifier))
	if base64.RawURLEncoding.EncodeToString(sum[:]) != gotChallenge {
		t.Fatalf("PKCE verifier does not match challenge")
	}
	var sessionCookie string
	for _, c := range rec.Result().Cookies() {
		if c.Name == sessionCookieName {
			sessionCookie = c.Value
		}
	}
	if sessionCookie == "" {
		t.Fatalf("missing session cookie after broker callback")
	}
	req = httptest.NewRequest("GET", "https://stache.example.com/api/auth/me", nil)
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: sessionCookie})
	p := h.AuthenticateShell(req)
	if p == nil || p.Email != "alice@1984.vc" || p.Name != "Alice" {
		t.Fatalf("unexpected principal from session: %+v", p)
	}
}

func TestDeviceStartRejectsInvalidRequests(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), ".stache", "app.db"), "")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	cfg := config.Config{
		Listen:       "127.0.0.1:8080",
		DataDir:      t.TempDir(),
		PublicOrigin: "https://stache.example.com",
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	h := NewHandler(cfg, st)
	mux := http.NewServeMux()
	h.RegisterShellRoutes(mux)

	cases := []struct {
		name string
		body string
		want int
	}{
		{"malformed json", "{", http.StatusBadRequest},
		{"missing name", `{}`, http.StatusBadRequest},
		{"blank name", `{"name":"   "}`, http.StatusBadRequest},
		{"valid", `{"name":"agent"}`, http.StatusOK},
	}
	for _, tc := range cases {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "https://stache.example.com/api/device/start", strings.NewReader(tc.body))
		req.Header.Set("Content-Type", "application/json")
		mux.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Fatalf("%s: status = %d, want %d (%s)", tc.name, rec.Code, tc.want, rec.Body.String())
		}
		if tc.want == http.StatusOK {
			var out map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || out["device_code"] == "" || out["verification_uri"] == "" {
				t.Fatalf("valid device start response: %v %s", err, rec.Body.String())
			}
		}
	}
}

func TestOAuthRedirectURIValidation(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), ".stache", "app.db"), "")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	bad := []string{
		"javascript:alert(1)",
		"data:text/html,<script>alert(1)</script>",
		"file:///etc/passwd",
		"vbscript:msgbox(1)",
		"https://evil.com/cb#frag",
		"https://user@evil.com/cb",
		"http://evil.com/cb",
		"not a uri",
	}
	for _, uri := range bad {
		if _, err := st.RegisterOAuthClient(ctx, "Bad", []string{uri}); err == nil {
			t.Fatalf("expected redirect_uri %q to be rejected", uri)
		}
	}
	good := []string{
		"http://localhost:9999/cb",
		"http://127.0.0.1:8080/cb",
		"http://[::1]:8080/cb",
		"https://app.example.com/oauth/cb",
		"cursor://anysphere.cursor-retrieval/oauth/callback",
	}
	for _, uri := range good {
		if _, err := st.RegisterOAuthClient(ctx, "Good", []string{uri}); err != nil {
			t.Fatalf("expected redirect_uri %q to be accepted: %v", uri, err)
		}
	}
}

func TestSessionsHashedAtRestAndLegacyMigration(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), ".stache", "app.db"), "")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	p := Principal{Email: "alice@1984.vc", Name: "Alice", Sub: "sub-1"}
	sid, err := st.CreateSession(ctx, p, time.Hour)
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	var n int
	if err := st.db.QueryRow("SELECT COUNT(*) FROM web_sessions WHERE id = ?", sid).Scan(&n); err != nil || n != 0 {
		t.Fatalf("plaintext session id stored: n=%d err=%v", n, err)
	}
	if err := st.db.QueryRow("SELECT COUNT(*) FROM web_sessions WHERE id = ?", sha256Hex(sid)).Scan(&n); err != nil || n != 1 {
		t.Fatalf("hashed session id missing: n=%d err=%v", n, err)
	}
	if got, err := st.GetSession(ctx, sid); err != nil || got.Email != "alice@1984.vc" {
		t.Fatalf("GetSession: %+v %v", got, err)
	}

	// Legacy plaintext session rows migrate on first use.
	legacyID := "legacy-session-id"
	_, err = st.db.Exec("INSERT INTO web_sessions (id, email, name, sub, roles_json, expires_at) VALUES (?, ?, ?, ?, ?, ?)",
		legacyID, "bob@1984.vc", "Bob", "sub-2", "[]", time.Now().Add(time.Hour).Unix())
	if err != nil {
		t.Fatal(err)
	}
	if got, err := st.GetSession(ctx, legacyID); err != nil || got.Email != "bob@1984.vc" {
		t.Fatalf("legacy GetSession: %+v %v", got, err)
	}
	if err := st.db.QueryRow("SELECT COUNT(*) FROM web_sessions WHERE id = ?", legacyID).Scan(&n); err != nil || n != 0 {
		t.Fatalf("legacy row not migrated: n=%d err=%v", n, err)
	}
}

func TestAuthMutationsAndConsentCSRF(t *testing.T) {
	ctx := context.Background()
	cfg := config.Config{
		Listen:       "127.0.0.1:8080",
		DataDir:      t.TempDir(),
		PublicOrigin: "https://stache.example.com",
		AdminEmails:  []string{"alice@1984.vc"},
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	st, err := Open(filepath.Join(t.TempDir(), ".stache", "app.db"), "")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	h := NewHandler(cfg, st)
	mux := http.NewServeMux()
	h.RegisterShellRoutes(mux)

	p := Principal{Email: "alice@1984.vc", Name: "Alice", Sub: "sub-1"}
	sid, err := st.CreateSession(ctx, p, time.Hour)
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	do := func(req *http.Request) *httptest.ResponseRecorder {
		req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: sid})
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}

	// Token creation requires CSRF and same-origin.
	req := httptest.NewRequest("POST", "https://stache.example.com/api/tokens", strings.NewReader(`{"name":"laptop"}`))
	if rec := do(req); rec.Code != http.StatusForbidden {
		t.Fatalf("token create without CSRF: %d %s", rec.Code, rec.Body.String())
	}
	req = httptest.NewRequest("POST", "https://stache.example.com/api/tokens", strings.NewReader(`{"name":"laptop"}`))
	req.Header.Set("Origin", "https://staches.example.com")
	req.Header.Set("X-Stache-CSRF", "1")
	if rec := do(req); rec.Code != http.StatusForbidden {
		t.Fatalf("token create with foreign origin: %d %s", rec.Code, rec.Body.String())
	}
	req = httptest.NewRequest("POST", "https://stache.example.com/api/tokens", strings.NewReader(`{"name":"laptop"}`))
	req.Header.Set("Origin", "https://stache.example.com")
	req.Header.Set("X-Stache-CSRF", "1")
	if rec := do(req); rec.Code != http.StatusCreated {
		t.Fatalf("token create with CSRF: %d %s", rec.Code, rec.Body.String())
	}

	// Logout requires CSRF.
	req = httptest.NewRequest("POST", "https://stache.example.com/auth/logout", nil)
	if rec := httptest.NewRecorder(); func() bool { mux.ServeHTTP(rec, req); return rec.Code == http.StatusForbidden }() {
		// expected
	} else {
		t.Fatalf("logout without CSRF: %d", rec.Code)
	}

	// OAuth authorize GET has clickjacking headers and a signed consent token.
	cli, err := st.RegisterOAuthClient(ctx, "Claude", []string{"http://localhost:9999/cb"})
	if err != nil {
		t.Fatalf("RegisterOAuthClient: %v", err)
	}
	verifier := "test-pkce-verifier-string-1234567890"
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])
	authURL := "https://stache.example.com/oauth/authorize?client_id=" + url.QueryEscape(cli.ClientID) +
		"&redirect_uri=" + url.QueryEscape("http://localhost:9999/cb") +
		"&response_type=code&code_challenge=" + url.QueryEscape(challenge) +
		"&code_challenge_method=S256&state=xyz&scope=mcp&resource=" + url.QueryEscape("https://stache.example.com/mcp")
	req = httptest.NewRequest("GET", authURL, nil)
	rec := do(req)
	if rec.Code != http.StatusOK {
		t.Fatalf("authorize GET: %d %s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("X-Frame-Options") != "DENY" || !strings.Contains(rec.Header().Get("Content-Security-Policy"), "frame-ancestors 'none'") {
		t.Fatalf("missing clickjacking headers: %q %q", rec.Header().Get("X-Frame-Options"), rec.Header().Get("Content-Security-Policy"))
	}
	if strings.Contains(rec.Header().Get("Content-Security-Policy"), "form-action") {
		t.Fatalf("CSP must not restrict form-action (breaks cross-origin 302 redirect to OAuth redirect_uri in Chromium/Safari): %q", rec.Header().Get("Content-Security-Policy"))
	}
	if rec.Header().Get("Referrer-Policy") != "same-origin" {
		t.Fatalf("Referrer-Policy = %q, want same-origin (no-referrer causes browsers to send Origin: null on form POST)", rec.Header().Get("Referrer-Policy"))
	}
	m := regexp.MustCompile(`name="csrf_token" value="([^"]+)"`).FindStringSubmatch(rec.Body.String())
	if len(m) != 2 {
		t.Fatalf("missing consent csrf_token in %s", rec.Body.String())
	}
	token := m[1]
	form := url.Values{
		"csrf_token":     {token},
		"client_id":      {cli.ClientID},
		"redirect_uri":   {"http://localhost:9999/cb"},
		"code_challenge": {challenge},
		"state":          {"xyz"},
		"scope":          {"mcp"},
		"resource":       {"https://stache.example.com/mcp"},
		"decision":       {"allow"},
	}
	// Missing token -> 403.
	badForm := url.Values{}
	for k, v := range form {
		if k != "csrf_token" {
			badForm[k] = v
		}
	}
	req = httptest.NewRequest("POST", "https://stache.example.com/oauth/authorize", strings.NewReader(badForm.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if rec := do(req); rec.Code != http.StatusForbidden {
		t.Fatalf("authorize POST without token: %d %s", rec.Code, rec.Body.String())
	}
	// Foreign origin with valid token -> 403.
	req = httptest.NewRequest("POST", "https://stache.example.com/oauth/authorize", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "https://staches.example.com")
	if rec := do(req); rec.Code != http.StatusForbidden {
		t.Fatalf("authorize POST with foreign origin: %d %s", rec.Code, rec.Body.String())
	}
	// Valid same-origin POST -> redirect with code.
	req = httptest.NewRequest("POST", "https://stache.example.com/oauth/authorize", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "https://stache.example.com")
	rec = do(req)
	if rec.Code != http.StatusFound {
		t.Fatalf("authorize POST with token: %d %s", rec.Code, rec.Body.String())
	}
	loc, err := url.Parse(rec.Header().Get("Location"))
	if err != nil || loc.Query().Get("code") == "" || loc.Query().Get("state") != "xyz" {
		t.Fatalf("unexpected authorize redirect: %q %v", rec.Header().Get("Location"), err)
	}
}

func TestScopedTokensAndMigration(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), ".stache", "app.db"), "")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	p := Principal{Email: "alice@1984.vc", Name: "Alice", Sub: "sub-1"}
	raw, rec, err := st.CreateTokenScoped(ctx, "crm bot", p, "write", "team", "/crm", 0)
	if err != nil {
		t.Fatalf("CreateTokenScoped: %v", err)
	}
	if rec.Bucket != "team" || rec.PathPrefix != "/crm" {
		t.Fatalf("record scope mismatch: %+v", rec)
	}
	got, err := st.VerifyBearerToken(ctx, raw)
	if err != nil || got.TokenBucket != "team" || got.TokenPath != "/crm" {
		t.Fatalf("verified scope mismatch: %+v err=%v", got, err)
	}
	list, err := st.ListTokens(ctx, p.Email)
	if err != nil || len(list) != 1 || list[0].Bucket != "team" || list[0].PathPrefix != "/crm" {
		t.Fatalf("ListTokens: %+v err=%v", list, err)
	}
	if _, _, err := st.CreateTokenScoped(ctx, "bad", p, "full", "", "/crm", 0); err == nil {
		t.Fatalf("expected error for path prefix without bucket")
	}
	if _, _, err := st.CreateTokenScoped(ctx, "bad", p, "full", "team", "/.stache", 0); err == nil {
		t.Fatalf("expected error for .stache prefix")
	}
}

func TestConcurrentTokenVerificationAndRevocation(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), ".stache", "app.db"), "")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	p := Principal{Email: "alice@1984.vc", Name: "Alice", Sub: "sub-1"}
	raw, rec, err := st.CreateTokenScoped(ctx, "concurrent", p, "full", "team", "/crm", time.Hour)
	if err != nil {
		t.Fatalf("CreateTokenScoped: %v", err)
	}
	var wg sync.WaitGroup
	errCh := make(chan error, 16)
	for w := 0; w < 16; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 40; i++ {
				got, err := st.VerifyBearerToken(ctx, raw)
				if err != nil {
					errCh <- err
					return
				}
				if got.Email != p.Email || got.TokenBucket != "team" || got.TokenPath != "/crm" {
					errCh <- ErrUnauthorized
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		if err != nil {
			t.Fatalf("concurrent verification: %v", err)
		}
	}
	if err := st.RevokeToken(ctx, rec.ID, p.Email); err != nil {
		t.Fatalf("RevokeToken: %v", err)
	}
	if _, err := st.VerifyBearerToken(ctx, raw); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("revoked token verified: err=%v", err)
	}
}
