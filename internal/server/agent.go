package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/1984vc/1984-stache/internal/lua"
)

func (s *Server) handleRobotsTxt(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write([]byte("User-agent: *\nDisallow: /\n"))
}

func (s *Server) handleLLMsTxt(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	guide := fmt.Sprintf(`# Stache Agent Guide

Origin: %s
MCP endpoint: %s/mcp (Streamable HTTP JSON-RPC 2.0, Bearer token or OAuth 2.1)

## Model

Stache is a regular filesystem with whole-subtree directory shares:
- Admins have full filesystem access under '/'.
- Sharing a directory creates one stache at '/s/<slug>/' exposing its entire subtree.
- Shares cannot be nested; moving a shared directory carries its share and per-stache SQLite state automatically.
- Every shared directory has a hidden '.stache/' metadata directory containing 'share.json' (title, entry, access control, write rules, CSP) and 'state.db'. Admins can list, stat, and read '.stache/' files through the admin filesystem API and MCP (read-only; change shares with the shares API). It is never served publicly or shown in listings/search.
- '.git/' is hidden everywhere; git history captures the filesystem including '.stache/share.json' (runtime SQLite DBs are gitignored).

## SQLite files in the filesystem

SQLite databases are ordinary files (for example '/crm/contacts.sqlite'). Agents can create, query, and update them in place:
- Read-only SQL query: MCP 'sqlite_query' or POST '/api/fs/sqlite/query' with {"path": "/crm/contacts.sqlite", "sql": "SELECT ...", "params": [...], "max_rows": 500}.
- Transactional writes: MCP 'sqlite_exec' or POST '/api/fs/sqlite/exec' with {"path": "...", "sql": "INSERT/UPDATE/CREATE ...", "params": [...], "create": true, "expected_sha256": "..."}. Supports optimistic CAS on the database file sha256 and returns the new sha256.
- In 'run_lua', the 'sqlite' module provides 'sqlite.query(path, sql, params?)', 'sqlite.exec(path, sql, params?)', and 'sqlite.tables(path)'. SQLite changes are staged through the same optimistic transaction as 'fs' writes, so multi-file and database updates commit atomically or roll back together.

## Concurrency & Scripting

- File reads and stats return 'sha256' (and HTTP 'ETag').
- Single-file writes ('write_file', 'edit_file', 'PUT /api/fs/file') support optimistic CAS via 'expected_sha256' / 'If-Match' and 'create_only' / 'If-None-Match: *', returning '409 Conflict' with the current 'sha256' on mismatch.
- Multi-file transforms, CSV/JSON rewrites, batch edits, and SQLite updates use 'run_lua': a sandboxed Lua runtime with 'fs', 'json', 'csv', and 'sqlite' modules running inside an optimistic transaction (commits atomically or rolls back on error/conflict).

## MCP Tools

- Filesystem: ls, stat, mkdir, mv, cp, rm (ls/stat/read_file can read '.stache/' metadata for admins)
- Files & search: read_file, write_file, edit_file, glob_files, grep_files, run_lua
- SQLite files: sqlite_query, sqlite_exec
- Shares: share_directory, update_share, get_share, list_shares, unshare_directory
- State & comments: get_state, put_state, patch_state, reset_state, list_comments, add_comment, resolve_comment

## HTTP API (Admin)

- GET  /api/fs/list?path=/
- GET  /api/fs/stat?path=/file
- GET|HEAD|PUT /api/fs/file?path=/file (supports Range, If-Match, If-None-Match: *)
- POST /api/fs/dir   {"path": "/dir"}
- POST /api/fs/move  {"from": "/a", "to": "/b"}
- POST /api/fs/copy  {"from": "/a", "to": "/b", "recursive": true}
- DELETE /api/fs?path=/x&recursive=1
- POST /api/fs/lua   {"code": "...", "dry_run": false}
- POST /api/fs/sqlite/query {"path": "...", "sql": "SELECT ...", "params": []}
- POST /api/fs/sqlite/exec  {"path": "...", "sql": "...", "params": [], "create": false, "expected_sha256": "..."}
- GET|POST /api/shares, GET|PATCH|DELETE /api/shares/:slug
- GET|PUT|PATCH|DELETE /api/stashes/:slug/state
- GET|POST /api/stashes/:slug/comments
`, s.cfg.PublicOrigin, s.cfg.PublicOrigin)
	_, _ = w.Write([]byte(guide))
}

func (s *Server) handleCLIScript(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	script := fmt.Sprintf(`#!/usr/bin/env node
// Minimal zero-dependency Stache CLI helper for %s
// Usage: STACHE_TOKEN=... node stache.mjs <ls|cat|put|mkdir|mv|rm|share|unshare|shares> ...
const ORIGIN = process.env.STACHE_ORIGIN || %q;
const TOKEN = process.env.STACHE_TOKEN || "";
if (!TOKEN) {
  console.error("Set STACHE_TOKEN (create one at " + ORIGIN + "/settings/tokens)");
  process.exit(1);
}
const headers = { Authorization: "Bearer " + TOKEN };
const [cmd, ...args] = process.argv.slice(2);

async function api(method, path, body, extra = {}) {
  const res = await fetch(ORIGIN + path, { method, headers: { ...headers, ...extra }, body });
  const text = await res.text();
  if (!res.ok) {
    console.error(res.status + " " + text);
    process.exit(1);
  }
  return text;
}

switch (cmd) {
  case "ls":
    console.log(await api("GET", "/api/fs/list?path=" + encodeURIComponent(args[0] || "/")));
    break;
  case "cat":
    process.stdout.write(await api("GET", "/api/fs/file?path=" + encodeURIComponent(args[0] || "")));
    break;
  case "put": {
    const chunks = [];
    for await (const c of process.stdin) chunks.push(c);
    console.log(await api("PUT", "/api/fs/file?path=" + encodeURIComponent(args[0] || ""), Buffer.concat(chunks)));
    break;
  }
  case "mkdir":
    console.log(await api("POST", "/api/fs/dir", JSON.stringify({ path: args[0] }), { "Content-Type": "application/json" }));
    break;
  case "mv":
    console.log(await api("POST", "/api/fs/move", JSON.stringify({ from: args[0], to: args[1] }), { "Content-Type": "application/json" }));
    break;
  case "rm":
    console.log(await api("DELETE", "/api/fs?path=" + encodeURIComponent(args[0] || "") + (args.includes("-r") ? "&recursive=1" : "")));
    break;
  case "shares":
    console.log(await api("GET", "/api/shares"));
    break;
  case "share":
    console.log(await api("POST", "/api/shares", JSON.stringify({ path: args[0], slug: args[1], public: args.includes("--public") }), { "Content-Type": "application/json" }));
    break;
  case "unshare":
    console.log(await api("DELETE", "/api/shares/" + encodeURIComponent(args[0] || "")));
    break;
  default:
    console.error("Usage: stache <ls|cat|put|mkdir|mv|rm|shares|share|unshare> [args...]");
    process.exit(1);
}
`, s.cfg.PublicOrigin, s.cfg.PublicOrigin)
	_, _ = w.Write([]byte(script))
}

func (s *Server) handleFSLua(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdminMutation(w, r); !ok {
		return
	}
	var body struct {
		Code      string `json:"code"`
		DryRun    bool   `json:"dry_run"`
		TimeoutMS int    `json:"timeout_ms"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_request", "message": "invalid json"})
		return
	}
	if strings.TrimSpace(body.Code) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_request", "message": "code is required"})
		return
	}
	res, err := lua.Run(r.Context(), s.store, body.Code, lua.Options{
		DryRun:  body.DryRun,
		Timeout: time.Duration(body.TimeoutMS) * time.Millisecond,
	})
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}
