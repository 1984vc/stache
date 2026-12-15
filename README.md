# stache

[![ci](https://github.com/1984vc/stache/actions/workflows/ci.yml/badge.svg)](https://github.com/1984vc/stache/actions/workflows/ci.yml)
[![license: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

### **Firebase + Obsidian + Dropbox — built for humans and AI agents.**

**stache** is a single, CGO-free Go binary backed by plain files on disk. Drop Markdown notes, folders, SQLite databases, and single-file HTML apps into independent **buckets**, share any path at a clean URL (`/s/<bucket>/<path>`), and let humans and AI agents collaborate on the exact same files and databases in real time.

No external database. No build pipelines for hosted apps. No cloud lock-in.

---

## Why Stache?

Most tools force you to choose between a human workspace and an agent backend. Stache unifies both around a real filesystem:

| Pillar | What Stache gives you |
| --- | --- |
| **Dropbox** | Independent filesystem **buckets** (`team`, `personal`, …) with their own admins, per-bucket auto-committed **git history**, fast `ripgrep` search, and path-based sharing (`/s/<bucket>/<path>`). |
| **Obsidian** | On-the-fly **Markdown rendering** (GFM tables, frontmatter titles), inline **TipTap + Yjs collaborative editing** (preserving YAML frontmatter & images), and an inline code editor. |
| **Firebase** | **Zero-build HTML + SQLite apps.** Put `index.html` next to `data.sqlite` and Stache gives the page automatic same-origin auth, `/api/fs/sqlite/query`, `/api/fs/sqlite/exec`, `/api/access`, and optimistic locking (`expected_sha256`). |
| **Agent-Native** | Remote **Streamable HTTP MCP** (`/mcp`) with OAuth 2.1 + PKCE, transactional **Lua scripting** (`fs` + `sqlite` + `json` + `csv`), `/llms.txt`, and an **embedded `stache-apps` skill** served over both MCP and HTTP so any agent knows how to build polished apps out of the box. |

```text
                    ┌──────────────────────────────────────────┐
  Humans (browser) ─┤  Shell origin (stache.example.com)       │
  Agents (MCP/API) ─┤  • Workspace UI (Spaces + Artifacts)     │
                    │  • /mcp (Bearer-only, OAuth 2.1 + PKCE)  │
                    │  • /llms.txt & /skills/stache-apps/      │
                    └────────────────────┬─────────────────────┘
                                         │
                  ┌──────────────────────┴──────────────────────┐
                  │  Plain filesystem (<data>/<bucket>/...)     │
                  │  • Independent buckets + per-bucket .git/   │
                  │  • Ordinary *.sqlite databases              │
                  │  • Hidden .stache/ (share.json + state.db)  │
                  └──────────────────────┬──────────────────────┘
                                         │
                    ┌────────────────────┴─────────────────────┐
  Shared links ─────┤  Content origin (content.example.com)    │
  Hosted HTML apps ─┤  • Isolated /s/<bucket>/<path> viewer    │
                    │  • Same-origin /api/fs/* & /api/fs/sqlite│
                    │  • Public, members, email globs, or roles│
                    │  • Read-only or Read & Write shares      │
                    └──────────────────────────────────────────┘
```

Two-origin separation keeps untrusted shared HTML isolated from your admin session while still letting hosted apps query and update SQLite on their own origin using the viewer's scoped permission grant.

---

## Build a Live Multi-User App in 60 Seconds

With Stache, an AI agent (or a human) can spin up a real internal tool—a CRM, deal tracker, editorial calendar, or dashboard—without provisioning a server, writing an API, or setting up auth:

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
2. **Drop a single `index.html`** next to it at `/crm/index.html` that calls `/api/fs/sqlite/query`, `/api/fs/sqlite/exec` (with `X-Stache-CSRF: 1` and `expected_sha256`), and `/api/access`.
3. **Share `/crm`** to `*@yourcompany.com` (read-only or read & write) and open:
   ```text
   https://stache.example.com/s/team/crm/
   ```

Humans browse and edit in a fast dark-mode web app; agents query and update the exact same `contacts.sqlite` over MCP with optimistic concurrency (`409 Conflict` on stale `sha256`).

> **Automatic Agent Skill:** Every Stache instance serves a complete, zero-build HTML + SQLite app guide and dark-mode CSS/JS starter kit at `GET /skills/stache-apps/SKILL.md` (alias `/guides/apps`), MCP tool `get_guide`, and MCP resource `stache://guides/apps`. Agents connected to your Stache discover it automatically—no local skill installation required.

---

## Quickstart (Local)

**Requirements:** Go 1.27+, Node 22+ (only to bundle the embedded frontend), and optionally `git` (for history) and `rg` (for fast search).

```bash
git clone https://github.com/1984vc/stache.git
cd stache
npm install
npm run build:ui

ADMIN_EMAILS=you@example.com \
DEV_MODE=1 \
PUBLIC_ORIGIN=http://127.0.0.1:8080 \
go run ./cmd/stache serve -listen 127.0.0.1:8080 -data ./data
```

Create your first bucket:

```bash
go run ./cmd/stache bucket create --data ./data \
  --slug team --title Team --admins '*@example.com'
```

Sign in locally (dev mode only):

```text
http://127.0.0.1:8080/dev/login?email=you@example.com&next=/
```

Or mint a personal bearer token for MCP / CLI / `curl`:

```bash
go run ./cmd/stache token create --email you@example.com --name laptop --data ./data
```

For quick local API testing without creating a token, pass `STACHE_ADMIN_TOKEN=dev-token`. To test two-origin isolation locally, add `-content-listen 127.0.0.1:8081`.

---

## Production Deployment

### Option A: Single Static Binary (Linux / VM / Instabox)

```bash
npm ci && npm run build:ui
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o stache ./cmd/stache
```

Run `stache serve` behind systemd + Cloudflare Tunnel (or any reverse proxy) routing your shell host (`stache.example.com` → `:8080`) and content host (`content.example.com` → `:8081`).

### Option B: Docker Compose + Two Cloudflare Tunnels

The repo ships a multi-stage [`Dockerfile`](Dockerfile) and [`docker-compose.yml`](docker-compose.yml) pairing **stache** with two outbound `cloudflared` connectors—zero open inbound ports required.

1. Create two tunnels in Cloudflare Zero Trust → Networks → Tunnels:
   - **Shell:** `stache.example.com` → `http://stache:8080`
   - **Content:** `content.example.com` → `http://stache:8081`
2. Configure `.env`:
   ```bash
   cp .env.example .env
   ```
   Set `PUBLIC_ORIGIN`, `CONTENT_ORIGIN`, `ADMIN_EMAILS`, your Google OIDC (or broker) credentials, and `CLOUDFLARE_TUNNEL_TOKEN_SHELL` / `CLOUDFLARE_TUNNEL_TOKEN_CONTENT`.
   *(Google OAuth redirect URI: `${PUBLIC_ORIGIN}/auth/callback`.)*
3. Start:
   ```bash
   docker compose up -d --build
   ```

---

## Connecting AI Agents (MCP & HTTP)

Point Claude, Claude Code, OpenCode, Codex, Cursor, or any MCP client at:

```text
https://<PUBLIC_ORIGIN>/mcp
```

- **Auth:** OAuth 2.1 + PKCE with dynamic client registration (`/.well-known/oauth-protected-resource`), or `Authorization: Bearer stache_…`. Browser cookies are never accepted on `/mcp`.
- **Discovery:** `GET /llms.txt` (and `/AGENTS.md`) returns the live API guide; `GET /cli` serves a zero-dependency Node CLI helper; `GET /skills/stache-apps/SKILL.md` returns the interactive app starter kit.

### MCP Tools & Resources

| Group | Tools / Resources |
| --- | --- |
| **Guides & Skills** | `get_guide` (`topic: "apps"`), MCP resource `stache://guides/apps` |
| **Buckets** | `list_buckets`, `create_bucket`, `update_bucket` |
| **Filesystem** | `ls`, `stat`, `mkdir`, `mv`, `cp`, `rm` *(cross-bucket `mv`/`cp` when admin of both)* |
| **Files & Search** | `read_file`, `write_file`, `edit_file`, `glob_files`, `grep_files` |
| **SQLite** | `sqlite_query`, `sqlite_exec` *(auto-transactional, `expected_sha256` CAS)* |
| **Scripting** | `run_lua` *(sandboxed `fs`, `sqlite`, `json`, `csv` in one atomic optimistic transaction)* |
| **Sharing** | `share_directory`, `update_share`, `get_share`, `list_shares`, `unshare_directory` |
| **State & Comments** | `get_state`, `put_state`, `patch_state`, `reset_state`, `list_comments`, `add_comment`, `resolve_comment` |

#### Transactional Lua example (`run_lua`)

Multi-file and SQLite mutations commit together or roll back atomically on error/conflict:

```lua
assert(sqlite.exec("/crm/contacts.sqlite",
  "INSERT INTO contacts (name, email) VALUES (?, ?)", {"Grace", "grace@example.com"}))
local rows = assert(sqlite.query("/crm/contacts.sqlite", "SELECT count(*) AS n FROM contacts"))
assert(fs.write("/crm/summary.md", "# CRM\n\nTotal contacts: " .. rows.rows[1][1] .. "\n"))
```

---

## Filesystem Layout

```text
<data>/
  .stache/app.db                  instance auth DB (sessions, tokens, OAuth 2.1)
  team/                           independent bucket
    .git/                         auto-committed history for this bucket
    .stache/bucket.json           bucket title, description, admin rules
    crm/
      index.html                  hosted zero-build app at /s/team/crm/
      vc.sqlite                   ordinary SQLite file on disk
      .stache/
        share.json                access rules (public/members/emails/roles, read/write, CSP)
        state.db                  per-share JSON state, comments, Yjs collab state
  personal/                       separate bucket with its own admins & git history
```

- **Fail-closed everywhere:** Empty `ADMIN_EMAILS` means nobody is an instance admin; empty bucket admins or empty share rules deny everyone.
- **Hidden/protected paths:** `.stache/` is never exposed publicly or in non-admin listings; `.git/`, symlinks, `.env`, `.dev.vars`, and `.npmrc` are blocked everywhere.
- **Clean URLs:** Workspace paths live at `/<bucket>/<path>`; shared views live at `/s/<bucket>/<path>` (`?view=files` forces directory listing, `?raw=1` returns raw Markdown).

---

## Configuration Reference

| Variable | Default | Purpose |
| --- | --- | --- |
| `STACHE_LISTEN` | `127.0.0.1:8080` | Shell / admin / MCP bind address |
| `STACHE_CONTENT_LISTEN` | *(empty)* | Optional second bind address for the content origin |
| `STACHE_DATA_DIR` | `./data` | Root data directory |
| `PUBLIC_ORIGIN` | `http://127.0.0.1:8080` | Shell origin (links, OAuth redirects, CSP `frame-ancestors`) |
| `CONTENT_ORIGIN` | `PUBLIC_ORIGIN` | Separate content origin to isolate shared HTML |
| `ADMIN_EMAILS` | *(empty)* | Comma-separated instance admin email globs |
| `SESSION_SECRET` | *(auto-generated)* | Fixed signing secret (persisted in `app.db` if omitted) |
| `GOOGLE_CLIENT_ID` / `GOOGLE_CLIENT_SECRET` | *(empty)* | Google OIDC login |
| `GOOGLE_HOSTED_DOMAIN` | *(empty)* | Restrict Google login to a Workspace domain |
| `AUTH_BROKER_URL` / `AUTH_BROKER_CLIENT_ID` / `AUTH_BROKER_SECRET` | *(empty)* | Broker-mode SSO with role claims |
| `DEV_MODE` | `0` | Enables `/dev/login` (local development only) |
| `STACHE_ADMIN_TOKEN` | *(empty)* | Static admin bearer token (testing only) |
| `STACHE_GIT_HISTORY` | `1` | Set `0` to disable per-bucket git auto-commits |

---

## HTTP API Overview

```text
# Discovery & Health
GET  /health
GET  /llms.txt, /AGENTS.md, /cli, /skills/stache-apps/SKILL.md, /guides/apps

# Buckets & Auth
GET|POST /api/buckets, GET|PATCH /api/buckets/{bucket}
GET  /api/auth/me, POST /api/auth/logout
GET|POST /api/tokens, DELETE /api/tokens/{id}
POST /mcp                                       Bearer-only Streamable HTTP MCP

# Filesystem, SQLite & Lua (bucket-scoped; path-scoped endpoints also on content origin)
GET  /api/access?bucket=team&path=/dir
GET  /api/fs/list?bucket=team&path=/
GET  /api/fs/stat?bucket=team&path=/file
GET|HEAD|PUT /api/fs/file?bucket=team&path=/file    If-Match / If-None-Match CAS, Range
POST /api/fs/dir, /api/fs/move, /api/fs/copy, /api/fs/lua
DELETE /api/fs?bucket=team&path=/x&recursive=1
POST /api/fs/sqlite/query, /api/fs/sqlite/exec      expected_sha256 CAS

# Shares, Collab, Search & History
GET|POST /api/shares, GET|PATCH|DELETE /api/shares/{slug}
GET  /s/{bucket}/{path}                             rendered viewer (?raw=1, ?view=files)
GET  /api/stashes/{slug}/collab                     WebSocket (TipTap + Yjs)
GET|PUT|PATCH|DELETE /api/stashes/{slug}/state
GET|POST /api/stashes/{slug}/comments, PATCH /api/stashes/{slug}/comments/{id}
GET  /api/search?bucket=team&q=...
GET  /api/history?bucket=team, POST /api/history/commit, GET /api/history/show, POST /api/history/restore
```

## License

MIT — see [`LICENSE`](LICENSE).
