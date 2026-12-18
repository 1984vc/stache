# Architecture

stache is a single CGO-free Go binary backed by plain files on disk. It embeds the browser UI and editor bundle, uses pure-Go SQLite (`modernc.org/sqlite`) for state/auth metadata, and shells out only for optional `git` history and `ripgrep` search acceleration.

There is no external database, queue, object store, or build service.

```text
                       ┌─────────────────────────────────────────────┐
  Humans (browser) ───▶│ Shell origin (PUBLIC_ORIGIN)                │
  Agents (MCP/API)  ───▶│  • workspace UI, viewer frame, editor       │
                       │  • /mcp (Bearer-only), /api/*, /llms.txt    │
                       └──────────────────────┬──────────────────────┘
                                              │ plain files
                       ┌──────────────────────▼──────────────────────┐
                       │ <DATA_DIR>/                                 │
                       │  .stache/app.db      auth, sessions, tokens │
                       │  <bucket>/           independent bucket     │
                       │    .git/            auto-committed history  │
                       │    .stache/bucket.json                      │
                       │    <dir>/.stache/   share.json + shares/ + state.db │
                       └──────────────────────┬──────────────────────┘
                                              │
  Shared links ──────┐  Content origin (CONTENT_ORIGIN, optional)
  Hosted HTML apps ──┴─▶ • /s/<bucket>/<path> viewer
                          • path-scoped /api/fs/*, /api/fs/sqlite/*
                          • signed stache_view grant scoped to bucket+path
```

## Source map

| Path | Responsibility |
| --- | --- |
| `cmd/stache/main.go` | CLI (`serve`, `bucket create|list`, `token create`, `version`), listeners, graceful shutdown, auto-commit loop |
| `internal/config/` | Env/flag config, origin validation, host matching for shell/content origins |
| `internal/buckets/` | Bucket registry, `.stache/bucket.json`, bucket admin checks, loading per-bucket stores/history |
| `internal/store/` | Filesystem store: path safety, atomic writes, CAS, shares metadata, transactions, recursive sync trees/batches, markdown rendering |
| `internal/server/` | HTTP shell/content muxes, authz, FS/SQLite/share/state/history/search APIs, viewer templates, CSP, agent `/llms.txt` + `/cli` |
| `internal/auth/` | Google OIDC + broker auth, sessions, personal tokens, device flow, OAuth 2.1 AS/DCR, signed view grants |
| `internal/mcp/` | Streamable HTTP MCP server at `/mcp`: JSON-RPC 2.0, resources, tools, read-only scope enforcement |
| `internal/sqlitefs/` | Sandboxed SQLite query/exec/batch, semantic diff, schema introspection, per-operation authorizer and actor functions, CAS |
| `internal/fslock/` | Shared/exclusive per-bucket lock coordinating SQLite writes with git snapshots |
| `internal/watch/` | In-process pub/sub hub behind the `/api/fs/watch` SSE endpoint |
| `internal/js/` | Sandboxed JavaScript runtime (goja) with transactional `fs`, `csv`, `sqlite` bindings |
| `internal/history/` | Per-bucket git repository, snapshots, log/show/restore |
| `internal/search/` | `ripgrep` (or Go fallback) content search with hidden-path exclusions |
| `internal/state/` | Per-share SQLite state, audit, comments, and Yjs collab tables |
| `internal/collab/` | TipTap/Yjs WebSocket rooms, seeding, external-change reload, debounced markdown flush |
| `internal/guides/` | Embedded `stache-apps` skill (`stache-apps.md`) exposed over HTTP and MCP |
| `internal/ui/` | Embedded built workspace assets (`internal/ui/dist`) |
| `ui/`, `editor/`, `scripts/build-ui.mjs` | Workspace UI + TipTap/Yjs client bundled with esbuild into `internal/ui/dist` |

The repository also contains an older TypeScript/Cloudflare Worker implementation under `src/`, `shared/`, `tests/`, `build/`, and `wrangler*.jsonc`. It is not compiled or used by the Go binary.

## Design rules

1. **The filesystem is the source of truth.** Bucket contents, shares, and metadata are ordinary files and directories. There is no second index that must be kept in sync.
2. **Buckets are independent.** Each bucket has its own root, admins, shares, SQLite state, and `.git/` repository. Cross-bucket `mv`/`cp` requires admin rights on both buckets.
3. **Fail closed.** Empty `ADMIN_EMAILS` means nobody is an instance admin; empty bucket admins or share rules deny everyone. Missing metadata or unreadable bucket records simply disappear from the registry.
4. **Single binary, optional two origins.** One process serves both the shell and content muxes. Separate hostnames/listeners isolate shared HTML from the admin session.
5. **Plain files + pure Go.** No CGO; `git` enables history and `rg` accelerates search, with graceful fallbacks when absent.
6. **Agents and humans share one model.** HTTP, viewer, MCP, JavaScript scripts, and SQLite all resolve the same bucket/path/share permissions.

## Storage layout

```text
<data>/
  .stache/app.db                  instance auth DB (global)
  team/
    .git/                         per-bucket auto-committed history
    .gitignore                    ignores runtime SQLite DBs/temp files
    .stache/bucket.json           bucket metadata + admins
    crm/
      index.html                  hosted zero-build app
      vc.sqlite                   ordinary SQLite database file
      .stache/
        share.json                share metadata/access/CSP for /crm (first share)
        shares/<slug>.json        additional overlapping/coexisting shares
        state.db                  JSON state, audit, comments, Yjs collab
```

### Bucket metadata (`<bucket>/.stache/bucket.json`)

```json
{
  "schemaVersion": 1,
  "slug": "team",
  "title": "Team",
  "description": "",
  "admins": { "emails": ["*@1984.vc"], "roles": [] },
  "createdAt": "...",
  "updatedAt": "..."
}
```

A directory under `<data>` is a bucket only when `.stache/bucket.json` exists and is valid. Instance admins (`ADMIN_EMAILS`) create buckets and can manage bucket metadata; bucket admins (email globs or roles) have full read/write/delete access inside their bucket.

### Share metadata (`<shared dir>/.stache/share.json`)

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
    "write": { "public": false, "members": false, "emails": ["creator@1984.vc"], "roles": [] }
  },
  "csp": { "mode": "artifact", "scriptHashes": [], "connect": [], "images": [] },
  "createdAt": "...",
  "updatedAt": "..."
}
```

The slug is used by state/comments/collab APIs (`/api/stashes/{slug}/...`) and is auto-generated with a 12-char base36 suffix (admins can override it); human-facing URLs are path-based (`/s/<bucket>/<path>/` for directories, `/s/<bucket>/<path>/<file>` for single-file shares). Public shares also carry an auto-generated 12-char base36 `token` (`?share=<token>`) that is required for non-admin viewer/API access and sets a share cookie on first valid visit so relative links and apps work. Setting `file` restricts that share to that file only; siblings are denied by that share. Shares are **additive grants**: directory shares and single-file shares can overlap and nest, and multiple file shares can live in one folder. Access is the union of all shares covering a path (no share subtracts access granted by another); the most specific granting share supplies viewer metadata. The first share in a directory uses `.stache/share.json`; additional shares use `.stache/shares/<slug>.json`. `POST /api/shares/{slug}/expand` turns a single-file share into its containing folder share while preserving its slug, token, and old links.

Runtime databases (`.stache/app.db` and `.stache/state.db`) are ignored by git. Share metadata is tracked so a bucket clone retains share definitions.

## HTTP serving and origins

`internal/config` validates `PUBLIC_ORIGIN` and `CONTENT_ORIGIN` (must be `http(s)` origins with no path). Host matching ignores default ports and is case-insensitive.

- **Single-origin mode** (`CONTENT_ORIGIN` empty or equal to `PUBLIC_ORIGIN`): one listener/mux serves both shell and content routes, keyed by host.
- **Two-origin mode** (`STACHE_CONTENT_LISTEN` set): the shell listener uses `ShellHandler()` and the content listener uses `ContentHandler()`. Both use the same `Server` and storage.
- Unknown hosts on the dispatcher get `421 Misdirected Request`.

### Shell vs content routes

Shell host routes include bucket/share management, filesystem/SQLite/JavaScript APIs, directory sync (`/api/fs/tree`, `/api/fs/sync`), state/comments/collab, history/search, `/mcp`, auth/OAuth, token/device management, the workspace UI, `/llms.txt`, `/cli`, and `/skills/stache-apps/SKILL.md`.

Content host routes are limited to:

- `/s/<bucket>/<path>` viewer (Markdown, HTML, files, directory listings)
- `/api/access`, `/api/fs/list|stat|file|dir|move|copy`, `DELETE /api/fs`
- `/api/fs/sqlite/query`, `/api/fs/sqlite/exec`
- `/api/search`
- `/_assets/location.js`, `/robots.txt`, `/favicon.svg`, `/favicon.ico`, `/health`
- `/_open` for the signed view-grant handshake

Request bodies are bounded (`maxUploadBytes` = 50 MiB for file uploads; `maxSyncBytes` = 100 MiB for `/api/fs/sync` JSON/base64 batches; 8 MiB default; 16 MiB for JavaScript scripts; 64 MiB for MCP).

## Viewer and Markdown pipeline

The viewer is path-based: `/s/<bucket>/<path>` resolves a bucket by slug or title, validates the path, and authorizes either the covering share or bucket-admin access. Directory requests redirect to a trailing slash, render `index.html`, `index.md`, `index.markdown`, or `README.md` when present, otherwise show a directory listing. Extensionless paths try `.html` then `.md`; `kind: "app"` shares fall back to `index.html`; shares can provide a custom `404.html`.

Markdown pages are rendered **on the fly** with Goldmark + GFM extensions and wrapped in a responsive light/dark template. `?raw=1` serves the source bytes. Frontmatter is rendered as document content here; TipTap editing strips and reattaches YAML frontmatter around the body so metadata survives round trips.

HTML/SVG/PDF and other document content types receive the share's CSP (default `artifact` mode, strict mode supported, `off` disables) and `frame-ancestors` set to the shell origin when origins are split.

### Content-origin handoff

When origins are split, the shell frames content from the content origin:

1. The shell UI loads `/api/open?next=/s/<bucket>/<path>` on the shell origin.
2. The shell authorizes the request (share read or bucket admin). Unauthenticated users go to `/auth/login?next=...`; unauthorized users get a gate page.
3. For an authenticated viewer, the shell mints a signed, 2-minute view grant containing the principal, bucket, and path prefix, and redirects to `<CONTENT_ORIGIN>/_open?grant=...&next=...`.
4. The content origin verifies the grant, mints a 1-hour `stache_view` cookie scoped to that bucket/path prefix, and redirects to the viewer path.

View grants are HMAC-SHA256 signed with the instance secret. `AuthenticateContent` accepts Bearer tokens or the `stache_view` cookie (and falls back to the shell session in single-origin mode). A view identity is confined to its granted bucket and path prefix even if its email is a bucket admin, and never gets `.stache` metadata access.

## Authentication

Credential modes:

- **Google OIDC** — Authorization Code + PKCE against Google. The `id_token` is verified against Google JWKS (issuer, audience, expiry, verified email, nonce, optional hosted domain). Requires `GOOGLE_CLIENT_ID` / `GOOGLE_CLIENT_SECRET`; redirect URI is `${PUBLIC_ORIGIN}/auth/callback`.
- **Broker mode** — configured with `AUTH_BROKER_URL`, optional `AUTH_BROKER_ISSUER`, `AUTH_BROKER_CLIENT_ID`, `AUTH_BROKER_SECRET`. Exchanges code + PKCE at the broker and verifies the returned JWT against broker JWKS, including role claims used for bucket/share access.
- **Dev mode** — `DEV_MODE=1` enables `/dev/login?email=...&next=...` (local only).
- **Static admin token** — `STACHE_ADMIN_TOKEN` grants admin via `Authorization: Bearer <token>`; intended for local testing and logs a warning when enabled.

Sessions are opaque random ids stored as SHA-256 hashes in `<data>/.stache/app.db` with a 30-day TTL. The cookie is `stache_session` (`HttpOnly`, `SameSite=Lax`, `Secure` on https). Legacy plaintext session rows migrate on first read. Expired sessions, device codes, and OAuth codes are purged on startup.

Personal tokens use the `stache_` prefix, are stored as SHA-256 hashes, can be created via `/api/tokens` or device flow (90-day TTL), and carry a scope (`full` by default, or read-only aliases). OAuth 2.1 access tokens use `stache_at_` (1 hour) and rotating refresh tokens `stache_rt_` (30 days, family revocation on reuse).

### Remote MCP OAuth

`/mcp` is Bearer-only. It supports:

- OAuth 2.1 Authorization Code + PKCE (`S256`), RFC 9728 protected-resource metadata at `/.well-known/oauth-protected-resource`, RFC 8414 AS metadata at `/.well-known/oauth-authorization-server`, and dynamic client registration at `/oauth/register`.
- DCR validates redirect URIs (HTTPS, loopback HTTP only, native schemes; rejects `javascript:`, `data:`, `file:`, fragments, userinfo), caps URIs/clients, and rate-limits registrations.
- `/oauth/authorize` GET renders a consent page with a signed, expiring CSRF token and clickjacking headers; POST binds and verifies the token, origin, client, and redirect URI before issuing a 5-minute code.
- Access tokens are bound to the resource and verified alongside personal tokens. Read-only scopes cannot mutate via MCP.

## Permissions model

All paths are bucket-relative and normalized by `store.CleanPath`. `.stache`, `.git`, `.env`, `.dev.vars`, and `.npmrc` are blocked for normal reads/writes; bucket admins can read/list `.stache` metadata through admin FS APIs and MCP, but cannot mutate it through FS APIs. Symlinks are rejected along the path.

- **Instance admin** (`ADMIN_EMAILS`, static admin token): create buckets and manage bucket metadata/admin lists; can also manage a bucket's metadata. Instance admin does not automatically grant bucket content access unless they are also listed as bucket admin or via admin-token.
- **Bucket admin** (`bucket.json` emails/roles): full read/write/delete inside that bucket, share management, history, and `.stache` metadata read.
- **Share access**: a share applies uniformly to its directory subtree (or to its single `file` target). `public` allows anonymous; `members` allows any authenticated email; `emails` are glob patterns; `roles` match broker/role claims. `write: true` permits mutations under the share (files, dirs, move/copy/delete within the share, SQLite exec, collab, and `/api/fs/sync` inside the share root). Non-admins cannot delete or move the shared root; sync changes must stay under the authorized sync root and never touch `.stache`.
- **State write**: `state.write` is separate from file/share write and is checked for state PUT/PATCH/DELETE.
- **View grant**: signed content-origin view identity restricted to one bucket + path prefix and never `.stache`.
- **Token scope**: read-only scopes block all mutating paths (HTTP, MCP, collab, token/device management, and `/api/fs/sync`). Optional bucket/path scopes restrict tokens to one folder/bucket (including sync roots and changes) and block management/scripts/history.

Cookie and view mutations require same-origin `Origin` (if present) plus `X-Stache-CSRF: 1`; Bearer requests skip CSRF but still enforce scope and permissions.

## SQLite files

`internal/sqlitefs` operates on ordinary `.sqlite`/`.db` files in a bucket with a private per-operation `modernc.org/sqlite` driver carrying an authorizer and actor-scoped SQL functions:

- **Query** (`/api/fs/sqlite/query`, MCP `sqlite_query`): read-only authorizer, `_query_only=1`, `_defensive=1`, `trusted_schema=OFF`, read-only pragmas allowlist, 10s timeout, default 500 rows / max 5000, max SQL 64 KiB. Returns columns, rows, rowCount, truncated, file sha256. Optional `sha` queries a historical commit (bucket admin).
- **Exec/Batch** (`/api/fs/sqlite/exec`, `/api/fs/sqlite/batch`, MCP `sqlite_exec`/`sqlite_batch`): rw authorizer that permits writes but denies `ATTACH`/`DETACH`, `load_extension`, unsafe pragmas, nested transactions/savepoints, and `VACUUM INTO`; wraps user statements in an explicit `BEGIN IMMEDIATE`/`COMMIT` transaction (15s timeout), supports `create: true`, optimistic CAS via `expected_sha256`, foreign keys on by default (`foreign_keys: false` opt-out for migrations), and `RETURNING` rows. SQLite writes take a shared bucket lock while git commits take an exclusive lock.
- **Diff/Schema** (`/api/fs/sqlite/diff`, `/api/fs/sqlite/schema`, MCP `sqlite_diff`/`sqlite_schema`): pure-Go semantic diff via temporary read-only handles (schema DDL, added/removed columns, inserted/deleted/updated rows with PK/composite PK/WITHOUT ROWID/rowid fallback, bounded change list with full counts) and one-call schema metadata (`user_version`, columns, PKs, FKs, indexes, row counts, views, triggers).
- **Actor functions**: each per-operation driver registers read-only `stache_actor()` and `stache_actor_via()` capturing the request identity, so triggers can write tamper-proof audit rows with zero cross-request state.
- **Watch** (`/api/fs/watch`): in-process SSE hub keyed by bucket emits `{id,bucket,path,kind,sha256,updatedAt,actor}` for HTTP/MCP mutations and history restore, with path/view/share/token scoping and non-blocking slow-subscriber coalescing.
- **Scoped tokens**: personal tokens may carry `bucket` and `path_prefix`; token bucket/path checks are enforced across HTTP, MCP, viewer, search, SQLite, state/comments/collab, while management routes/OAuth/device flow/history/scripts reject scoped tokens.
- **JavaScript** (`run_js` / `/api/fs/js`): staged store transaction with `fs`, `csv`, and `sqlite` (`query`/`exec`/`batch`/`tables`) globals. All file writes/deletes/mkdirs and SQLite changes validate read hashes and commit atomically or roll back on error/conflict. Default timeout 5s, max 15s, input SQL validated (no transaction statements, no attach/load/vacuum into).

## JavaScript runtime

`internal/js` runs goja (pure Go, CGO-free) with a fresh VM per call and a 512-frame call-stack cap. Scripts execute as a strict function body with synchronous `fs`, `sqlite`, `csv`, `print`, and `console` globals plus native `JSON` and standard JS built-ins. No Node APIs, modules, timers, network, or arbitrary host filesystem APIs are exposed, and host functions throw a JS `Error` on failure. Timeouts use `vm.Interrupt` via a context deadline (default 5s, max 15s); output is capped at 256 KiB. Return a JSON-serializable value with `return`. Available globals:

- `fs`: `read`, `write`, `delete`, `mkdir`, `exists`, `list`, `stat`
- `sqlite`: `query`, `exec`, `tables` (against staged DB bytes via `sqlitefs.QueryBytes`/`ExecBytes`, using the script context deadline)
- `csv`: `parse`, `stringify`
- `print` and `console.log`/`info`/`warn`/`error`/`debug`

`dry_run: true` runs the script and returns its output/result without committing the store transaction.

## Git history

`internal/history` initializes a `.git` repository per bucket (when `git` is available and `STACHE_GIT_HISTORY != "0"`), writes a `.gitignore` for runtime SQLite/temp files, and commits changes with message `auto: snapshot` every 60 seconds plus a final shutdown snapshot. `POST /api/history/commit` can snapshot on demand. Log/show/restore are bucket-admin APIs; restore snapshots current state first (`auto: pre-restore snapshot`) then checks out the path from the given commit and commits the restore.

## Search

`internal/search` runs `rg --json --hidden --no-ignore` with explicit negative globs for `.git`, `.stache`, `.gitignore`, `.env`, `.dev.vars`, `.npmrc`; user include globs are validated and placed before exclusions so they cannot bypass hidden-path protection. If `rg` is unavailable it falls back to a Go walk with the same exclusions. Results are returned as `{path,line,text}` with literal-by-default matching (`regex=1` enables regex), optional case sensitivity, and bounded limits. Path authorization is checked before searching; results are filtered to valid clean paths.

## State, comments, and collaboration

Each share's `.stache/state.db` holds:

- `docs`: one JSON state document with monotonic version, updatedAt/By, size limit (default 256 KiB via `state.maxBytes`), optimistic version via `If-Match`/`ifMatch` (stale → `412`), RFC 7396 merge patch.
- `audit`: recent state writes.
- `comments`: review comments (`file`, `anchor`, `body`, author, timestamps, resolvedAt/By).
- `collab` / `collab_updates`: Yjs snapshot + append-only updates per shared markdown path.

Collab WebSocket (`GET /api/stashes/{slug}/collab?path=...`) requires authentication and write access (share `write: true` or bucket admin) and rejects foreign `Origin`. The first connection is elected seeder and parses the markdown body; subsequent clients sync from the Yjs doc. Updates persist to SQLite and markdown snapshots are debounced (2s) and flushed to the underlying file while preserving frontmatter. External file changes reset the room and broadcast `external_update`.

## Security boundaries

- **Session cookie**: `HttpOnly`, `SameSite=Lax`, `Secure` on https, 30 days, SHA-256 stored at rest.
- **CSRF**: cookie/view mutations require `X-Stache-CSRF: 1` and matching `Origin`; OAuth consent uses a signed expiring token; WebSocket collab checks `Origin`.
- **View grants**: HMAC signed, short-lived handshake, 1-hour content cookie scoped to bucket/path; cannot escape to siblings, other buckets, or `.stache`.
- **SQLite**: authorizer sandboxing + defensive DSN settings; no file attaches or extension loading.
- **Search**: hidden files/metadata always excluded even with crafted include globs.
- **OAuth/DCR**: redirect URI validation, client/URI caps, registration rate limiting.
- **Body limits**: request bodies capped per route.
- **CSP**: artifact/relaxed/strict modes; `frame-ancestors` restricted to shell origin when split.
- **Snapshots**: Instabox snapshots include `<data>/.stache/app.db` and should be treated as secret-bearing.

See [`SECURITY.md`](../SECURITY.md) for the full threat model and known limitations.
