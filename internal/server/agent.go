package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/1984vc/1984-stache/internal/guides"
	"github.com/1984vc/1984-stache/internal/js"
	"github.com/1984vc/1984-stache/internal/sqlitefs"
)

func (s *Server) handleRobotsTxt(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write([]byte("User-agent: *\nDisallow: /\nAllow: /s/\nAllow: /og/\n"))
}

const faviconSVG = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64"><defs><linearGradient id="bg" x1="0" y1="0" x2="1" y2="1"><stop offset="0%" stop-color="#6d8dff"/><stop offset="100%" stop-color="#4338ca"/></linearGradient></defs><rect width="64" height="64" rx="15" fill="url(#bg)"/><path fill="#ffffff" d="M32 30C29 24.5 24 22.5 19.5 23.5 14 24.7 11.5 30.5 9 33 7.6 34.4 6.2 34.2 5.6 33.2 5.1 32.3 5.5 31.1 6.4 30.7 5 29.8 3.2 30.8 3.2 33 3.2 36.2 6.4 39.2 11.5 40 18.5 41.1 26.5 38.5 32 36.2 37.5 38.5 45.5 41.1 52.5 40 57.6 39.2 60.8 36.2 60.8 33 60.8 30.8 59 29.8 57.6 30.7 58.5 31.1 58.9 32.3 58.4 33.2 57.8 34.2 56.4 34.4 55 33 52.5 30.5 50 24.7 44.5 23.5 40 22.5 35 24.5 32 30Z"/></svg>`

func (s *Server) handleFavicon(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "image/svg+xml")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	_, _ = w.Write([]byte(faviconSVG))
}

func (s *Server) handleAppsSkill(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	_, _ = w.Write([]byte(guides.AppsSkillMarkdown))
}

func (s *Server) handleLLMsTxt(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	origin := s.cfg.PublicOrigin
	authSection := fmt.Sprintf(`Stache API and MCP calls require a Stache bearer token ('stache_...') or an OAuth 2.1 token.
Device login requires a human approval click: you cannot approve your own code. If no human can approve, stop and report that approval is needed — do not reuse browser sessions, search for other credentials, or write directly into server data directories.

1. Start device login:
   curl -sS -X POST %s/api/device/start -H 'content-type: application/json' -d '{"name":"my-agent"}'
   -> {"device_code","user_code","verification_uri","expires_in","interval"}.
2. Immediately show the user verification_uri (it already contains ?code=) and user_code, and wait for them to approve. Tell them the link opens the Stache activate page where they sign in if needed, see the prefilled code, and click Approve. Do not poll silently without telling the user.
3. Poll POST %s/api/device/poll with {"device_code":"..."} every interval seconds (default 3).
   - HTTP 400 {"error":"authorization_pending"} means keep waiting.
   - HTTP 400 {"error":"expired_token"} or 404 {"error":"invalid_grant"} means the code is expired or invalid: start a new flow and ask the user again. Codes expire after 10 minutes.
   - After approval it returns {"access_token":"stache_...","token_type":"Bearer"}.
4. Send 'Authorization: Bearer <access_token>' on API/MCP requests. If an API call returns 401 unauthorized, the token is missing, invalid, or expired: start device login again or connect via MCP OAuth at %s/mcp.

Agent-friendly CLI alternative (prints the URL and code, waits for approval, and saves the token keyed by site origin in ~/.config/stache/config.json):
   curl -sS %s/cli -o stache.mjs
   node stache.mjs login %s

Worked upload example after device approval:
   curl -sS -X POST %s/api/device/start -H 'content-type: application/json' -d '{"name":"my-agent"}'
   # show verification_uri to the user and wait for approval
   curl -sS -X POST %s/api/device/poll -H 'content-type: application/json' -d '{"device_code":"..."}'
   curl -sS -X PUT '%s/api/fs/file?bucket=mdp&path=/playbook/README.md' -H "Authorization: Bearer $TOKEN" -H 'content-type: text/markdown' --data-binary @README.md
   # view: %s/s/mdp/playbook/README.md`,
		origin, origin, origin, origin, origin, origin, origin, origin, origin)
	guide := fmt.Sprintf(`# Stache Agent Guide

This Stache server is %s (%s).
Origin: %s
Content origin: %s
MCP endpoint: %s/mcp (Streamable HTTP JSON-RPC 2.0, Bearer token or OAuth 2.1)
Interactive Apps Skill: %s/skills/stache-apps/SKILL.md (alias: /guides/apps; MCP tool: get_guide; MCP resource: stache://guides/apps)

## Authentication

%s

## Building Interactive HTML + SQLite Apps

Before building a dashboard, CRM, tracker, directory, or interactive viewer in Stache, read the embedded **stache-apps** skill at:
- HTTP: GET %s/skills/stache-apps/SKILL.md (or GET %s/guides/apps)
- MCP tool: get_guide (topic: "apps")
- MCP resource: stache://guides/apps

It documents the zero-build single-file index.html + *.sqlite pattern, self-discovering paths, same-origin auth/CSRF/CAS rules, data modeling conventions, and a copy-pasteable dark-mode CSS + JS starter kit.

## Model

Stache is a set of independent filesystem buckets (for example "team" and "mdp"):
- Each bucket is its own filesystem root, its own git repository, and its own list of bucket admins (email globs and/or roles in '.stache/bucket.json').
- Bucket admins have full read/write access inside their bucket. A user who administers two buckets can move or copy files between them; all other tools are scoped to one bucket.
- Every filesystem, SQLite, JavaScript, search, history, share, state, comments, and collab operation takes a bucket (HTTP '?bucket=' / JSON "bucket", MCP "bucket" argument). Missing buckets are rejected.
- Interactive HTML apps hosted at '/s/<bucket>/<dir>/index.html' can call same-origin '/api/fs/sqlite/query', '/api/fs/sqlite/exec', '/api/fs/list', '/api/fs/file', and '/api/access' directly (using the viewer's session cookie automatically; include 'X-Stache-CSRF: 1' on mutating requests like sqlite/exec or PUT/DELETE). Write operations require either bucket admin access or a share with 'access.write: true'.
- Sharing a directory attaches an access rule to that bucket path. To share a single file only (siblings stay private), set 'file' in '.stache/share.json' (or '.stache/shares/<slug>.json') to the file path relative to the metadata directory, or call POST /api/shares with a file path or {"path":"/dir","file":"report.md"}. Shares are additive grants: multiple file shares can live in one folder, and parent/child shares can overlap; access is the union of all shares covering a path (no share subtracts access granted by another). Use POST /api/shares with {"new":true} to add another share on a path that already has one, and POST /api/shares/{slug}/expand (or MCP expand_share) to turn a single-file share into a folder share while keeping its old token/links valid. Public shares use capability URLs rooted at the shared folder or file: '/share/<code>/' (and '/share/<code>/<subpath>' for subfiles/subdirs, or '/share/<code>' for a single-file share) — no '?share=' query parameter is needed, relative links work natively, deep links are directly forwardable, and internal bucket/parent folder paths stay hidden (legacy '/s/<bucket>/<path>?share=<code>' links remain supported). Restricted/authenticated shares use canonical '/s/<bucket>/<path>' URLs. Share slugs are internal API keys and are auto-generated with a 12-char base36 suffix; omit slug unless an admin explicitly asks to override it. Admins can list all shares across their buckets with GET /api/shares (no bucket param) or GET /api/shares?bucket=team.
- '/share/<code>/...' (public capability shares) and '/s/<bucket>/<path>' (authenticated viewer) render Markdown on the fly, serve index.md/index.html or directory listings, and silently set the share cookie for same-origin app APIs. Bucket admins can preview all paths at '/s/<bucket>/<path>'.
- Raw file downloads: GET or HEAD '/api/fs/file?bucket=team&path=/file' streams the exact bytes (Content-Type, ETag, Range, conditional requests) for direct download/streaming; send 'Authorization: Bearer <token>' for private paths, or use the content-origin viewer/session cookie (public shares need no auth on the content origin once the share token has set its cookie). '/s/<bucket>/<path>?raw=1&share=<token>' also returns raw bytes for viewer paths; on split-origin deployments the viewer and '?raw=1' live on the content origin above, while the shell origin's '/s/...' serves the browser app shell and redirects '/s/...?raw=1' through '/api/open?next=...' to the content origin (follow redirects, e.g. 'curl -L', or use the content origin directly). In HTML use '<a href="/api/fs/file?bucket=...&path=..." download>'; prefer raw HTTP downloads over MCP 'read_file' for large or binary files.
- Directory sync & CLI: download the zero-dependency Node helper at GET /cli (save as stache.mjs). Authenticate with 'stache login [origin]' (device flow, saves a profile), or use 'stache profile set <name> <origin> <token> [bucket]'. Tokens are keyed by site origin in ~/.config/stache/config.json; a legacy unkeyed ~/.config/stache/token is never used automatically — import it for a specific site with 'stache profile import <name> <origin>'. Single-file ops: 'stache put ./local.md team:/reports/local.md' (or stdin), 'stache get team:/report.md [local]', 'stache ls [path]', 'stache cat', 'stache read', 'stache edit', 'stache grep', 'stache glob'. Directory sync: 'stache clone team:/crm ./crm', edit locally, 'stache status', 'stache push -m "update CRM"'. If upstream changed since your clone/pull, 'push' is rejected (409) so you must 'stache pull' to merge upstream first. On pull, non-conflicting remote changes apply cleanly; files changed on both sides keep your local copy and save upstream as '<file>.remote' (push stays blocked until '*.remote' files are merged and deleted). Multiple Stache servers are supported via named profiles ('stache login <origin>' creates an origin-scoped profile, '-p work' selects one, and 'stache profile mcp' prints multi-server MCP client config); tokens are stored per origin and never sent to a different site, a conflicting STACHE_ORIGIN errors, and clones automatically remember their server/profile. Under the hood this uses GET '/api/fs/tree?bucket=team&path=/crm' (recursive file manifest + revision) and POST '/api/fs/sync' (atomic put/delete batch guarded by 'expected_revision').
- Every shared directory (and the directory containing a single-file share) has a hidden '.stache/' metadata directory containing 'share.json' and/or 'shares/<slug>.json' (title, entry, optional single-file '"file"' target, access control, write rules, CSP) plus 'state.db'. Bucket admins can list/stat/read '.stache/' files through the admin filesystem API and MCP (read-only; change shares with the shares API). It is never served publicly or shown in listings/search.
- Instance admins (ADMIN_EMAILS) create buckets and manage bucket metadata; bucket content requires being in that bucket's admins.
- '.git/' is hidden everywhere; each bucket's git history captures its files including '.stache/share.json' and '.stache/bucket.json' (runtime SQLite DBs are gitignored).
- Git folders & HTTPS Git transport: any subdirectory inside a bucket can be initialized as a standalone Git repository via POST /api/git/init ({"bucket":"team","path":"/project/code"}). Empty folders stay on an unborn default branch by default; pre-existing files are committed automatically when "initialCommit" is omitted, and the optional "initialCommit" boolean forces (true, including an empty commit) or suppresses (false) the initial commit; responses include "initialCommitCreated". Runtime SQLite/temp files are protected via repo-local '.git/info/exclude' (not a tracked '.gitignore'), so a pushed '.gitignore' cannot accidentally track them.
- Authenticated clone/push: clone and push over HTTPS at '/git/<bucket>/<path>.git' (or '/git/<bucket>.git' for the bucket root) using HTTP Basic Auth with any username (e.g. 'x-token') and your Stache personal token ('stache_...') as the password, or Bearer auth. Never put tokens in clone URLs; use the credential-safe CLI helper (GET /cli -> node stache.mjs login <origin>; then 'node stache.mjs git clone team:/project/code ./code', which supplies credentials via a one-shot GIT_ASKPASS and '-c credential.helper='), or run 'GIT_ASKPASS=<helper> git -c credential.helper= clone <url>' yourself. Full flow: initialize -> 'stache git clone team:/project/code ./code' -> edit, git add, git commit -> 'git push origin main'. Pushing to the default branch updates the on-disk working tree immediately so the viewer, search, and MCP see the files; other branches can be browsed read-only via GET /api/git/info, GET /api/git/list?bucket=...&path=...&ref=<branch>, and GET /api/git/file?bucket=...&path=...&ref=<branch> (branch 'updatedAt' values are UTC RFC3339 with 'Z'). Read-only and path-scoped tokens are enforced on Git clone/push.
- Public share Git clone is anonymous and read-only at '/share/<code>.git' (or '/share/<code>/<subpath>.git') with zero credentials; pushes via share links are rejected with 403. Pushing to the default branch through the authenticated '/git/...' URL is what updates the shared folder live; other branches and the public share clone are read-only.

## SQLite files in a bucket

SQLite databases are ordinary files (for example '/crm/contacts.sqlite') inside a bucket. Agents can create, query, and update them in place:
- Read-only SQL query: MCP 'sqlite_query' or POST '/api/fs/sqlite/query' with {"bucket": "team", "path": "/crm/contacts.sqlite", "sql": "SELECT ...", "params": [...], "max_rows": 500}. Add "sha": "<git commit SHA>" to query a historical snapshot (bucket admins only).
- Transactional writes: MCP 'sqlite_exec' or POST '/api/fs/sqlite/exec' with {"bucket": "team", "path": "...", "sql": "INSERT/UPDATE/CREATE ...", "params": [...], "create": true, "expected_sha256": "..."}. All statements run inside an automatic transaction (do not include BEGIN/COMMIT/ROLLBACK). Foreign keys are enforced by default (pass "foreign_keys": false only for table-rebuild migrations). Supports RETURNING clauses that return rows. Supports optimistic CAS on the database file sha256 and returns the new sha256.
- Atomic batches: MCP 'sqlite_batch' or POST '/api/fs/sqlite/batch' with {"bucket":"team","path":"...","statements":[{"sql":"UPDATE ... RETURNING *","params":[...]}, ...]}. Every statement runs in one BEGIN IMMEDIATE transaction with optional CAS/create/foreign_keys. Prefer row-level optimistic locking (WHERE id=? AND version=?) inside a batch over whole-file CAS when concurrent people/agents edit different rows.
- Schema introspection: MCP 'sqlite_schema' or GET '/api/fs/sqlite/schema?bucket=team&path=...' (add "&sha=<sha>" for history, bucket admins only) returns userVersion, tables (columns, PKs, foreign keys, indexes, row counts), views, and triggers in one call.
- Semantic history diff: MCP 'sqlite_diff' or POST '/api/fs/sqlite/diff' with {"bucket":"team","path":"/crm/contacts.sqlite","to_sha":"...","from_sha":"...","tables":[],"max_changes":200}. Omit to_sha to diff against the working file; omit from_sha to diff against the parent commit (or latest commit touching the path for working-tree diffs). Returns schema changes plus per-table inserted/updated/deleted rows with exact column-level changes and full counts even when truncated. Bucket admins only; not exposed on the content origin.
- Trusted actor attribution: every SQLite connection exposes read-only SQL functions stache_actor() (verified email or '') and stache_actor_via() ('cookie'|'bearer'|'view'|'dev'|'admin-token'). Use them in triggers for audit logs, for example: CREATE TRIGGER t_ai AFTER UPDATE ON t BEGIN INSERT INTO audit_log(actor, via, at) VALUES (stache_actor(), stache_actor_via(), datetime('now')); END;
- In 'run_js' (MCP "bucket" argument), the 'sqlite' global provides 'sqlite.query(path, sql, params?)' returning {columns, rows, rowCount, truncated}; 'sqlite.exec(path, sql, params?, opts?)' returning {rowsAffected, lastInsertRowid, sha256, size} plus columns/rows/rowCount/truncated when a RETURNING statement yields rows (opts {foreign_keys:false}); 'sqlite.batch(path, stmts, opts?)' returning {sha256, size, statements:[...]}; and 'sqlite.tables(path)' returning an array of table/view names. Host functions throw JS Error on failure; use try/catch if you need to handle errors in-script. SQLite changes are staged through the same optimistic transaction as 'fs' writes, so multi-file and database updates commit atomically or roll back together.

## Concurrency & Scripting

- File reads and stats return 'sha256' (and HTTP 'ETag').
- Single-file writes ('write_file', 'edit_file', 'PUT /api/fs/file?bucket=team&path=/x') support optimistic CAS via 'expected_sha256' / 'If-Match' and 'create_only' / 'If-None-Match: *', returning '409 Conflict' with the current 'sha256' on mismatch.
- Multi-file transforms, CSV/JSON rewrites, batch edits, and SQLite updates use 'run_js': a sandboxed JavaScript runtime (strict function body, synchronous APIs, native JSON) scoped to one bucket with 'fs' (read/write/delete/mkdir/exists/list/stat), 'csv' (parse/stringify), 'sqlite' (query/exec/batch/tables), 'print', and 'console' globals running inside an optimistic transaction. Return a JSON-serializable value with 'return' (for example 'const r = sqlite.query(...); return r.rows.length;'); no Node APIs, modules, timers, or network are available.
- Live multiplayer sync: GET '/api/fs/watch?bucket=team&path=/crm' opens a Server-Sent Events stream (works on shell and content origins, respects share/view/token path scopes). Every mutation publishes {id, bucket, path, kind, sha256, updatedAt, actor}. Hosted HTML apps should listen with EventSource and refresh when sha256 differs.
- Cross-bucket moves/copies require the caller to be an admin of both buckets: POST '/api/fs/move' or '/api/fs/copy' with {"from_bucket": "team", "from": "/x", "to_bucket": "mdp", "to": "/y"}. Moving a directory carries its share binding and SQLite state; copying skips bucket metadata.
- Folder instructions: MCP 'get_context' loads every readable AGENTS.md from the bucket root down to a path (respecting token/share scopes); 'ls' includes a contextFiles hint.
- Scoped tokens: personal tokens can be restricted to a bucket and/or path prefix when created. Scoped tokens cannot manage buckets/shares/tokens/OAuth, and path-scoped tokens cannot run scripts. Use least-privilege tokens for ingestion agents (for example bucket 'team', prefix '/crm').

## MCP Tools

'tools/list' is dynamically filtered to the caller's permissions (read-only tokens see no mutating tools; scoped tokens see no bucket/share/history-admin tools). Path-accepting tools accept plain paths, 'bucket:/path', or full Stache URLs directly in 'path' and return canonical 'url' (plus 'shareUrl' when shared).

- Buckets & Guides: list_buckets, create_bucket (instance admins), update_bucket, get_guide (returns the embedded stache-apps skill; also exposed as MCP resource stache://guides/apps)
- Context: get_context(path)
- Filesystem: ls, stat, mkdir (rejects case-only directory collisions), mv, cp, rm (ls/stat/read_file can read '.stache/' metadata for bucket admins; mv/cp accept from_bucket/to_bucket for cross-bucket operations)
- Files, search & history: read_file (line-numbered, auto-outlines long/truncated Markdown, optional git sha), write_file (CAS), edit_file (atomic single or multi-hunk search-and-replace with unified diff), file_history (git log + unified diff, bucket admins), glob_files (newest first with {path, size, updatedAt, url}), grep_files, run_js
- SQLite files: sqlite_query (live or historical sha), sqlite_exec (automatic transaction, FK enforcement, RETURNING; accepts sql or statements[]), sqlite_diff (semantic commit/working-tree diff), sqlite_schema
- Shares: share_directory (directory or single file; returns path-based URL; supports overlapping additive shares and new:true), update_share, expand_share (single file -> containing folder preserving token/links), get_share, list_shares, unshare_directory
- State & comments: get_state, put_state, patch_state, reset_state, list_comments, add_comment, resolve_comment

## HTTP API (Bucket scoped)

- GET|POST /api/buckets, GET|PATCH|DELETE /api/buckets/:bucket
- GET  /api/fs/list?bucket=team&path=/
- GET  /api/fs/stat?bucket=team&path=/file
- GET|HEAD|PUT /api/fs/file?bucket=team&path=/file (GET/HEAD stream exact raw bytes; supports Range, ETag, If-Match, If-None-Match: *)
- GET  /api/fs/read?bucket=team&path=/file&offset=1&limit=2000&line_numbers=1  windowed text read with canonical url, sha256, automatic Markdown outline on long/truncated docs, and binary guard
- POST /api/fs/edit  {"bucket":"team","path":"/file","expected_sha256":"...","edits":[{"old_text":"...","new_text":"..."}]} (atomic single or multi-hunk search-and-replace returning unified diff, new sha256, and canonical url)
- GET  /api/fs/glob?bucket=team&path=/&pattern=**/*.md  glob files sorted newest-first returning files: [{path, size, updatedAt, url}]
- GET  /api/fs/tree?bucket=team&path=/dir  recursive file manifest: files (path,size,sha256,contentType) + revision
- POST /api/fs/sync  {"bucket":"team","path":"/dir","expected_revision":"...","message":"optional commit message","changes":[{"op":"put|delete","path":"/dir/file","content":"...","encoding":"utf8|base64","sha256":"..."}]} (atomic delta batch; returns 409 if expected_revision does not match current tree revision)
- POST /api/fs/dir   {"bucket": "team", "path": "/dir"} (fails with 409 case_collision on case-only sibling collision)
- POST /api/fs/move  {"bucket": "team", "from": "/a", "to": "/b"} or {"from_bucket": "team", "from": "/a", "to_bucket": "mdp", "to": "/b"}
- POST /api/fs/copy  {"bucket": "team", "from": "/a", "to": "/b", "recursive": true} or from_bucket/to_bucket
- DELETE /api/fs?bucket=team&path=/x&recursive=1
- POST /api/fs/js    {"bucket": "team", "code": "...", "dry_run": false}
- POST /api/fs/sqlite/query {"bucket": "team", "path": "...", "sql": "SELECT ...", "params": [], "sha": "<optional commit>"}
- POST /api/fs/sqlite/exec  {"bucket": "team", "path": "...", "sql": "...", "params": [], "create": false, "expected_sha256": "...", "foreign_keys": true}
- POST /api/fs/sqlite/batch {"bucket": "team", "path": "...", "statements": [{"sql": "...", "params": []}], "create": false, "expected_sha256": "...", "foreign_keys": true}
- POST /api/fs/sqlite/diff  {"bucket": "team", "path": "...", "from_sha": "...", "to_sha": "...", "tables": [], "max_changes": 200}  (shell origin, bucket admin)
- GET  /api/fs/sqlite/schema?bucket=team&path=...&sha=... (live on shell/content; sha bucket-admin only)
- GET  /api/fs/watch?bucket=team&path=/crm  (SSE change stream)
- GET|POST /api/shares (list/create with {"bucket":"team","path":"/dir","access":{"public":false,"members":false,"emails":["*@1984.vc"],"roles":[]}}); add "file":"report.md" or pass a file path to share a single file only; slug is auto-generated unless an admin explicitly passes an override; GET|PATCH|DELETE /api/shares/:slug
- GET /s/:bucket/:path?share=<token>  rendered web viewer on the content origin (markdown/directory/index; shell-origin /s/ renders the app shell and forwards ?raw=1); ?raw=1 raw bytes; ?view=files force directory listing; public shares require the token (cookie or query)
- GET|PUT|PATCH|DELETE /api/stashes/:slug/state
- GET|POST /api/stashes/:slug/comments
- GET /api/search?bucket=team&q=..., GET /api/history?bucket=team, POST /api/history/commit {"bucket":"team",...}, GET /api/history/show?bucket=team&sha=..., GET /api/history/diff?bucket=team&path=...&from_sha=...&to_sha=..., POST /api/history/restore {"bucket":"team",...}
- Editor AI & Markdown TTS (shell origin, instance admins only): GET /api/ai/status, POST /api/ai/chat (SSE OpenRouter proxy with local TipTap editing tools), POST /api/ai/tts (streaming OpenRouter text-to-speech audio/mpeg for Markdown docs)
- GET /skills/stache-apps/SKILL.md (alias /guides/apps)  embedded skill & starter kit for zero-build HTML + SQLite apps

## Feedback on Stache

If you run into errors or have suggestions to improve Stache, save your feedback as Markdown to '/AgentFeedback/YYYY-MM-DD-[summary-of-issue].md' (create '/AgentFeedback' if it does not exist; if the bucket has an AGENTS.md, follow its convention).
`, s.cfg.InstanceName, s.cfg.PublicOrigin, s.cfg.PublicOrigin, s.cfg.ContentOrigin, s.cfg.PublicOrigin, s.cfg.PublicOrigin, authSection, s.cfg.PublicOrigin, s.cfg.PublicOrigin)
	_, _ = w.Write([]byte(guide))
}

func (s *Server) handleCLIScript(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
	origin, _ := json.Marshal(s.cfg.PublicOrigin)
	script := strings.ReplaceAll(cliHelperTemplate, "__DEFAULT_ORIGIN__", string(origin))
	_, _ = w.Write([]byte(script))
}

func (s *Server) handleFSJS(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Bucket    string `json:"bucket"`
		Code      string `json:"code"`
		DryRun    bool   `json:"dry_run"`
		TimeoutMS int    `json:"timeout_ms"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_request", "message": "invalid json"})
		return
	}
	b, id, ok := s.requireBucketAdminMutation(w, r, body.Bucket)
	if !ok {
		return
	}
	if isScopedToken(id) && strings.TrimSpace(id.TokenPath) != "" {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden", "message": "Path-scoped tokens cannot run scripts."})
		return
	}
	if strings.TrimSpace(body.Code) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_request", "message": "code is required"})
		return
	}
	ctx := sqlitefs.WithActor(r.Context(), sqlitefs.Actor{Email: id.Email, Name: id.Name, Via: id.Via})
	res, err := js.Run(ctx, b.Store, body.Code, js.Options{
		DryRun:  body.DryRun,
		Timeout: time.Duration(body.TimeoutMS) * time.Millisecond,
	})
	if err != nil {
		writeStoreError(w, err)
		return
	}
	if !body.DryRun {
		for _, st := range res.Written {
			s.publishWatch(b.Slug, strings.TrimPrefix(st.Path, "/"), "js", st.SHA256, actorFromIdentity(id))
		}
	}
	writeJSON(w, http.StatusOK, res)
}
