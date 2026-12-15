# stache

[![ci](https://github.com/1984vc/1984-stache/actions/workflows/ci.yml/badge.svg)](https://github.com/1984vc/1984-stache/actions/workflows/ci.yml)
[![license: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

**A self-hosted home for small artifacts.** Upload a file, get a URL, and decide
who can see it. Markdown docs, single-file HTML, PDFs, decks, images — plus a
little JSON state that a bot with a token can read.

No repository, no build step, no checkout. Content lives in Cloudflare R2; the
Worker and its Durable Objects are stateless application code. The project is
used in production at **https://stache.1984.vc**.

```text
client ──token──> Worker ──authz──> R2 (files + manifest)
                              └───> Durable Object (state, live editing)
```

![The stache index](docs/home.png)

## What you get

- **An admin filesystem on R2.** The bucket root is `/`; directories nest
  arbitrarily and files live inside them. Admins get the whole tree; no
  per-directory or per-admin ACLs. Agents use ordinary filesystem tools
  (`ls`, `stat`, `mkdir`, `mv`, `cp`, `rm`, `read_file`, `write_file`,
  `edit_file`, `glob_files`, `grep_files`).
- **Share a directory, get a stache.** Sharing any directory makes it a stache
  at `/s/<slug>/` and exposes its entire subtree — files and nested folders —
  to whoever the share allows. One stache level: subdirectories inside a shared
  directory are not separate staches. Moving a shared directory keeps its
  slug/URL.
- **Apps and docs.** A shared directory can hold markdown docs, images, PDFs
  or a static HTML/JS app with JSON state (`Stache.get/patch/put/subscribe`)
  and CSP config. Markdown is published next to its source (`notes/plan.md` →
  `notes/plan.html`) and relative `.md` links keep working.
- **Agent-first building and sharing.** Filesystem tools plus
  `share_directory`, `update_share`, `unshare_directory`, `list_shares` on MCP,
  the CLI and HTTP API let an agent build files and publish a directory in a
  couple of calls.
- **Private by default.** Share access can be public, members-only, email globs
  (`*@example.com`), roles, or any combination.
- **A JSON document per stache.** CAS (`If-Match`), merge patches, an audit log
  and a browser SDK. Bots can read and write it with a token.
- **Markdown that behaves like an app.** `.md` uploads are rendered with a doc
  template, TOC and typography. Admins can edit in a TipTap multiplayer editor
  backed by the stache's Durable Object.
- **Admin-only AI Search.** Each space has its own Cloudflare AI Search index.
  Admins can search passages across the staches they can read; every hit is
  re-checked against the current manifest, so deletes and narrowed access apply
  immediately.
- **Remote MCP with OAuth 2.1.** Connect Claude, Claude Code, OpenCode, Codex or
  Cursor to `/mcp` over Streamable HTTP. OAuth 2.1 + PKCE starts automatically
  (or pass a Bearer token). Coding-agent file tools (`glob_files`, `grep_files`,
  `read_file`, `edit_file`, `write_file`) and generic CSV tools (`query_csv`,
  `edit_csv`) let an agent work on stache as a living workspace.
- **Agent-first discovery.** `/llms.txt`, `AGENTS.md`, a standalone `/cli`, a
  remote MCP server at `/mcp`, and a `401` that explains how to authenticate
  instead of redirecting to a login page.
- **Google OAuth built in.** Point it at a Google OAuth client and you are done.
  (An OIDC-style broker mode is also supported for existing SSO deployments.)
- **Runs on Cloudflare's free tier shape.** Workers, R2, SQLite Durable Objects.
  No servers, no database to operate.

![A stache in the shell](docs/stache.png)

## Quickstart (local)

```bash
npm install
cp .dev.vars.example .dev.vars
npm run dev
```

Open <http://localhost:8787> and use the development sign-in:

```text
http://localhost:8787/dev/login?email=you@example.com&next=/
```

`/dev/login` only works when `ENVIRONMENT=development` **and** `DEV_AUTH=1`. A
production deploy cannot be talked into minting a session from a query string.

Upload from the browser, or from the standalone CLI printed at `/cli`:

```bash
mkdir -p ~/.local/bin
curl -fsSL http://localhost:8787/cli -o ~/.local/bin/stache && chmod +x ~/.local/bin/stache
stache login
stache push deck.pdf
```

## Deploy your own

You need a Cloudflare account, a Google OAuth client, and about ten minutes.
[`docs/self-hosting.md`](docs/self-hosting.md) has the detailed version,
including custom domains and a separate content origin.

1. **Log in to Cloudflare and create the bucket.**

   ```bash
   npx wrangler login
   npx wrangler r2 bucket create stache
   ```

2. **Edit `wrangler.jsonc`.** At minimum:

   ```jsonc
   "vars": {
     "AUTH_MODE": "google",
     "ADMIN_EMAILS": "you@example.com",
     "GOOGLE_HD": "example.com",        // recommended: restrict sign-in
     "SIGNIN_EMAILS": "*@example.com"  // or restrict by email glob
   }
   ```

   Empty `ADMIN_EMAILS` means nobody can create anything — that is deliberate.
   Without `GOOGLE_HD`/`SIGNIN_EMAILS`, any verified Google account can sign in.

3. **Deploy once to get your hostname.**

   ```bash
   npm run deploy
   ```

   Wrangler prints the `workers.dev` URL. Sign-in will not work until the
   Google credentials are set, which is expected. Add a custom domain in the
   `routes` block later if you want one.

4. **Create a Google OAuth client.** In Google Cloud Console → APIs & Services →
   Credentials → Create credentials → OAuth client ID → **Web application**.
   Add an authorized redirect URI using the hostname from step 3:

   ```text
   https://<your-worker-host>/auth/callback
   ```

5. **Set the client credentials as Worker secrets.**

   ```bash
   npx wrangler secret put GOOGLE_CLIENT_ID
   npx wrangler secret put GOOGLE_CLIENT_SECRET
   ```

   Secrets take effect on the next request; no redeploy is needed.

6. **Sign in and publish.** Open the deployment, sign in with Google, press
   **New doc**, and share the link.

> **Serving uploaded HTML safely.** By default content is served from the same
> origin as the session. That is fine when only trusted admins upload, which is
> the v1 model. If you want uploaded HTML isolated from the session cookie, add
> a second hostname (`staches.example.com`) and set `CONTENT_ORIGIN`; the shell
> then frames content from that origin.

The maintainers' own deployment uses `wrangler.1984.vc.jsonc` and
`npm run deploy:1984`.

## Using it

### Browser

- `/` — the admin filesystem browser (`/?path=/team/reports`), with directory
  crumb trails, new folder/upload controls, share/unshare controls and links to
  each stache's `/s/<slug>/`. Non-admins see only shared staches available to
  their account; anonymous visitors get a sign-in page.
- `/s/<slug>/` — a shared directory's public stache: landing page/app or folder
  view (including nested paths like `/s/<slug>/q4/notes.html`), with the shell
  toolbar for admins (**Share**, **Files**, **Edit**, **Delete**).
- `/settings/tokens` — personal access tokens for terminals and agents.
- `/search?q=…&space=…` — admin-only AI Search across passages. The home filter
  still matches titles instantly; press Enter to run the index query.

![The multiplayer editor](docs/editor.png)

### CLI

The Worker serves a zero-dependency Node CLI at `/cli`. It stores a 30-day
token in `~/.config/stache/token` and works on Linux, macOS and WSL (Node 18+).

```bash
stache login                  # device flow: approve in the browser
stache whoami                 # account and admin status
stache mcp                    # print the remote MCP endpoint and auth options
stache ls /                   # list the filesystem root
stache ls /team/reports/q4    # list a directory
stache stat /team/reports/q4/notes.md
stache mkdir /team/reports/q4
stache put ./packet /team/reports/q4   # upload a local file/folder
stache cat /team/reports/q4/notes.md
stache mv /team/reports/q4 /archive/q4
stache cp /archive/q4 /archive/q4-copy --recursive
stache rm /archive/q4-copy --recursive
stache share /archive/q4 --slug q4-review --title "Q4 review" --public
stache shares
stache unshare /archive/q4     # files remain
stache state q4-review patch '{"votes":1}'
stache search "vla calibration"  # admin-only AI Search
```

Legacy space-scoped commands (`spaces`, `push --space`, `mv-folder`, `files`,
`entry`, `title`, `versions`, `restore`, `comments`) remain supported for old
stashes; new work uses the filesystem and shares.

A bare `/s/<slug>/` serves the landing page derived from the **file set**: a
pinned entry, else root `index.html`, else the only file, else the only
document (`.md`, `.html`, `.pdf`), else the folder view. Assets do not count as
documents, and adding a second document turns the landing page into the list.
Pin an entry when a shared link must keep showing the same cover.

A supplied name is a **seed**, not a lease on the URL: `"LP docs"` becomes
`lp-docs-a3f9`. Use `--exact` (or `"exact":true`) only when a URL must be
stable and is free.

### HTTP API

Everything the UI and CLI do is an HTTP call. Creating, uploading and deleting
need an admin token; reading only needs view access.

```bash
# Mint a token with the device flow (30 days by default)
curl -s -X POST https://stache.example.com/api/auth/device \
  -H 'content-type: application/json' \
  -d '{"name":"laptop","ttl_seconds":2592000}'

# Spaces you can see
curl -s -H "authorization: Bearer $STACHE_TOKEN" \
  https://stache.example.com/api/spaces

# Create a stache in a team space (omit space for Personal)
curl -s -X POST https://stache.example.com/api/stashes \
  -H "authorization: Bearer $STACHE_TOKEN" \
  -H 'content-type: application/json' \
  -d '{"space":"1984","name":"q4-review","exact":true,"title":"Q4 review"}'

# Upload one file
curl -s -X PUT "https://stache.example.com/api/stashes/q4-review/files/deck.pdf" \
  -H "authorization: Bearer $STACHE_TOKEN" \
  -H 'content-type: application/pdf' \
  --data-binary @deck.pdf

# Read or update structured state
curl -s -H "authorization: Bearer $STACHE_TOKEN" \
  https://stache.example.com/api/stashes/q4-review/state
```

See [`docs/api.md`](docs/api.md) for the full route table, state semantics and
error codes.

### Permissions

- **Admins have full access to the entire filesystem.** Every address in
  `ADMIN_EMAILS` (and truthy role in `ADMIN_ROLES` in broker mode) can read,
  write, move and delete anything. There are no admin-vs-admin ACLs or personal
  space boundaries.
- **Sharing is the only access boundary.** A shared directory's `access` rule
  applies uniformly to its entire subtree; there are no per-subdirectory
  permissions.

Inside a share, the rule looks like:

```json
{
  "public": false,
  "members": true,
  "emails": ["*@example.com", "board@example.org"],
  "roles": ["hasDataroomAccess"]
}
```

- **`public: true`** → anonymous visitors can read the shared subtree.
- **`members: true`** → any signed-in user can read it.
- **`emails`** are globs: `*` matches any run, the whole address must match,
  case-insensitive. `*@example.com` is one domain; `*@*.example.com` includes
  subdomains.
- **`roles`** match truthy role claims. Google sign-in has no app roles; broker
  mode does. Use email rules with Google.
- All rules are OR'd. An empty rule list means nobody.

State writes are separate (`state.write` on the share; the creator gets an
email grant by default). Anonymous writes are never allowed. Unshared paths are
invisible to non-admins; admin API/MCP access requires an admin identity.

### State for apps and agents

Each stache has one JSON document, global to the stache and preserved across
re-uploads.

| Method | Path | Needs |
| --- | --- | --- |
| `GET` | `/api/stashes/:name/state` | view |
| `PUT` | `/api/stashes/:name/state` | write — replaces |
| `PATCH` | `/api/stashes/:name/state` | write — RFC 7396 merge |
| `DELETE` | `/api/stashes/:name/state` | write — reset |
| `GET` | `/api/stashes/:name/state/audit?limit=50` | view |

`ETag` is `"v<version>"`; send `If-Match: "v3"` for compare-and-swap. A stale
write gets `412` with the current document. `PATCH` is the friendly option for
concurrent editors. Limits: 256 KiB by default (4 MiB max) and 120 writes per
identity per minute.

Inside a stache, `/sdk/v1.js` exposes `Stache.get/patch/put/update/subscribe`
using the visitor's cookies.

### Agents

Tell a teammate's agent **"use https://stache.example.com to build and publish
this, start at /llms.txt"** and it has everything:

```text
GET  /llms.txt          the guide (also /AGENTS.md, /agents.md, /agent.md, /.well-known/agent.md)
GET  /cli               a zero-dependency Node CLI (stache mcp prints the MCP URL)
POST /mcp               remote MCP server (Streamable HTTP; OAuth 2.1 or Bearer)
GET  /                  the same guide when the client is not a browser
```

MCP clients such as Claude, Claude Code, OpenCode, Codex and Cursor connect
directly to `https://stache.example.com/mcp`; OAuth 2.1 + PKCE discovery is
automatic, and connected clients can be revoked at `/settings/tokens`. Agents
get a regular filesystem (`ls`, `stat`, `mkdir`, `mv`, `cp`, `rm`, `read_file`,
`write_file`, `edit_file`, `glob_files`, `grep_files`, `query_csv`,
`edit_csv`) plus sharing/app tools (`share_directory`, `update_share`,
`get_share`, `list_shares`, `unshare_directory`, state/comments/versions). A
typical app build is `mkdir /apps/tool`, write `index.html`/JS/CSS with
`write_file`, then `share_directory /apps/tool slug=tool kind=app
entry=index.html public=true`. See [`docs/api.md`](docs/api.md#filesystem-api).

A private stache returns `401` — not a redirect — with the access rule, the
device-auth and MCP URLs and copy-pasteable `curl`. A bare `curl` to the origin
gets the markdown guide; a browser still gets the HTML page.

## Configuration

Non-secret values live in `wrangler.jsonc` (`vars`); Google credentials are
secrets.

| Name | Kind | Purpose |
| --- | --- | --- |
| `AUTH_MODE` | var | `google` (default when client credentials exist) or `broker` |
| `GOOGLE_CLIENT_ID` | secret | Google OAuth web client |
| `GOOGLE_CLIENT_SECRET` | secret | Google OAuth web client secret |
| `GOOGLE_HD` | var | Restrict sign-in to one Workspace domain |
| `SIGNIN_EMAILS` | var | Email globs allowed to sign in |
| `ADMIN_EMAILS` | var | Email globs that may manage staches (empty = nobody) |
| `ADMIN_ROLES` | var | Role claims that also grant admin (broker mode) |
| `PUBLIC_ORIGIN` | var | Canonical origin for redirect URIs and links |
| `CONTENT_ORIGIN` | var | Second origin for framed stache content (optional) |
| `STACHE_BUCKET_NAME` | var | Human-readable bucket name for `/health` and docs |
| `SEARCH_ENABLED` | var | `1` turns on admin-only AI Search (requires the `SEARCH` binding) |
| `SEARCH_RATE` | binding | Optional Workers Rate Limiting binding for search queries |
| `AUTH_URL`, `AUTH_ISSUER` | var | Broker mode only |
| `EMBED_SECRET` | secret | Optional fixed HMAC key for view grants |

Local development reads `.dev.vars`; production reads Worker vars and secrets.
The `dev` script rebuilds the editor bundle first, so `src/generated/` does not
need to be committed.

### Broker mode

`stache` started as a relying party of a small self-hosted auth broker. That
contract is still supported: set `AUTH_MODE=broker`, `AUTH_URL`, `AUTH_ISSUER`,
and the broker must expose `/.well-known/jwks.json`, `/oauth/authorize` and
`/oauth/token` (Authorization Code + PKCE, ES256 JWT, `aud` = this origin,
`roles` claim). The 1984 deployment uses this. New self-hosted deployments
should use Google.

## Security model

- Host-only, `HttpOnly`, `SameSite=Lax` session cookie; `Secure` in production.
  It lasts 30 days and holds an opaque id backed by `TokenStore`; the provider
  token never reaches the browser.
- Google `id_token` is verified locally against Google's JWKS, with issuer,
  audience, expiry, verified-email, nonce and optional hosted-domain checks.
- Strict CSP on HTML: no external scripts or fonts, inline scripts allowed only
  by upload-time hash, `frame-ancestors 'none'`, `base-uri 'none'`.
- `connect-src 'self'` plus a per-stache allowlist, so a stache cannot post another
  stache's state to an outside host.
- Cookie writes require `X-Stache-CSRF: 1` and a matching `Origin`. Bearer tokens
  are not ambient credentials and do not need it.
- API tokens are stored as SHA-256 hashes, can be revoked, and expire (30 days
  by default, 90 max).
- The admin filesystem (`/api/fs/*`, `/api/shares*`) is admin-only; non-admins
  can only read shared stache subtrees according to each share's access rule.
  There are no per-admin filesystem ACLs.
- Remote MCP (`/mcp`) is Bearer-only (session cookies are rejected). OAuth 2.1 +
  PKCE + dynamic client registration live in `TokenStore`: 1-hour access tokens
  are audience-bound to `<origin>/mcp`, and 30-day refresh tokens rotate on use
  with replay revocation. Connected clients can be revoked at `/settings/tokens`.
- Read-modify-write MCP tools CAS against the manifest `buildId` (`ifMatch`)
  and commit `latest.json` with an R2 ETag precondition.
- Gated content is `private`, never shared-cacheable.
- `.env`, `.dev.vars`, `.npmrc` and friends are rejected before they reach R2.

Stashes share an origin with the session unless you set `CONTENT_ORIGIN`. Only
admins upload in v1, so content is trusted. See [`SECURITY.md`](SECURITY.md) for
the full model and how to report a vulnerability.

## Development

```bash
npm run dev        # wrangler dev + local R2 and Durable Objects
npm run typecheck  # tsc (Worker + Node sides)
npm test           # vitest
npm run build:editor
```

The editor (`editor/`) is bundled by `scripts/build-editor.mjs` into a
content-hashed asset. `predev`, `pretest`, `pretypecheck` and `predeploy`
rebuild it, so a fresh clone works with the normal scripts.

Repository map:

```text
src/            Worker, auth, API, MCP, pages, Durable Objects
src/fs.ts       R2 filesystem nodes, shares, directory operations
src/mcp/        remote MCP server, protocol and filesystem/share tools
src/agent-guide.ts public /llms.txt guide; src/cli-script.ts /cli
shared/         markdown, permissions, manifests, spaces, glob, edit, csv, text-files
editor/         TipTap + Yjs editor bundle
tests/          vitest
docs/           self-hosting, API, architecture, spaces, screenshots
scripts/        editor build
wrangler.jsonc  default self-hosted config
wrangler.1984.vc.jsonc  maintainers' production config
```

## Docs

- [Self-hosting](docs/self-hosting.md) — Google OAuth, custom domains, content
  origin, Cloudflare Access, MCP and continuous deploy
- [HTTP API](docs/api.md) — every route, MCP/OAuth, state semantics, errors
- [Architecture](docs/architecture.md) — R2 manifests, Durable Objects, the
  shell/content split, the collaborative editor, MCP
- [Filesystem design notes](docs/filesystem.md) — nodes, shares, permissions and agent tooling
- [Earlier spaces/AI Search notes](docs/spaces.md) — historical planning context
- [Agent guide](https://stache.1984.vc/llms.txt) — the live version of what the
  server serves at `/llms.txt`

## Contributing

Issues and pull requests are welcome. Start with
[`CONTRIBUTING.md`](CONTRIBUTING.md). By participating you agree to the
[Code of Conduct](CODE_OF_CONDUCT.md).

## License

[MIT](LICENSE). The name and the hosted deployment at `stache.1984.vc` are the
maintainers'; the code is yours to run.
