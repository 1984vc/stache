package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

type Client struct {
	http *http.Client
}

func newClient() *Client {
	tr := &http.Transport{
		Proxy:                 nil,
		MaxIdleConns:          1024,
		MaxIdleConnsPerHost:   1024,
		MaxConnsPerHost:       0,
		IdleConnTimeout:       90 * time.Second,
		DisableCompression:    true,
		ForceAttemptHTTP2:     false,
		ResponseHeaderTimeout: 45 * time.Second,
		ReadBufferSize:        64 << 10,
		WriteBufferSize:       64 << 10,
	}
	return &Client{
		http: &http.Client{
			Transport: tr,
			Timeout:   90 * time.Second,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
}

func (c *Client) doRaw(ctx context.Context, method, fullURL, token string, body []byte, headers map[string]string) (int, http.Header, []byte, error) {
	var rdr io.Reader
	if body != nil {
		rdr = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, fullURL, rdr)
	if err != nil {
		return 0, nil, nil, err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	if body != nil && req.Header.Get("Content-Type") == "" {
		req.Header.Set("Content-Type", "application/octet-stream")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, nil, nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return resp.StatusCode, resp.Header, nil, err
	}
	return resp.StatusCode, resp.Header, data, nil
}

func (c *Client) doJSON(ctx context.Context, base, method, path, token string, payload any) (int, []byte, error) {
	var body []byte
	if payload != nil {
		var err error
		body, err = json.Marshal(payload)
		if err != nil {
			return 0, nil, err
		}
	}
	status, _, data, err := c.doRaw(ctx, method, base+path, token, body, map[string]string{"Content-Type": "application/json"})
	return status, data, err
}

func (c *Client) get(ctx context.Context, base, path, token string) (int, []byte, error) {
	status, _, data, err := c.doRaw(ctx, http.MethodGet, base+path, token, nil, nil)
	return status, data, err
}

func (c *Client) putFile(ctx context.Context, base, token, bucket, path string, data []byte, headers map[string]string) (int, []byte, error) {
	q := url.Values{}
	q.Set("bucket", bucket)
	q.Set("path", path)
	full := base + "/api/fs/file?" + q.Encode()
	h := map[string]string{}
	for k, v := range headers {
		h[k] = v
	}
	if _, ok := h["Content-Type"]; !ok {
		h["Content-Type"] = "application/octet-stream"
	}
	status, _, out, err := c.doRaw(ctx, http.MethodPut, full, token, data, h)
	return status, out, err
}

func (c *Client) getFile(ctx context.Context, base, token, bucket, path string) (int, []byte, error) {
	q := url.Values{}
	q.Set("bucket", bucket)
	q.Set("path", path)
	status, _, data, err := c.doRaw(ctx, http.MethodGet, base+"/api/fs/file?"+q.Encode(), token, nil, nil)
	return status, data, err
}

func (c *Client) deletePath(ctx context.Context, base, token, bucket, path string, recursive bool) (int, []byte, error) {
	q := url.Values{}
	q.Set("bucket", bucket)
	q.Set("path", path)
	if recursive {
		q.Set("recursive", "1")
	}
	status, _, data, err := c.doRaw(ctx, http.MethodDelete, base+"/api/fs?"+q.Encode(), token, nil, nil)
	return status, data, err
}

func (c *Client) sqliteQuery(ctx context.Context, base, token, bucket, path, sqlText string, params []any, maxRows int, sha string) (int, []byte, error) {
	payload := map[string]any{
		"bucket": bucket,
		"path":   path,
		"sql":    sqlText,
	}
	if params != nil {
		payload["params"] = params
	}
	if maxRows > 0 {
		payload["max_rows"] = maxRows
	}
	if sha != "" {
		payload["sha"] = sha
	}
	return c.doJSON(ctx, base, http.MethodPost, "/api/fs/sqlite/query", token, payload)
}

func (c *Client) sqliteExec(ctx context.Context, base, token, bucket, path, sqlText string, params []any, create bool, expectedSHA *string) (int, []byte, error) {
	payload := map[string]any{
		"bucket": bucket,
		"path":   path,
		"sql":    sqlText,
		"create": create,
	}
	if params != nil {
		payload["params"] = params
	}
	if expectedSHA != nil {
		payload["expected_sha256"] = *expectedSHA
	}
	return c.doJSON(ctx, base, http.MethodPost, "/api/fs/sqlite/exec", token, payload)
}

type sqlStmt struct {
	SQL    string `json:"sql"`
	Params []any  `json:"params,omitempty"`
}

func (c *Client) sqliteBatch(ctx context.Context, base, token, bucket, path string, stmts []sqlStmt, create bool, expectedSHA *string) (int, []byte, error) {
	payload := map[string]any{
		"bucket":     bucket,
		"path":       path,
		"statements": stmts,
		"create":     create,
	}
	if expectedSHA != nil {
		payload["expected_sha256"] = *expectedSHA
	}
	return c.doJSON(ctx, base, http.MethodPost, "/api/fs/sqlite/batch", token, payload)
}

type mcpRequest struct {
	JSONRPC string `json:"jsonrpc"`
	ID      any    `json:"id"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

func mcpBody(method string, params any) ([]byte, error) {
	return json.Marshal(mcpRequest{JSONRPC: "2.0", ID: 1, Method: method, Params: params})
}

func (c *Client) mcpCall(ctx context.Context, base, token, method string, params any) (int, []byte, error) {
	body, err := mcpBody(method, params)
	if err != nil {
		return 0, nil, err
	}
	status, _, data, err := c.doRaw(ctx, http.MethodPost, base+"/mcp", token, body, map[string]string{"Content-Type": "application/json"})
	return status, data, err
}

func (c *Client) mcpTool(ctx context.Context, base, token, name string, args map[string]any) (int, []byte, error) {
	return c.mcpCall(ctx, base, token, "tools/call", map[string]any{"name": name, "arguments": args})
}

func checkMCPResponse(body []byte) error {
	var r struct {
		Error *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
		Result struct {
			IsError bool `json:"isError"`
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
	}
	if err := json.Unmarshal(body, &r); err != nil {
		return fmt.Errorf("decode mcp response: %w", err)
	}
	if r.Error != nil {
		return fmt.Errorf("mcp error %d: %s", r.Error.Code, r.Error.Message)
	}
	if r.Result.IsError {
		msg := ""
		if len(r.Result.Content) > 0 {
			msg = r.Result.Content[0].Text
		}
		return errors.New("mcp tool error: " + msg)
	}
	return nil
}

func httpStatusError(op string, status int, body []byte) error {
	if status >= 200 && status < 300 {
		return nil
	}
	return fmt.Errorf("%s: status %d: %s", op, status, truncate(string(body), 180))
}

// --- SSE client ---

type watchEvent struct {
	ID        uint64 `json:"id"`
	Bucket    string `json:"bucket"`
	Path      string `json:"path"`
	Kind      string `json:"kind"`
	SHA256    string `json:"sha256"`
	UpdatedAt string `json:"updatedAt"`
	Actor     string `json:"actor"`
}

type sseDelivery struct {
	Event      watchEvent
	ReceivedAt time.Time
}

type sseStream struct {
	base   string
	cancel context.CancelFunc
	resp   *http.Response
	Events chan sseDelivery
	Ready  chan struct{}
	Done   chan struct{}
	once   sync.Once
	errMu  sync.Mutex
	err    error
}

func (c *Client) openSSE(base, token, bucket, path string) (*sseStream, error) {
	ctx, cancel := context.WithCancel(context.Background())
	q := url.Values{}
	q.Set("bucket", bucket)
	q.Set("path", path)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/fs/watch?"+q.Encode(), nil)
	if err != nil {
		cancel()
		return nil, err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		cancel()
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		data, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		cancel()
		return nil, fmt.Errorf("watch status %d: %s", resp.StatusCode, truncate(string(data), 160))
	}
	if !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		resp.Body.Close()
		cancel()
		return nil, fmt.Errorf("watch content-type %q", resp.Header.Get("Content-Type"))
	}
	s := &sseStream{
		base:   base,
		cancel: cancel,
		resp:   resp,
		Events: make(chan sseDelivery, 4096),
		Ready:  make(chan struct{}),
		Done:   make(chan struct{}),
	}
	go s.readLoop()
	select {
	case <-s.Ready:
		return s, nil
	case <-s.Done:
		return nil, fmt.Errorf("sse closed before ready: %v", s.Err())
	case <-time.After(3 * time.Second):
		s.Close()
		return nil, errors.New("sse stream not ready after 3s")
	}
}

func (s *sseStream) readLoop() {
	defer close(s.Done)
	defer close(s.Events)
	sc := bufio.NewScanner(s.resp.Body)
	sc.Buffer(make([]byte, 64<<10), 2<<20)
	var eventName string
	var data string
	flush := func() {
		if data != "" {
			var ev watchEvent
			if err := json.Unmarshal([]byte(data), &ev); err == nil && eventName == "change" {
				select {
				case s.Events <- sseDelivery{Event: ev, ReceivedAt: time.Now()}:
				default:
				}
			}
		}
		eventName = ""
		data = ""
	}
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, ":") {
			if strings.Contains(line, "connected") {
				s.once.Do(func() { close(s.Ready) })
			}
			continue
		}
		if line == "" {
			flush()
			continue
		}
		if strings.HasPrefix(line, "event:") {
			eventName = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		} else if strings.HasPrefix(line, "data:") {
			part := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			if data == "" {
				data = part
			} else {
				data += "\n" + part
			}
		}
	}
	if err := sc.Err(); err != nil && !errors.Is(err, context.Canceled) {
		s.setErr(err)
	}
}

func (s *sseStream) setErr(err error) {
	s.errMu.Lock()
	if s.err == nil {
		s.err = err
	}
	s.errMu.Unlock()
}

func (s *sseStream) Err() error {
	s.errMu.Lock()
	defer s.errMu.Unlock()
	return s.err
}

func (s *sseStream) Close() {
	s.cancel()
	_ = s.resp.Body.Close()
	select {
	case <-s.Done:
	case <-time.After(2 * time.Second):
	}
}
