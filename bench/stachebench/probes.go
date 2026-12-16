package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

func statusIn(status int, wants ...int) bool {
	for _, w := range wants {
		if status == w {
			return true
		}
	}
	return false
}

func (b *Bench) probeJSONBase(group, name, expected, base, method, path, token string, payload any, headers map[string]string, wants ...int) {
	b.probe(group, name, expected, func() probeOutcome {
		var body []byte
		if payload != nil {
			var err error
			body, err = json.Marshal(payload)
			if err != nil {
				return probeOutcome{detail: err.Error()}
			}
			if headers == nil {
				headers = map[string]string{}
			}
			if _, ok := headers["Content-Type"]; !ok {
				hh := make(map[string]string, len(headers)+1)
				for k, v := range headers {
					hh[k] = v
				}
				hh["Content-Type"] = "application/json"
				headers = hh
			}
		}
		status, _, data, err := b.client.doRaw(context.Background(), method, base+path, token, body, headers)
		if err != nil {
			return probeOutcome{detail: err.Error()}
		}
		return probeOutcome{
			status: status,
			pass:   statusIn(status, wants...),
			detail: fmt.Sprintf("%s", truncate(string(data), 300)),
		}
	})
}

func (b *Bench) probeJSON(group, name, expected, method, path, token string, payload any, wants ...int) {
	b.probeJSONBase(group, name, expected, b.shellBase, method, path, token, payload, nil, wants...)
}

func qpath(base string, params map[string]string) string {
	v := url.Values{}
	for k, val := range params {
		v.Set(k, val)
	}
	if len(v) == 0 {
		return base
	}
	return base + "?" + v.Encode()
}

func (b *Bench) runProbesMain() error {
	ctx := context.Background()
	// --- Filesystem basics ---
	b.probeJSON("fs", "health", "200", http.MethodGet, "/health", "", nil, 200)

	b.probe("fs", "put file", "200", func() probeOutcome {
		status, body, err := b.client.putFile(ctx, b.shellBase, b.fullToken, "bench", "/probe/crud.txt", []byte("hello benchmark"), nil)
		if err != nil {
			return probeOutcome{detail: err.Error()}
		}
		return probeOutcome{status: status, pass: status == 200, detail: truncate(string(body), 200)}
	})
	b.probe("fs", "get file content+sha", "200 matching bytes", func() probeOutcome {
		status, data, err := b.client.getFile(ctx, b.shellBase, b.fullToken, "bench", "/probe/crud.txt")
		if err != nil {
			return probeOutcome{detail: err.Error()}
		}
		ok := status == 200 && string(data) == "hello benchmark"
		return probeOutcome{status: status, pass: ok, detail: truncate(string(data), 160)}
	})
	b.probe("fs", "stat size+sha256", "200 size=15 non-empty sha", func() probeOutcome {
		status, data, err := b.client.get(ctx, b.shellBase, qpath("/api/fs/stat", map[string]string{"bucket": "bench", "path": "/probe/crud.txt"}), b.fullToken)
		if err != nil {
			return probeOutcome{detail: err.Error()}
		}
		var st struct {
			Size   int64  `json:"size"`
			SHA256 string `json:"sha256"`
		}
		_ = json.Unmarshal(data, &st)
		ok := status == 200 && st.Size == 15 && len(st.SHA256) == 64
		return probeOutcome{status: status, pass: ok, detail: fmt.Sprintf("size=%d sha=%s", st.Size, truncate(st.SHA256, 16))}
	})
	b.probeStatusGet("fs", "list directory", "200 contains crud.txt", "/api/fs/list?bucket=bench&path=/probe", b.fullToken, "crud.txt")
	b.probeJSON("fs", "move file", "200", http.MethodPost, "/api/fs/move", b.fullToken, map[string]any{"bucket": "bench", "from": "/probe/crud.txt", "to": "/probe/crud-moved.txt"}, 200)
	b.probeJSON("fs", "copy file", "200", http.MethodPost, "/api/fs/copy", b.fullToken, map[string]any{"bucket": "bench", "from": "/probe/crud-moved.txt", "to": "/probe/crud-copy.txt"}, 200)
	b.probeJSON("fs", "delete file", "200", http.MethodDelete, qpath("/api/fs", map[string]string{"bucket": "bench", "path": "/probe/crud-copy.txt"}), b.fullToken, nil, 200)

	// CAS semantics.
	b.probe("fs", "create-only conflict", "409", func() probeOutcome {
		status, body, err := b.client.putFile(ctx, b.shellBase, b.fullToken, "bench", "/files/small.txt", []byte("overwrite"), map[string]string{"If-None-Match": "*"})
		if err != nil {
			return probeOutcome{detail: err.Error()}
		}
		return probeOutcome{status: status, pass: status == 409, detail: truncate(string(body), 240)}
	})
	b.probe("fs", "if-match conflict", "409 with hashes", func() probeOutcome {
		status, body, err := b.client.putFile(ctx, b.shellBase, b.fullToken, "bench", "/files/small.txt", []byte("overwrite"), map[string]string{"If-Match": `"deadbeef"`})
		if err != nil {
			return probeOutcome{detail: err.Error()}
		}
		text := string(body)
		ok := status == 409 && strings.Contains(text, `"error":"conflict"`) && strings.Contains(text, `"actual"`)
		return probeOutcome{status: status, pass: ok, detail: truncate(text, 240)}
	})
	b.probe("fs", "if-match success", "200", func() probeOutcome {
		// Ensure the target exists, then conditionally overwrite it with its own hash.
		status, body, err := b.client.putFile(ctx, b.shellBase, b.fullToken, "bench", "/probe/cas.txt", []byte("cas v1"), nil)
		if err != nil {
			return probeOutcome{detail: err.Error()}
		}
		if status != 200 {
			return probeOutcome{status: status, detail: "initial put: " + truncate(string(body), 160)}
		}
		status, body, err = b.client.get(ctx, b.shellBase, qpath("/api/fs/stat", map[string]string{"bucket": "bench", "path": "/probe/cas.txt"}), b.fullToken)
		if err != nil {
			return probeOutcome{detail: err.Error()}
		}
		var st struct {
			SHA256 string `json:"sha256"`
		}
		_ = json.Unmarshal(body, &st)
		if status != 200 || st.SHA256 == "" {
			return probeOutcome{status: status, detail: "could not read sha: " + truncate(string(body), 160)}
		}
		status, body, err = b.client.putFile(ctx, b.shellBase, b.fullToken, "bench", "/probe/cas.txt", []byte("cas ok"), map[string]string{"If-Match": `"` + st.SHA256 + `"`})
		if err != nil {
			return probeOutcome{detail: err.Error()}
		}
		return probeOutcome{status: status, pass: status == 200, detail: truncate(string(body), 200)}
	})

	// Auth, path safety, token scoping.
	b.probeJSON("auth", "unauthenticated list", "401", http.MethodGet, "/api/fs/list?bucket=bench&path=/", "", nil, 401)
	b.probeJSON("auth", "bad bearer token", "401", http.MethodGet, "/api/fs/list?bucket=bench&path=/", "stache_not-a-real-token", nil, 401)
	b.probeJSON("auth", "path traversal ../", "400", http.MethodGet, "/api/fs/file?bucket=bench&path=..%2Fetc%2Fpasswd", b.fullToken, nil, 400)
	b.probeJSON("auth", "blocked .env path", "400", http.MethodGet, "/api/fs/file?bucket=bench&path=/.env", b.fullToken, nil, 400)
	b.probe("auth", "read-only token blocks PUT", "403", func() probeOutcome {
		status, body, err := b.client.putFile(ctx, b.shellBase, b.readOnlyToken, "bench", "/probe/ro-denied.txt", []byte("no"), nil)
		if err != nil {
			return probeOutcome{detail: err.Error()}
		}
		return probeOutcome{status: status, pass: status == 403, detail: truncate(string(body), 200)}
	})
	b.probe("auth", "read-only token allows GET", "200", func() probeOutcome {
		status, body, err := b.client.getFile(ctx, b.shellBase, b.readOnlyToken, "bench", "/files/small.txt")
		if err != nil {
			return probeOutcome{detail: err.Error()}
		}
		return probeOutcome{status: status, pass: status == 200 && len(body) == 4096, detail: fmt.Sprintf("bytes=%d", len(body))}
	})
	b.probeJSON("auth", "scoped token inside prefix", "200", http.MethodGet, "/api/fs/list?bucket=bench&path=/crm", b.scopedToken, nil, 200)
	b.probeJSON("auth", "scoped token outside prefix", "403", http.MethodGet, "/api/fs/list?bucket=bench&path=/files", b.scopedToken, nil, 403)
	b.probeJSON("auth", "scoped token wrong bucket", "403", http.MethodGet, "/api/fs/list?bucket=bench2&path=/crm", b.scopedToken, nil, 403)
	b.probeJSON("auth", "scoped token cannot run js", "403", http.MethodPost, "/api/fs/js", b.scopedToken, map[string]any{"bucket": "bench", "code": "return 1"}, 403)
	b.probeJSON("auth", "scoped token cannot diff", "403", http.MethodPost, "/api/fs/sqlite/diff", b.scopedToken, map[string]any{"bucket": "bench", "path": "/crm/small.sqlite"}, 403)
	b.probeJSON("auth", "scoped token cannot create tokens", "403", http.MethodPost, "/api/tokens", b.scopedToken, map[string]any{"name": "nope"}, 403)

	// Two-origin separation and public share.
	b.probeJSONBase("content", "content origin health", "200", b.contentBase, http.MethodGet, "/health", "", nil, nil, 200)
	b.probeJSONBase("content", "public shared file via content API", "200", b.contentBase, http.MethodGet, "/api/fs/file?bucket=bench&path=/shared/hello.md", "", nil, nil, 200)
	b.probeJSONBase("content", "public share viewer", "200", b.contentBase, http.MethodGet, "/s/bench/shared/hello.md", "", nil, nil, 200)
	b.probeJSONBase("content", "content origin hides /mcp", "404", b.contentBase, http.MethodPost, "/mcp", "", map[string]any{}, nil, 404)
	b.probeJSONBase("content", "content origin hides /api/history", "404", b.contentBase, http.MethodGet, "/api/history?bucket=bench", "", nil, nil, 404)
	b.probeJSONBase("content", "content origin hides /api/tokens", "404", b.contentBase, http.MethodGet, "/api/tokens", "", nil, nil, 404)
	b.probeJSONBase("content", "content origin hides sqlite diff", "404", b.contentBase, http.MethodPost, "/api/fs/sqlite/diff", b.fullToken, map[string]any{"bucket": "bench", "path": "/crm/small.sqlite"}, nil, 404)
	b.probeJSONBase("content", "content origin sqlite query", "200", b.contentBase, http.MethodPost, "/api/fs/sqlite/query", b.fullToken, map[string]any{"bucket": "bench", "path": "/crm/small.sqlite", "sql": "SELECT count(*) FROM contacts"}, nil, 200)

	// Upload size limits.
	b.probe("limits", "50 MiB upload accepted", "200", func() probeOutcome {
		data := makePattern(50<<20, 5)
		status, body, err := b.client.putFile(ctx, b.shellBase, b.fullToken, "bench", "/limits/50m.bin", data, nil)
		if err != nil {
			return probeOutcome{detail: err.Error()}
		}
		return probeOutcome{status: status, pass: status == 200, detail: truncate(string(body), 200)}
	})
	b.probe("limits", "50 MiB + 1 upload rejected", "413", func() probeOutcome {
		data := make([]byte, (50<<20)+1)
		status, body, err := b.client.putFile(ctx, b.shellBase, b.fullToken, "bench", "/limits/over.bin", data, nil)
		if err != nil {
			return probeOutcome{detail: err.Error()}
		}
		return probeOutcome{status: status, pass: status == 413, detail: truncate(string(body), 200)}
	})
	if status, _, err := b.client.deletePath(ctx, b.shellBase, b.fullToken, "bench", "/limits/50m.bin", false); err != nil || status != 200 {
		logProgress("cleanup 50m file: status=%d err=%v", status, err)
	}

	// SQLite semantics and sandbox.
	if err := b.setupProbeSQLite(); err != nil {
		return err
	}
	b.probe("sqlite", "batch RETURNING rows", "200 with rows", func() probeOutcome {
		stmts := []sqlStmt{
			{SQL: "INSERT INTO parents(id, name) VALUES (?, ?) RETURNING id, name", Params: []any{1, "returned-parent"}},
			{SQL: "INSERT INTO children(id, parent_id, body) VALUES (?, ?, ?)", Params: []any{1, 1, "child"}},
			{SQL: "INSERT INTO notes(body) VALUES (?) RETURNING id, body", Params: []any{"hello-return"}},
		}
		status, body, err := b.client.sqliteBatch(ctx, b.shellBase, b.fullToken, "bench", "/probe/probe.sqlite", stmts, false, nil)
		if err != nil {
			return probeOutcome{detail: err.Error()}
		}
		text := string(body)
		ok := status == 200 && strings.Contains(text, "returned-parent") && strings.Contains(text, "hello-return")
		return probeOutcome{status: status, pass: ok, detail: truncate(text, 300)}
	})
	b.probe("sqlite", "FK violation rolls back batch", "400 and zero rows committed", func() probeOutcome {
		stmts := []sqlStmt{
			{SQL: "INSERT INTO parents(id, name) VALUES (?, ?)", Params: []any{50, "must-rollback"}},
			{SQL: "INSERT INTO children(id, parent_id, body) VALUES (?, ?, ?)", Params: []any{50, 999, "bad-fk"}},
		}
		status, body, err := b.client.sqliteBatch(ctx, b.shellBase, b.fullToken, "bench", "/probe/probe.sqlite", stmts, false, nil)
		if err != nil {
			return probeOutcome{detail: err.Error()}
		}
		if status != 400 {
			return probeOutcome{status: status, detail: "expected 400: " + truncate(string(body), 200)}
		}
		qstatus, qbody, err := b.client.sqliteQuery(ctx, b.shellBase, b.fullToken, "bench", "/probe/probe.sqlite", "SELECT count(*) AS c FROM parents WHERE id = 50", nil, 0, "")
		if err != nil {
			return probeOutcome{detail: err.Error()}
		}
		ok := qstatus == 200 && strings.Contains(string(qbody), "[0]")
		return probeOutcome{status: qstatus, pass: ok, detail: truncate(string(qbody), 200)}
	})
	b.probe("sqlite", "authorizer blocks ATTACH", "400", func() probeOutcome {
		status, body, err := b.client.sqliteQuery(ctx, b.shellBase, b.fullToken, "bench", "/probe/probe.sqlite", "ATTACH DATABASE '/tmp/stache-bench-evil.sqlite' AS evil", nil, 0, "")
		if err != nil {
			return probeOutcome{detail: err.Error()}
		}
		return probeOutcome{status: status, pass: status == 400, detail: truncate(string(body), 240)}
	})
	b.probe("sqlite", "authorizer blocks writable_schema", "400", func() probeOutcome {
		status, body, err := b.client.sqliteQuery(ctx, b.shellBase, b.fullToken, "bench", "/probe/probe.sqlite", "PRAGMA writable_schema=ON", nil, 0, "")
		if err != nil {
			return probeOutcome{detail: err.Error()}
		}
		return probeOutcome{status: status, pass: status == 400, detail: truncate(string(body), 240)}
	})
	b.probe("sqlite", "exec rejects transaction control", "400", func() probeOutcome {
		status, body, err := b.client.sqliteExec(ctx, b.shellBase, b.fullToken, "bench", "/probe/probe.sqlite", "BEGIN", nil, false, nil)
		if err != nil {
			return probeOutcome{detail: err.Error()}
		}
		return probeOutcome{status: status, pass: status == 400, detail: truncate(string(body), 240)}
	})
	b.probe("sqlite", "expected_sha256 conflict", "409", func() probeOutcome {
		wrong := "deadbeef"
		status, body, err := b.client.sqliteExec(ctx, b.shellBase, b.fullToken, "bench", "/probe/probe.sqlite", "UPDATE notes SET body='x' WHERE id=1", nil, false, &wrong)
		if err != nil {
			return probeOutcome{detail: err.Error()}
		}
		return probeOutcome{status: status, pass: status == 409, detail: truncate(string(body), 240)}
	})
	b.probe("sqlite", "actor attribution in trigger", "200 admin@local/bearer", func() probeOutcome {
		status, body, err := b.client.sqliteBatch(ctx, b.shellBase, b.fullToken, "bench", "/probe/probe.sqlite", []sqlStmt{{SQL: "INSERT INTO notes(body) VALUES (?)", Params: []any{"actor-test"}}}, false, nil)
		if err != nil {
			return probeOutcome{detail: err.Error()}
		}
		if status != 200 {
			return probeOutcome{status: status, detail: truncate(string(body), 240)}
		}
		status, body, err = b.client.sqliteQuery(ctx, b.shellBase, b.fullToken, "bench", "/probe/probe.sqlite", "SELECT actor, via FROM notes WHERE body = 'actor-test' ORDER BY id DESC LIMIT 1", nil, 0, "")
		if err != nil {
			return probeOutcome{detail: err.Error()}
		}
		text := string(body)
		ok := status == 200 && strings.Contains(text, "admin@local") && strings.Contains(text, "bearer")
		return probeOutcome{status: status, pass: ok, detail: truncate(text, 240)}
	})

	// JavaScript runtime.
	b.probeJSON("js", "trivial script", "200 result 4", http.MethodPost, "/api/fs/js", b.fullToken, map[string]any{"bucket": "bench", "code": "return 2 + 2;"}, 200)
	b.probe("js", "sandbox globals unavailable", "200 sandboxed", func() probeOutcome {
		code := `if (typeof require !== 'undefined' || typeof process !== 'undefined' || typeof fetch !== 'undefined') { throw new Error('escape'); } return 'sandboxed';`
		status, body, err := b.client.doJSON(ctx, b.shellBase, http.MethodPost, "/api/fs/js", b.fullToken, map[string]any{"bucket": "bench", "code": code})
		if err != nil {
			return probeOutcome{detail: err.Error()}
		}
		ok := status == 200 && strings.Contains(string(body), "sandboxed")
		return probeOutcome{status: status, pass: ok, detail: truncate(string(body), 200)}
	})
	b.probe("js", "script error rolls back writes", "error and file absent", func() probeOutcome {
		code := `fs.write('/probe/js-rollback.txt', 'should-not-commit'); throw new Error('boom');`
		status, body, err := b.client.doJSON(ctx, b.shellBase, http.MethodPost, "/api/fs/js", b.fullToken, map[string]any{"bucket": "bench", "code": code})
		if err != nil {
			return probeOutcome{detail: err.Error()}
		}
		if status < 400 {
			return probeOutcome{status: status, detail: "expected error: " + truncate(string(body), 200)}
		}
		gstatus, _, gerr := b.client.getFile(ctx, b.shellBase, b.fullToken, "bench", "/probe/js-rollback.txt")
		if gerr != nil {
			return probeOutcome{detail: gerr.Error()}
		}
		return probeOutcome{status: status, pass: gstatus == 404, detail: fmt.Sprintf("script_status=%d file_status=%d", status, gstatus)}
	})
	b.probe("js", "infinite loop timeout", "error within 2s", func() probeOutcome {
		start := time.Now()
		status, body, err := b.client.doJSON(ctx, b.shellBase, http.MethodPost, "/api/fs/js", b.fullToken, map[string]any{"bucket": "bench", "code": "while (true) {}", "timeout_ms": 200})
		elapsed := time.Since(start)
		if err != nil {
			return probeOutcome{detail: err.Error()}
		}
		ok := status >= 400 && elapsed < 2*time.Second
		return probeOutcome{status: status, pass: ok, detail: fmt.Sprintf("elapsed=%dms %s", elapsed.Milliseconds(), truncate(string(body), 160))}
	})

	// Search.
	b.probe("search", "grep finds needle", "200 matches", func() probeOutcome {
		path := qpath("/api/search", map[string]string{"bucket": "bench", "path": "/search", "q": "needle-in-haystack", "limit": "20"})
		status, body, err := b.client.get(ctx, b.shellBase, path, b.fullToken)
		if err != nil {
			return probeOutcome{detail: err.Error()}
		}
		text := string(body)
		ok := status == 200 && strings.Contains(text, "needle-in-haystack") && strings.Contains(text, "doc-0000.md")
		return probeOutcome{status: status, pass: ok, detail: fmt.Sprintf("bytes=%d %s", len(body), truncate(text, 160))}
	})
	b.probe("search", "glob finds markdown", "200 matches", func() probeOutcome {
		status, body, err := b.client.mcpTool(ctx, b.shellBase, b.fullToken, "glob_files", map[string]any{"bucket": "bench", "path": "/search", "pattern": "**/*.md", "limit": 20})
		if err != nil {
			return probeOutcome{detail: err.Error()}
		}
		ok := status == 200 && checkMCPResponse(body) == nil && strings.Contains(string(body), "doc-0001.md")
		return probeOutcome{status: status, pass: ok, detail: truncate(string(body), 200)}
	})

	// MCP surface.
	b.probe("mcp", "initialize", "200 serverInfo", func() probeOutcome {
		status, body, err := b.client.mcpCall(ctx, b.shellBase, b.fullToken, "initialize", map[string]any{})
		if err != nil {
			return probeOutcome{detail: err.Error()}
		}
		ok := status == 200 && strings.Contains(string(body), "protocolVersion") && strings.Contains(string(body), "serverInfo")
		return probeOutcome{status: status, pass: ok, detail: truncate(string(body), 220)}
	})
	b.probe("mcp", "tools/list has new tools", "200 sqlite_batch/get_context/sqlite_diff/sqlite_schema", func() probeOutcome {
		status, body, err := b.client.mcpCall(ctx, b.shellBase, b.fullToken, "tools/list", map[string]any{})
		if err != nil {
			return probeOutcome{detail: err.Error()}
		}
		text := string(body)
		ok := status == 200 && strings.Contains(text, "sqlite_batch") && strings.Contains(text, "get_context") && strings.Contains(text, "sqlite_diff") && strings.Contains(text, "sqlite_schema")
		return probeOutcome{status: status, pass: ok, detail: fmt.Sprintf("bytes=%d", len(body))}
	})
	b.probe("mcp", "write_file + read_file", "200 content roundtrip", func() probeOutcome {
		status, body, err := b.client.mcpTool(ctx, b.shellBase, b.fullToken, "write_file", map[string]any{"bucket": "bench", "path": "/probe/mcp-write.txt", "content": "mcp-content-123"})
		if err != nil {
			return probeOutcome{detail: err.Error()}
		}
		if err := checkMCPResponse(body); err != nil {
			return probeOutcome{status: status, detail: err.Error()}
		}
		status, body, err = b.client.mcpTool(ctx, b.shellBase, b.fullToken, "read_file", map[string]any{"bucket": "bench", "path": "/probe/mcp-write.txt"})
		if err != nil {
			return probeOutcome{detail: err.Error()}
		}
		ok := status == 200 && checkMCPResponse(body) == nil && strings.Contains(string(body), "mcp-content-123")
		return probeOutcome{status: status, pass: ok, detail: truncate(string(body), 200)}
	})
	b.probe("mcp", "get_context loads ancestor AGENTS.md", "200 contains both rules", func() probeOutcome {
		status, body, err := b.client.mcpTool(ctx, b.shellBase, b.fullToken, "get_context", map[string]any{"bucket": "bench", "path": "/crm/small.sqlite"})
		if err != nil {
			return probeOutcome{detail: err.Error()}
		}
		text := string(body)
		ok := status == 200 && checkMCPResponse(body) == nil && strings.Contains(text, "Bench bucket rules") && strings.Contains(text, "CRM bucket rules")
		return probeOutcome{status: status, pass: ok, detail: truncate(text, 240)}
	})
	b.probe("mcp", "ls includes contextFiles hint", "200 crm/AGENTS.md", func() probeOutcome {
		status, body, err := b.client.mcpTool(ctx, b.shellBase, b.fullToken, "ls", map[string]any{"bucket": "bench", "path": "/crm"})
		if err != nil {
			return probeOutcome{detail: err.Error()}
		}
		text := string(body)
		ok := status == 200 && checkMCPResponse(body) == nil && strings.Contains(text, "contextFiles") && strings.Contains(text, "crm/AGENTS.md")
		return probeOutcome{status: status, pass: ok, detail: fmt.Sprintf("bytes=%d", len(body))}
	})
	b.probe("mcp", "read-only scope denies write_file", "200 JSON-RPC isError", func() probeOutcome {
		status, body, err := b.client.mcpTool(ctx, b.shellBase, b.readOnlyToken, "write_file", map[string]any{"bucket": "bench", "path": "/probe/mcp-ro.txt", "content": "no"})
		if err != nil {
			return probeOutcome{detail: err.Error()}
		}
		text := string(body)
		ok := status == 200 && strings.Contains(text, `"isError":true`) && strings.Contains(text, "read-only")
		return probeOutcome{status: status, pass: ok, detail: truncate(text, 240)}
	})
	b.probe("mcp", "requires bearer auth", "401", func() probeOutcome {
		status, body, err := b.client.mcpCall(ctx, b.shellBase, "", "initialize", map[string]any{})
		if err != nil {
			return probeOutcome{detail: err.Error()}
		}
		return probeOutcome{status: status, pass: status == 401, detail: truncate(string(body), 200)}
	})

	// SSE probes and benchmarks are in scenarios_sse.go; correctness probes here.
	b.runSSEProbes()
	return nil
}

func (b *Bench) probeStatusGet(group, name, expected, path, token, wantSubstr string) {
	b.probe(group, name, expected, func() probeOutcome {
		status, body, err := b.client.get(context.Background(), b.shellBase, path, token)
		if err != nil {
			return probeOutcome{detail: err.Error()}
		}
		ok := status == 200 && strings.Contains(string(body), wantSubstr)
		return probeOutcome{status: status, pass: ok, detail: fmt.Sprintf("bytes=%d has=%v", len(body), strings.Contains(string(body), wantSubstr))}
	})
}

func (b *Bench) setupProbeSQLite() error {
	ctx := context.Background()
	schema := []sqlStmt{
		{SQL: "CREATE TABLE parents (id INTEGER PRIMARY KEY, name TEXT NOT NULL)"},
		{SQL: "CREATE TABLE children (id INTEGER PRIMARY KEY, parent_id INTEGER NOT NULL REFERENCES parents(id), body TEXT)"},
		{SQL: "CREATE TABLE notes (id INTEGER PRIMARY KEY, body TEXT, actor TEXT, via TEXT)"},
		{SQL: "CREATE TRIGGER notes_ai AFTER INSERT ON notes BEGIN UPDATE notes SET actor=stache_actor(), via=stache_actor_via() WHERE id=NEW.id; END"},
	}
	status, body, err := b.client.sqliteBatch(ctx, b.shellBase, b.fullToken, "bench", "/probe/probe.sqlite", schema, true, nil)
	if err != nil {
		return err
	}
	if status != 200 {
		return fmt.Errorf("setup probe sqlite: status %d: %s", status, truncate(string(body), 300))
	}
	return nil
}

func (b *Bench) runSSEProbes() {
	ctx := context.Background()
	b.probe("sse", "watch delivers event with actor", "event path=crm/sse-probe.txt kind=write actor=admin@local", func() probeOutcome {
		stream, err := b.client.openSSE(b.shellBase, b.fullToken, "bench", "/crm")
		if err != nil {
			return probeOutcome{detail: err.Error()}
		}
		defer stream.Close()
		path := "/crm/sse-probe.txt"
		status, body, err := b.client.putFile(ctx, b.shellBase, b.fullToken, "bench", path, []byte("sse"), nil)
		if err != nil {
			return probeOutcome{detail: err.Error()}
		}
		if status != 200 {
			return probeOutcome{status: status, detail: truncate(string(body), 200)}
		}
		select {
		case d := <-stream.Events:
			ev := d.Event
			ok := ev.Path == "/crm/sse-probe.txt" && ev.Kind == "write" && ev.Actor == "admin@local"
			return probeOutcome{status: 200, pass: ok, detail: fmt.Sprintf("path=%s kind=%s actor=%q", ev.Path, ev.Kind, ev.Actor)}
		case <-time.After(3 * time.Second):
			return probeOutcome{detail: "no SSE event within 3s"}
		}
	})
	b.probe("sse", "path filter excludes sibling", "no event for sibling; matching event delivered", func() probeOutcome {
		stream, err := b.client.openSSE(b.shellBase, b.fullToken, "bench", "/crm/watchscope")
		if err != nil {
			return probeOutcome{detail: err.Error()}
		}
		defer stream.Close()
		// Same parent (/crm) but sibling to the watched /crm/watchscope prefix.
		_, _, err = b.client.putFile(ctx, b.shellBase, b.fullToken, "bench", "/crm/sibling.txt", []byte("sibling update"), nil)
		if err != nil {
			return probeOutcome{detail: err.Error()}
		}
		select {
		case d := <-stream.Events:
			return probeOutcome{detail: "unexpected event: " + d.Event.Path}
		case <-time.After(300 * time.Millisecond):
		}
		_, _, err = b.client.putFile(ctx, b.shellBase, b.fullToken, "bench", "/crm/watchscope/ok.txt", []byte("match"), nil)
		if err != nil {
			return probeOutcome{detail: err.Error()}
		}
		select {
		case d := <-stream.Events:
			ok := d.Event.Path == "/crm/watchscope/ok.txt"
			return probeOutcome{status: 200, pass: ok, detail: fmt.Sprintf("path=%s", d.Event.Path)}
		case <-time.After(3 * time.Second):
			return probeOutcome{detail: "no matching event within 3s"}
		}
	})
	b.probe("sse", "anonymous public watcher omits actor", "event has empty actor", func() probeOutcome {
		stream, err := b.client.openSSE(b.contentBase, "", "bench", "/shared")
		if err != nil {
			return probeOutcome{detail: err.Error()}
		}
		defer stream.Close()
		path := "/shared/anonwatch.txt"
		status, body, err := b.client.putFile(ctx, b.shellBase, b.fullToken, "bench", path, []byte("anon"), nil)
		if err != nil {
			return probeOutcome{detail: err.Error()}
		}
		if status != 200 {
			return probeOutcome{status: status, detail: truncate(string(body), 200)}
		}
		select {
		case d := <-stream.Events:
			ok := d.Event.Path == "/shared/anonwatch.txt" && d.Event.Actor == ""
			return probeOutcome{status: 200, pass: ok, detail: fmt.Sprintf("path=%s actor=%q", d.Event.Path, d.Event.Actor)}
		case <-time.After(3 * time.Second):
			return probeOutcome{detail: "no SSE event within 3s"}
		}
	})
}
