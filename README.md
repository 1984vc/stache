# stache

[![ci](https://github.com/1984vc/stache/actions/workflows/ci.yml/badge.svg)](https://github.com/1984vc/stache/actions/workflows/ci.yml)
[![license: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

### **Firebase + Obsidian + Dropbox — built for humans and AI agents.**

**stache** is a single, CGO-free Go binary backed by plain files on disk. Drop Markdown notes, folders, SQLite databases, and single-file HTML apps into independent **buckets**, share any path at a clean URL (`/s/<bucket>/<path>`), and let humans and AI agents collaborate on the exact same files and databases in real time.

No external database. No build pipeline for hosted apps. No cloud lock-in.

```text
  Humans (browser) ──▶ Shell origin (stache.example.com)
  Agents (MCP/API) ──▶  • Workspace UI, Markdown + code editing, TipTap/Yjs collab
                       • /mcp (Bearer-only, OAuth 2.1 + PKCE)
                       • /llms.txt • /cli • /skills/stache-apps/SKILL.md
                             │
                             ▼
                       <data>/<bucket>/...          plain files on disk
                       • per-bucket .git/           auto-committed history
                       • .stache/bucket.json        bucket metadata
                       • shared dir/.stache/        share.json + state.db
                             │
                             ▼
  Shared links ──────▶ Content origin (content.example.com)
  Hosted HTML apps ──▶  • Isolated /s/<bucket>/<path> viewer
                        • Path-scoped /api/fs/*, /api/fs/sqlite/*, /api/access
                        • Public, members, email globs, roles • read-only or read & write
```

Two-origin separation keeps untrusted shared HTML away from the admin session while still letting hosted apps query and update SQLite on their own origin with the viewer's scoped permission grant.

---

## Why Stache?

Most tools force you to choose between a human workspace and an agent backend. Stache unifies both around a real filesystem:

| Pillar | What Stache gives you |
| --- | --- |
| **Dropbox** | Independent filesystem **buckets** (`team`, `personal`, …) with their own admins, per-bucket auto-committed **git history**, `ripgrep` search, atomic `mv`/`cp` (including cross-bucket for admins of both), and path-based sharing at `/s/<bucket>/<path>`. |
| **Obsidian** | On-the-fly **Markdown rendering** (GFM), inline **TipTap + Yjs collaborative editing** for shared docs (preserving YAML frontmatter and images), and a text/code editor with preview and raw views. |
| **Firebase** | **Zero-build HTML + SQLite apps.** Put `index.html` next to `data.sqlite` and Stache gives the page same-origin auth, `/api/fs/sqlite/query`, `/api/fs/sqlite/exec`, `/api/access`, CSRF protection, and optimistic locking (`expected_sha256` / `If-Match`). |
| **Agent-Native** | Remote **Streamable HTTP MCP** (`/mcp`) with OAuth 2.1 + PKCE or Bearer tokens, transactional **JavaScript scripting** (`fs` + `sqlite` + `csv` + native `JSON`), `/llms.txt`, and an **embedded `stache-apps` skill** served over both MCP and HTTP so any agent knows how to build polished apps out of the box. |

Everything fails closed: empty `ADMIN_EMAILS` means nobody is an instance admin; empty bucket admin lists and empty share rules deny everyone; MCP never accepts browser cookies.

---

## Build a Live Multi-User App in 60 Seconds

With Stache, an AI agent (or a human) can spin up a real internal tool — a CRM, deal tracker, editorial calendar, or dashboard — without provisioning a server, writing an API, or setting up auth:

1. **Create a SQLite database** inside a bucket (via MCP `sqlite_exec` or HTTP):
   ```bash
   curl -s -X POST https://stache.example.com/api/fs/sqlite/exec \
     -H "Authorization: Bearer $STACHE_TOKEN" \
     -H 'Content-Type: application/json' \
     -d '{
       "bucket": "team",
       "path": "/crm/contacts.sqlite",
       "create": true,
       "sql": "CREATE TABLE contacts (id INTEGER PRIMARY KEY, name TEXT, email TEXT, notes TEXT)"
     }'
   ```
2. **Drop a single `index.html`** next to it at `/crm/index.html` that calls `/api/access`, `/api/fs/sqlite/query`, and `/api/fs/sqlite/exec` (with `X-Stache-CSRF: 1` and `expected_sha256`).
3. **Share `/crm`** to `*@yourcompany.com` (read-only or read & write) and open:
   ```text
   https://stache.example.com/s/team/crm/
   ```

Humans browse and edit in the browser; agents query and update the exact same `contacts.sqlite` over MCP with optimistic concurrency (`409 Conflict` on a stale `sha256`).

> **Automatic agent skill:** every Stache instance serves a complete zero-build HTML + SQLite app guide and starter kit at `GET /skills/stache-apps/SKILL.md` (alias `/guides/apps`), MCP tool `get_guide`, and MCP resource `stache://guides/apps`. Agents discover it automatically — no local skill installation required.

---

## Quickstart (Local)

**Requirements:** Go 1.27+, Node 22+ (only to bundle the embedded UI), and optionally `git` (history) and `rg` (fast search).

```bash
git clone https://github.com/1984vc/stache.git
cd stache

npm ci
npm run build:ui
go build -o stache ./cmd/stache

ADMIN_EMAILS=you@example.com \
DEV_MODE=1 \
PUBLIC_ORIGIN=http://127.0.0.1:8080 \
./stache serve -listen 127.0.0.1:8080 -data ./data
```

Create your first bucket and a bearer token:

```bash
./stache bucket create --data ./data \
  --slug team --title Team --admins '*@example.com'

./stache token create --email you@example.com --name laptop --data ./data
# Least-privilege example: only the team bucket and /crm folder, read/write:
./stache token create --email you@example.com --name crm-agent --scope full --bucket team --prefix /crm --data ./data
```

Sign in locally (dev mode only):

```text
http://127.0.0.1:8080/dev/login?email=you@example.com&next=/
```

For quick local API testing without creating a token, set `STACHE_ADMIN_TOKEN=dev-token`. To test two-origin isolation locally, add `-content-listen 127.0.0.1:8081`.

Run the checks:

```bash
go vet ./...
go test ./...
go test -race ./...
```

---

## Benchmarks

An end-to-end black-box benchmark suite lives in [`bench/`](bench/README.md). It launches an isolated server, seeds buckets, 7k+ files, and 100k-row SQLite CRM databases, then runs 66 correctness/security probes and 70 HTTP, SQLite, JavaScript, MCP, SSE, mixed-load, and git-history scenarios, writing Markdown + JSON reports.

```bash
./bench/run.sh          # full profile (~1 minute on 4 vCPUs)
./bench/run.sh -quick   # reduced iterations, skips slow probe cases
```

Latest run on the 4-vCPU / 7.8 GiB sandbox: **66/66 probes pass, 70 scenarios, 0 request errors across 94,013 requests**. Selected before → after results from the SQLite/request-path performance fixes:

| Scenario | Before | After |
| --- | --- | --- |
| SQLite point query (30.7 MiB DB) | 36.8ms / 188 req/s | **0.73ms / 6.9k req/s** |
| SQLite index range (30.7 MiB DB) | 33.6ms / 197 req/s | **1.19ms / 5.8k req/s** |
| `sqlite_schema` (30.7 MiB DB) | 67.2ms / 342 MiB RSS | **1.78ms / 55 MiB RSS** |
| `stat` 16 MiB file | 23.6ms / 265 MiB RSS | **0.22ms cached / 36 MiB RSS** |
| Delete / move 1 KiB in 7k-file bucket | 3.2ms / 1.9ms | **0.06ms / 0.11ms** |
| Mixed fs + SQLite + MCP (32 workers) | 3.2k req/s | **6.5k req/s** |

See [`bench/FINDINGS.md`](bench/FINDINGS.md) for analysis and residual bottlenecks, plus the [after-fix report](bench/results/bench-after-fixes-20261216.md) and [baseline report](bench/results/bench-baseline-20261216.md).

---

## Production Deployment

### Option A: Release Binary (Linux / macOS)

Download a static binary from [GitHub Releases](https://github.com/1984vc/stache/releases), or build one yourself:

```bash
npm ci && npm run build:ui
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
  go build -trimpath -ldflags="-s -w" -o stache ./cmd/stache
```

Run `stache serve` under systemd (or another supervisor) behind a reverse proxy / Cloudflare Tunnel:

- shell host (`stache.example.com`) → `:8080`
- content host (`content.example.com`) → `:8081`

See [`docs/self-hosting.md`](docs/self-hosting.md) for environment variables, Google OAuth / broker auth, Cloudflare Tunnel, systemd, and CI/CD setup.

### Option B: Docker

Published images are available from GitHub Container Registry:

```text
ghcr.io/1984vc/stache:latest   # plus main, v1.2.3, 1.2, and sha-<commit> tags
```

Tags are built automatically for `linux/amd64` and `linux/arm64` on pushes to `main` and `v*` tags (see [`.github/workflows/docker.yml`](.github/workflows/docker.yml)). Images include `git`, `ripgrep`, `ca-certificates`, and `tzdata`, run as a non-root user, and store all data under `/data`.

**Standalone Docker:**

```bash
docker run -d --name stache -p 8080:8080 \
  -v stache-data:/data \
  -e PUBLIC_ORIGIN=http://localhost:8080 \
  -e ADMIN_EMAILS=you@example.com \
  -e DEV_MODE=1 \
  ghcr.io/1984vc/stache:latest
```

Use `GOOGLE_CLIENT_ID`/`GOOGLE_CLIENT_SECRET` (or broker auth) instead of `DEV_MODE=1` in production, and put TLS/reverse proxy or a tunnel in front. Create your first bucket with:

```bash
docker exec stache stache bucket create --data /data \
  --slug team --title Team --admins 'you@example.com'
```

**Docker Compose + two Cloudflare Tunnels:** the repo also ships [`docker-compose.yml`](docker-compose.yml) pairing **stache** with two outbound `cloudflared` connectors — zero open inbound ports required.

1. Create two tunnels in Cloudflare Zero Trust → Networks → Tunnels:
   - **Shell:** `stache.example.com` → `http://stache:8080`
   - **Content:** `content.example.com` → `http://stache:8081`
2. Configure `.env`:
   ```bash
   cp .env.example .env
   ```
   Set `PUBLIC_ORIGIN`, `CONTENT_ORIGIN`, `ADMIN_EMAILS`, your Google OIDC (or broker) credentials, and `CLOUDFLARE_TUNNEL_TOKEN_SHELL` / `CLOUDFLARE_TUNNEL_TOKEN_CONTENT`.
   *(Google OAuth redirect URI: `${PUBLIC_ORIGIN}/auth/callback`.)*
3. Start (set `STACHE_IMAGE=ghcr.io/1984vc/stache:latest` in `.env` and use `--no-build` to run the published image, or build locally):

   ```bash
   docker compose up -d --build
   ```

The maintainers' [`.github/workflows/deploy.yml`](.github/workflows/deploy.yml) builds, tests, pushes the binary to the `stache` Instabox machine, restarts the service, and saves an Instabox snapshot on every push to `main`.

---

## Connecting AI Agents (MCP & HTTP)

Point Claude, Claude Code, OpenCode, Codex, Cursor, or any MCP client at:

```text
https://<PUBLIC_ORIGIN>/mcp
```

- **Auth:** OAuth 2.1 + PKCE with dynamic client registration (`/.well-known/oauth-protected-resource`, `/.well-known/oauth-authorization-server`), or `Authorization: Bearer stache_…`. Browser session cookies are never accepted on `/mcp`.
- **Token scopes:** `full` tokens can read and write; read-only scopes (`read`, `readonly`, `read-only`, `read_only`) block mutations across HTTP, MCP tools, and collab, and cannot manage tokens or approve devices. Tokens can also be restricted to one bucket and/or path prefix (for example `team` + `/crm`) for least-privilege agents.
- **Agents as teammates:** SQLite audit triggers can call `stache_actor()` / `stache_actor_via()` for tamper-proof attribution; hosted apps subscribe to `GET /api/fs/watch` (SSE) for live human+agent updates; folder-level `AGENTS.md` files teach agents local rules.
- **Discovery:** `GET /llms.txt` (and `/AGENTS.md`) returns the live API guide including the device-login flow and 401 recovery guidance; `GET /cli` serves a zero-dependency Node CLI helper (`login`, single-file `put`/`get`/`ls`, directory sync `clone`/`pull`/`push`/`status`); `GET /skills/stache-apps/SKILL.md` returns the interactive app starter kit.
- **Authentication:** agents without a token need human approval: run `POST /api/device/start`, immediately show the returned `verification_uri` (already includes `?code=`) + `user_code` to the user, and poll `POST /api/device/poll` until they receive `access_token` (`Authorization: Bearer stache_...`). Codes expire after 10 minutes; `authorization_pending` means keep waiting, while `expired_token`/`invalid_grant` requires a new flow. The `/cli` helper automates this with `stache login [origin]`; `401` API responses state that human approval is required and include the device-login and MCP OAuth recovery hint plus `WWW-Authenticate` metadata. Tokens are stored per site origin in `~/.config/stache/config.json`; an unkeyed legacy `~/.config/stache/token` is never used automatically and can be imported explicitly with `stache profile import <name> <origin>`.
- **Directory sync & single files:** save `/cli` as `stache.mjs`, run `stache login`, then `stache put ./local.md team:/reports/local.md` / `stache get team:/reports/local.md` / `stache ls team:/`; for directories use `stache clone team:/crm ./crm`, edit locally, and `stache push -m "message"`. Push uploads only the delta guarded by `expected_revision` (`POST /api/fs/sync`); if upstream changed, push fails with `409` so you must `stache pull` to merge first (same-file conflicts are saved as `<file>.remote` and block push until merged and deleted).
- **Multiple Stache servers:** named profiles live in `~/.config/stache/config.json` alongside a `tokens` map keyed by site origin; create them with `stache login [origin]` or `stache profile set <name> <origin> <token> [bucket]` (for example `work` and `personal`), switch with `-p <name>` or `stache profile use <name>`, and run `stache profile mcp` to generate multi-server MCP config. Tokens are only sent to their recorded origin (explicit `-p` overrides clone state; a mismatched `STACHE_ORIGIN` fails clearly), clones remember their server/profile automatically, and each server advertises its `STACHE_NAME` + `PUBLIC_ORIGIN` in MCP `serverInfo`, `instructions`, and `list_buckets`.

### MCP Tools & Resources

| Group | Tools / Resources |
| --- | --- |
| **Guides & Skills** | `get_guide` (`topic: "apps"`), MCP resource `stache://guides/apps`, `get_context` *(ancestor `AGENTS.md` discovery)* |
| **Buckets** | `list_buckets`, `create_bucket`, `update_bucket` |
| **Filesystem** | `ls`, `stat`, `mkdir`, `mv`, `cp`, `rm` *(cross-bucket `mv`/`cp` when admin of both)* |
| **Files & Search** | `read_file`, `write_file`, `edit_file`, `glob_files`, `grep_files`, `run_js` |
| **SQLite** | `sqlite_query` *(live or historical `sha`)*, `sqlite_exec` *(auto-transactional, FK on, `RETURNING`, `expected_sha256` CAS)*, `sqlite_batch` *(atomic multi-statement/row-level locking)*, `sqlite_diff` *(semantic schema/row history diff)*, `sqlite_schema` *(one-call introspection)* |
| **Sharing** | `share_directory` *(directory or single file)*, `update_share`, `get_share`, `list_shares`, `unshare_directory` |
| **State & Comments** | `get_state`, `put_state`, `patch_state`, `reset_state`, `list_comments`, `add_comment`, `resolve_comment` |

Every bucket-scoped tool takes a `bucket` argument. Metadata lives under `.stache/` and is readable by bucket admins through the filesystem APIs but never exposed publicly.

#### Transactional JavaScript example (`run_js`)

Multi-file and SQLite mutations commit together or roll back atomically on error/conflict. Scripts run as a strict function body with synchronous host globals `fs`, `sqlite`, `csv`, `print`, and `console` (plus native `JSON`); return a JSON-serializable result with `return`:

```js
sqlite.exec("/crm/contacts.sqlite",
  "INSERT INTO contacts (name, email) VALUES (?, ?)", ["Grace", "grace@example.com"]);
const rows = sqlite.query("/crm/contacts.sqlite", "SELECT count(*) AS n FROM contacts");
fs.write("/crm/summary.md", "# CRM\n\nTotal contacts: " + rows.rows[0][0] + "\n");
return rows.rowCount;
```

`sqlite.query(...)` returns `{columns, rows, rowCount, truncated}`, `sqlite.exec(...)` returns `{rowsAffected, lastInsertRowid, sha256, size}` (plus `columns/rows/rowCount/truncated` with `RETURNING`), and `sqlite.tables(...)` returns an array of names. Host functions throw a JS `Error` on failure, so wrap in `try`/`catch` if you need to handle errors in-script. No Node APIs, modules, timers, network, or arbitrary host filesystem access are exposed.

---

## Filesystem Layout

```text
<data>/
  .stache/app.db                  instance auth DB (sessions, tokens, OAuth 2.1)
  team/                           independent bucket
    .git/                         auto-committed history for this bucket
    .gitignore                    ignores runtime SQLite DBs and temp files
    .stache/bucket.json           bucket title, description, admin rules
    crm/
      index.html                  hosted zero-build app at /s/team/crm/
      vc.sqlite                   ordinary SQLite file on disk
      .stache/
        share.json                share metadata (first share in this directory)
        shares/<slug>.json        additional overlapping/coexisting shares
        state.db                  per-share JSON state, comments, Yjs collab tables
  personal/                       separate bucket with its own admins & git history
```

- **Plain files are the source of truth.** There is no separate index to synchronize; shares and metadata live in `.stache/` next to the files they describe.
- **Hidden/protected paths:** `.stache/` is never exposed publicly or in non-admin listings; `.git/`, symlinks, `.env`, `.dev.vars`, and `.npmrc` are rejected everywhere.
- **Clean URLs:** workspace paths live at `/<bucket>/<path>`; shared views live at `/s/<bucket>/<path>` (`?view=files` forces a directory listing, `?raw=1` returns raw bytes on the content origin; on split-origin deployments the shell origin redirects `?raw=1` through `/api/open`).
- **Raw downloads:** `GET /api/fs/file?bucket=<bucket>&path=<path>` streams the exact file bytes for direct downloads (`HEAD`, `Range`, `ETag`; Bearer token or viewer/session cookie on the matching origin). Prefer raw HTTP downloads for large or binary files; MCP `read_file` returns text/JSON.
- **Directory sync:** `GET /api/fs/tree?bucket=<bucket>&path=<dir>` returns a recursive file manifest (`files` with per-file sha256/size plus a `revision`); `POST /api/fs/sync` applies atomic `put`/`delete` batches guarded by `expected_revision` and returns the new manifest. The `/cli` helper wraps this as `clone`, `pull`, `push`, and `status` plus `login`, `put`, `get`, and `ls`, keeping local sync metadata in `.stache/sync.json`.
- **Sharing:** a share covers a directory and its whole subtree, or a single file when metadata sets `"file": "report.md"` (siblings stay private via that share). Shares are additive grants: multiple file shares can coexist in one folder and parent/child shares may overlap; access is the union of covering shares, and a single-file share can be expanded to its containing folder with `POST /api/shares/{slug}/expand` while keeping old links valid. Internal API slugs are auto-generated with a 12-char base36 suffix (admins can override). Public shares also receive an unguessable 12-char base36 token appended as `?share=<token>` (public viewer/API requests require it; valid visits set a share cookie so relative links and apps keep working). Public share pages emit Open Graph/Twitter link preview metadata and a generated 1200×630 preview card (`/og/{bucket}`); Markdown previews take their title from the first heading (or frontmatter/custom share title) and description from the first paragraph. Access is Public or Restricted (signed-in members, email globs, roles) and either Read-only or Read & write. Signed-in bucket admins can see all shares across their spaces at `/shares`.
- **SQLite safety:** queries are read-only, writes run inside an automatic transaction, and the SQLite authorizer blocks `ATTACH`/`DETACH`, `load_extension`, unsafe pragmas, embedded transaction statements, and `VACUUM INTO`.

---

## Configuration Reference

Environment variables (flags: `-listen`, `-content-listen`, `-data`, `-public-origin`, `-content-origin`, `-dev`, `-admin-token`):

| Variable | Default | Purpose |
| --- | --- | --- |
| `STACHE_LISTEN` | `127.0.0.1:8080` | Shell / admin / MCP bind address |
| `STACHE_CONTENT_LISTEN` | *(empty)* | Optional second bind address for the content origin |
| `STACHE_DATA_DIR` | `./data` | Root data directory |
| `PUBLIC_ORIGIN` | `http://127.0.0.1:8080` | Shell origin (links, OAuth redirects, CSRF checks, CSP `frame-ancestors`) |
| `CONTENT_ORIGIN` | `PUBLIC_ORIGIN` | Separate content origin to isolate shared HTML |
| `ADMIN_EMAILS` | *(empty)* | Comma-separated instance admin email globs (create buckets, manage users) |
| `SESSION_SECRET` | *(auto-generated)* | Fixed signing secret for sessions/view grants/state (persisted in `app.db` if omitted) |
| `GOOGLE_CLIENT_ID` / `GOOGLE_CLIENT_SECRET` | *(empty)* | Google OIDC login |
| `GOOGLE_HOSTED_DOMAIN` | *(empty)* | Restrict Google login to a Workspace domain |
| `AUTH_BROKER_URL` / `AUTH_BROKER_ISSUER` / `AUTH_BROKER_CLIENT_ID` / `AUTH_BROKER_SECRET` | *(empty)* | Broker-mode SSO with role claims |
| `DEV_MODE` | `0` | Enables `/dev/login` (local development only) |
| `STACHE_ADMIN_TOKEN` | *(empty)* | Static admin bearer token (local testing only) |
| `STACHE_GIT_HISTORY` | `1` | Set `0` to disable per-bucket git auto-commits |
| `OPENROUTER_API_KEY` | *(empty)* | Optional OpenRouter API key for the admin-only markdown editor AI assistant and TTS listener (empty disables both) |
| `OPENROUTER_MODEL` | `deepseek/deepseek-chat` | Model forced by the server for all editor AI requests |
| `OPENROUTER_TTS_MODEL` | `google/gemini-3.8-flash-tts` | Text-to-speech model used by Markdown Listen |
| `OPENROUTER_TTS_VOICE` | `Rasalgethi` | Voice passed to the TTS model |
| `OPENROUTER_TTS_INSTRUCTIONS` | `British BBC accent` | Optional delivery instructions passed to the TTS model |
| `OPENROUTER_BASE_URL` | `https://openrouter.ai/api/v1` | OpenAI-compatible upstream base URL |
| `OPENROUTER_MAX_TOKENS` | `4096` | Maximum completion tokens per editor AI request |

CLI commands built into the binary: `stache serve`, `stache bucket create|list`, `stache token create`, `stache version`.

---

## HTTP API Overview

Routes on the **shell origin** (and shared by the content origin where noted):

```text
# Discovery & Health
GET  /health
GET  /llms.txt, /AGENTS.md, /cli, /skills/stache-apps/SKILL.md, /guides/apps, /robots.txt, /favicon.svg

# Auth & OAuth 2.1
GET  /auth/login, /auth/callback          POST /auth/logout
GET  /api/auth/me
GET|POST /api/tokens, DELETE /api/tokens/{id}
POST /api/device/start, /api/device/poll, /api/device/approve
GET  /.well-known/oauth-protected-resource, /.well-known/oauth-authorization-server
POST /oauth/register, /oauth/authorize, /oauth/token, /oauth/revoke
POST /mcp                                 Bearer-only Streamable HTTP MCP

# Buckets
GET|POST /api/buckets, GET|PATCH|DELETE /api/buckets/{bucket}

# Editor AI & Markdown TTS (shell origin only, instance admins only)
GET  /api/ai/status                                    {enabled, model, tts, ttsModel, ttsVoice}
POST /api/ai/chat                                      SSE proxy to OpenRouter with TipTap tools
POST /api/ai/tts                                       streaming OpenRouter TTS (audio/mpeg)

# Filesystem, SQLite & JavaScript (bucket-scoped)
GET  /api/access?bucket=team&path=/dir
GET  /api/fs/list?bucket=team&path=/
GET  /api/fs/stat?bucket=team&path=/file
GET|HEAD|PUT /api/fs/file?bucket=team&path=/file    If-Match / If-None-Match CAS, Range
GET  /api/fs/read?bucket=team&path=/file            windowed text read (url, line numbers, auto outline, binary guard)
POST /api/fs/edit                                    atomic multi-hunk search-and-replace + unified diff
GET  /api/fs/glob?bucket=team&pattern=**/*.md       glob files newest-first ({path, size, updatedAt, url})
GET  /api/fs/tree?bucket=team&path=/dir              recursive file manifest + sha256 + revision
POST /api/fs/sync                                    atomic delta push guarded by expected_revision
POST /api/fs/dir, /api/fs/move, /api/fs/copy, /api/fs/js
DELETE /api/fs?bucket=team&path=/x&recursive=1
POST /api/fs/sqlite/query, /api/fs/sqlite/exec      live/historical query, CAS/FK/RETURNING
POST /api/fs/sqlite/batch                           atomic statements + RETURNING
POST /api/fs/sqlite/diff                            semantic diff (bucket admin, shell)
GET  /api/fs/sqlite/schema                          schema metadata
GET  /api/fs/watch?bucket=team&path=/crm            SSE live change stream

# Shares, State, Comments, Collab, Search & History
GET|POST /api/shares, GET|PATCH|DELETE /api/shares/{slug}
GET  /s/{bucket}/{path}                             viewer (?raw=1, ?view=files; public shares use ?share=token)
GET  /api/open?next=/s/...                          shell → content open handshake
GET|PUT|PATCH|DELETE /api/stashes/{slug}/state
GET|POST /api/stashes/{slug}/comments, PATCH /api/stashes/{slug}/comments/{id}
GET  /api/stashes/{slug}/collab                     WebSocket (TipTap + Yjs)
GET  /api/search?bucket=team&q=...&path=/...
GET  /api/history?bucket=team, POST /api/history/commit, GET /api/history/show, GET /api/history/diff, POST /api/history/restore
```

The **content origin** serves `/s/*`, `/api/access`, path-scoped `/api/fs/*` (including `sqlite/query`, `sqlite/exec`, `sqlite/batch`, `sqlite/schema`, `/api/fs/watch` SSE), `/api/search`, `/_assets/location.js`, favicon/robots, and the `/_open` handshake. It does not expose bucket management, shares, tokens, MCP, `sqlite/diff`, history, or state APIs.

Cookie-authenticated mutations require a matching `Origin` and `X-Stache-CSRF: 1`. Bearer-token requests do not need CSRF headers. See [`docs/api.md`](docs/api.md) for request/response bodies and errors.

---

## Security

- **Content isolation:** set `CONTENT_ORIGIN` and `STACHE_CONTENT_LISTEN` so shared HTML runs on a different origin from the session cookie. Signed `stache_view` grants are scoped to one bucket + path prefix and expire after one hour.
- **SQLite sandboxing:** isolated pure-Go driver with per-connection authorizers; no `ATTACH`, extension loading, unsafe pragmas, nested transactions, or writes in query mode.
- **Auth hardening:** sessions are stored hashed at rest; OAuth redirect URIs are validated; dynamic client registration is rate-limited; OAuth consent forms use signed expiring CSRF tokens; collab WebSockets check `Origin`.
- **Fail-closed access:** bucket admins, share rules, token scopes, and view grants are checked on every API, viewer, and MCP call.

See [`SECURITY.md`](SECURITY.md) for the threat model and reporting process.

---

## Documentation

- [`docs/architecture.md`](docs/architecture.md) — how the binary, storage, auth, SQLite, JavaScript, collab, and content origin fit together
- [`docs/filesystem.md`](docs/filesystem.md) — buckets, paths, shares, CAS, SQLite, JavaScript, search, and git history
- [`docs/buckets.md`](docs/buckets.md) — bucket/share permission model and metadata formats
- [`docs/api.md`](docs/api.md) — HTTP API, auth, MCP tools, and errors
- [`docs/self-hosting.md`](docs/self-hosting.md) — systemd, Docker Compose, Cloudflare Tunnel, Google OAuth, CI/CD

## License

MIT — see [`LICENSE`](LICENSE).
