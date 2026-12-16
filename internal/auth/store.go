package auth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

var (
	ErrNotFound     = errors.New("not found")
	ErrExpired      = errors.New("expired")
	ErrUnauthorized = errors.New("unauthorized")
	ErrBadRequest   = errors.New("bad request")
)

type Principal struct {
	Email       string   `json:"email"`
	Name        string   `json:"name"`
	Sub         string   `json:"sub"`
	Roles       []string `json:"roles"`
	Scope       string   `json:"scope,omitempty"`
	Via         string   `json:"via"`
	ViewBucket  string   `json:"viewBucket,omitempty"`
	ViewPath    string   `json:"viewPath,omitempty"`
	TokenBucket string   `json:"tokenBucket,omitempty"`
	TokenPath   string   `json:"tokenPath,omitempty"`
}

type TokenRecord struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Prefix     string `json:"prefix"`
	Email      string `json:"email"`
	Scope      string `json:"scope"`
	Bucket     string `json:"bucket,omitempty"`
	PathPrefix string `json:"pathPrefix,omitempty"`
	CreatedAt  int64  `json:"createdAt"`
	ExpiresAt  *int64 `json:"expiresAt,omitempty"`
	RevokedAt  *int64 `json:"revokedAt,omitempty"`
}

type OAuthClient struct {
	ClientID     string   `json:"client_id"`
	ClientName   string   `json:"client_name"`
	RedirectURIs []string `json:"redirect_uris"`
	CreatedAt    int64    `json:"created_at"`
}

const authDBPoolSize = 16

type Store struct {
	db     *sql.DB
	secret []byte
}

func Open(dbPath, configuredSecret string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		return nil, fmt.Errorf("create auth db dir: %w", err)
	}
	u := url.URL{Scheme: "file", Path: dbPath}
	q := u.Query()
	q.Add("_pragma", "journal_mode(WAL)")
	q.Add("_pragma", "busy_timeout(5000)")
	q.Add("_pragma", "foreign_keys(1)")
	u.RawQuery = q.Encode()
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	// WAL + busy_timeout allow concurrent read-only token/session lookups to
	// use a small connection pool; writes still serialize inside SQLite.
	db.SetMaxOpenConns(authDBPoolSize)
	db.SetMaxIdleConns(authDBPoolSize)
	if _, err := db.Exec(`
CREATE TABLE IF NOT EXISTS meta (
  key TEXT PRIMARY KEY,
  value TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS web_sessions (
  id TEXT PRIMARY KEY,
  email TEXT NOT NULL,
  name TEXT NOT NULL,
  sub TEXT NOT NULL,
  roles_json TEXT NOT NULL,
  expires_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS tokens (
  id TEXT PRIMARY KEY,
  token_hash TEXT UNIQUE NOT NULL,
  name TEXT NOT NULL,
  prefix TEXT NOT NULL,
  email TEXT NOT NULL,
  name_claim TEXT NOT NULL,
  sub TEXT NOT NULL,
  roles_json TEXT NOT NULL,
  scope TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  expires_at INTEGER,
  revoked_at INTEGER
);
CREATE TABLE IF NOT EXISTS device_codes (
  device_code TEXT PRIMARY KEY,
  user_code TEXT UNIQUE NOT NULL,
  name TEXT NOT NULL,
  email TEXT,
  name_claim TEXT,
  sub TEXT,
  roles_json TEXT,
  approved INTEGER NOT NULL DEFAULT 0,
  raw_token TEXT,
  expires_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS oauth_clients (
  client_id TEXT PRIMARY KEY,
  client_name TEXT NOT NULL,
  redirect_uris_json TEXT NOT NULL,
  created_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS oauth_codes (
  code TEXT PRIMARY KEY,
  client_id TEXT NOT NULL,
  redirect_uri TEXT NOT NULL,
  code_challenge TEXT NOT NULL,
  scope TEXT NOT NULL,
  resource TEXT NOT NULL,
  email TEXT NOT NULL,
  name TEXT NOT NULL,
  sub TEXT NOT NULL,
  roles_json TEXT NOT NULL,
  expires_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS oauth_tokens (
  token_hash TEXT PRIMARY KEY,
  kind TEXT NOT NULL,
  client_id TEXT NOT NULL,
  family_id TEXT NOT NULL,
  scope TEXT NOT NULL,
  resource TEXT NOT NULL,
  email TEXT NOT NULL,
  name TEXT NOT NULL,
  sub TEXT NOT NULL,
  roles_json TEXT NOT NULL,
  expires_at INTEGER NOT NULL,
  revoked_at INTEGER
);
`); err != nil {
		db.Close()
		return nil, fmt.Errorf("init auth db: %w", err)
	}
	if err := migrateTokenScopeColumns(db); err != nil {
		db.Close()
		return nil, err
	}

	var secret []byte
	if configuredSecret != "" {
		sum := sha256.Sum256([]byte(configuredSecret))
		secret = sum[:]
	} else {
		var hexSecret string
		err := db.QueryRow("SELECT value FROM meta WHERE key = 'signing_secret'").Scan(&hexSecret)
		if errors.Is(err, sql.ErrNoRows) {
			raw := make([]byte, 32)
			_, _ = rand.Read(raw)
			hexSecret = hex.EncodeToString(raw)
			if _, err := db.Exec("INSERT INTO meta (key, value) VALUES ('signing_secret', ?)", hexSecret); err != nil {
				db.Close()
				return nil, err
			}
			secret = raw
		} else if err != nil {
			db.Close()
			return nil, err
		} else {
			secret, err = hex.DecodeString(hexSecret)
			if err != nil {
				db.Close()
				return nil, err
			}
		}
	}

	// Best-effort cleanup of expired auth artifacts.
	now := time.Now().Unix()
	_, _ = db.Exec("DELETE FROM web_sessions WHERE expires_at < ?", now)
	_, _ = db.Exec("DELETE FROM device_codes WHERE expires_at < ?", now)
	_, _ = db.Exec("DELETE FROM oauth_codes WHERE expires_at < ?", now)

	return &Store{db: db, secret: secret}, nil
}

func (s *Store) Close() error { return s.db.Close() }

// --- Sessions ---

func (s *Store) CreateSession(ctx context.Context, p Principal, ttl time.Duration) (string, error) {
	id := randomToken(32)
	rolesJSON, _ := json.Marshal(nonNilRoles(p.Roles))
	exp := time.Now().Add(ttl).Unix()
	_, err := s.db.ExecContext(ctx,
		"INSERT INTO web_sessions (id, email, name, sub, roles_json, expires_at) VALUES (?, ?, ?, ?, ?, ?)",
		sha256Hex(id), strings.ToLower(p.Email), p.Name, p.Sub, string(rolesJSON), exp)
	return id, err
}

func (s *Store) getSessionRow(ctx context.Context, key string) (*Principal, int64, error) {
	var email, name, sub, rolesJSON string
	var exp int64
	err := s.db.QueryRowContext(ctx,
		"SELECT email, name, sub, roles_json, expires_at FROM web_sessions WHERE id = ?", key).
		Scan(&email, &name, &sub, &rolesJSON, &exp)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, 0, ErrNotFound
	}
	if err != nil {
		return nil, 0, err
	}
	var roles []string
	_ = json.Unmarshal([]byte(rolesJSON), &roles)
	return &Principal{Email: email, Name: name, Sub: sub, Roles: roles, Via: "cookie"}, exp, nil
}

func (s *Store) GetSession(ctx context.Context, id string) (*Principal, error) {
	if id == "" {
		return nil, ErrNotFound
	}
	key := sha256Hex(id)
	p, exp, err := s.getSessionRow(ctx, key)
	if errors.Is(err, ErrNotFound) && key != id {
		// Migrate legacy sessions stored in plaintext on first use.
		p, exp, err = s.getSessionRow(ctx, id)
		if err == nil {
			_, _ = s.db.ExecContext(ctx, "UPDATE web_sessions SET id = ? WHERE id = ?", key, id)
		}
	}
	if err != nil {
		return nil, err
	}
	if time.Now().Unix() > exp {
		_, _ = s.db.ExecContext(ctx, "DELETE FROM web_sessions WHERE id = ?", key)
		return nil, ErrExpired
	}
	return p, nil
}

func (s *Store) DeleteSession(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM web_sessions WHERE id = ? OR id = ?", sha256Hex(id), id)
	return err
}

// --- Personal Tokens ---

func (s *Store) CreateToken(ctx context.Context, name string, p Principal, scope string, ttl time.Duration) (string, TokenRecord, error) {
	return s.CreateTokenScoped(ctx, name, p, scope, "", "", ttl)
}

// CreateTokenScoped creates a personal token optionally restricted to a bucket
// and path prefix. Empty scope fields preserve legacy whole-account tokens.
func (s *Store) CreateTokenScoped(ctx context.Context, name string, p Principal, scope, bucket, pathPrefix string, ttl time.Duration) (string, TokenRecord, error) {
	bucket, pathPrefix, err := normalizeTokenScope(bucket, pathPrefix)
	if err != nil {
		return "", TokenRecord{}, err
	}
	id := randomHex(12)
	raw := "stache_" + randomToken(32)
	prefix := raw[:14]
	hash := sha256Hex(raw)
	rolesJSON, _ := json.Marshal(nonNilRoles(p.Roles))
	now := time.Now().Unix()
	var exp *int64
	if ttl > 0 {
		v := now + int64(ttl.Seconds())
		exp = &v
	}
	_, err = s.db.ExecContext(ctx, `
INSERT INTO tokens (id, token_hash, name, prefix, email, name_claim, sub, roles_json, scope, bucket, path_prefix, created_at, expires_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, hash, name, prefix, strings.ToLower(p.Email), p.Name, p.Sub, string(rolesJSON), scope, bucket, pathPrefix, now, exp)
	if err != nil {
		return "", TokenRecord{}, err
	}
	return raw, TokenRecord{
		ID:         id,
		Name:       name,
		Prefix:     prefix,
		Email:      strings.ToLower(p.Email),
		Scope:      scope,
		Bucket:     bucket,
		PathPrefix: pathPrefix,
		CreatedAt:  now,
		ExpiresAt:  exp,
	}, nil
}

func (s *Store) ListTokens(ctx context.Context, email string) ([]TokenRecord, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT id, name, prefix, email, scope, bucket, path_prefix, created_at, expires_at, revoked_at
FROM tokens WHERE email = ? ORDER BY created_at DESC`, strings.ToLower(email))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TokenRecord{}
	for rows.Next() {
		var r TokenRecord
		var exp, rev sql.NullInt64
		if err := rows.Scan(&r.ID, &r.Name, &r.Prefix, &r.Email, &r.Scope, &r.Bucket, &r.PathPrefix, &r.CreatedAt, &exp, &rev); err != nil {
			return nil, err
		}
		if exp.Valid {
			v := exp.Int64
			r.ExpiresAt = &v
		}
		if rev.Valid {
			v := rev.Int64
			r.RevokedAt = &v
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) RevokeToken(ctx context.Context, id, email string) error {
	now := time.Now().Unix()
	res, err := s.db.ExecContext(ctx,
		"UPDATE tokens SET revoked_at = ? WHERE id = ? AND email = ?", now, id, strings.ToLower(email))
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// VerifyBearerToken checks personal tokens first, then OAuth 2.1 access tokens.
func (s *Store) VerifyBearerToken(ctx context.Context, raw string) (*Principal, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, ErrUnauthorized
	}
	hash := sha256Hex(raw)
	now := time.Now().Unix()

	// 1. Personal tokens
	var email, nameClaim, sub, rolesJSON, scope, tokenBucket, tokenPath string
	var exp, rev sql.NullInt64
	err := s.db.QueryRowContext(ctx, `
SELECT email, name_claim, sub, roles_json, scope, bucket, path_prefix, expires_at, revoked_at
FROM tokens WHERE token_hash = ?`, hash).Scan(&email, &nameClaim, &sub, &rolesJSON, &scope, &tokenBucket, &tokenPath, &exp, &rev)
	if err == nil {
		if rev.Valid {
			return nil, ErrUnauthorized
		}
		if exp.Valid && now > exp.Int64 {
			return nil, ErrExpired
		}
		var roles []string
		_ = json.Unmarshal([]byte(rolesJSON), &roles)
		return &Principal{Email: email, Name: nameClaim, Sub: sub, Roles: roles, Scope: scope, TokenBucket: tokenBucket, TokenPath: tokenPath, Via: "bearer"}, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}

	// 2. OAuth 2.1 access tokens
	var oauthExp int64
	err = s.db.QueryRowContext(ctx, `
SELECT email, name, sub, roles_json, scope, expires_at, revoked_at
FROM oauth_tokens WHERE token_hash = ? AND kind = 'access'`, hash).
		Scan(&email, &nameClaim, &sub, &rolesJSON, &scope, &oauthExp, &rev)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrUnauthorized
	}
	if err != nil {
		return nil, err
	}
	if rev.Valid {
		return nil, ErrUnauthorized
	}
	if now > oauthExp {
		return nil, ErrExpired
	}
	var roles []string
	_ = json.Unmarshal([]byte(rolesJSON), &roles)
	return &Principal{Email: email, Name: nameClaim, Sub: sub, Roles: roles, Scope: scope, Via: "bearer"}, nil
}

// --- Device Flow ---

type DeviceStart struct {
	DeviceCode string `json:"device_code"`
	UserCode   string `json:"user_code"`
	ExpiresIn  int    `json:"expires_in"`
	Interval   int    `json:"interval"`
}

func (s *Store) StartDeviceFlow(ctx context.Context, name string) (DeviceStart, error) {
	if strings.TrimSpace(name) == "" {
		name = "CLI"
	}
	deviceCode := randomToken(24)
	userCode := formatUserCode()
	exp := time.Now().Add(10 * time.Minute).Unix()
	_, err := s.db.ExecContext(ctx,
		"INSERT INTO device_codes (device_code, user_code, name, expires_at) VALUES (?, ?, ?, ?)",
		deviceCode, userCode, name, exp)
	return DeviceStart{
		DeviceCode: deviceCode,
		UserCode:   userCode,
		ExpiresIn:  600,
		Interval:   3,
	}, err
}

func (s *Store) ApproveDeviceFlow(ctx context.Context, userCode string, p Principal) error {
	userCode = strings.ToUpper(strings.TrimSpace(userCode))
	var deviceCode, name string
	var exp int64
	var approved int
	err := s.db.QueryRowContext(ctx,
		"SELECT device_code, name, expires_at, approved FROM device_codes WHERE user_code = ?", userCode).
		Scan(&deviceCode, &name, &exp, &approved)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if time.Now().Unix() > exp {
		return ErrExpired
	}
	if approved != 0 {
		return nil
	}
	raw, _, err := s.CreateToken(ctx, name, p, "full", 90*24*time.Hour)
	if err != nil {
		return err
	}
	rolesJSON, _ := json.Marshal(nonNilRoles(p.Roles))
	_, err = s.db.ExecContext(ctx, `
UPDATE device_codes SET approved = 1, email = ?, name_claim = ?, sub = ?, roles_json = ?, raw_token = ?
WHERE device_code = ?`, strings.ToLower(p.Email), p.Name, p.Sub, string(rolesJSON), raw, deviceCode)
	return err
}

func (s *Store) PollDeviceFlow(ctx context.Context, deviceCode string) (token string, pending bool, err error) {
	var approved int
	var exp int64
	var raw sql.NullString
	err = s.db.QueryRowContext(ctx,
		"SELECT approved, expires_at, raw_token FROM device_codes WHERE device_code = ?", deviceCode).
		Scan(&approved, &exp, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, ErrNotFound
	}
	if err != nil {
		return "", false, err
	}
	if time.Now().Unix() > exp {
		_, _ = s.db.ExecContext(ctx, "DELETE FROM device_codes WHERE device_code = ?", deviceCode)
		return "", false, ErrExpired
	}
	if approved == 0 || !raw.Valid {
		return "", true, nil
	}
	_, _ = s.db.ExecContext(ctx, "DELETE FROM device_codes WHERE device_code = ?", deviceCode)
	return raw.String, false, nil
}

// --- OAuth 2.1 ---

func (s *Store) RegisterOAuthClient(ctx context.Context, name string, redirectURIs []string) (OAuthClient, error) {
	if len(redirectURIs) == 0 {
		return OAuthClient{}, fmt.Errorf("%w: redirect_uris required", ErrBadRequest)
	}
	if len(redirectURIs) > 10 {
		return OAuthClient{}, fmt.Errorf("%w: too many redirect_uris", ErrBadRequest)
	}
	for _, raw := range redirectURIs {
		if err := validateRedirectURI(raw); err != nil {
			return OAuthClient{}, fmt.Errorf("%w: %v", ErrBadRequest, err)
		}
	}
	if len(name) > 200 {
		name = name[:200]
	}
	var clientCount int
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM oauth_clients").Scan(&clientCount); err != nil {
		return OAuthClient{}, err
	}
	if clientCount >= 10000 {
		return OAuthClient{}, fmt.Errorf("%w: OAuth client registry is full", ErrBadRequest)
	}
	id := "cli_" + randomHex(12)
	now := time.Now().Unix()
	rawURIs, _ := json.Marshal(redirectURIs)
	_, err := s.db.ExecContext(ctx,
		"INSERT INTO oauth_clients (client_id, client_name, redirect_uris_json, created_at) VALUES (?, ?, ?, ?)",
		id, name, string(rawURIs), now)
	return OAuthClient{ClientID: id, ClientName: name, RedirectURIs: redirectURIs, CreatedAt: now}, err
}

func validateRedirectURI(raw string) error {
	if raw == "" || len(raw) > 2048 || strings.TrimSpace(raw) != raw {
		return errors.New("invalid redirect_uri")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.User != nil || u.Fragment != "" {
		return errors.New("invalid redirect_uri")
	}
	switch strings.ToLower(u.Scheme) {
	case "javascript", "data", "vbscript", "file", "blob", "about":
		return errors.New("unsupported redirect_uri scheme")
	case "https":
		if u.Host == "" {
			return errors.New("https redirect_uri requires a host")
		}
	case "http":
		if u.Host == "" {
			return errors.New("http redirect_uri requires a host")
		}
		host := strings.ToLower(u.Hostname())
		if host != "localhost" && host != "127.0.0.1" && host != "::1" {
			return errors.New("http redirect_uri is only allowed for loopback hosts")
		}
	default:
		if len(u.Scheme) < 2 || (u.Host == "" && u.Path == "") {
			return errors.New("invalid native redirect_uri")
		}
	}
	return nil
}

func (s *Store) GetOAuthClient(ctx context.Context, clientID string) (OAuthClient, error) {
	var name, rawURIs string
	var createdAt int64
	err := s.db.QueryRowContext(ctx,
		"SELECT client_name, redirect_uris_json, created_at FROM oauth_clients WHERE client_id = ?", clientID).
		Scan(&name, &rawURIs, &createdAt)
	if errors.Is(err, sql.ErrNoRows) {
		return OAuthClient{}, ErrNotFound
	}
	if err != nil {
		return OAuthClient{}, err
	}
	var uris []string
	_ = json.Unmarshal([]byte(rawURIs), &uris)
	return OAuthClient{ClientID: clientID, ClientName: name, RedirectURIs: uris, CreatedAt: createdAt}, nil
}

func (s *Store) CreateOAuthCode(ctx context.Context, clientID, redirectURI, codeChallenge, scope, resource string, p Principal) (string, error) {
	code := randomToken(32)
	rolesJSON, _ := json.Marshal(nonNilRoles(p.Roles))
	exp := time.Now().Add(5 * time.Minute).Unix()
	_, err := s.db.ExecContext(ctx, `
INSERT INTO oauth_codes (code, client_id, redirect_uri, code_challenge, scope, resource, email, name, sub, roles_json, expires_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		code, clientID, redirectURI, codeChallenge, scope, resource, strings.ToLower(p.Email), p.Name, p.Sub, string(rolesJSON), exp)
	return code, err
}

type OAuthTokenPair struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	TokenType    string `json:"token_type"`
	ExpiresIn    int    `json:"expires_in"`
	Scope        string `json:"scope,omitempty"`
}

func (s *Store) ExchangeOAuthCode(ctx context.Context, code, clientID, redirectURI, codeVerifier string) (OAuthTokenPair, error) {
	var storedClient, storedRedirect, challenge, scope, resource, email, name, sub, rolesJSON string
	var exp int64
	err := s.db.QueryRowContext(ctx, `
SELECT client_id, redirect_uri, code_challenge, scope, resource, email, name, sub, roles_json, expires_at
FROM oauth_codes WHERE code = ?`, code).
		Scan(&storedClient, &storedRedirect, &challenge, &scope, &resource, &email, &name, &sub, &rolesJSON, &exp)
	if errors.Is(err, sql.ErrNoRows) {
		return OAuthTokenPair{}, ErrUnauthorized
	}
	if err != nil {
		return OAuthTokenPair{}, err
	}
	_, _ = s.db.ExecContext(ctx, "DELETE FROM oauth_codes WHERE code = ?", code)
	if time.Now().Unix() > exp || storedClient != clientID || storedRedirect != redirectURI {
		return OAuthTokenPair{}, ErrUnauthorized
	}
	if !verifyPKCES256(codeVerifier, challenge) {
		return OAuthTokenPair{}, ErrUnauthorized
	}
	return s.mintOAuthPair(ctx, clientID, randomHex(12), scope, resource, email, name, sub, rolesJSON)
}

func (s *Store) RotateOAuthRefreshToken(ctx context.Context, refreshToken, clientID string) (OAuthTokenPair, error) {
	hash := sha256Hex(refreshToken)
	var storedClient, familyID, scope, resource, email, name, sub, rolesJSON string
	var exp int64
	var rev sql.NullInt64
	err := s.db.QueryRowContext(ctx, `
SELECT client_id, family_id, scope, resource, email, name, sub, roles_json, expires_at, revoked_at
FROM oauth_tokens WHERE token_hash = ? AND kind = 'refresh'`, hash).
		Scan(&storedClient, &familyID, &scope, &resource, &email, &name, &sub, &rolesJSON, &exp, &rev)
	if errors.Is(err, sql.ErrNoRows) {
		return OAuthTokenPair{}, ErrUnauthorized
	}
	if err != nil {
		return OAuthTokenPair{}, err
	}
	now := time.Now().Unix()
	if rev.Valid {
		// Refresh token reuse -> revoke entire family.
		_, _ = s.db.ExecContext(ctx, "UPDATE oauth_tokens SET revoked_at = ? WHERE family_id = ?", now, familyID)
		return OAuthTokenPair{}, ErrUnauthorized
	}
	if now > exp || (clientID != "" && storedClient != clientID) {
		return OAuthTokenPair{}, ErrUnauthorized
	}
	_, _ = s.db.ExecContext(ctx, "UPDATE oauth_tokens SET revoked_at = ? WHERE token_hash = ?", now, hash)
	return s.mintOAuthPair(ctx, storedClient, familyID, scope, resource, email, name, sub, rolesJSON)
}

func (s *Store) RevokeOAuthToken(ctx context.Context, raw string) error {
	now := time.Now().Unix()
	_, err := s.db.ExecContext(ctx, "UPDATE oauth_tokens SET revoked_at = ? WHERE token_hash = ?", now, sha256Hex(raw))
	return err
}

func (s *Store) mintOAuthPair(ctx context.Context, clientID, familyID, scope, resource, email, name, sub, rolesJSON string) (OAuthTokenPair, error) {
	access := "stache_at_" + randomToken(32)
	refresh := "stache_rt_" + randomToken(32)
	now := time.Now().Unix()
	accessExp := now + 3600
	refreshExp := now + 30*86400

	for _, row := range []struct {
		raw  string
		kind string
		exp  int64
	}{
		{access, "access", accessExp},
		{refresh, "refresh", refreshExp},
	} {
		if _, err := s.db.ExecContext(ctx, `
INSERT INTO oauth_tokens (token_hash, kind, client_id, family_id, scope, resource, email, name, sub, roles_json, expires_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			sha256Hex(row.raw), row.kind, clientID, familyID, scope, resource, email, name, sub, rolesJSON, row.exp); err != nil {
			return OAuthTokenPair{}, err
		}
	}
	return OAuthTokenPair{
		AccessToken:  access,
		RefreshToken: refresh,
		TokenType:    "Bearer",
		ExpiresIn:    3600,
		Scope:        scope,
	}, nil
}

// --- Signed payloads (view grants, content cookies, OAuth state) ---

type ViewGrant struct {
	Slug       string   `json:"slug"`
	Bucket     string   `json:"bucket"`
	PathPrefix string   `json:"pathPrefix"`
	Email      string   `json:"email"`
	Name       string   `json:"name"`
	Sub        string   `json:"sub"`
	Roles      []string `json:"roles"`
	Exp        int64    `json:"exp"`
}

func (s *Store) SignJSON(v any) (string, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	payload := base64.RawURLEncoding.EncodeToString(raw)
	mac := hmac.New(sha256.New, s.secret)
	mac.Write([]byte(payload))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return payload + "." + sig, nil
}

func (s *Store) VerifyJSON(token string, dst any) error {
	dot := strings.LastIndexByte(token, '.')
	if dot <= 0 || dot >= len(token)-1 {
		return ErrUnauthorized
	}
	payload, sig := token[:dot], token[dot+1:]
	mac := hmac.New(sha256.New, s.secret)
	mac.Write([]byte(payload))
	want := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(sig), []byte(want)) {
		return ErrUnauthorized
	}
	raw, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		return ErrUnauthorized
	}
	return json.Unmarshal(raw, dst)
}

func (s *Store) SignViewGrant(slug, bucket, pathPrefix string, p Principal, ttl time.Duration) (string, error) {
	return s.SignJSON(ViewGrant{
		Slug:       slug,
		Bucket:     bucket,
		PathPrefix: pathPrefix,
		Email:      p.Email,
		Name:       p.Name,
		Sub:        p.Sub,
		Roles:      nonNilRoles(p.Roles),
		Exp:        time.Now().Add(ttl).Unix(),
	})
}

func (s *Store) VerifyViewGrant(token string) (*ViewGrant, error) {
	var g ViewGrant
	if err := s.VerifyJSON(token, &g); err != nil {
		return nil, err
	}
	if time.Now().Unix() > g.Exp {
		return nil, ErrExpired
	}
	return &g, nil
}

func migrateTokenScopeColumns(db *sql.DB) error {
	rows, err := db.Query("PRAGMA table_info(tokens)")
	if err != nil {
		return fmt.Errorf("inspect tokens table: %w", err)
	}
	have := map[string]bool{}
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull int
		var dflt any
		var pk int
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			rows.Close()
			return fmt.Errorf("inspect tokens table: %w", err)
		}
		have[strings.ToLower(name)] = true
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if !have["bucket"] {
		if _, err := db.Exec("ALTER TABLE tokens ADD COLUMN bucket TEXT NOT NULL DEFAULT ''"); err != nil {
			return fmt.Errorf("migrate tokens.bucket: %w", err)
		}
	}
	if !have["path_prefix"] {
		if _, err := db.Exec("ALTER TABLE tokens ADD COLUMN path_prefix TEXT NOT NULL DEFAULT ''"); err != nil {
			return fmt.Errorf("migrate tokens.path_prefix: %w", err)
		}
	}
	return nil
}

var tokenBucketRe = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9._-]{0,62}[a-z0-9])?$`)

func normalizeTokenScope(bucket, pathPrefix string) (string, string, error) {
	bucket = strings.ToLower(strings.TrimSpace(bucket))
	pathPrefix = strings.TrimSpace(pathPrefix)
	if bucket != "" && !tokenBucketRe.MatchString(bucket) {
		return "", "", fmt.Errorf("%w: invalid bucket slug", ErrBadRequest)
	}
	if pathPrefix == "" || pathPrefix == "/" {
		pathPrefix = ""
	} else {
		if strings.ContainsRune(pathPrefix, 0) || strings.Contains(pathPrefix, "\\") {
			return "", "", fmt.Errorf("%w: invalid path prefix", ErrBadRequest)
		}
		clean := path.Clean("/" + strings.TrimPrefix(pathPrefix, "/"))
		if clean == "/" {
			pathPrefix = ""
		} else {
			for _, seg := range strings.Split(strings.TrimPrefix(clean, "/"), "/") {
				if seg == "" || seg == "." || seg == ".." || seg == ".stache" || seg == ".git" {
					return "", "", fmt.Errorf("%w: invalid path prefix", ErrBadRequest)
				}
			}
			pathPrefix = clean
		}
	}
	if pathPrefix != "" && bucket == "" {
		return "", "", fmt.Errorf("%w: bucket is required when path_prefix is set", ErrBadRequest)
	}
	return bucket, pathPrefix, nil
}

// --- Helpers ---

func verifyPKCES256(verifier, challenge string) bool {
	if verifier == "" || challenge == "" {
		return false
	}
	sum := sha256.Sum256([]byte(verifier))
	got := base64.RawURLEncoding.EncodeToString(sum[:])
	return hmac.Equal([]byte(got), []byte(challenge))
}

func sha256Hex(v string) string {
	sum := sha256.Sum256([]byte(v))
	return hex.EncodeToString(sum[:])
}

func randomToken(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func randomHex(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func formatUserCode() string {
	const alphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	out := make([]byte, 9)
	for i := 0; i < 4; i++ {
		out[i] = alphabet[int(b[i])%len(alphabet)]
	}
	out[4] = '-'
	for i := 0; i < 4; i++ {
		out[5+i] = alphabet[int(b[4+i])%len(alphabet)]
	}
	return string(out)
}

func nonNilRoles(roles []string) []string {
	if roles == nil {
		return []string{}
	}
	return roles
}
