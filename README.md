# stache

[![ci](https://github.com/1984vc/1984-stache/actions/workflows/ci.yml/badge.svg)](https://github.com/1984vc/1984-stache/actions/workflows/ci.yml)
[![license: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

**A self-hosted filesystem for documents, apps, and agent workspaces — share a
directory, get a URL.**

stache is a single CGO-free Go binary backed by a regular directory on disk.
Files live in independent **buckets** (for example **Team** and **MDP**), each
its own filesystem, git repository, and admin list. Inside a bucket you can
upload files, render Markdown on the fly, edit collaboratively, run sandboxed
Lua across multiple files, work with ordinary SQLite database files, and
publish any directory as a **stache** (`/s/<slug>/`) with its own access rules.

There is no cloud dependency. Content lives on your filesystem; per-stache
SQLite files and git history live next to it. Two origins (a shell origin and a
content origin) keep untrusted shared HTML away from your session, and two
Cloudflare Tunnels can expose both without opening inbound ports.

```text
browser / CLI / agent ──> shell origin / MCP / admin API
                              │
                              ├── regular files on disk (<data>)
                              ├── <dir>/.stache/share.json + state.db
                              ├── git history (auto-commit)
                              └── content origin /s/<slug>/ (public or gated)
```

## What you get

- **Buckets with separate filesystems and admins.** A bucket is a top-level
  group like `team` or `mdp` with its own filesystem root, its own git
  repository under `<bucket>/.git`, and its own admin list in
  `.stache/bucket.json`. Bucket admins have full access inside their buckets;
  all agent/API tools are scoped to one bucket. Moving/copying between buckets
  is allowed only for someone who administers both.
- **A real filesystem.** Within a bucket, admins get the whole tree under `/`:
  `ls`, `stat`, `mkdir`, `mv`, `cp`, `rm`, `read_file`, `write_file`,
  `edit_file`, `glob_files`, `grep_files`. Files are plain files on disk — back
  them up, sync them, or inspect them with normal tools.
- **Share a directory by bucket + path.** Sharing attaches an access rule to a
  bucket path and exposes its whole subtree at the canonical web URL
  `/s/<bucket>/<path>/...` — no share slugs to invent. The share dialog lets you
  choose **Public**, **any signed-in user**, **email globs** such as
  `*@1984.vc`, or broker roles. There are no nested shares; moving a shared
  directory carries its `.stache/` metadata with it.
- **The admin browser uses the same default views.** Opening a bucket/path in the UI renders the same Markdown/directory/index view as `/s/<bucket>/<path>` (with admin actions for upload, new folder, share, and a **Manage files** table for deletes/raw links).
- **Beautiful web viewer at `/s/<bucket>/<path>`.** Markdown files render on the
  fly with a clean typographic layout; directories show a tidy file browser, and
  `index.md` / `index.html` render automatically when present (with a `Files`
  link to browse the folder). `?raw=1` returns raw Markdown, and
  `/api/fs/file?bucket=...&path=...` is the raw file API.
- **Private per-stache metadata.** Every shared directory has a hidden
  `.stache/` directory containing `share.json` (title, entry, access control,
  write grants, CSP) and `state.db`. Admins can list/read `.stache/` through the
  admin filesystem API and MCP; public serving and non-admin listings never show
  it. Settings are committed with the filesystem in git.
- **SQLite files as first-class artifacts.** Keep a CRM, contacts list, or any
  other SQLite database in the filesystem (e.g. `/crm/contacts.sqlite`) and let
  agents query and update it with `sqlite_query` / `sqlite_exec`, the HTTP API,
  or the `sqlite` module inside `run_lua`.
- **Transactional scripting with Lua.** `run_lua` runs a sandboxed Lua script
  with `fs`, `json`, `csv`, and `sqlite` modules. Multi-file transforms and
  SQLite updates stage into one optimistic transaction and commit atomically or
  roll back together on error/conflict.
- **Optimistic concurrency.** Every file has a `sha256`; writes support
  `expected_sha256` / `If-Match` and `create_only` / `If-None-Match: *`, returning
  `409 Conflict` with the current hash on mismatch. SQLite writes support the
  same `expected_sha256` CAS.
- **Markdown rendered on the fly.** `.md` files are rendered with GFM tables and
  front-matter titles, no sibling `.html` needed; `?raw=1` returns the source.
- **Collaborative Markdown editing.** A TipTap + Yjs editor is embedded in the
  binary and syncs over WebSocket (`/api/stashes/{slug}/collab`) using
  `Deln0r/ygo`, with SQLite persistence and debounced Markdown flushes that
  preserve front matter.
- **Git history.** The data root is a git repository; changes auto-commit every
  60 seconds and on shutdown. Inspect and restore through `/api/history`.
- **Fast search.** `rg` is used when installed, with a pure-Go fallback.
- **Agent-first surfaces.** Streamable HTTP MCP at `/mcp`, `/llms.txt` /
  `/AGENTS.md` guide, `/cli` standalone Node helper, and `/api/fs/*`.
- **Auth that stays out of the filesystem path.** Google OIDC and broker mode,
  30-day web sessions, device-flow personal tokens, OAuth 2.1 + PKCE for remote
  MCP clients, and a static admin token for local testing.
- **Single binary.** Frontend TypeScript is bundled with esbuild and embedded
  with `//go:embed`. SQLite is pure-Go (`modernc.org/sqlite`), so the binary is
  CGO-free and cross-compiles easily.

## Quickstart (local)

Requirements: Go 1.27+, Node 22+ (only to build the embedded UI), and `git`
(optional, for history; `rg` is optional, for faster search).

```bash
git clone https://github.com/1984vc/1984-stache.git
cd 1984-stache
npm install
npm run build:ui          # writes internal/ui/dist for go:embed

ADMIN_EMAILS=you@example.com \
DEV_MODE=1 \
PUBLIC_ORIGIN=http://127.0.0.1:8080 \
go run ./cmd/stache serve -listen 127.0.0.1:8080 -data ./data
```

Create your first bucket from the CLI (or from the UI once signed in as an
instance admin):

```bash
go run ./cmd/stache bucket create --data ./data \
  --slug team --title Team --admins '*@example.com'
```

Open <http://127.0.0.1:8080> and sign in through the development login (enabled
by `DEV_MODE=1`):

```text
http://127.0.0.1:8080/dev/login?email=you@example.com&next=/
```

Or give the server a static admin bearer token for curl/MCP testing:

```bash
STACHE_ADMIN_TOKEN=dev-token \
ADMIN_EMAILS=you@example.com \
go run ./cmd/stache serve -listen 127.0.0.1:8080 -data ./data

curl -H "Authorization: Bearer dev-token" "http://127.0.0.1:8080/api/fs/list?bucket=team&path=/"
```

Create a persistent personal token from the CLI subcommand:

```bash
go run ./cmd/stache token create --email you@example.com --name laptop --data ./data
# prints a stache_… bearer token
```

To test the two-origin split locally, add a second listener:

```bash
go run ./cmd/stache serve \
  -listen 127.0.0.1:8080 \
  -content-listen 127.0.0.1:8081 \
  -data ./data
```

## Docker Compose + two Cloudflare Tunnels

The repository ships a [`Dockerfile`](Dockerfile) (multi-stage Node UI build →
Go binary → small Alpine runtime with `git` and `ripgrep`) and a
[`docker-compose.yml`](docker-compose.yml) that runs **stache plus two
`cloudflared` connectors**, one for the shell origin and one for the content
origin. Nothing binds a public port on the host; both tunnels dial out to
Cloudflare.

### 1. Create the two tunnels in Cloudflare

In Cloudflare Zero Trust → Networks → Tunnels, create two tunnels (or one
tunnel with two public hostnames if you prefer — the compose file expects two
tokens):

| Tunnel | Public hostname | Service URL inside Compose |
| --- | --- | --- |
| Shell | `stache.example.com` | `http://stache:8080` |
| Content | `content.example.com` | `http://stache:8081` |

Copy each tunnel's connector token.

### 2. Configure `.env`

```bash
cp .env.example .env
```

Set at minimum:

```dotenv
PUBLIC_ORIGIN=https://stache.example.com
CONTENT_ORIGIN=https://content.example.com
ADMIN_EMAILS=you@example.com
GOOGLE_CLIENT_ID=...
GOOGLE_CLIENT_SECRET=...
CLOUDFLARE_TUNNEL_TOKEN_SHELL=eyJ...
CLOUDFLARE_TUNNEL_TOKEN_CONTENT=eyJ...
```

- Google OAuth redirect URI: `${PUBLIC_ORIGIN}/auth/callback`.
- Leave `CONTENT_ORIGIN` equal to `PUBLIC_ORIGIN` only if you want single-origin
  mode; with two tunnels use distinct hostnames so shared HTML is isolated from
  the admin session.
- `SESSION_SECRET` is optional; if omitted, one is generated and persisted in
  `/data/.stache/app.db`.
- Leave `STACHE_ADMIN_TOKEN` and `DEV_MODE` unset/0 in production.

### 3. Build and start

```bash
docker compose up -d --build
docker compose logs -f stache
```

Data (the filesystem, `.stache/app.db`, per-stache `state.db`, and the git
history) is stored in the named volume `stache-data`, mounted at `/data`.

```bash
docker compose ps
docker compose down            # keeps the stache-data volume
```

To make a token from inside the running container:

```bash
docker compose exec stache stache token create --email you@example.com --name cli
```

If you prefer to run the binary on a host without Docker, build it with
`CGO_ENABLED=0 go build -o stache ./cmd/stache` after `npm run build:ui`, then
run `stache serve` behind your own reverse proxy or tunnel.

## Configuration

Environment variables (flags exist for `-listen`, `-content-listen`, `-data`,
`-public-origin`, `-content-origin`, `-dev`, `-admin-token`):

| Variable | Default | Purpose |
| --- | --- | --- |
| `STACHE_LISTEN` | `127.0.0.1:8080` | Shell/admin bind address |
| `STACHE_CONTENT_LISTEN` | *(empty)* | Optional second bind address for the content origin |
| `STACHE_DATA_DIR` | `./data` | Root filesystem directory |
| `PUBLIC_ORIGIN` | `http://127.0.0.1:8080` | Shell origin (links, OAuth redirects, CSP `frame-ancestors`) |
| `CONTENT_ORIGIN` | same as `PUBLIC_ORIGIN` | Content origin; set differently to isolate shared HTML |
| `ADMIN_EMAILS` | *(empty)* | Instance admins (comma-separated email globs): create buckets and manage tokens. Bucket content access is controlled separately by each bucket's `admins` list |
| `SESSION_SECRET` | generated | Optional fixed signing secret for sessions/view grants |
| `GOOGLE_CLIENT_ID` / `GOOGLE_CLIENT_SECRET` | *(empty)* | Google OIDC sign-in |
| `GOOGLE_HOSTED_DOMAIN` | *(empty)* | Restrict Google sign-in to a Workspace domain |
| `AUTH_BROKER_URL` / `AUTH_BROKER_CLIENT_ID` / `AUTH_BROKER_SECRET` | *(empty)* | Broker-mode SSO |
| `DEV_MODE` | `0` | Enables `/dev/login` for local development |
| `STACHE_ADMIN_TOKEN` | *(empty)* | Static bearer token with admin access (testing only; logs a warning) |
| `STACHE_GIT_HISTORY` | `1` | Set `0` to disable git history |

Fail-closed defaults: empty `ADMIN_EMAILS` means nobody is admin; empty share
access rules mean nobody can read the share.

## Filesystem model

```text
<data>/
  .stache/app.db                 instance auth DB: sessions, tokens, OAuth 2.1, device codes
  team/                          bucket "team" (its own filesystem, .git, admins)
    .git/                        auto-committed history for this bucket only
    .stache/
      bucket.json                bucket title/description/admins
    crm/
      contacts.sqlite            ordinary SQLite file, queryable by bucket agents
      notes.md                   rendered on the fly at /s/crm/notes.md
      .stache/
        share.json               title, access (public/members/emails/roles), state write, CSP
        state.db                 per-stache JSON state, audit log, comments, collab data
  mdp/                           separate bucket with its own admins, files, and git history
    .stache/bucket.json
    ...
```

- Hidden/rejected everywhere: `.stache` in public serving and non-admin file
  operations, `.git`, `.gitignore`, symlinks, `.env`, `.dev.vars`, `.npmrc`.
- Bucket admins can read their bucket's `.stache/` metadata through `/api/fs/*`
  and MCP; it is read-only there (change shares via `/api/shares` and bucket
  metadata/admins via `/api/buckets`). Runtime SQLite databases are gitignored;
  `share.json` and `bucket.json` files are committed in each bucket's git repo.
- Bucket creation and admin management: `POST /api/buckets` (instance admin) or
  `stache bucket create --slug team --title Team --admins a@example.com,b@example.com`.
  A bucket's admins are email globs and/or broker roles; empty denies everyone.
- Share access rules are OR'd: `public`, `members` (any signed-in user), email
  globs (`*@example.com`), and broker roles. Share `state.write` controls
  per-stache JSON state and comments separately.
- Web URLs mirror the filesystem: `/s/<bucket>/<path>` (bucket segment is
  case-insensitive). A directory renders `index.html` or `index.md` when
  present, else a styled directory listing; files render Markdown inline and
  serve other assets directly. `?view=files` forces the directory listing and
  `?raw=1` returns raw Markdown. Raw file bytes for agents live under
  `/api/fs/file` and `/mcp`.

## SQLite, Lua, and agent tools

SQLite databases are just files inside a bucket. For example, create a small CRM
in the `team` bucket and query it over HTTP (bucket-admin bearer token):

```bash
# Create /crm/contacts.sqlite in bucket "team" and its schema
curl -s -X POST https://stache.example.com/api/fs/sqlite/exec \
  -H "Authorization: Bearer $STACHE_TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"bucket":"team","path":"/crm/contacts.sqlite","create":true,"sql":"CREATE TABLE contacts (id INTEGER PRIMARY KEY, name TEXT, email TEXT)"}'

# Insert with bind params and CAS on the returned sha256
curl -s -X POST https://stache.example.com/api/fs/sqlite/exec \
  -H "Authorization: Bearer $STACHE_TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"bucket":"team","path":"/crm/contacts.sqlite","sql":"INSERT INTO contacts (name,email) VALUES (?,?)","params":["Ada","ada@example.com"],"expected_sha256":"<sha>"}'

# Read-only query
curl -s -X POST https://stache.example.com/api/fs/sqlite/query \
  -H "Authorization: Bearer $STACHE_TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"bucket":"team","path":"/crm/contacts.sqlite","sql":"SELECT name, email FROM contacts"}'
```

Inside `run_lua`, the `sqlite` module stages database changes through the same
optimistic transaction as `fs` writes:

```lua
assert(sqlite.exec("/crm/contacts.sqlite",
  "CREATE TABLE IF NOT EXISTS contacts (id INTEGER PRIMARY KEY, name TEXT, email TEXT)"))
assert(sqlite.exec("/crm/contacts.sqlite",
  "INSERT INTO contacts (name, email) VALUES (?, ?)", {"Grace", "grace@example.com"}))

local rows = assert(sqlite.query("/crm/contacts.sqlite",
  "SELECT name, email FROM contacts ORDER BY id"))
assert(fs.write("/crm/contacts.md", "Contacts: " .. rows.rowCount))
```

If the script errors after the `sqlite.exec`, both the SQLite change and the
Markdown file are rolled back.

### MCP tools (`/mcp`, Bearer-only)

All bucket-scoped tools take a `bucket` argument; `mv`/`cp` also accept
`from_bucket`/`to_bucket` for cross-bucket moves when the caller administers both.

- **Buckets:** `list_buckets`, `create_bucket`, `update_bucket`
- **Filesystem (`bucket` required):** `ls`, `stat`, `mkdir`, `mv`, `cp`, `rm`
- **Files & search:** `read_file`, `write_file`, `edit_file`, `glob_files`,
  `grep_files`, `run_lua`
- **SQLite:** `sqlite_query`, `sqlite_exec`
- **Shares:** `share_directory`, `update_share`, `get_share`, `list_shares`,
  `unshare_directory`
- **State & comments:** `get_state`, `put_state`, `patch_state`,
  `reset_state`, `list_comments`, `add_comment`, `resolve_comment`

Connect Claude, Claude Code, OpenCode, Codex, Cursor, etc. to
`https://<PUBLIC_ORIGIN host>/mcp`. OAuth 2.1 + PKCE discovery is supported
(`/.well-known/oauth-protected-resource`, `/oauth/register`, `/oauth/token`), or
pass `Authorization: Bearer stache_…`. Session cookies are never accepted at
`/mcp`.

`GET /llms.txt` (also `/AGENTS.md`) returns the always-current agent guide with
input schemas, semantics, and copy-pasteable curl. `GET /cli` serves a
zero-dependency Node helper for basic filesystem and share calls.

### HTTP API summary (admin endpoints use Bearer or admin session)

```text
GET  /health
GET  /llms.txt, /AGENTS.md, /cli, /robots.txt
GET  /                                 embedded web UI (filesystem browser)
GET  /settings/tokens, /activate
GET  /s/<slug>/...                     public or gated content (content origin)

GET|POST /api/buckets, GET|PATCH /api/buckets/{bucket}

GET  /api/auth/me
POST /api/auth/logout
GET  /api/tokens, POST /api/tokens, DELETE /api/tokens/{id}
POST /api/device/start, /api/device/poll, /api/device/approve
GET/POST /oauth/authorize, POST /oauth/token, POST /oauth/revoke, POST /oauth/register
POST /mcp

GET    /api/fs/list?bucket=team&path=/
GET    /api/fs/stat?bucket=team&path=/x
GET|HEAD|PUT /api/fs/file?bucket=team&path=/x    CAS via If-Match / If-None-Match, Range supported
POST   /api/fs/dir, /api/fs/move, /api/fs/copy, /api/fs/lua   ({"bucket":"team",...})
DELETE /api/fs?bucket=team&path=/x&recursive=1
POST   /api/fs/sqlite/query, /api/fs/sqlite/exec  ({"bucket":"team",...})
       move/copy across buckets: {"from_bucket":"team","from":"/x","to_bucket":"mdp","to":"/y"}

GET|POST /api/shares?bucket=team / {"bucket":"team","path":"/docs","access":{...}}
GET|PATCH|DELETE /api/shares/{slug}
GET  /s/<bucket>/<path>                rendered web viewer (Markdown, index, directory listing; ?raw=1 / ?view=files)
GET|PUT|PATCH|DELETE /api/stashes/{slug}/state
GET|POST /api/stashes/{slug}/comments, PATCH /api/stashes/{slug}/comments/{id}
GET  /api/stashes/{slug}/collab        WebSocket (Yjs sync/awareness)
GET  /api/search?bucket=team&q=...
GET  /api/history?bucket=team, POST /api/history/commit, GET /api/history/show,
POST /api/history/restore
```

See the live `/llms.txt` on your instance for the authoritative request/response
shapes, and [`docs/api.md`](docs/api.md) for background (parts of `docs/`
describe the earlier Cloudflare Workers runtime and are kept for history).

## Auth and permissions

- **Google OIDC:** set `GOOGLE_CLIENT_ID` / `GOOGLE_CLIENT_SECRET` and add
  `${PUBLIC_ORIGIN}/auth/callback` as an authorized redirect URI. Use
  `GOOGLE_HOSTED_DOMAIN` to restrict to a Workspace domain.
- **Broker mode:** set `AUTH_BROKER_URL`, `AUTH_BROKER_CLIENT_ID`, and
  `AUTH_BROKER_SECRET`; tokens/roles come from your broker's JWKS.
- **Dev mode:** `DEV_MODE=1` enables `/dev/login` (never enable in production).
- **Personal tokens:** 30-day device flow or `stache token create`; stored as
  SHA-256 hashes and revocable at `/settings/tokens`.
- **OAuth 2.1 for MCP:** dynamic client registration, PKCE S256, 1-hour
  audience-bound access tokens, rotating refresh tokens with family revocation.
- **Content origin isolation:** when `CONTENT_ORIGIN` differs from
  `PUBLIC_ORIGIN`, a signed shell session on the shell origin mints a short-lived
  grant and redirects to `CONTENT_ORIGIN/_open`, which sets an `HttpOnly` view
  cookie for the content host. Public shares work anonymously on the content
  host without any cookie.
- **Bucket admin surface:** `/api/fs/*`, `/api/shares*`, `/api/history*`,
  `/api/search`, `/mcp`, and collab require an admin identity for the relevant
  bucket. Each bucket has its own admin list (`admins.emails`, `admins.roles`)
  stored in `<bucket>/.stache/bucket.json`; instance admins (`ADMIN_EMAILS`) can
  create buckets but do **not** automatically read or write their contents.
  Bucket admins of both source and destination may move/copy between buckets;
  every other operation is scoped to one bucket. Non-admins can only read shares
  allowed by each share's access rule. Writes through cookie sessions require
  `X-Stache-CSRF: 1` and a matching `Origin`; bearer tokens are not ambient
  credentials.
- **Security headers:** public HTML carries a strict CSP with
  `frame-ancestors` limited to the shell origin, `base-uri 'none'`, and
  `X-Content-Type-Options: nosniff`; gated content is `Cache-Control: no-store`.

## Development

```bash
npm install
npm run build:ui       # rebuild ui/main.ts + editor/ into internal/ui/dist
go test ./...
go build -o stache ./cmd/stache
./stache serve -listen 127.0.0.1:8080 -data /tmp/stache-dev
```

The UI bundle is generated and embedded at compile time; `internal/ui/dist` is
not committed, so run `npm run build:ui` before `go build` from a fresh checkout
(the Dockerfile does this automatically).

Project layout:

```text
cmd/stache/             CLI entrypoint: serve, token create
internal/buckets/       bucket discovery, per-bucket admins, separate stores + git histories
internal/store/         filesystem CRUD, shares, on-the-fly Markdown, CAS/Tx
internal/state/         per-stache SQLite (state, audit, comments)
internal/sqlitefs/      SQLite file query/exec with CAS and byte-level helpers for Lua
internal/lua/           sandboxed gopher-lua runtime with fs/json/csv/sqlite modules
internal/search/        rg + Go fallback search, glob
internal/history/       git auto-commit, log/show/restore
internal/collab/        Yjs WebSocket rooms over Deln0r/ygo + SQLite persistence
internal/auth/          global app.db auth, sessions, tokens, device flow, OAuth 2.1, OIDC
internal/mcp/           Streamable HTTP MCP server and tools
internal/server/        host router, admin/content APIs, public serving, CSP
internal/config/        env config and host matching
internal/ui/            embedded frontend (built by scripts/build-ui.mjs)
ui/, editor/            TypeScript shell UI and TipTap/Yjs editor sources
Dockerfile, docker-compose.yml, .env.example   container + two-tunnel deployment
src/, shared/, tests/   legacy Cloudflare Workers runtime and tests (pre-Go)
docs/                   design notes and legacy documentation
```

## License

[MIT](LICENSE).
