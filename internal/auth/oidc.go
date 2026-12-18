package auth

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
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
	jwksTTL        = 15 * time.Minute
)

type OIDCVerifier struct {
	HTTPClient *http.Client
	JWKSURL    string
	TokenURL   string
	AuthURL    string

	mu    sync.Mutex
	cache map[string]jwkSet
}

type jwkSet struct {
	fetchedAt time.Time
	keys      map[string]verifiedKey
}

type verifiedKey struct {
	alg string
	rsa *rsa.PublicKey
	ec  *ecdsa.PublicKey
}

func NewOIDCVerifier() *OIDCVerifier {
	return &OIDCVerifier{
		HTTPClient: &http.Client{Timeout: 10 * time.Second},
		JWKSURL:    googleJWKSURL,
		TokenURL:   googleTokenURL,
		AuthURL:    googleAuthURL,
		cache:      map[string]jwkSet{},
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

// BrokerClaims are the claims grant.1984vc.com puts in its ES256 access tokens.
// Roles arrive as a map of role name to boolean.
type BrokerClaims struct {
	Iss           string          `json:"iss"`
	Sub           string          `json:"sub"`
	Aud           string          `json:"aud"`
	Email         string          `json:"email"`
	EmailVerified bool            `json:"email_verified"`
	Name          string          `json:"name"`
	Roles         map[string]bool `json:"roles"`
	Exp           int64           `json:"exp"`
}

// RoleList returns the role names whose claim is true.
func (c BrokerClaims) RoleList() []string {
	var out []string
	for name, ok := range c.Roles {
		if ok {
			out = append(out, name)
		}
	}
	return out
}

func (v *OIDCVerifier) client() *http.Client {
	if v.HTTPClient != nil {
		return v.HTTPClient
	}
	return http.DefaultClient
}

// ExchangeCode exchanges a Google authorization code for an ID token.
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
	resp, err := v.client().Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("token exchange failed with status %d", resp.StatusCode)
	}
	var payload struct {
		IDToken     string `json:"id_token"`
		AccessToken string `json:"access_token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return "", err
	}
	if payload.IDToken != "" {
		return payload.IDToken, nil
	}
	if payload.AccessToken != "" {
		return payload.AccessToken, nil
	}
	return "", errors.New("missing token in token response")
}

// ExchangeBrokerCode exchanges an auth broker authorization code (PKCE) for
// its ES256 access token.
func (v *OIDCVerifier) ExchangeBrokerCode(ctx context.Context, brokerURL, clientID, clientSecret, code, redirectURI, codeVerifier string) (string, error) {
	endpoint := strings.TrimRight(brokerURL, "/") + "/oauth/token"
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {redirectURI},
		"code_verifier": {codeVerifier},
	}
	if clientID != "" {
		form.Set("client_id", clientID)
	}
	if clientSecret != "" {
		form.Set("client_secret", clientSecret)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := v.client().Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("broker token exchange failed with status %d", resp.StatusCode)
	}
	var payload struct {
		AccessToken string `json:"access_token"`
		IDToken     string `json:"id_token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return "", err
	}
	if payload.AccessToken != "" {
		return payload.AccessToken, nil
	}
	if payload.IDToken != "" {
		return payload.IDToken, nil
	}
	return "", errors.New("missing access_token in broker token response")
}

// VerifyIDToken validates a Google ID token against Google's JWKS.
func (v *OIDCVerifier) VerifyIDToken(ctx context.Context, rawJWT, expectedAud, expectedHD string) (IDTokenClaims, error) {
	payload, err := v.verifySignature(ctx, rawJWT, v.JWKSURL, []string{"RS256"})
	if err != nil {
		return IDTokenClaims{}, err
	}
	var claims IDTokenClaims
	if err := json.Unmarshal(payload, &claims); err != nil {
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

// VerifyBrokerToken validates an ES256 access token issued by the auth broker:
// signature against its JWKS, issuer, audience (this deployment's origin), and
// expiry.
func (v *OIDCVerifier) VerifyBrokerToken(ctx context.Context, rawJWT, jwksURL, expectedIssuer, expectedAud string) (BrokerClaims, error) {
	payload, err := v.verifySignature(ctx, rawJWT, jwksURL, []string{"ES256"})
	if err != nil {
		return BrokerClaims{}, err
	}
	var claims BrokerClaims
	if err := json.Unmarshal(payload, &claims); err != nil {
		return BrokerClaims{}, err
	}
	if claims.Exp == 0 || time.Now().Unix() >= claims.Exp {
		return BrokerClaims{}, ErrExpired
	}
	if expectedIssuer != "" && strings.TrimRight(claims.Iss, "/") != strings.TrimRight(expectedIssuer, "/") {
		return BrokerClaims{}, fmt.Errorf("unexpected iss %q", claims.Iss)
	}
	if expectedAud != "" && claims.Aud != expectedAud {
		return BrokerClaims{}, fmt.Errorf("unexpected aud %q", claims.Aud)
	}
	if claims.Sub == "" || !strings.Contains(claims.Email, "@") {
		return BrokerClaims{}, errors.New("broker token missing subject or email")
	}
	return claims, nil
}

func (v *OIDCVerifier) verifySignature(ctx context.Context, rawJWT, jwksURL string, allowedAlgs []string) ([]byte, error) {
	if rawJWT == "" || len(rawJWT) > 8192 {
		return nil, errors.New("invalid jwt")
	}
	if jwksURL == "" {
		jwksURL = v.JWKSURL
	}
	parts := strings.Split(rawJWT, ".")
	if len(parts) != 3 {
		return nil, errors.New("invalid jwt format")
	}
	headerBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, err
	}
	var header struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}
	if err := json.Unmarshal(headerBytes, &header); err != nil {
		return nil, err
	}
	allowed := false
	for _, alg := range allowedAlgs {
		if header.Alg == alg {
			allowed = true
			break
		}
	}
	if !allowed {
		return nil, fmt.Errorf("unsupported jwt alg %q", header.Alg)
	}
	if header.Kid == "" {
		return nil, errors.New("jwt missing kid")
	}
	key, err := v.getKey(ctx, jwksURL, header.Kid)
	if err != nil {
		return nil, err
	}
	if key.alg != header.Alg {
		return nil, fmt.Errorf("jwt alg %q does not match key alg %q", header.Alg, key.alg)
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	switch header.Alg {
	case "RS256":
		if key.rsa == nil {
			return nil, errors.New("jwk is not an RSA key")
		}
		if err := rsa.VerifyPKCS1v15(key.rsa, crypto.SHA256, digest[:], sig); err != nil {
			return nil, fmt.Errorf("invalid jwt signature: %w", err)
		}
	case "ES256":
		if key.ec == nil {
			return nil, errors.New("jwk is not an EC key")
		}
		if len(sig) != 64 {
			return nil, errors.New("invalid ES256 signature length")
		}
		r := new(big.Int).SetBytes(sig[:32])
		s := new(big.Int).SetBytes(sig[32:])
		if !ecdsa.Verify(key.ec, digest[:], r, s) {
			return nil, errors.New("invalid jwt signature")
		}
	default:
		return nil, fmt.Errorf("unsupported jwt alg %q", header.Alg)
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, err
	}
	return payload, nil
}

func (v *OIDCVerifier) getKey(ctx context.Context, jwksURL, kid string) (verifiedKey, error) {
	v.mu.Lock()
	if v.cache == nil {
		v.cache = map[string]jwkSet{}
	}
	if set, ok := v.cache[jwksURL]; ok && time.Since(set.fetchedAt) < jwksTTL {
		if key, found := set.keys[kid]; found {
			v.mu.Unlock()
			return key, nil
		}
	}
	v.mu.Unlock()

	fresh, err := v.fetchJWKS(ctx, jwksURL)
	if err != nil {
		return verifiedKey{}, err
	}
	v.mu.Lock()
	v.cache[jwksURL] = jwkSet{fetchedAt: time.Now(), keys: fresh}
	key, ok := fresh[kid]
	v.mu.Unlock()
	if !ok {
		return verifiedKey{}, fmt.Errorf("jwk kid %q not found", kid)
	}
	return key, nil
}

func (v *OIDCVerifier) fetchJWKS(ctx context.Context, jwksURL string) (map[string]verifiedKey, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, jwksURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := v.client().Do(req)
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
			Alg string `json:"alg"`
			Crv string `json:"crv"`
			N   string `json:"n"`
			E   string `json:"e"`
			X   string `json:"x"`
			Y   string `json:"y"`
		} `json:"keys"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&jwks); err != nil {
		return nil, err
	}
	fresh := map[string]verifiedKey{}
	for _, k := range jwks.Keys {
		if k.Kid == "" {
			continue
		}
		switch k.Kty {
		case "RSA":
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
			alg := k.Alg
			if alg == "" {
				alg = "RS256"
			}
			fresh[k.Kid] = verifiedKey{
				alg: alg,
				rsa: &rsa.PublicKey{N: new(big.Int).SetBytes(nb), E: eVal},
			}
		case "EC":
			if k.Crv != "" && k.Crv != "P-256" {
				continue
			}
			xb, err := base64.RawURLEncoding.DecodeString(k.X)
			if err != nil {
				continue
			}
			yb, err := base64.RawURLEncoding.DecodeString(k.Y)
			if err != nil {
				continue
			}
			curve := elliptic.P256()
			x := new(big.Int).SetBytes(xb)
			y := new(big.Int).SetBytes(yb)
			if !curve.IsOnCurve(x, y) {
				continue
			}
			alg := k.Alg
			if alg == "" {
				alg = "ES256"
			}
			fresh[k.Kid] = verifiedKey{
				alg: alg,
				ec:  &ecdsa.PublicKey{Curve: curve, X: x, Y: y},
			}
		}
	}
	if len(fresh) == 0 {
		return nil, errors.New("jwks has no usable keys")
	}
	return fresh, nil
}
