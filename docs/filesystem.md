# Filesystem, buckets, and shares

stache is a plain filesystem on disk with sharing and agent APIs layered on top. Everything is scoped to a **bucket** — an independent root directory with its own admins, shares, git history, and metadata.

## Model

- **Buckets are independent roots.** A bucket lives at `<DATA_DIR>/<slug>/` and is only recognized when `<slug>/.stache/bucket.json` is present and valid. Bucket admins (email globs and/or roles) have full read/write/delete access inside their bucket.
- **Paths are bucket-relative.** API paths look like `/crm/vc/vc.sqlite` and are prefixed with `?bucket=team` on HTTP or `"bucket": "team"` in JSON/MCP. `..`, empty segments, backslashes, NULs, symlinks, `.git`, `.env`, `.dev.vars`, and `.npmrc` are rejected.
- **A share is a directory or single-file grant.** Sharing `/team/crm` records access rules in `/team/crm/.stache/share.json`; the share covers that directory and its entire subtree at `/s/team/crm/...`. To share one file only, set `"file": "report.md"` (relative to the directory containing `.stache/share.json`); only `/team/crm/report.md` is exposed by that share and siblings stay private. Shares are additive grants: multiple file shares can live in one directory, and parent/child shares can overlap. Access is the union of all shares covering a path, never a subtractive override. The first share in a directory uses `.stache/share.json`; extra shares use `.stache/shares/<slug>.json`.
- **Access is uniform inside a share.** Share rules apply to every descendant (or the single shared file). Non-admins with `write: true` can create/edit/delete inside a directory share (except the shared root itself) or edit the single shared file, and run SQLite writes; read-only shares allow reads and SQLite queries only.
- **Slugs are API keys; public URLs carry a random token.** Each share gets an auto-generated slug (with a 12-char base36 suffix; admins can override it) for state/comments/collab APIs (`/api/stashes/{slug}/...`). Human-facing viewer URLs are path-based: `/s/<bucket>/<path>/` for directories and `/s/<bucket>/<path-to-file>` for single-file shares, with `?share=<12-char-base36-token>` appended for public shares. Public viewer and API access requires that token (a valid visit sets a share cookie so relative links and HTML apps work); bucket admins can preview clean paths.

## Layout

```text
<DATA_DIR>/
  .stache/app.db                       global auth DB (sessions, tokens, OAuth)
  team/
    .git/                              auto-committed history
    .gitignore                         ignores runtime SQLite/temp files
    .stache/bucket.json                bucket metadata/admins
    crm/
      index.html                       hosted app (entry at /s/team/crm/)
      vc.sqlite                        SQLite database file
      .stache/
        share.json                     share rules for /crm
        state.db                       state, audit, comments, Yjs collab
```

Runtime SQLite databases (`.stache/app.db`, `.stache/state.db`) are gitignored. Share metadata and `bucket.json` are tracked by the bucket's git repository.

### Bucket metadata

`<bucket>/.stache/bucket.json`:

```json
{
  "schemaVersion": 1,
  "slug": "team",
  "title": "Team",
  "description": "Shared team workspace",
  "admins": { "emails": ["*@1984.vc"], "roles": [] },
  "createdAt": "2026-12-15T16:00:00Z",
  "updatedAt": "2026-12-15T16:00:00Z"
}
```

Manage buckets with the CLI (`stache bucket create|list`) or `GET|POST /api/buckets`, `GET|PATCH /api/buckets/{bucket}`. Creating a bucket requires instance admin (`ADMIN_EMAILS`). Updating a bucket's metadata/admin list requires bucket admin or instance admin.

### Share metadata

`<shared-dir>/.stache/share.json` (and `<shared-dir>/.stache/shares/<slug>.json` for additional shares in the same directory; `"file"` omitted/empty for a directory share, set for a single-file share):

```json
{
  "schemaVersion": 1,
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
  "state": {
    "enabled": true,
    "maxBytes": 262144,
    "write": {
      "public": false,
      "members": false,
      "emails": ["creator@1984.vc"],
      "roles": []
    }
  },
  "csp": {
    "mode": "artifact",
    "scriptHashes": [],
    "connect": [],
    "images": []
  },
  "createdAt": "...",
  "updatedAt": "..."
}
```

Access fields:

| Field | Meaning |
| --- | --- |
| `public: true` | Anyone (including anonymous) can read. |
| `members: true` | Any authenticated user can read. |
| `emails` | Case-insensitive email globs (`*@1984.vc`, `alice@example.com`). |
| `roles` | Role names from broker-mode claims. |
| `write: true` | Readers may also mutate files/SQLite/collab inside the share. |

If `public` and `members` are false and both `emails` and `roles` are empty, nobody can access the share (bucket admins still can).

`file` is optional. When non-empty it names the single shared file relative to the metadata directory; that share only authorizes `/s/<bucket>/<dir>/<file>` (plus `?raw=1` and raw FS APIs for that exact path), not `/s/<bucket>/<dir>/` or siblings. Moving the file updates the binding; deleting it removes that share's metadata. Other shares covering the path are unaffected. `POST /api/shares/{slug}/expand` converts a file share to a directory share on its containing folder while keeping the slug, token, and existing links valid.

`state.enabled` defaults to `true`; `state.write` is a separate access rule for `PUT`/`PATCH`/`DELETE /api/stashes/{slug}/state` (creator email by default). `csp.mode` is `artifact` (default), `relaxed`, `strict`, or `off`; `connect` and `images` extend the CSP sources.

### Metadata visibility

`.stache/` is hidden from public serving, non-admin listings, search, and normal reads. Bucket admins can list/stat/read `.stache` metadata files through `GET /api/fs/list|stat|file` and MCP `ls`/`stat`/`read_file`, but writes through FS APIs cannot target `.stache` (use the shares API to change sharing). Content-origin view identities never see `.stache`.

## Filesystem API

All routes require `?bucket=<slug>` for path operations (or `"bucket"` in JSON bodies). Bucket admins can access everything in the bucket; non-admins are limited to shared paths matching their access rules, and read-only token scopes cannot mutate.

| Method | Path | Purpose |
| --- | --- | --- |
| `GET` | `/api/access?bucket=team&path=/crm` | `{ bucket, title, path, isAdmin, canRead, canWrite, share }` |
| `GET` | `/api/fs/list?bucket=team&path=/dir` | List directory entries (`.stache` hidden unless bucket admin) |
| `GET` | `/api/fs/stat?bucket=team&path=/file` | Name, type, size, contentType, sha256, updatedAt, share |
| `GET`/`HEAD` | `/api/fs/file?bucket=team&path=/file` | Stream exact raw file bytes for download (Range supported, ETag = sha256) |
| `PUT` | `/api/fs/file?bucket=team&path=/file` | Write up to 50 MiB with optional CAS headers |
| `GET` | `/api/fs/read?bucket=team&path=/file` | Windowed text read with canonical `url`, `sha256`, `line_numbers=1`, auto Markdown outline on long/truncated docs, and binary guard |
| `POST` | `/api/fs/edit` | Atomic single or multi-hunk search-and-replace returning unified diff, new `sha256`, and canonical `url` |
| `GET` | `/api/fs/glob?bucket=team&pattern=**/*.md` | Glob files sorted newest-first returning `files: [{path, size, updatedAt, url}]` and `truncated` |
| `POST` | `/api/fs/dir` | Create directory `{ "bucket": "team", "path": "/dir" }` (fails `409 case_collision` on case-only sibling collision) |
| `POST` | `/api/fs/move` | Move file/dir; same or cross-bucket (admin on both) |
| `POST` | `/api/fs/copy` | Copy file/dir; `recursive: true` for directories; same or cross-bucket |
| `DELETE` | `/api/fs?bucket=team&path=/x&recursive=1` | Delete file or directory subtree |
| `GET` | `/api/fs/tree?bucket=team&path=/dir` | Recursive file manifest (`path,size,sha256,contentType,updatedAt`) plus `revision` |
| `POST` | `/api/fs/sync` | Atomic `put`/`delete` delta batch guarded by `expected_revision` |
| `POST` | `/api/fs/js` | Run sandboxed JavaScript script transactionally |
| `POST` | `/api/fs/sqlite/query` | Read-only SQL query (live or historical `sha`) |
| `POST` | `/api/fs/sqlite/exec` | Transactional SQL writes with CAS/create/FK/RETURNING |
| `POST` | `/api/fs/sqlite/batch` | Atomic multiple-statement transaction with `RETURNING` |
| `POST` | `/api/fs/sqlite/diff` | Semantic SQLite diff between commits/working file (bucket admin, shell) |
| `GET` | `/api/fs/sqlite/schema` | Structured schema metadata (tables/PKs/FKs/indexes/views/triggers) |
| `GET` | `/api/fs/watch` | SSE stream of changes under a path |

`PUT /api/fs/file` accepts:

- `If-Match: "<sha256>"` (quotes/weak prefix optional) — fail with `409 conflict` and `{expected, actual}` if the current file differs. Use `If-Match: ""` to require non-existence.
- `If-None-Match: *` — create only; fails `409` if the file already exists.

`POST /api/fs/move` and `/api/fs/copy` accept either `{"bucket":"team","from":"/a","to":"/b"}` or cross-bucket `{"from_bucket":"team","from":"/a","to_bucket":"mdp","to":"/b"}`. Cross-bucket operations require bucket-admin rights on both buckets. Missing destination parent directories are created automatically. Moving a directory inside a bucket carries its `.stache` share binding/state; copying skips `.stache` metadata.

`POST /api/fs/js` body: `{"bucket":"team","code":"...","dry_run":false,"timeout_ms":5000}`. Scripts run as a strict function body with synchronous `fs`, `sqlite`, `csv`, `print`, and `console` globals plus native `JSON`; return a JSON-serializable value with `return`, and catch thrown errors with `try`/`catch` if needed. No Node APIs, modules, timers, network, or OS access. Default timeout 5s, max 15s; output capped at 256 KiB.

## Directory sync

Agents can download a bucket directory locally, edit it with normal tools, and push only the delta back to Stache. `GET /api/fs/tree?bucket=team&path=/crm` returns a recursive file manifest with sizes, SHA-256 hashes, and a deterministic `revision`. `POST /api/fs/sync` applies an atomic `put`/`delete` batch guarded by `expected_revision` and returns the new manifest.

The zero-dependency Node helper served at `GET /cli` wraps authentication, single-file operations, and directory sync:

```bash
curl -fsS "$STACHE_ORIGIN/cli" -o stache.mjs

# Authenticate via device flow (prints a verification URL + code) and save a profile.
node stache.mjs login https://stache.example.com

# Single-file helpers (accept <bucket>:/path or the profile default bucket):
node stache.mjs put ./report.md team:/reports/report.md
node stache.mjs get team:/reports/report.md ./downloads/report.md
node stache.mjs ls team:/

# Clone a directory locally, make edits, and push only what changed.
node stache.mjs clone team:/crm ./crm
cd crm
node stache.mjs status
node stache.mjs push -m "update CRM notes"

# If upstream changed while you were working, push fails (409) until you pull and merge:
node stache.mjs pull
# (If a file changed on both sides, upstream is saved to <file>.remote; merge and delete *.remote.)
node stache.mjs push -m "merge upstream and apply updates"
```

- `stache login [origin]` drives `POST /api/device/start` → prints `verification_uri` and `user_code` → polls `/api/device/poll` → saves the profile in `~/.config/stache/config.json` (auto-selecting the bucket when the token has exactly one).
- Profiles support multiple Stache servers (`-p <name>`, `STACHE_PROFILE`, `stache profile set|ls|use|rm|mcp`). Tokens live in `config.json` under `tokens` keyed by site origin and are only sent to that origin; an explicit profile overrides clone state, and a conflicting `STACHE_ORIGIN` errors instead of mixing credentials. A legacy raw `~/.config/stache/token` has no site association and is never used automatically; import it explicitly with `stache profile import <name> <origin> [bucket]`. Env overrides remain `STACHE_ORIGIN`, `STACHE_TOKEN`, `STACHE_BUCKET`, `STACHE_PROFILE`, `STACHE_CONFIG`, `STACHE_TOKEN_FILE`.
- Sync metadata lives locally in `.stache/sync.json` (never uploaded). Scanning skips `.stache`, `.git`, `.gitignore`, `.env`, `.dev.vars`, `.npmrc`, SQLite WAL/SHM journal files, and symlinks.
- `push` sends `expected_revision` from `.stache/sync.json`. If anything in the remote directory changed since your last `clone`/`pull`, the server returns `409` without applying anything, forcing you to `pull` first.
- `pull` applies non-conflicting remote changes and leaves non-conflicting local edits alone. For files changed on both sides, `pull` keeps your local file, saves upstream to `<file>.remote`, and updates `.stache/sync.json` to the new remote revision; `push` stays blocked until all `*.remote` files are merged and deleted.
- Permissions follow normal path rules: bucket admins can sync any directory; share writers can sync inside a directory share with `write: true`; read-only tokens/shares cannot push. Single-file shares cannot be used as sync roots.
- For unscoped bucket admins with git history enabled, a push creates a bucket git commit using `message` (`committed`/`commit` in the response); share writers rely on the normal 60s auto-commit.

## SQLite files in a bucket

SQLite databases are ordinary files (for example `/crm/contacts.sqlite`). They can be queried and updated in place through HTTP, MCP, and JavaScript:

```bash
# Create and seed
curl -s -X POST https://stache.example.com/api/fs/sqlite/exec \
  -H "Authorization: Bearer $STACHE_TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{
    "bucket": "team",
    "path": "/crm/contacts.sqlite",
    "create": true,
    "sql": "CREATE TABLE contacts (id INTEGER PRIMARY KEY, name TEXT, email TEXT); INSERT INTO contacts (name, email) VALUES (?, ?)",
    "params": ["Ada", "ada@example.com"]
  }'

# Read-only query
curl -s -X POST https://stache.example.com/api/fs/sqlite/query \
  -H "Authorization: Bearer $STACHE_TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"bucket":"team","path":"/crm/contacts.sqlite","sql":"SELECT * FROM contacts ORDER BY id","max_rows":500}'
```

- Queries are read-only, have a 10s timeout, default 500 rows (max 5000), and return `{columns, rows, rowCount, truncated, sha256, path}`. Pass `sha` to query a historical commit (bucket admins only).
- Execs and batches run in an automatic `BEGIN IMMEDIATE` transaction (15s timeout); do **not** include `BEGIN`, `COMMIT`, `ROLLBACK`, or `SAVEPOINT`. Exec returns `{sha256, size, rowsAffected, lastInsertRowid, path}`; batches return per-statement results. Statements with `RETURNING` (or `SELECT`/`PRAGMA`/`VALUES`/`EXPLAIN`) also return `columns`, `rows`, `rowCount`, and `truncated`.
- `sqlite/batch` body: `{"bucket":"team","path":"/crm/vc.sqlite","statements":[{"sql":"UPDATE ... WHERE id=? AND version=? RETURNING *","params":[...]}],"expected_sha256":null,"foreign_keys":true}`. All statements commit or roll back together.
- Pass `expected_sha256` for whole-file optimistic concurrency; mismatch returns `409` with expected/actual hashes. `expected_sha256: ""` requires the file to not exist. For concurrent edits to different rows, prefer row-level `WHERE id=? AND version=? RETURNING *` inside a batch without whole-file CAS.
- Foreign keys are enforced by default (`foreign_keys: true`). Set `foreign_keys: false` only when a migration must recreate referenced tables; then re-enable and run `PRAGMA foreign_key_check`.
- Each SQLite connection provides read-only `stache_actor()` (caller email or empty) and `stache_actor_via()` (`cookie`, `bearer`, `view`, `dev`, `admin-token`) for audit triggers; the functions are captured per operation handle, so identity never leaks between requests.
- The SQLite authorizer blocks `ATTACH`/`DETACH`, `load_extension`, `VACUUM INTO`, unsafe pragmas, and transaction control inside user SQL. Only safe introspection pragmas and harmless settings are allowed.
- SQLite mutations take a shared bucket snapshot lock; git commits take the exclusive lock so a commit never captures a mid-write database. Journal/WAL/SHM files are ignored by git.
- `POST /api/fs/sqlite/diff` computes a semantic schema + row diff (schema changes, added/removed columns, inserted/deleted/updated rows with exact changed columns, PK/composite PK/WITHOUT ROWID/rowid fallback, truncation bounds with full counts). `to_sha` omitted compares the working file to the latest commit touching the path; `from_sha` omitted compares a commit to its first parent. Shell origin only, bucket admin.
- `GET /api/fs/sqlite/schema` returns `userVersion`, tables with columns/PK/foreign keys/indexes/row counts, views, and triggers; supports historical `sha` for bucket admins.
- In JavaScript (`run_js`), `sqlite.query(path, sql, params?)` returns `{columns, rows, rowCount, truncated}`, `sqlite.exec(path, sql, params?, opts?)` returns `{rowsAffected, lastInsertRowid, sha256, size}` plus `columns/rows/rowCount/truncated` when `RETURNING` yields rows, `sqlite.batch(path, stmts, opts?)` returns `{sha256, size, statements:[...]}`, and `sqlite.tables(path)` returns an array of names. They operate against staged database bytes so file and DB changes commit or roll back together with `fs` writes. `exec` and `batch` support `RETURNING` and `{foreign_keys:false}`.

## Viewer URLs

`GET /s/<bucket>/<path>` serves shared content (or bucket-admin previews of unshared content):

- Markdown (`.md`/`.markdown`) is rendered on the fly with GFM tables/tasks/strikethrough and displayed in a responsive light/dark template. `?raw=1` returns raw bytes on the content origin; when origins are split, the shell origin's `/s/...?raw=1` redirects through `/api/open?next=...` to the content origin (follow redirects).
- Raw file downloads: `GET`/`HEAD /api/fs/file?bucket=team&path=/file` streams exact bytes with Content-Type, ETag, Range, and conditional-request support (Bearer token or session/view cookie on the matching origin). Use it for large/binary downloads; MCP `read_file` returns file content as JSON text.
- Directories redirect to a trailing slash, then render the first present entry of `index.html`, `index.md`, `index.markdown`, `README.md`; otherwise show a directory listing. `?view=files` forces the listing.
- Extensionless paths inside a share try `<path>.html` then `<path>.md`.
- Shares with `kind: "app"` fall back to `index.html` for unknown paths (SPA-style).
- Shared roots can provide a custom `404.html`.
- HTML and SVG are served with the share's CSP; `X-Content-Type-Options: nosniff` and `Referrer-Policy: no-referrer` are set. Range requests work for files.

Viewing a shared HTML app in the shell frames the content origin (when configured) through `/api/open?next=...`; hosted apps can call same-origin `/api/access`, `/api/fs/file`, `/api/fs/list`, `/api/fs/sqlite/query`, and `/api/fs/sqlite/exec` on the content origin. Mutations from a hosted app need `X-Stache-CSRF: 1` and a same-origin `Origin`; the view grant is scoped to the share path and bucket.

## Sharing examples

```bash
# Share /crm in bucket team (restricted to *@1984.vc, read-only)
curl -s -X POST https://stache.example.com/api/shares \
  -H "Authorization: Bearer $STACHE_TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{
    "bucket": "team",
    "path": "/crm",
    "title": "Team CRM",
    "access": {"public": false, "members": false, "emails": ["*@1984.vc"], "roles": [], "write": false}
  }'
# → share.url = "/s/team/crm/"

# Upgrade to read & write
curl -s -X POST https://stache.example.com/api/shares \
  -H "Authorization: Bearer $STACHE_TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{
    "bucket": "team",
    "path": "/crm",
    "access": {"public": false, "members": false, "emails": ["*@1984.vc"], "roles": [], "write": true}
  }'

# Public share on the root of a bucket
curl -s -X POST https://stache.example.com/api/shares \
  -H "Authorization: Bearer $STACHE_TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"bucket":"team","path":"/","access":{"public":true}}'

# Share a single file only (siblings stay private)
curl -s -X POST https://stache.example.com/api/shares \
  -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" \
  -d '{"bucket":"team","path":"/crm","file":"report.md","access":{"public":true}}'
# → share.url = "/s/team/crm/report.md"

# Unshare (files remain untouched)
curl -s -X DELETE https://stache.example.com/api/shares/team-crm \
  -H "Authorization: Bearer $STACHE_TOKEN"
```

`POST /api/shares` creates a share or updates the existing share on that path. `PATCH /api/shares/{slug}` updates metadata/access; admins can also override the slug there. `DELETE /api/shares/{slug}` removes the share metadata only.

## Search and history

```bash
# Content search (literal by default; regex=1 for regex; case=1 for case-sensitive)
curl -s 'https://stache.example.com/api/search?bucket=team&q=roadmap&path=/crm&include=*.md&limit=50' \
  -H "Authorization: Bearer $STACHE_TOKEN"

# Git history for a bucket (auto-commits every 60s when git is available)
curl -s 'https://stache.example.com/api/history?bucket=team&limit=30&path=/crm' \
  -H "Authorization: Bearer $STACHE_TOKEN"

# Snapshot now
curl -s -X POST https://stache.example.com/api/history/commit \
  -H "Authorization: Bearer $STACHE_TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"bucket":"team","message":"checkpoint"}'

# Show or restore a historical file
curl -s 'https://stache.example.com/api/history/show?bucket=team&sha=<sha>&path=/crm/README.md' \
  -H "Authorization: Bearer $STACHE_TOKEN"
curl -s -X POST https://stache.example.com/api/history/restore \
  -H "Authorization: Bearer $STACHE_TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"bucket":"team","sha":"<sha>","path":"/crm/README.md"}'
```

History endpoints require bucket admin. Search requires read access to the base path (bucket admin or share reader). Search always excludes `.stache`, `.git`, `.env`, `.dev.vars`, `.npmrc`, and `.gitignore`, even when `include` attempts to match them. Set `STACHE_GIT_HISTORY=0` to disable bucket git repositories.

## Agent tools

MCP and the embedded `/cli` helper use the same operations:

- Buckets/guides: `list_buckets`, `create_bucket`, `update_bucket`, `get_guide`
- Filesystem: `ls`, `stat`, `mkdir`, `mv`, `cp`, `rm`, `read_file`, `write_file`, `edit_file`, `glob_files`, `grep_files`; discovery also mentions `/cli` directory sync (`clone`/`pull`/`push`/`status`) and `/api/fs/tree`/`/api/fs/sync`
- SQLite/JavaScript: `sqlite_query`, `sqlite_exec`, `sqlite_batch`, `sqlite_diff`, `sqlite_schema`, `run_js`
- Context: `get_context` (loads ancestor `AGENTS.md` files; `ls` returns a `contextFiles` hint)
- Shares: `share_directory` *(directory or single file)*, `update_share`, `get_share`, `list_shares`, `unshare_directory`
- State/comments: `get_state`, `put_state`, `patch_state`, `reset_state`, `list_comments`, `add_comment`, `resolve_comment`

## Scoped tokens and live updates

Personal tokens can be scoped to a bucket and optional path prefix (`stache token create --email you@example.com --scope write --bucket team --prefix /crm`, or `{bucket, path_prefix}` on `POST /api/tokens`). Scoped tokens cannot manage buckets, shares, tokens, OAuth/device flows, history/diff, or other bucket-level settings; path-prefixed tokens cannot run scripts. Share state/comments/collab and viewer access are also denied outside the prefix.

`GET /api/fs/watch?bucket=team&path=/crm` streams Server-Sent Events (`event: change`, JSON `{id, bucket, path, kind, sha256, updatedAt, actor}`) for writes, mkdir/move/copy/delete, SQLite exec/batch, `run_js` commits, and history restores. It is available on shell and content origins and enforces path read/share/view/token scopes. Put folder-specific agent instructions in `AGENTS.md` (for example `/crm/AGENTS.md`); MCP `get_context` and `ls` surface them to agents automatically.

See [`docs/api.md`](api.md) for request/response details and [`docs/buckets.md`](buckets.md) for the permission model.
