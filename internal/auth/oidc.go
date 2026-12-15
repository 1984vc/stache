package auth

import (
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	googleAuthURL  = "https://accounts.google.com/o/oauth2/v2/auth"
	googleTokenURL = "https://oauth2.googleapis.com/token"
	googleJWKSURL  = "https://www.googleapis.com/oauth2/v3/certs"
)

type OIDCVerifier struct {
	HTTPClient *http.Client
	JWKSURL    string
	TokenURL   string
	AuthURL    string

	mu        sync.Mutex
	keys      map[string]*rsa.PublicKey
	fetchedAt time.Time
}

func NewOIDCVerifier() *OIDCVerifier {
	return &OIDCVerifier{
		HTTPClient: &http.Client{Timeout: 10 * time.Second},
		JWKSURL:    googleJWKSURL,
		TokenURL:   googleTokenURL,
		AuthURL:    googleAuthURL,
		keys:       map[string]*rsa.PublicKey{},
	}
}

type IDTokenClaims struct {
	Iss           string   `json:"iss"`
	Sub           string   `json:"sub"`
	Aud           string   `json:"aud"`
	Email         string   `json:"email"`
	EmailVerified bool     `json:"email_verified"`
	Name          string   `json:"name"`
	HD            string   `json:"hd"`
	Exp           int64    `json:"exp"`
	Roles         []string `json:"roles"`
}

func (v *OIDCVerifier) ExchangeCode(ctx context.Context, tokenURL, clientID, clientSecret, code, redirectURI string) (string, error) {
	if tokenURL == "" {
		tokenURL = v.TokenURL
	}
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"client_id":     {clientID},
		"client_secret": {clientSecret},
		"redirect_uri":  {redirectURI},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := v.HTTPClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("token exchange failed with status %d", resp.StatusCode)
	}
	var payload struct {
		IDToken string `json:"id_token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return "", err
	}
	if payload.IDToken == "" {
		return "", errors.New("missing id_token in token response")
	}
	return payload.IDToken, nil
}

func (v *OIDCVerifier) VerifyIDToken(ctx context.Context, rawJWT, expectedAud, expectedHD string) (IDTokenClaims, error) {
	parts := strings.Split(rawJWT, ".")
	if len(parts) != 3 {
		return IDTokenClaims{}, errors.New("invalid jwt format")
	}
	headerBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return IDTokenClaims{}, err
	}
	var header struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}
	if err := json.Unmarshal(headerBytes, &header); err != nil {
		return IDTokenClaims{}, err
	}
	if header.Alg != "RS256" {
		return IDTokenClaims{}, fmt.Errorf("unsupported jwt alg %q", header.Alg)
	}
	pub, err := v.getKey(ctx, header.Kid)
	if err != nil {
		return IDTokenClaims{}, err
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return IDTokenClaims{}, err
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(pub, crypto.SHA256, digest[:], sig); err != nil {
		return IDTokenClaims{}, fmt.Errorf("invalid jwt signature: %w", err)
	}

	claimBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return IDTokenClaims{}, err
	}
	var claims IDTokenClaims
	if err := json.Unmarshal(claimBytes, &claims); err != nil {
		return IDTokenClaims{}, err
	}
	if time.Now().Unix() > claims.Exp {
		return IDTokenClaims{}, ErrExpired
	}
	if expectedAud != "" && claims.Aud != expectedAud {
		return IDTokenClaims{}, fmt.Errorf("unexpected aud %q", claims.Aud)
	}
	if !claims.EmailVerified || claims.Email == "" {
		return IDTokenClaims{}, errors.New("email not verified")
	}
	if expectedHD != "" && !strings.EqualFold(claims.HD, expectedHD) {
		return IDTokenClaims{}, fmt.Errorf("hosted domain mismatch")
	}
	return claims, nil
}

func (v *OIDCVerifier) getKey(ctx context.Context, kid string) (*rsa.PublicKey, error) {
	v.mu.Lock()
	if pub, ok := v.keys[kid]; ok && time.Since(v.fetchedAt) < 15*time.Minute {
		v.mu.Unlock()
		return pub, nil
	}
	v.mu.Unlock()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, v.JWKSURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := v.HTTPClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("jwks fetch failed: %d", resp.StatusCode)
	}
	var jwks struct {
		Keys []struct {
			Kid string `json:"kid"`
			Kty string `json:"kty"`
			N   string `json:"n"`
			E   string `json:"e"`
		} `json:"keys"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&jwks); err != nil {
		return nil, err
	}
	fresh := map[string]*rsa.PublicKey{}
	for _, k := range jwks.Keys {
		if k.Kty != "RSA" {
			continue
		}
		nb, err := base64.RawURLEncoding.DecodeString(k.N)
		if err != nil {
			continue
		}
		eb, err := base64.RawURLEncoding.DecodeString(k.E)
		if err != nil {
			continue
		}
		eVal := 0
		for _, b := range eb {
			eVal = (eVal << 8) | int(b)
		}
		fresh[k.Kid] = &rsa.PublicKey{
			N: new(big.Int).SetBytes(nb),
			E: eVal,
		}
	}

	v.mu.Lock()
	v.keys = fresh
	v.fetchedAt = time.Now()
	pub, ok := v.keys[kid]
	v.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("jwk kid %q not found", kid)
	}
	return pub, nil
}
