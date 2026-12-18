package config

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"strings"
)

type Config struct {
	Listen        string
	DataDir       string
	InstanceName  string
	PublicOrigin  string
	ContentOrigin string
	AdminEmails   []string
	DevMode       bool

	// Auth (Google OIDC + Broker mode)
	GoogleClientID     string
	GoogleClientSecret string
	GoogleHostedDomain string
	AuthBrokerURL      string
	AuthBrokerIssuer   string
	AuthBrokerClientID string
	AuthBrokerSecret   string
	SessionSecret      string
	// AdminToken is an explicit static bearer token that grants admin access.
	// Intended for local testing only; leave empty in production.
	AdminToken string

	// Editor AI assistant (OpenRouter-compatible API). Disabled when the key is empty.
	OpenRouterAPIKey          string
	OpenRouterModel           string
	OpenRouterTTSModel        string
	OpenRouterTTSVoice        string
	OpenRouterTTSInstructions string
	OpenRouterBaseURL         string
	OpenRouterMaxTokens       int

	publicURL  *url.URL
	contentURL *url.URL
}

func FromEnv() (Config, error) {
	cfg := Config{
		Listen:                    envOr("STACHE_LISTEN", "127.0.0.1:8080"),
		DataDir:                   envOr("STACHE_DATA_DIR", "./data"),
		InstanceName:              strings.TrimSpace(os.Getenv("STACHE_NAME")),
		PublicOrigin:              envOr("PUBLIC_ORIGIN", "http://127.0.0.1:8080"),
		ContentOrigin:             strings.TrimSpace(os.Getenv("CONTENT_ORIGIN")),
		AdminEmails:               splitCSV(os.Getenv("ADMIN_EMAILS")),
		DevMode:                   envBool("DEV_MODE"),
		GoogleClientID:            strings.TrimSpace(os.Getenv("GOOGLE_CLIENT_ID")),
		GoogleClientSecret:        strings.TrimSpace(os.Getenv("GOOGLE_CLIENT_SECRET")),
		GoogleHostedDomain:        strings.TrimSpace(os.Getenv("GOOGLE_HOSTED_DOMAIN")),
		AuthBrokerURL:             strings.TrimSpace(os.Getenv("AUTH_BROKER_URL")),
		AuthBrokerIssuer:          strings.TrimSpace(firstNonEmpty(os.Getenv("AUTH_BROKER_ISSUER"), os.Getenv("AUTH_ISSUER"))),
		AuthBrokerClientID:        strings.TrimSpace(os.Getenv("AUTH_BROKER_CLIENT_ID")),
		AuthBrokerSecret:          strings.TrimSpace(os.Getenv("AUTH_BROKER_SECRET")),
		SessionSecret:             strings.TrimSpace(os.Getenv("SESSION_SECRET")),
		AdminToken:                strings.TrimSpace(os.Getenv("STACHE_ADMIN_TOKEN")),
		OpenRouterAPIKey:          strings.TrimSpace(os.Getenv("OPENROUTER_API_KEY")),
		OpenRouterModel:           envOr("OPENROUTER_MODEL", "deepseek/deepseek-chat"),
		OpenRouterTTSModel:        envOr("OPENROUTER_TTS_MODEL", "google/gemini-3.8-flash-tts"),
		OpenRouterTTSVoice:        envOr("OPENROUTER_TTS_VOICE", "Rasalgethi"),
		OpenRouterTTSInstructions: envOr("OPENROUTER_TTS_INSTRUCTIONS", "British BBC accent"),
		OpenRouterBaseURL:         envOr("OPENROUTER_BASE_URL", "https://openrouter.ai/api/v1"),
		OpenRouterMaxTokens:       envInt("OPENROUTER_MAX_TOKENS", 4096),
	}
	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func (c *Config) Validate() error {
	if strings.TrimSpace(c.Listen) == "" {
		return fmt.Errorf("STACHE_LISTEN must not be empty")
	}
	if strings.TrimSpace(c.DataDir) == "" {
		return fmt.Errorf("STACHE_DATA_DIR must not be empty")
	}
	pub, err := parseOrigin("PUBLIC_ORIGIN", c.PublicOrigin)
	if err != nil {
		return err
	}
	c.publicURL = pub
	c.PublicOrigin = pub.Scheme + "://" + pub.Host
	if strings.TrimSpace(c.InstanceName) == "" {
		c.InstanceName = pub.Hostname()
	}

	if c.AuthBrokerIssuer == "" && c.AuthBrokerURL != "" {
		c.AuthBrokerIssuer = strings.TrimRight(c.AuthBrokerURL, "/")
	}
	if strings.TrimSpace(c.ContentOrigin) == "" {
		c.contentURL = pub
		c.ContentOrigin = c.PublicOrigin
	} else {
		cont, err := parseOrigin("CONTENT_ORIGIN", c.ContentOrigin)
		if err != nil {
			return err
		}
		c.contentURL = cont
		c.ContentOrigin = cont.Scheme + "://" + cont.Host
	}

	if strings.TrimSpace(c.OpenRouterBaseURL) == "" {
		c.OpenRouterBaseURL = "https://openrouter.ai/api/v1"
	}
	c.OpenRouterBaseURL = strings.TrimRight(strings.TrimSpace(c.OpenRouterBaseURL), "/")
	if u, err := url.Parse(c.OpenRouterBaseURL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("OPENROUTER_BASE_URL must be a valid http(s) URL, got %q", c.OpenRouterBaseURL)
	}
	if strings.TrimSpace(c.OpenRouterModel) == "" {
		c.OpenRouterModel = "deepseek/deepseek-chat"
	}
	if strings.TrimSpace(c.OpenRouterTTSModel) == "" {
		c.OpenRouterTTSModel = "google/gemini-3.8-flash-tts"
	}
	if strings.TrimSpace(c.OpenRouterTTSVoice) == "" {
		c.OpenRouterTTSVoice = "Rasalgethi"
	}
	if strings.TrimSpace(c.OpenRouterTTSInstructions) == "" {
		c.OpenRouterTTSInstructions = "British BBC accent"
	}
	if c.OpenRouterMaxTokens <= 0 {
		c.OpenRouterMaxTokens = 4096
	}
	return nil
}

func (c *Config) PublicHost() string {
	if c.publicURL == nil {
		return ""
	}
	return normalizeHost(c.publicURL.Host, c.publicURL.Scheme)
}

func (c *Config) ContentHost() string {
	if c.contentURL == nil {
		return ""
	}
	return normalizeHost(c.contentURL.Host, c.contentURL.Scheme)
}

func (c *Config) SeparateContentHost() bool {
	return c.PublicHost() != c.ContentHost()
}

// MatchHost returns true if the incoming HTTP Host header matches expectedHost
// (already normalized via normalizeHost).
func MatchHost(reqHost, expectedHost, expectedScheme string) bool {
	return normalizeHost(reqHost, expectedScheme) == expectedHost
}

func (c *Config) PublicScheme() string {
	if c.publicURL == nil {
		return "http"
	}
	return c.publicURL.Scheme
}

func (c *Config) ContentScheme() string {
	if c.contentURL == nil {
		return "http"
	}
	return c.contentURL.Scheme
}

func parseOrigin(name, raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("%s must be a valid http(s) origin, got %q", name, raw)
	}
	if u.Path != "" && u.Path != "/" {
		return nil, fmt.Errorf("%s must not include a path, got %q", name, raw)
	}
	u.Path = ""
	u.RawQuery = ""
	u.Fragment = ""
	return u, nil
}

func normalizeHost(raw, scheme string) string {
	h := strings.ToLower(strings.TrimSpace(raw))
	host, port, err := net.SplitHostPort(h)
	if err != nil {
		return h
	}
	if (scheme == "http" && port == "80") || (scheme == "https" && port == "443") {
		return host
	}
	return net.JoinHostPort(host, port)
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func envBool(key string) bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv(key)))
	return v == "1" || v == "true" || v == "yes"
}

func envInt(key string, fallback int) int {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	var n int
	if _, err := fmt.Sscanf(raw, "%d", &n); err != nil || n <= 0 {
		return fallback
	}
	return n
}

func splitCSV(raw string) []string {
	var out []string
	for _, part := range strings.Split(raw, ",") {
		if trimmed := strings.ToLower(strings.TrimSpace(part)); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
