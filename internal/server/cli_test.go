package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func cliTestEnv(t *testing.T, xdg string, extra map[string]string) []string {
	t.Helper()
	drop := map[string]bool{
		"HOME": true, "XDG_CONFIG_HOME": true, "STACHE_PROFILE": true, "STACHE_ORIGIN": true,
		"STACHE_TOKEN": true, "STACHE_BUCKET": true, "STACHE_CONFIG": true, "STACHE_TOKEN_FILE": true,
	}
	var env []string
	for _, part := range os.Environ() {
		key := part
		if i := strings.IndexByte(part, '='); i >= 0 {
			key = part[:i]
		}
		if !drop[key] {
			env = append(env, part)
		}
	}
	env = append(env, "HOME="+xdg, "XDG_CONFIG_HOME="+filepath.Join(xdg, ".config"))
	for k, v := range extra {
		env = append(env, k+"="+v)
	}
	return env
}

func runCLI(t *testing.T, script, xdg string, args []string, extra map[string]string) (string, string, error) {
	t.Helper()
	cmd := exec.Command("node", append([]string{script}, args...)...)
	cmd.Env = cliTestEnv(t, xdg, extra)
	var out, errOut strings.Builder
	cmd.Stdout = &out
	cmd.Stderr = &errOut
	err := cmd.Run()
	return out.String(), errOut.String(), err
}

func TestCLITokensKeyedBySiteAndLegacyImport(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node not installed")
	}
	srv := newTestServer(t, func(r *http.Request) *Identity { return nil })
	rec := doReq(srv, "GET", "stache.example.com", "/cli", nil, nil)
	if rec.Code != 200 {
		t.Fatalf("GET /cli: %d", rec.Code)
	}
	dir := t.TempDir()
	script := filepath.Join(dir, "stache.mjs")
	if err := os.WriteFile(script, rec.Body.Bytes(), 0o755); err != nil {
		t.Fatalf("write cli: %v", err)
	}
	configDir := filepath.Join(dir, ".config", "stache")
	if err := os.MkdirAll(configDir, 0o755); err != nil {
		t.Fatalf("mkdir config: %v", err)
	}
	if err := os.WriteFile(filepath.Join(configDir, "token"), []byte("legacy-token-1984\n"), 0o600); err != nil {
		t.Fatalf("write legacy token: %v", err)
	}

	// The unkeyed legacy token is never auto-selected for a site, and its value
	// is not echoed in errors or MCP config.
	out, errOut, err := runCLI(t, script, dir, []string{"profile", "mcp"}, nil)
	if err != nil {
		t.Fatalf("profile mcp with legacy token: %v stderr=%s", err, errOut)
	}
	if strings.Contains(out, "legacy-token-1984") || !strings.Contains(errOut, "unkeyed legacy token") {
		t.Fatalf("legacy token should not be auto-used: stdout=%s stderr=%s", out, errOut)
	}

	// A request to a personal site must not pick up the 1984 legacy token.
	out, errOut, err = runCLI(t, script, dir, []string{"buckets"}, map[string]string{"STACHE_ORIGIN": "https://personal.example.com"})
	if err == nil {
		t.Fatalf("expected missing token error, stdout=%s", out)
	}
	if !strings.Contains(out+errOut, "No token configured for https://personal.example.com") || !strings.Contains(out+errOut, "profile import") {
		t.Fatalf("missing origin-keyed token guidance: stdout=%s stderr=%s", out, errOut)
	}
	if strings.Contains(out+errOut, "legacy-token-1984") {
		t.Fatalf("token value leaked in error: %s", out+errOut)
	}

	// Explicit import records the token keyed by the chosen origin.
	out, errOut, err = runCLI(t, script, dir, []string{"profile", "import", "personal", "https://personal.example.com", "team"}, nil)
	if err != nil {
		t.Fatalf("profile import: %v %s %s", err, out, errOut)
	}
	raw, err := os.ReadFile(filepath.Join(configDir, "config.json"))
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	var cfg struct {
		Default  string `json:"default"`
		Profiles map[string]struct {
			Origin string `json:"origin"`
			Bucket string `json:"bucket"`
			Token  string `json:"token"`
		} `json:"profiles"`
		Tokens map[string]string `json:"tokens"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatalf("decode config: %v\n%s", err, raw)
	}
	if cfg.Tokens["https://personal.example.com"] != "legacy-token-1984" {
		t.Fatalf("token not stored keyed by origin: %s", raw)
	}
	if cfg.Profiles["personal"].Origin != "https://personal.example.com" || cfg.Profiles["personal"].Bucket != "team" {
		t.Fatalf("profile not stored: %s", raw)
	}
	if cfg.Profiles["personal"].Token != "" {
		t.Fatalf("token should not be stored inside profile: %s", raw)
	}

	// MCP config uses the origin-keyed token for that site only.
	out, errOut, err = runCLI(t, script, dir, []string{"profile", "mcp"}, nil)
	if err != nil {
		t.Fatalf("profile mcp: %v %s", err, errOut)
	}
	var mcp struct {
		MCPServers map[string]struct {
			URL     string            `json:"url"`
			Headers map[string]string `json:"headers"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal([]byte(out), &mcp); err != nil {
		t.Fatalf("decode mcp output: %v\n%s", err, out)
	}
	entry := mcp.MCPServers["stache-personal"]
	if entry.URL != "https://personal.example.com/mcp" || entry.Headers["Authorization"] != "Bearer legacy-token-1984" {
		t.Fatalf("unexpected personal MCP entry: %+v", mcp)
	}

	// A different site still has no token; the personal token is not sent there.
	out, errOut, err = runCLI(t, script, dir, []string{"buckets"}, map[string]string{"STACHE_ORIGIN": "https://other.example.com"})
	if err == nil || !strings.Contains(out+errOut, "No token configured for https://other.example.com") {
		t.Fatalf("other site should not use personal token: err=%v out=%s errOut=%s", err, out, errOut)
	}

	// Old configs with per-profile tokens migrate into the origin-keyed map.
	legacyCfg := `{
  "default": "1984",
  "profiles": {
    "1984": {"origin": "https://stache.1984.vc", "token": "tok-1984", "bucket": "team"},
    "personal": {"origin": "https://personal.example.com", "token": "tok-personal", "bucket": "team"}
  }
}`
	if err := os.WriteFile(filepath.Join(configDir, "config.json"), []byte(legacyCfg), 0o600); err != nil {
		t.Fatalf("write legacy config: %v", err)
	}
	out, errOut, err = runCLI(t, script, dir, []string{"profile", "mcp"}, nil)
	if err != nil {
		t.Fatalf("profile mcp migrated: %v %s", err, errOut)
	}
	mcp.MCPServers = nil
	if err := json.Unmarshal([]byte(out), &mcp); err != nil {
		t.Fatalf("decode migrated mcp: %v\n%s", err, out)
	}
	if got := mcp.MCPServers["stache-1984"]; got.URL != "https://stache.1984.vc/mcp" || got.Headers["Authorization"] != "Bearer tok-1984" {
		t.Fatalf("unexpected 1984 MCP entry: %+v", got)
	}
	if got := mcp.MCPServers["stache-personal"]; got.URL != "https://personal.example.com/mcp" || got.Headers["Authorization"] != "Bearer tok-personal" {
		t.Fatalf("unexpected personal migrated MCP entry: %+v", got)
	}
	// Saving after `profile use` persists tokens keyed by origin.
	if out, errOut, err := runCLI(t, script, dir, []string{"profile", "use", "personal"}, nil); err != nil {
		t.Fatalf("profile use: %v %s %s", err, out, errOut)
	}
	raw, _ = os.ReadFile(filepath.Join(configDir, "config.json"))
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatalf("decode saved config: %v", err)
	}
	if cfg.Tokens["https://stache.1984.vc"] != "tok-1984" || cfg.Tokens["https://personal.example.com"] != "tok-personal" {
		t.Fatalf("tokens not persisted keyed by origin: %s", raw)
	}
	if strings.Contains(string(raw), `"token"`) {
		t.Fatalf("saved config still contains unkeyed token field: %s", raw)
	}
}

func TestCLIGitCloneUsesOneShotAskpass(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node not installed")
	}
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	const tok = "stache-cli-test-token"
	srv := newTestServer(t, func(r *http.Request) *Identity {
		if r.Header.Get("X-Test-User") == "admin" {
			return &Identity{Email: "admin@1984.vc", Name: "Admin", Via: "bearer"}
		}
		if u, p, ok := r.BasicAuth(); ok && u == "x-token" && p == tok {
			return &Identity{Email: "admin@1984.vc", Name: "Admin", Via: "bearer"}
		}
		return nil
	})
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		srv.ShellHandler().ServeHTTP(w, r)
	}))
	defer ts.Close()
	admin := map[string]string{"X-Test-User": "admin"}
	if rec := doReq(srv, "PUT", "stache.example.com", "/api/fs/file?bucket=main&path=/repo/README.md", []byte("# CLI Git Clone\n"), admin); rec.Code != 200 {
		t.Fatalf("seed readme: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(srv, "POST", "stache.example.com", "/api/git/init", []byte(`{"bucket":"main","path":"/repo"}`), admin); rec.Code != 200 {
		t.Fatalf("git init: %d %s", rec.Code, rec.Body.String())
	}

	rec := doReq(srv, "GET", "stache.example.com", "/cli", nil, nil)
	if rec.Code != 200 {
		t.Fatalf("GET /cli: %d", rec.Code)
	}
	dir := t.TempDir()
	script := filepath.Join(dir, "stache.mjs")
	if err := os.WriteFile(script, rec.Body.Bytes(), 0o755); err != nil {
		t.Fatalf("write cli: %v", err)
	}
	if out, errOut, err := runCLI(t, script, dir, []string{"profile", "set", "local", ts.URL, tok, "main"}, nil); err != nil {
		t.Fatalf("profile set: %v out=%s err=%s", err, out, errOut)
	}
	cloneDir := filepath.Join(dir, "clone")
	out, errOut, err := runCLI(t, script, dir, []string{"git", "clone", "main:/repo", cloneDir}, nil)
	if err != nil {
		t.Fatalf("stache git clone: %v out=%s err=%s", err, out, errOut)
	}
	if strings.Contains(out+errOut, tok) {
		t.Fatalf("token leaked in git clone output: %s %s", out, errOut)
	}
	got, err := os.ReadFile(filepath.Join(cloneDir, "README.md"))
	if err != nil || string(got) != "# CLI Git Clone\n" {
		t.Fatalf("cloned README mismatch: %q err=%v", string(got), err)
	}
}
