# HTTP API

All routes are served by the Go `stache` binary. When `CONTENT_ORIGIN` and `STACHE_CONTENT_LISTEN` are configured, the shell origin and content origin expose different route sets (noted below). Otherwise both run on one listener.

All JSON errors have the shape `{"error":"code","message":"optional detail"}` unless noted. Request bodies are limited per route (8 MiB default; 50 MiB for file uploads; 100 MiB for `/api/fs/sync` batches; 16 MiB for JavaScript scripts; 64 MiB for MCP).

## Authentication

Credential families:

| Credential | Transport | Notes |
| --- | --- | --- |
| Session cookie | `stache_session` cookie | Browser sign-in; `HttpOnly`, `SameSite=Lax`, `Secure` on https, 30-day opaque session hashed at rest. Mutations need `X-Stache-CSRF: 1` and matching `Origin`. |
| Personal token | `Authorization: Bearer stache_…` | Created at `/settings/tokens`, `POST /api/tokens`, or device flow. Stored hashed. Scope defaults to `full`. May optionally be restricted to one bucket and/or path prefix. |
| OAuth access token | `Authorization: Bearer stache_at_…` | 1-hour token issued by the OAuth 2.1 token endpoint for MCP clients. |
| Static admin token | `Authorization: Bearer <STACHE_ADMIN_TOKEN>` | Local testing only; grants instance + bucket admin. Logs a warning at startup. |
| Content view grant | `stache_view` cookie | 1-hour signed cookie issued by the content origin `/_open` handshake; scoped to one bucket + path prefix. |

**Scopes:** `full` can mutate. Any of `read`, `readonly`, `read-only`, `read_only` is treated as read-only: it blocks mutations across HTTP, MCP tools, collab WebSockets, token creation/revocation, device approval, and OAuth consent.

**Scoped tokens:** `POST /api/tokens` and `stache token create` accept optional `bucket` and `path_prefix` (e.g. `team` + `/crm`). A token with a bucket is confined to that bucket; a path prefix confines reads/writes/searches/viewer access to that folder and its descendants (`.stache`/`.git` prefixes are rejected). Scoped tokens cannot create/update buckets, manage shares, inspect history/diff, create/revoke tokens, approve devices, authorize OAuth apps, or manage other bucket-level settings. Path-prefixed tokens cannot run `run_js`; bucket-wide tokens may run scripts in their bucket.

**CSRF:** cookie-authenticated and view-authenticated mutations require `X-Stache-CSRF: 1`; if an `Origin` header is present it must match the expected origin (shell origin on shell routes, content origin on content-origin view requests). Bearer requests do not need CSRF headers.

### Device flow

Device login requires a human approval click. Agents should immediately show the user `verification_uri` (already containing `?code=`) and `user_code`, then poll while the user signs in if needed and clicks Approve. `400 authorization_pending` means keep waiting; `expired_token` / `invalid_grant` means start a new flow.

```bash
# 1. Start
curl -s -X POST https://stache.example.com/api/device/start \
  -H 'Content-Type: application/json' \
  -d '{"name":"laptop"}'
# → {"device_code":"...","user_code":"ABCD-EFGH","verification_uri":"https://stache.example.com/activate?code=ABCD-EFGH","expires_in":600,"interval":3}

# 2. Signed-in human approves (cookie + CSRF)
curl -s -X POST https://stache.example.com/api/device/approve \
  -H 'Cookie: stache_session=...' -H 'X-Stache-CSRF: 1' -H 'Origin: https://stache.example.com' \
  -H 'Content-Type: application/json' \
  -d '{"user_code":"ABCD-EFGH"}'

# 3. Poll until approved
curl -s -X POST https://stache.example.com/api/device/poll \
  -H 'Content-Type: application/json' -d '{"device_code":"..."}'
# 400 {"error":"authorization_pending"} → 200 {"access_token":"stache_…","token_type":"Bearer"}
```

Codes expire after 10 minutes and are consumed once. Device-issued tokens are `full` scope with a 90-day TTL.

**401 recovery:** `401 unauthorized` API responses identify this server by name and origin and include a `message` stating that authentication requires human approval, the device-login and MCP OAuth recovery paths, and a `WWW-Authenticate: Bearer resource_metadata="<origin>/.well-known/oauth-protected-resource"` header. `/llms.txt` starts with the same server identity (`This Stache server is <name> (<origin>)`) and documents the same flow, including the immediate handoff of `verification_uri` + `user_code` to the user, polling/expiry behavior, a worked upload example, and the `/cli` alternative. The shell HTML links `/llms.txt` via `<link rel="alternate">` and a `<noscript>` note. `GET /cli` automates login with `stache login [origin]` (tokens are stored per origin and never sent to a different Stache server; an unkeyed legacy `~/.config/stache/token` is never used automatically and must be imported explicitly for a site with `stache profile import <name> <origin>`).

## Route table

### Shell origin (and shared routes)

| Method | Path | Auth | Purpose |
| --- | --- | --- | --- |
| `GET` | `/health` | none | `{"ok":true}` (also on content origin) |
| `GET` | `/llms.txt`, `/AGENTS.md` | none | Live agent guide |
| `GET` | `/skills/stache-apps/SKILL.md`, `/guides/apps` | none | Embedded zero-build HTML+SQLite app skill |
| `GET` | `/cli` | none | Zero-dependency Node CLI helper |
| `GET` | `/robots.txt`, `/favicon.svg`, `/favicon.ico` | none | Static assets (also on content origin) |
| `GET` | `/auth/login?next=/` | none | Start sign-in (Google or broker) |
| `GET` | `/auth/callback` | none | OAuth callback |
| `POST` | `/auth/logout` | cookie + CSRF | Clear session |
| `GET`, `POST` | `/dev/login` | none | Dev login when `DEV_MODE=1` (`?email=&next=`) |
| `GET` | `/activate`, `/settings/tokens` | none | Workspace HTML UI routes |
| `GET` | `/api/auth/me` | optional | `{"authenticated":bool,"user":principal\|null}` |
| `GET` | `/api/tokens` | cookie/bearer | List caller's personal tokens |
| `POST` | `/api/tokens` | cookie/bearer (+ CSRF for cookie) | Create token: `{name, scope?, daysValid?, bucket?, path_prefix?}` |
| `DELETE` | `/api/tokens/{id}` | cookie/bearer (+ CSRF for cookie) | Revoke caller's token |
| `POST` | `/api/device/start`, `/api/device/poll` | none | Device flow start/poll |
| `POST` | `/api/device/approve` | cookie + CSRF | Approve device code |
| `GET` | `/.well-known/oauth-protected-resource` | none | RFC 9728 metadata for `/mcp` |
| `GET` | `/.well-known/oauth-authorization-server` | none | RFC 8414 OAuth 2.1 AS metadata |
| `POST` | `/oauth/register` | none | RFC 7591 dynamic client registration |
| `GET` | `/oauth/authorize` | session | Consent page (signed CSRF token, clickjacking headers) |
| `POST` | `/oauth/authorize` | session + consent token + Origin | Issue authorization code |
| `POST` | `/oauth/token` | client (PKCE) | Exchange code or rotate refresh token |
| `POST` | `/oauth/revoke` | client | Revoke OAuth token |
| `POST` | `/mcp` | Bearer only | Streamable HTTP MCP server |
| `GET` | `/api/buckets` | signed-in | List buckets caller administers (all for static admin token) |
| `POST` | `/api/buckets` | instance admin | Create bucket |
| `GET`, `PATCH` | `/api/buckets/{bucket}` | bucket manager | Read/update bucket metadata/admins |
| `GET` | `/api/access?bucket=&path=` | path read | `{bucket,title,path,isAdmin,canRead,canWrite,share}` |
| `GET` | `/api/fs/list` | path read | List directory entries |
| `GET` | `/api/fs/stat` | path read | File/directory metadata incl. sha256 |
| `GET`, `HEAD` | `/api/fs/file` | path read | Stream exact raw file bytes for download (Range, ETag, conditional requests) |
| `PUT` | `/api/fs/file` | path write + CSRF | Write file (max 50 MiB, CAS headers) |
| `GET` | `/api/fs/read` | path read | Windowed text read (`offset`, `limit`, `line_numbers=1`, auto Markdown outline on long/truncated docs, canonical `url`, binary guard) |
| `POST` | `/api/fs/edit` | path write + CSRF | Atomic single or multi-hunk search-and-replace returning unified diff, new `sha256`, and canonical `url` |
| `GET` | `/api/fs/glob` | path read | Glob files sorted newest-first returning `files: [{path, size, updatedAt, url}]` (`pattern`, `path`, `limit`) |
| `POST` | `/api/fs/dir` | path write + CSRF | Create directory (fails `409 case_collision` on case-only sibling collision) |
| `POST` | `/api/fs/move`, `/api/fs/copy` | path write/read + CSRF | Move/copy within or across buckets |
| `DELETE` | `/api/fs?bucket=&path=&recursive=` | path write + CSRF | Delete file/subtree |
| `GET` | `/api/fs/tree?bucket=&path=` | path read | Recursive file manifest (`files` + `sha256` + `revision`) |
| `POST` | `/api/fs/sync` | path write + CSRF | Atomic `put`/`delete` delta batch guarded by `expected_revision` |
| `POST` | `/api/fs/js` | bucket admin + CSRF | Run transactional JavaScript script |
| `POST` | `/api/fs/sqlite/query` | path read (or bucket admin for `sha`) | Read-only SQL query (live or historical commit) |
| `POST` | `/api/fs/sqlite/exec` | path write + CSRF | Transactional SQL writes (FK on, RETURNING) |
| `POST` | `/api/fs/sqlite/batch` | path write + CSRF | Atomic parameterized statement batch |
| `POST` | `/api/fs/sqlite/diff` | bucket admin | Semantic SQLite schema/row diff (shell only) |
| `GET` | `/api/fs/sqlite/schema` | path read (or bucket admin for `sha`) | Structured SQLite schema metadata |
| `GET` | `/api/fs/watch` | path read | Server-Sent Events change stream |
| `GET` | `/api/shares?bucket=` | bucket admin | List shares in bucket |
| `POST` | `/api/shares` | bucket admin + CSRF | Create or update share on bucket path |
| `GET`, `PATCH`, `DELETE` | `/api/shares/{slug}` | bucket admin (+ CSRF for mutations) | Read/update/unshare |
| `GET` | `/s/{bucket}/{path}?share={token}` | path read + share token | Viewer (shell frames content when split); public shares require the token query or cookie |
| `GET` | `/api/open?next=/s/...` | path read | Shell→content open handshake |
| `GET`, `PUT`, `PATCH`, `DELETE` | `/api/stashes/{slug}/state` | read / state write (+ CSRF) | Per-share JSON state |
| `GET`, `POST` | `/api/stashes/{slug}/comments` | read / read + CSRF | List/add comments |
| `PATCH` | `/api/stashes/{slug}/comments/{id}` | read + CSRF | Resolve/unresolve comment |
| `GET` | `/api/stashes/{slug}/collab?path=` | write access | WebSocket for TipTap/Yjs collab |
| `GET` | `/api/stashes/{slug}/open?next=` | read | Legacy slug-based view-grant minting |
| `GET` | `/api/search?bucket=&q=&path=&include=&limit=&case=&regex=` | path read | Content search |
| `GET` | `/api/history?bucket=&limit=&path=` | bucket admin | Git log |
| `POST` | `/api/history/commit` | bucket admin + CSRF | Create snapshot commit |
| `GET` | `/api/history/show?bucket=&sha=&path=` | bucket admin | Show file at commit |
| `GET` | `/api/history/diff?bucket=&path=&from_sha=&to_sha=` | bucket admin | Unified text diff between commits or working file |
| `POST` | `/api/history/restore` | bucket admin + CSRF | Restore file from commit |
| `GET` | `/api/git/info` | bucket admin or share read | Enclosing Git folder status, branches, clone URL |
| `POST` | `/api/git/init` | bucket admin or share write + CSRF | Initialize a subfolder as a standalone Git repo |
| `GET` | `/api/git/list` | bucket admin or share read | List directory entries on a Git branch (`ref`) |
| `GET` | `/api/git/file` | bucket admin or share read | Read raw file bytes on a Git branch (`ref`) |
| `GET`/`POST` | `/git/{bucket}[/{path}].git/*` | HTTP Basic (token as password) or Bearer | Git Smart HTTP clone/fetch/push |
| `GET` | `/share/{code}[/{path}]` | Public capability code | Public share viewer rooted at the shared folder/file (no `?share=` param) |
| `GET`/`POST` | `/share/{code}[/{path}].git/*` | Public capability code (read-only) | Anonymous read-only Git Smart HTTP clone/fetch for shared Git folders |
| `GET` | `/api/ai/status` | instance admin | AI/TTS enablement (`enabled`, `model`, `tts`, `ttsModel`, `ttsVoice`) |
| `POST` | `/api/ai/chat` | instance admin + CSRF | SSE OpenRouter proxy with local editor tools |
| `POST` | `/api/ai/tts` | instance admin + CSRF | Streaming OpenRouter TTS (`{input}` → `audio/mpeg`), shell origin only |
| `GET` | `/{$}`, `/{bucket}/...` | optional | Workspace HTML UI for clean bucket URLs |

### Content origin

Only these routes are registered on the content origin when split:

- `GET /health`, `/robots.txt`, `/favicon.svg`, `/favicon.ico`
- `GET /s/{bucket}/{path}?share={token}` viewer (public shares require token query or share cookie), `GET /_assets/location.js`
- `GET /_open` (view-grant handshake; sets `stache_view` cookie)
- `GET /api/access`, `/api/fs/list`, `/api/fs/stat`, `/api/fs/file` (+ `HEAD`)
- `PUT /api/fs/file`, `POST /api/fs/dir`, `/api/fs/move`, `/api/fs/copy`, `DELETE /api/fs`
- `GET /api/fs/tree`, `POST /api/fs/sync`
- `POST /api/fs/sqlite/query`, `/api/fs/sqlite/exec`, `/api/fs/sqlite/batch`
- `GET /api/fs/sqlite/schema`, `/api/fs/watch` (SSE)
- `GET /api/search`

Shell-only endpoints (buckets, shares, tokens, state/comments/collab, history, JavaScript scripts, MCP, auth/OAuth) return `404` on the content origin. Requests to an unknown host on the dispatcher return `421`.

## Buckets

```http
GET /api/buckets
→ {"buckets":[{"slug":"team","title":"Team","description":"","admins":{"emails":["*@1984.vc"],"roles":[]},"createdAt":"...","updatedAt":"...","isAdmin":true}],"canCreate":true}
```

`POST /api/buckets` (instance admin) body:

```json
{
  "slug": "team",
  "title": "Team",
  "description": "Shared workspace",
  "admins": { "emails": ["*@1984.vc"], "roles": [] }
}
```

`GET /api/buckets/{bucket}` returns `{"bucket": {...}}`. `PATCH /api/buckets/{bucket}` accepts partial `{title, description, admins}` and requires bucket manager rights (bucket admin or instance admin). Creating requires at least one admin email or role.

## Filesystem API

All operations are bucket-scoped. See [`docs/filesystem.md`](filesystem.md) for path rules and examples.

```http
GET /api/fs/list?bucket=team&path=/crm
→ {"bucket":"team","path":"/crm","parent":"/","share":{...}|null,"entries":[{"name":"vc.sqlite","path":"/crm/vc.sqlite","type":"file","size":123,"contentType":"application/vnd.sqlite3","updatedAt":"..."}]}
```

```http
GET /api/fs/stat?bucket=team&path=/crm/vc.sqlite
→ {"bucket":"team","name":"vc.sqlite","path":"/crm/vc.sqlite","type":"file","size":123,"contentType":"...","sha256":"...","updatedAt":"...","share":"","shareInfo":null}
```

Write file:

```http
PUT /api/fs/file?bucket=team&path=/crm/notes.md
Content-Type: text/markdown; charset=utf-8
If-Match: "<expected sha256>"         # optional CAS; "" asserts non-existence
If-None-Match: *                       # optional create-only
```

Response: `{"bucket":"team","file":{"path":"crm/notes.md","size":12,"sha256":"...","contentType":"..."}}` with `ETag: "<sha256>"`. Conflict returns `409` with `{"error":"conflict","message":"...","path":"/crm/notes.md","expected":"...","actual":"..."}`.

Directory/move/copy/delete:

```http
POST /api/fs/dir
{"bucket":"team","path":"/docs/sub"}

POST /api/fs/move
{"bucket":"team","from":"/docs/a.md","to":"/docs/b.md"}
// or cross-bucket (admin on both):
{"from_bucket":"team","from":"/docs/a.md","to_bucket":"mdp","to":"/archive/a.md"}

POST /api/fs/copy
{"bucket":"team","from":"/docs","to":"/docs-copy","recursive":true}

DELETE /api/fs?bucket=team&path=/docs/b.md&recursive=1
```

`DELETE` on a non-empty directory without `recursive=1` returns `409 not_empty`. Non-admin share writers cannot delete or move the shared root.

Directory sync manifest and delta push:

```http
GET /api/fs/tree?bucket=team&path=/crm
→ {"bucket":"team","path":"/crm","revision":"<sha256 over sorted files>","files":[
  {"path":"/crm/index.html","size":1234,"sha256":"...","contentType":"text/html; charset=utf-8","updatedAt":"..."},
  {"path":"/crm/notes/todo.md","size":12,"sha256":"...","contentType":"text/markdown; charset=utf-8","updatedAt":"..."}
]}
```

```http
POST /api/fs/sync
{
  "bucket": "team",
  "path": "/crm",
  "expected_revision": "<revision from clone/pull>",
  "message": "update CRM notes",
  "changes": [
    {"op":"put","path":"/crm/notes/todo.md","content":"# Todo\n","encoding":"utf8","sha256":"<new sha>"},
    {"op":"put","path":"/crm/data.bin","encoding":"base64","content":"AAEC/w=="},
    {"op":"delete","path":"/crm/notes/old.md"}
  ]
}
→ {"bucket":"team","path":"/crm","revision":"<new revision>","files":[...],
   "applied":{"written":2,"deleted":1},"committed":true,"commit":"<bucket git sha>"}
```

- Sync roots must be directories, either bucket-admin paths or a directory share the caller can read/write. Every change path must stay inside `path`; `.stache`/`.git`/`.env` paths and deleting the root itself are rejected.
- `put` content defaults to UTF-8 text; use `"encoding":"base64"` for binary. Optional `sha256` verifies uploaded bytes. Parent directories are created automatically on `put` and pruned when emptied by `delete`.
- `expected_revision` is checked under the bucket store lock before any mutation: if upstream changed, `POST /api/fs/sync` returns `409` (`conflict`) with `{path, expected, actual}` and applies nothing.
- On success the response includes the full new manifest/revision. For unscoped bucket admins with git history enabled, sync also creates a bucket git commit using `message` (or `sync: update /path`). Watch events are emitted for every written/deleted file.
- The `/cli` helper wraps this API as `clone`, `pull`, `push`, and `status`; it stores sync metadata in `<clone>/.stache/sync.json`, rejects `push` if upstream changed, and saves same-file pull conflicts as `<file>.remote` (which blocks `push` until merged and deleted).

JavaScript:

```http
POST /api/fs/js
{"bucket":"team","code":"fs.write('/notes/todo.md','# Todo'); return 1;","dry_run":false,"timeout_ms":5000}
→ {"output":"","result":1,"written":[...],"committed":true,"dryRun":false}
```

Scripts run as a strict function body with synchronous globals `fs` (`read`, `write`, `delete`, `mkdir`, `exists`, `list`, `stat`), `sqlite` (`query`, `exec`, `batch`, `tables`), `csv` (`parse`, `stringify`), `print`, and `console` (`log`/`info`/`warn`/`error`/`debug`), plus native `JSON` and other standard JS built-ins. `sqlite.query(...)` returns `{columns, rows, rowCount, truncated}`, `sqlite.exec(...)` returns `{rowsAffected, lastInsertRowid, sha256, size}` (plus `columns/rows/rowCount/truncated` when `RETURNING` yields rows), `sqlite.batch(...)` returns `{sha256, size, statements:[...]}`, and `sqlite.tables(...)` returns an array of names. Return a JSON-serializable value with `return`; host functions throw a JS `Error` on failure. There are no Node APIs, modules, timers, network, or arbitrary host filesystem APIs.

`dry_run: true` executes and returns outputs/result without committing. Timeouts are capped at 15000 ms; output at 256 KiB. Filesystem and SQLite changes share one optimistic transaction and roll back together on script error, timeout, or commit conflict.

## SQLite API

```http
POST /api/fs/sqlite/query
{"bucket":"team","path":"/crm/vc.sqlite","sql":"SELECT name FROM partners WHERE active = ?","params":["1"],"max_rows":500}
→ {"path":"/crm/vc.sqlite","sha256":"...","columns":["name"],"rows":[["Ada"]],"rowCount":1,"truncated":false}
```

Add `"sha": "<7-40 hex commit>"` to query a historical snapshot. That path requires bucket admin, rejects view grants and scoped tokens, and needs git history enabled.

```http
POST /api/fs/sqlite/exec
{"bucket":"team","path":"/crm/vc.sqlite","sql":"INSERT INTO partners (name) VALUES (?) RETURNING id, name","params":["Grace"],"create":false,"expected_sha256":"...","foreign_keys":true}
→ {"path":"/crm/vc.sqlite","sha256":"...","size":123456,"rowsAffected":0,"lastInsertRowid":0,"columns":["id","name"],"rows":[[7,"Grace"]],"rowCount":1}
```

```http
POST /api/fs/sqlite/batch
{"bucket":"team","path":"/crm/vc.sqlite","statements":[
  {"sql":"UPDATE partners SET name=? WHERE id=? AND version=? RETURNING *","params":["Ada",1,2]},
  {"sql":"INSERT INTO audit_log(msg) VALUES (?)","params":["rename"]}
],"expected_sha256":"...","create":false,"foreign_keys":true}
→ {"path":"/crm/vc.sqlite","sha256":"...","size":123456,"statements":[{"columns":[...],"rows":[...],"rowCount":1,"rowsAffected":0,"lastInsertRowid":0},{"rowsAffected":1,"lastInsertRowid":9}]}
```

- Read-only queries: 10s timeout, default 500 rows, max 5000, max SQL 64 KiB.
- Execs and batches wrap statements in an automatic `BEGIN IMMEDIATE` transaction (15s timeout); do not include `BEGIN`/`COMMIT`/`ROLLBACK`. `create: true` creates the DB (and parent dirs). `expected_sha256` enforces CAS; `""` means the file must not exist. Batch accepts up to 200 statements.
- Foreign keys are enforced by default (`foreign_keys: true`); pass `false` only when a migration must rebuild referenced tables.
- Statements that return rows (`SELECT`, `PRAGMA`, `VALUES`, `EXPLAIN`, or `RETURNING`) include `columns`, `rows`, `rowCount`, and `truncated` (return rows are capped at 5000).
- Every connection exposes read-only functions `stache_actor()` (caller email or empty) and `stache_actor_via()` (`cookie`, `bearer`, `view`, `dev`, `admin-token`) for audit triggers. Functions are registered per database handle, so concurrent requests never share identity.
- The SQLite authorizer blocks `ATTACH`/`DETACH`, `load_extension`, `VACUUM INTO`, unsafe pragmas, and transaction/savepoint statements inside user SQL. Read-only inspection connections also use `trusted_schema=OFF`; write connections allow trusted schema so triggers can call `stache_actor()`.
- SQLite writes hold a shared bucket snapshot lock; git commits take the exclusive lock so auto-commits never capture a mid-transaction database. Journal/WAL/SHM files are gitignored.

```http
POST /api/fs/sqlite/diff
{"bucket":"team","path":"/crm/vc.sqlite","to_sha":"<sha>","from_sha":"<optional sha>","tables":[],"max_changes":200,"include_schema":true}
→ {"path":"/crm/vc.sqlite","fromSha":"...","toSha":"...","beforeSha256":"...","afterSha256":"...","schemaChanged":false,"tables":[{"name":"companies","insertedCount":1,"updatedCount":1,"deletedCount":0,"changes":[{"type":"updated","pk":{"id":1},"changes":{"stage":{"from":"lead","to":"partner"}}},{"type":"inserted","pk":{"id":2},"row":{"id":2,"name":"Beta","stage":"lead"}}],"truncated":false}],"totalChanges":2,"truncated":false}
```

- Shell origin only, bucket admin (view grants and scoped tokens denied). Compares SQLite schemas and rows semantically: schema objects added/removed/modified, per-table added/removed columns, inserted/deleted rows, and updated rows with only changed columns. Supports single/composite PKs, `WITHOUT ROWID`, and rowid fallback.
- `to_sha` omitted compares the latest commit touching the path against the working file. `to_sha` present with `from_sha` omitted compares that commit against its first parent. `from_sha` without `to_sha` compares that commit against the working file.
- `max_changes` defaults to 200 and caps stored row changes at 2000; per-table and total counts still reflect the full diff (`truncated: true` when changes were omitted).

```http
GET /api/fs/sqlite/schema?bucket=team&path=/crm/vc.sqlite
→ {"path":"/crm/vc.sqlite","sha256":"...","userVersion":3,"tables":[{"name":"companies","sql":"CREATE TABLE ...","withoutRowId":false,"columns":[{"cid":0,"name":"id","type":"INTEGER","notNull":false,"default":null,"pk":1}],"primaryKey":["id"],"foreignKeys":[],"indexes":[...],"rowCount":12}],"views":[],"triggers":[]}
```

Available on shell and content origins for live reads; `&sha=<commit>` is bucket-admin only. Returns `PRAGMA user_version`, columns, PK, foreign keys, indexes, row counts, views, and triggers.

```http
GET /api/fs/watch?bucket=team&path=/crm
Content-Type: text/event-stream

id: 12
event: change
data: {"id":12,"bucket":"team","path":"/crm/vc.sqlite","kind":"sqlite_exec","sha256":"...","updatedAt":"...","actor":"you@example.com"}
```

- SSE stream on shell and content origins; requires path read access and respects share/view/token path scopes. Events are emitted for HTTP/MCP file writes, mkdir, moves/copies/deletes, `sqlite/exec`, `sqlite/batch`, `run_js` commits, and history restore. Slow subscribers drop the oldest buffered events; keepalive comments are sent every 25s. Anonymous viewers do not receive the `actor` field.

## Shares API

`GET /api/shares?bucket=team` requires bucket admin and returns `{"bucket":"team","shares":[shareSummary...]}`. `GET /api/shares` without a bucket returns all shares across buckets the caller administers (`bucket`, `bucketTitle`, etc. included in each summary).

`POST /api/shares` creates a share if absent or updates the existing share on that path (status `201` created, `200` updated). Pass `"new": true` to create an additional share on a path that already has one:

```json
{
  "bucket": "team",
  "path": "/crm",
  "slug": "team-crm",
  "file": "",
  "title": "CRM",
  "description": "",
  "kind": "auto",
  "entry": "",
  "entryMode": "auto",
  "tags": [],
  "access": {
    "public": false,
    "members": false,
    "emails": ["*@1984.vc"],
    "roles": [],
    "write": false
  },
  "public": false,
  "state": {
    "enabled": true,
    "maxBytes": 262144,
    "write": { "public": false, "members": false, "emails": ["admin@1984.vc"], "roles": [] }
  },
  "csp": { "mode": "artifact", "scriptHashes": [], "connect": [], "images": [] }
}
```

- `slug` is optional and auto-generated as `<bucket>-<path>-<12-char base36 suffix>`; callers/agents should omit it unless explicitly asked to set an override. Slugs are globally unique across buckets. Admins can rename one later with `PATCH /api/shares/{slug}` (`{"slug":"..."}`) or MCP `update_share` (`new_slug`).
- Public shares include an auto-generated 12-char base36 `token` in the share summary and append `?share=<token>` to `share.url`. Public viewer and path API access requires that token (via query or the share cookie set by visiting the tokenized link); clean `/s/<bucket>/<path>` previews work for bucket admins.
- `file` is optional: pass a file path relative to `path` (or pass the file itself as `path`) to share a single file. Only that file is readable; siblings and directory listings stay private. The response `path` is the file path and `url` has no trailing slash (e.g. `/s/team/crm/report.md`).
- `kind`: `auto`, `app`, `markdown`, `static`, `file`, or `collection`.
- `entryMode`: `auto` or `pinned` (with `entry`); `entry` is stored without a leading slash.
- `public: bool` is shorthand for `access.public`. `access.write` controls read & write sharing.
- Shares are additive grants and may overlap/nest (multiple file shares in one folder, parent/child shares, public child inside a restricted folder). Access is the union of all covering shares; no share subtracts access granted by another. Sharing requires an existing file or directory (`404` otherwise); target (`path`/`file`) cannot be changed after creation, except that `POST /api/shares/{slug}/expand` converts a single-file share into a folder share on its containing directory while preserving slug, token, and existing links.

Response shape (`shareSummary`): `{bucket, bucketTitle, slug, path, file, title, description, kind, entry, entryMode, tags, access, accessSummary, state, csp, url, createdAt, updatedAt}`. `url` is path-based, e.g. `/s/team/crm/` for a folder or `/s/team/crm/report.md` for a single-file share. Non-admin responses (e.g. `/api/access` for capped viewers) redact email globs/roles and simplify `accessSummary`.

`GET /api/shares/{slug}`, `PATCH /api/shares/{slug}` (partial `ShareInput`; path immutable, admins may override `slug`), `POST /api/shares/{slug}/expand` (single-file share -> containing folder, preserving token/links), `DELETE /api/shares/{slug}` (removes only that share's metadata; files and other shares remain; returns `{"unshared":true,"share":{...}}`). Share metadata uses `.stache/share.json` for the first share in a directory and `.stache/shares/<slug>.json` for additional shares.

### Link previews

Public share pages (Markdown documents, folder listings, index HTML apps, and split-origin shell `/s/...` routes) emit Open Graph and Twitter Card metadata (`og:title`, `og:description`, `og:image`, `og:url`, `twitter:card=summary_large_image`) for rich unfurls in WhatsApp, Slack, Telegram, Discord, and similar apps. Restricted shares and missing-token responses never emit preview metadata.

- **Markdown titles** use an explicit custom share title, then frontmatter `title:`, then the first Markdown heading (`h1`–`h3` in document order, falling back to any heading), then the filename.
- **Descriptions** use an explicit share description, then frontmatter `description:`/`excerpt:`, then the first paragraph, then a generic bucket description. Markdown frontmatter `image:` or the first Markdown image is used when it resolves to a public file under the share.
- **Preview images:** `GET /og/{bucket}?path=/dir/file.md&share=<token>&v=<hash>` returns a 1200×630 branded PNG card (cache-busted by `v`). Directory shares with `index.html`/`index.md` use the index document's metadata. The same authorization and public share token rules apply as viewer requests.

## State API

State is stored per share in `<share-dir>/.stache/state.db`; `slug` comes from the share. Default `state.enabled` is true; state max size defaults to 256 KiB (configurable via `state.maxBytes`).

```http
GET /api/stashes/team-crm/state
→ {"value":{...},"version":7,"updatedAt":"2026-12-15T00:00:00Z","updatedBy":"you@example.com"}
ETag: "7"

PUT /api/stashes/team-crm/state
If-Match: "7"
{"known":{"ada":true}}
→ 200 with updated document, or 412 {"error":"conflict"} on version mismatch

PATCH /api/stashes/team-crm/state
{"theme":"dark"}                 # RFC 7396 merge patch

DELETE /api/stashes/team-crm/state   # resets value to null
```

State write authorization: bucket admin, share writer, or `state.write` rule match. Cookie/view mutations need `X-Stache-CSRF: 1`; read-only tokens are blocked. `If-Match` is also accepted via `?ifMatch=7`; quotes/weak prefixes are tolerated. Disabled state returns `403 {"error":"state_disabled"}`.

## Comments API

Comments are stored in the same per-share state database.

```http
GET /api/stashes/team-crm/comments
→ {"comments":[{"id":"...","file":"vc.sqlite","anchor":"","body":"...","authorEmail":"you@example.com","authorName":"You","createdAt":"...","resolvedAt":null,"resolvedBy":null}]}

POST /api/stashes/team-crm/comments
{"body":"Check the ARR chart","file":"notes.md","anchor":"## Summary"}
→ 201 {"comment":{...}}

PATCH /api/stashes/team-crm/comments/{id}
{"resolved":true}
→ 200 {"comment":{...}}
```

Listing requires share read access; adding/resolving requires an authenticated reader and CSRF for cookie/view sessions. `body` is required.

## Collaboration (WebSocket)

```text
GET /api/stashes/{slug}/collab?path=<relative path inside share>
```

- Requires authentication and write access (`share.access.write` or bucket admin) and rejects non-matching `Origin`.
- Binary frames use Yjs sync (`0`) and awareness (`1`) message encodings; text frames are JSON control messages (`hello`, `seed`, `seeded`, `can_seed`, `snapshot`, `flush`, `saved`, `external_update`, `error`).
- First eligible client seeds the Yjs document from the Markdown file; markdown snapshots are debounced (~2s) and flushed to disk preserving YAML frontmatter. External file edits reset the room and broadcast `external_update`.

## Search API

```http
GET /api/search?bucket=team&q=roadmap&path=/crm&include=*.md&limit=50&case=1&regex=1
→ {"bucket":"team","query":"roadmap","matches":[{"path":"/crm/plan.md","line":12,"text":"Roadmap ..."}],"truncated":false}
```

- Requires read access to the base `path` (default `/`). Anonymous callers may search public shares only if the path is covered by a public share.
- Literal matching by default; `regex=1` enables RE2 regex; `case=1` enables case-sensitive matching.
- `limit` defaults to 50, max 200. Uses `rg` when installed, otherwise a Go fallback. Hidden paths (`.stache`, `.git`, `.env`, `.dev.vars`, `.npmrc`, `.gitignore`) are always excluded and include globs cannot bypass that.

## History API

Git history is per bucket; disabled if `STACHE_GIT_HISTORY=0` or `git` is unavailable.

```http
GET /api/history?bucket=team&limit=30&path=/crm
→ {"bucket":"team","enabled":true,"entries":[{"sha":"...","shortSha":"...","timestamp":"...","message":"auto: snapshot"}]}

POST /api/history/commit
{"bucket":"team","message":"checkpoint"}
→ {"bucket":"team","committed":true,"sha":"..."}

GET /api/history/show?bucket=team&sha=<sha>&path=/crm/vc.sqlite
→ file bytes (text/plain)

POST /api/history/restore
{"bucket":"team","sha":"<sha>","path":"/crm/README.md"}
→ {"bucket":"team","restored":true,"sha":"<new commit sha>"}
```

History endpoints require bucket admin (`POST` requires CSRF for cookie/view sessions). SHAs must be 7–40 lowercase hex chars. Restore commits current state first as `auto: pre-restore snapshot`.

## Git folders

Any subfolder (including the bucket root via `/git/{bucket}.git`) can be initialized as a standalone Git repository:

```http
POST /api/git/init
{"bucket":"team","path":"/project/code","defaultBranch":"main","initialCommit":true}
→ {"ok":true,"isRepo":true,"repoPath":"/project/code","cloneUrl":"https://stache.example.com/git/team/project/code.git",
   "headBranch":"main","headSha":"...","dirty":false,"branches":[...],"initialCommitCreated":true}
```

- `initialCommit` is optional: omitted commits pre-existing files when `HEAD` is unborn and leaves empty folders unborn (clones still succeed with an empty-repo warning); `true` always creates an initial commit (even an empty one); `false` never creates one. `initialCommitCreated` reports whether this call created a commit.
- Runtime files (`.stache/state.db*`, `.stache-tmp-*`, SQLite/DB journal, WAL, and SHM files) are ignored through repo-local `.git/info/exclude`, not a tracked `.gitignore`, so a pushed `.gitignore` cannot cause them to be tracked.
- **Authenticated transport:** `GET`/`POST /git/{bucket}[/{path}].git/*` uses Git Smart HTTP with HTTP Basic Auth (any username, personal token as password) or Bearer auth. Read-only and path-scoped tokens are enforced. Chunked or unknown-length POST bodies (large pushes/clones over HTTP/1.1 or HTTP/2) are spooled and replayed with a `Content-Length` (capped at 256 MiB).
- **Credential-safe clone:** use `node stache.mjs git clone team:/project/code ./code` (the `/cli` helper supplies the token via a one-shot `GIT_ASKPASS` and `-c credential.helper=`), or the equivalent `GIT_ASKPASS=... git -c credential.helper= clone https://stache.example.com/git/team/project/code.git`. Do not embed tokens in URLs.
- **Full flow:** init -> clone -> edit, commit -> `git push origin main`. Pushing to the default branch updates the on-disk working tree live so the viewer, search, and MCP see the files; pushing or cloning other branches is browse-only via `/api/git/info`, `/api/git/list?bucket=&path=&ref=`, and `/api/git/file?bucket=&path=&ref=`. Branch `updatedAt` timestamps are UTC RFC3339 (`Z`).
- **Public shares:** `GET`/`POST /share/{code}[/{subpath}].git/*` serves anonymous read-only Smart HTTP clone/fetch for public shared Git folders with zero credentials. Pushes via share links return `403`; public clones are read-only snapshots and never update the folder.

## Remote MCP (`/mcp`)

`POST /mcp` is a stateless Streamable HTTP JSON-RPC 2.0 endpoint. It accepts only `Authorization: Bearer …` (personal token, OAuth access token, or static admin token) — browser session cookies are never accepted.

Supported JSON-RPC methods: `initialize`, `ping`, `tools/list`, `tools/call`, `resources/list`, `resources/read`; notifications return `202 Accepted`.

- `initialize` returns protocol version `2025-03-26`, `serverInfo` named `stache`, tool/resource capabilities, and instructions describing buckets, shares, SQLite/JavaScript, and the embedded app guide.
- Resource `stache://guides/apps` returns the `stache-apps` skill markdown. MCP tool `get_guide` (`{"topic":"apps"}`) returns the same content.
- Session/auth failures return `401` with `WWW-Authenticate: Bearer resource_metadata="<PUBLIC_ORIGIN>/.well-known/oauth-protected-resource"`.

### Tools

| Tool | Arguments (highlights) |
| --- | --- |
| `get_guide` | `topic` (`apps`) |
| `list_buckets`, `create_bucket`, `update_bucket` | bucket admin/instance admin rules; `slug`, `title`, `description`, `admins` |
| `ls`, `stat`, `mkdir`, `rm` | `bucket`, `path` (+ `recursive` for `rm`); `ls` returns `contextFiles` hint |
| `get_context` | `bucket`, `path` — readable ancestor `AGENTS.md` files plus combined markdown |
| `mv`, `cp` | `from`, `to`, optional `bucket` or `from_bucket`/`to_bucket`, `recursive` for `cp` |
| `read_file`, `write_file`, `edit_file` | `bucket`, `path`; `read_file` returns JSON text (use raw `GET /api/fs/file` for large/binary downloads); `write_file` supports `expected_sha256`, `create_only`; `edit_file` supports `old_text`, `new_text`, `replace_all`, `expected_sha256` |
| `glob_files`, `grep_files` | `bucket`, `pattern`, `path`, `include`, `case_sensitive`, `literal`, `limit` |
| `run_js` | `bucket`, `code`, `dry_run`, `timeout_ms` |
| `sqlite_query`, `sqlite_exec` | `bucket`, `path`, `sql`, `params`, `max_rows` / `create`, `expected_sha256`, `foreign_keys`; `sqlite_query` accepts historical `sha` |
| `sqlite_batch` | `bucket`, `path`, `statements` (`[{sql, params}]`), `create`, `expected_sha256`, `foreign_keys` |
| `sqlite_diff`, `sqlite_schema` | `bucket`, `path` (+ `from_sha`/`to_sha`/`tables`/`max_changes`/`include_schema`; schema accepts historical `sha`) |
| `share_directory`, `update_share`, `get_share`, `list_shares`, `unshare_directory` | share metadata/access; pass a file path or `file` to `share_directory` to scope to one file; `list_shares` takes `bucket`; share responses include a path-based `url` (resolve against the server origin) |
| `get_state`, `put_state`, `patch_state`, `reset_state` | share `slug`, value/patch, optional `if_match` |
| `list_comments`, `add_comment`, `resolve_comment` | share `slug`, `id`, `file`, `anchor`, `body`, `resolved` |

Read-only scopes deny all mutating tools (`create_bucket`, `update_bucket`, `mkdir`, `mv`, `cp`, `rm`, `write_file`, `edit_file`, `run_js`, `sqlite_exec`, `sqlite_batch`, share/state/comment mutations) with an error mentioning read-only. Scoped tokens are enforced on every tool: bucket mismatches and paths outside the prefix are denied, path-scoped tokens cannot call `run_js`, and scoped tokens cannot manage buckets, shares, state/comments, `sqlite_diff`, historical queries, or schema history.

### OAuth 2.1 for MCP

- `GET /.well-known/oauth-protected-resource` returns resource `<PUBLIC_ORIGIN>/mcp` and authorization server `<PUBLIC_ORIGIN>`.
- `GET /.well-known/oauth-authorization-server` advertises authorize/token/register/revoke endpoints, `code` + `refresh_token` grants, `S256` PKCE, and `none` token auth.
- `POST /oauth/register` accepts `{client_name, redirect_uris}` (max 10 URIs, max 10,000 clients, 60 registrations/minute). Redirect URIs must be HTTPS, loopback HTTP (`localhost`, `127.0.0.1`, `::1`), or native app schemes; `javascript:`, `data:`, `file:`, fragments, and userinfo are rejected.
- `GET /oauth/authorize` requires a signed-in session, validates the client + exact redirect URI + PKCE S256 challenge, and renders a consent page with a signed, 10-minute `csrf_token` and clickjacking headers.
- `POST /oauth/authorize` verifies the consent token, origin, client, redirect URI, and parameters, then redirects to the client with `code` and `state` (or `error=access_denied`).
- `POST /oauth/token` (form-encoded):
  - `grant_type=authorization_code` with `code`, `client_id`, `redirect_uri`, `code_verifier` → `{access_token:"stache_at_…", refresh_token:"stache_rt_…", token_type:"Bearer", expires_in:3600, scope}`
  - `grant_type=refresh_token` with `refresh_token`, optional `client_id` → rotated pair. Reusing an already-rotated refresh token revokes the whole token family.
- `POST /oauth/revoke` revokes the supplied token (`token=...`).

## Errors

| Status | Error codes | Meaning |
| --- | --- | --- |
| `400` | `bad_request`, `sqlite_error`, `invalid_request`, `invalid_client`, `invalid_redirect_uri`, `invalid_grant`, `unsupported_grant_type`, `invalid_client_metadata`, `authorization_pending`, `expired_token` | Malformed request, invalid path, bad SQL/script, expired/unknown device or OAuth code |
| `401` | `unauthorized`, `invalid_view_grant`, `expired` | Missing/invalid credentials or view grant; sign-in required |
| `403` | `forbidden`, `csrf`, `state_disabled` | Not admin/allowed, cross-origin/CSRF failure, read-only token, or state disabled |
| `404` | `not_found`, `bucket_not_found`, `invalid_grant` | Unknown bucket/path/share/route/device code |
| `405` | `method_not_allowed` | Wrong HTTP method |
| `409` | `conflict`, `already_exists`, `not_empty` | CAS/create-only conflict, path/filename conflict, non-empty directory |
| `412` | `conflict` | State `If-Match`/version mismatch |
| `413` | `too_large` | Body/file/state exceeds limit |
| `421` | `unknown host` | Request host does not match configured shell/content origin |
| `429` | `slow_down` | OAuth client registration rate limit |
| `500` | `internal`, `server_error` | Unexpected failure |
| `503` | `auth_not_configured`, `history_disabled` | Missing Google/OAuth config or git history disabled |

## Serving behavior

- Paths are normalized segment by segment; `..`, empty segments, backslashes, NULs, symlinks, `.git`, `.env`, `.dev.vars`, and `.npmrc` are rejected. `.stache` is blocked for non-admin reads and writes; bucket admins can read metadata but not write it via FS APIs.
- `GET /s/<bucket>` redirects to `/s/<bucket>/`; directory paths redirect to a trailing slash.
- Directory requests render `index.html`, `index.md`, `index.markdown`, or `README.md`, else a directory listing; `?view=files` forces the listing.
- Files can be downloaded raw with `GET`/`HEAD /api/fs/file?bucket=<bucket>&path=<path>` (exact bytes, `Content-Type`, `ETag`, `Range`; Bearer token or viewer/session cookie). Prefer this over MCP `read_file` text JSON for large or binary files; `/s/<bucket>/<path>?raw=1` also returns raw viewer bytes on the content origin (on split-origin deployments, shell-origin `?raw=1` redirects through `/api/open?next=...` to the content origin; follow redirects).
- Markdown is rendered per request with Goldmark GFM; `?raw=1` serves raw bytes.
- HTML/SVG content receives the share CSP (`artifact`, `relaxed`, `strict`, or `off`) with `frame-ancestors` limited to the shell origin when origins are split; other files get `X-Content-Type-Options: nosniff` and `Referrer-Policy: no-referrer`.
- Range and conditional requests are supported via `http.ServeContent`; `ETag` for `/api/fs/file` writes is the file SHA-256.
- `GET /robots.txt` disallows crawling (`User-agent: * / Disallow: /`).
- `GET /cli` serves a zero-dependency Node script supporting device-flow `login [origin]`, named multi-server profiles (`profile set|import|ls|use|rm|mcp`; tokens are keyed by origin in `~/.config/stache/config.json`, and legacy `~/.config/stache/token` must be imported explicitly for a site), single-file helpers (`buckets`, `ls`, `cat`, `get`, `put [local] <target>`, `read`, `edit`, `grep`, `glob`, `mkdir`, `mv`, `cp`, `rm`, `search`, `shares`, `share`, `unshare`), and directory sync (`clone`, `pull`, `push`, `status`), plus `git clone <bucket>:/<path> [dir]` for credential-safe Git Smart HTTP clones.
