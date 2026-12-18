package server

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"
)

func shareTokenFromResponse(t *testing.T, body string) string {
	t.Helper()
	var parsed struct {
		Share struct {
			Token string `json:"token"`
		} `json:"share"`
	}
	if err := json.Unmarshal([]byte(body), &parsed); err != nil {
		t.Fatalf("decode share response: %v (%s)", err, body)
	}
	if parsed.Share.Token == "" {
		t.Fatalf("share response missing token: %s", body)
	}
	return parsed.Share.Token
}

func withShareToken(path, token string) string {
	if token == "" {
		return path
	}
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	return path + sep + "share=" + url.QueryEscape(token)
}

func shareCookieHeader(token string) string {
	if token == "" {
		return ""
	}
	return shareTokenCookieName(token) + "=1"
}

func headersWithCookie(hdr map[string]string, token string) map[string]string {
	out := make(map[string]string, len(hdr)+1)
	for k, v := range hdr {
		out[k] = v
	}
	if c := shareCookieHeader(token); c != "" {
		out["Cookie"] = c
	}
	return out
}
