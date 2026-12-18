package server

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	aiMaxBodyBytes       = 256 << 10
	aiMaxConcurrentPerUs = 2
	aiMaxMessages        = 100
	aiMaxTools           = 32
	ttsMaxBodyBytes      = 16 << 10
	ttsMaxRunes          = 4096
)

// aiLimiter bounds concurrent streaming completions per admin so a stuck tab
// or runaway client loop cannot exhaust upstream credits.
type aiLimiter struct {
	mu     sync.Mutex
	active map[string]int
}

func newAILimiter() *aiLimiter {
	return &aiLimiter{active: map[string]int{}}
}

func (l *aiLimiter) acquire(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.active[key] >= aiMaxConcurrentPerUs {
		return false
	}
	l.active[key]++
	return true
}

func (l *aiLimiter) release(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.active[key] <= 1 {
		delete(l.active, key)
		return
	}
	l.active[key]--
}

func newAIHTTPClient() *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	// Wait up to 30s for OpenRouter to start responding, but never cut off a
	// long SSE stream; cancellation follows the incoming request context.
	transport.ResponseHeaderTimeout = 30 * time.Second
	return &http.Client{Transport: transport}
}

func (s *Server) handleAIStatus(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	id := s.authenticate(r)
	if strings.TrimSpace(s.cfg.OpenRouterAPIKey) == "" || !s.isAdmin(id) {
		writeJSON(w, http.StatusOK, map[string]any{"enabled": false, "tts": false})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"enabled":  true,
		"model":    s.cfg.OpenRouterModel,
		"tts":      true,
		"ttsModel": s.cfg.OpenRouterTTSModel,
		"ttsVoice": s.cfg.OpenRouterTTSVoice,
	})
}

type aiIncomingMessage struct {
	Role       string          `json:"role"`
	Content    json.RawMessage `json:"content,omitempty"`
	ToolCalls  json.RawMessage `json:"tool_calls,omitempty"`
	ToolCallID string          `json:"tool_call_id,omitempty"`
	Name       string          `json:"name,omitempty"`
}

type aiChatRequest struct {
	Messages    []aiIncomingMessage `json:"messages"`
	Tools       []json.RawMessage   `json:"tools"`
	ToolChoice  json.RawMessage     `json:"tool_choice"`
	Temperature *float64            `json:"temperature"`
	MaxTokens   *int                `json:"max_tokens"`
}

func validateAIMessages(msgs []aiIncomingMessage) error {
	if len(msgs) == 0 {
		return errors.New("messages must not be empty")
	}
	if len(msgs) > aiMaxMessages {
		return fmt.Errorf("too many messages (max %d)", aiMaxMessages)
	}
	for i, m := range msgs {
		switch m.Role {
		case "system", "user", "assistant", "tool":
		default:
			return fmt.Errorf("message %d has invalid role %q", i, m.Role)
		}
		if len(m.Content) == 0 && len(m.ToolCalls) == 0 {
			return fmt.Errorf("message %d must have content or tool_calls", i)
		}
	}
	return nil
}

func (s *Server) handleAIChat(w http.ResponseWriter, r *http.Request) {
	id, ok := s.requireAdminMutation(w, r)
	if !ok {
		return
	}
	if strings.TrimSpace(s.cfg.OpenRouterAPIKey) == "" {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{
			"error":   "ai_not_configured",
			"message": "Editor AI is not configured on this server.",
		})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, aiMaxBodyBytes)
	var req aiChatRequest
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(&req); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{
				"error":   "request_too_large",
				"message": "AI request body is too large.",
			})
			return
		}
		writeJSON(w, http.StatusBadRequest, map[string]string{
			"error":   "bad_request",
			"message": "Invalid JSON body.",
		})
		return
	}
	if err := validateAIMessages(req.Messages); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{
			"error":   "bad_request",
			"message": err.Error(),
		})
		return
	}
	if len(req.Tools) > aiMaxTools {
		writeJSON(w, http.StatusBadRequest, map[string]string{
			"error":   "bad_request",
			"message": fmt.Sprintf("too many tools (max %d)", aiMaxTools),
		})
		return
	}

	limitKey := strings.ToLower(strings.TrimSpace(id.Email))
	if limitKey == "" {
		limitKey = "admin"
	}
	if s.aiLimiter == nil || !s.aiLimiter.acquire(limitKey) {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{
			"error":   "rate_limited",
			"message": "Too many concurrent AI requests. Wait for the current one to finish.",
		})
		return
	}
	defer s.aiLimiter.release(limitKey)

	// Build a strict upstream payload: client-supplied model, stream, and
	// arbitrary OpenRouter routing fields are never forwarded.
	maxTokens := s.cfg.OpenRouterMaxTokens
	if req.MaxTokens != nil && *req.MaxTokens > 0 && *req.MaxTokens < maxTokens {
		maxTokens = *req.MaxTokens
	}
	payload := map[string]any{
		"model":      s.cfg.OpenRouterModel,
		"messages":   req.Messages,
		"stream":     true,
		"max_tokens": maxTokens,
	}
	if len(req.Tools) > 0 {
		payload["tools"] = req.Tools
		if len(req.ToolChoice) > 0 && string(req.ToolChoice) != "null" {
			payload["tool_choice"] = req.ToolChoice
		}
	}
	if req.Temperature != nil {
		temp := *req.Temperature
		if temp < 0 {
			temp = 0
		}
		if temp > 2 {
			temp = 2
		}
		payload["temperature"] = temp
	}
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal_error"})
		return
	}

	upstreamURL := strings.TrimRight(s.cfg.OpenRouterBaseURL, "/") + "/chat/completions"
	upReq, err := http.NewRequestWithContext(r.Context(), http.MethodPost, upstreamURL, bytes.NewReader(bodyBytes))
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal_error"})
		return
	}
	upReq.Header.Set("Authorization", "Bearer "+s.cfg.OpenRouterAPIKey)
	upReq.Header.Set("Content-Type", "application/json")
	upReq.Header.Set("Accept", "text/event-stream")
	upReq.Header.Set("HTTP-Referer", s.cfg.PublicOrigin)
	upReq.Header.Set("X-Title", "Stache")

	client := s.aiClient
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(upReq)
	if err != nil {
		if r.Context().Err() != nil {
			return
		}
		writeJSON(w, http.StatusBadGateway, map[string]string{
			"error":   "upstream_error",
			"message": "Could not reach the AI provider.",
		})
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<10))
		msg := "AI provider returned an error."
		var parsed struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
			Message string `json:"message"`
		}
		if json.Unmarshal(raw, &parsed) == nil {
			if m := strings.TrimSpace(parsed.Error.Message); m != "" {
				msg = m
			} else if m := strings.TrimSpace(parsed.Message); m != "" {
				msg = m
			}
		}
		status := http.StatusBadGateway
		if resp.StatusCode == http.StatusTooManyRequests {
			status = http.StatusTooManyRequests
		}
		writeJSON(w, status, map[string]string{
			"error":   "upstream_error",
			"message": msg,
		})
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSON(w, http.StatusInternalServerError, map[string]string{
			"error":   "streaming_unsupported",
			"message": "Response streaming is not supported by this server.",
		})
		return
	}
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	reader := bufio.NewReaderSize(resp.Body, 64<<10)
	for {
		line, err := reader.ReadBytes('\n')
		if len(line) > 0 {
			if _, werr := w.Write(line); werr != nil {
				return
			}
			// Ensure each SSE line/event is delivered immediately.
			flusher.Flush()
		}
		if err != nil {
			return
		}
	}
}

func ttsResponseFormat(model string) (format, contentType string) {
	m := strings.ToLower(strings.TrimSpace(model))
	if strings.Contains(m, "gemini") && strings.Contains(m, "tts") {
		// Raw PCM lets the browser start playing as soon as the first chunks arrive.
		return "pcm", "audio/pcm;rate=24000;channels=1"
	}
	return "mp3", "audio/mpeg"
}

func (s *Server) handleAITTS(w http.ResponseWriter, r *http.Request) {
	id, ok := s.requireAdminMutation(w, r)
	if !ok {
		return
	}
	if strings.TrimSpace(s.cfg.OpenRouterAPIKey) == "" {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{
			"error":   "ai_not_configured",
			"message": "Text-to-speech is not configured on this server.",
		})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, ttsMaxBodyBytes)
	var req struct {
		Input string `json:"input"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{
				"error":   "request_too_large",
				"message": "TTS request body is too large.",
			})
			return
		}
		writeJSON(w, http.StatusBadRequest, map[string]string{
			"error":   "bad_request",
			"message": "Invalid JSON body.",
		})
		return
	}
	input := strings.TrimSpace(req.Input)
	if input == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{
			"error":   "bad_request",
			"message": "input must not be empty.",
		})
		return
	}
	if utf8.RuneCountInString(input) > ttsMaxRunes {
		writeJSON(w, http.StatusBadRequest, map[string]string{
			"error":   "bad_request",
			"message": fmt.Sprintf("input exceeds the %d character limit.", ttsMaxRunes),
		})
		return
	}

	limitKey := strings.ToLower(strings.TrimSpace(id.Email))
	if limitKey == "" {
		limitKey = "admin"
	}
	if s.ttsLimiter == nil || !s.ttsLimiter.acquire(limitKey) {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{
			"error":   "rate_limited",
			"message": "Too many concurrent TTS requests. Wait for the current one to finish.",
		})
		return
	}
	defer s.ttsLimiter.release(limitKey)

	// Server-controlled model/voice/format: client overrides are never forwarded.
	// Gemini TTS models stream pcm (mp3 is rejected); other models support mp3.
	responseFormat, audioContentType := ttsResponseFormat(s.cfg.OpenRouterTTSModel)
	payload := map[string]any{
		"model":           s.cfg.OpenRouterTTSModel,
		"input":           input,
		"response_format": responseFormat,
	}
	if v := strings.TrimSpace(s.cfg.OpenRouterTTSVoice); v != "" {
		payload["voice"] = v
	}
	if v := strings.TrimSpace(s.cfg.OpenRouterTTSInstructions); v != "" {
		payload["instructions"] = v
	}
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal_error"})
		return
	}

	upstreamURL := strings.TrimRight(s.cfg.OpenRouterBaseURL, "/") + "/audio/speech"
	upReq, err := http.NewRequestWithContext(r.Context(), http.MethodPost, upstreamURL, bytes.NewReader(bodyBytes))
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal_error"})
		return
	}
	upReq.Header.Set("Authorization", "Bearer "+s.cfg.OpenRouterAPIKey)
	upReq.Header.Set("Content-Type", "application/json")
	upReq.Header.Set("Accept", audioContentType)
	upReq.Header.Set("HTTP-Referer", s.cfg.PublicOrigin)
	upReq.Header.Set("X-Title", "Stache")

	client := s.aiClient
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(upReq)
	if err != nil {
		if r.Context().Err() != nil {
			return
		}
		writeJSON(w, http.StatusBadGateway, map[string]string{
			"error":   "upstream_error",
			"message": "Could not reach the text-to-speech provider.",
		})
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<10))
		msg := "Text-to-speech provider returned an error."
		var parsed struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
			Message string `json:"message"`
		}
		if json.Unmarshal(raw, &parsed) == nil {
			if m := strings.TrimSpace(parsed.Error.Message); m != "" {
				msg = m
			} else if m := strings.TrimSpace(parsed.Message); m != "" {
				msg = m
			}
		}
		status := http.StatusBadGateway
		if resp.StatusCode == http.StatusTooManyRequests {
			status = http.StatusTooManyRequests
		}
		writeJSON(w, status, map[string]string{
			"error":   "upstream_error",
			"message": msg,
		})
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSON(w, http.StatusInternalServerError, map[string]string{
			"error":   "streaming_unsupported",
			"message": "Response streaming is not supported by this server.",
		})
		return
	}
	// Prefer the upstream audio Content-Type when present so rate/channels hints
	// (for example audio/pcm;rate=24000;channels=1) reach the browser.
	if ct := strings.TrimSpace(resp.Header.Get("Content-Type")); strings.HasPrefix(strings.ToLower(ct), "audio/") {
		audioContentType = ct
	}
	w.Header().Set("Content-Type", audioContentType)
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	buf := make([]byte, 32<<10)
	for {
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return
			}
			flusher.Flush()
		}
		if readErr != nil {
			return
		}
	}
}
