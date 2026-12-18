package config

import "testing"

func TestConfigValidateAndHosts(t *testing.T) {
	cfg := Config{
		Listen:        "127.0.0.1:8080",
		DataDir:       "/tmp/stache-data",
		PublicOrigin:  "https://stache.1984.vc/",
		ContentOrigin: "https://staches.1984.vc:443",
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if !cfg.SeparateContentHost() {
		t.Fatalf("expected separate content host")
	}
	if cfg.PublicHost() != "stache.1984.vc" {
		t.Fatalf("PublicHost = %q", cfg.PublicHost())
	}
	if cfg.ContentHost() != "staches.1984.vc" {
		t.Fatalf("ContentHost = %q", cfg.ContentHost())
	}
	if !MatchHost("STACHE.1984.VC:443", cfg.PublicHost(), cfg.PublicScheme()) {
		t.Fatalf("expected case-insensitive default-port match")
	}
	if MatchHost("evil.example.com", cfg.PublicHost(), cfg.PublicScheme()) {
		t.Fatalf("unexpected match for unknown host")
	}
	if cfg.OpenRouterTTSModel != "openai/gpt-4o-mini-tts-2025-12-15" || cfg.OpenRouterTTSVoice != "nova" {
		t.Fatalf("unexpected TTS defaults: model=%q voice=%q", cfg.OpenRouterTTSModel, cfg.OpenRouterTTSVoice)
	}
}

func TestConfigSingleOriginFallback(t *testing.T) {
	cfg := Config{
		Listen:       "127.0.0.1:8080",
		DataDir:      "/tmp/stache-data",
		PublicOrigin: "http://127.0.0.1:8080",
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if cfg.SeparateContentHost() {
		t.Fatalf("expected single-origin mode when CONTENT_ORIGIN is empty")
	}
	if cfg.ContentOrigin != "http://127.0.0.1:8080" {
		t.Fatalf("ContentOrigin = %q", cfg.ContentOrigin)
	}
}
