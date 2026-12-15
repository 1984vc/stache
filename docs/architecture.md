# Architecture

stache is deliberately small: one Worker, one R2 bucket, three Durable Object
classes, no external database. This document explains where each part lives and
why.

```text
                        ┌──────────────────────────────┐
   browser/CLI/MCP ────▶│  Worker (stache.example.com)  │
                        │  auth · authz · upload API    │
                        └───────┬──────────────┬───────┘
                                │              │
                    ┌───────────▼───┐   ┌──────▼─────────┐
                    │  R2 bucket    │   │ Durable Objects│
                    │ files +       │   │ state, tokens, │
                    │ latest.json   │   │ registry, Yjs  │
                    └───────────────┘   └────────────────┘
                                │
                        ┌───────▼──────────────────────┐
                        │  content origin (optional)   │
                        │  staches.example.com         │
                        │  untrusted-ish HTML in a     │
                        │  framed shell                │
                        └──────────────────────────────┘
```

## Design rules

1. **R2 is the source of truth.** The Worker holds no content. **The admin
   filesystem is the primary model:** R2 root `/` is a tree of directories
   (`fs/dirs/`) and files (`fs/files/`), and a stache is a share binding
   (`fs/shares/<slug>.json`) on a directory whose entire subtree becomes public
   at `/s/<slug>/`. Staches do not nest. Legacy space-scoped manifests remain
   readable for compatibility.
2. **Upload-only.** No repository, no build step, no checkout. A client sends
   bytes to `PUT /api/stashes/:name/files/:path`.
3. **State is a bonus, not a schema.** Every stache gets one JSON document. The
   platform does not version or migrate its shape; that is the author's job.
4. **One Worker, two hostnames.** The shell and the content origin are the same
   code, selected by `Host`. That keeps cookies, CSP and the state bridge under
   one deployable.
5. **Fail closed.** Empty admin lists, empty access rules, missing space records
   and missing write grants mean nobody.
6. **Spaces first.** Every stache belongs to exactly one space. Personal spaces
   are owner-only; team spaces are admin-managed and read by their access rules.
   Folders organize staches *inside* a space, never across spaces.

## Storage layout

```text
fs/dirs/<path>/meta.json                      directory markers (supports empty dirs)
fs/files/<path>                               file bytes (contentType + sha256 metadata)
fs/shares/<slug>.json                         stache share binding on a directory path
# legacy space-scoped layout remains readable:
spaces/<space>/stashes/<name>/files/<path>    legacy payload files
stashes/<name>/latest.json                    legacy manifest
```

The payload lives under its space so deleting a space can delete one prefix.
The manifest catalog stays flat and name-addressed, so `/s/<name>/` remains an
O(1) lookup and a future cross-space copy can preserve the URL.

A manifest is compiled at upload time:

```json
{
  "schemaVersion": 1,
  "name": "q4-review",
  "space": "1984",
  "title": "Q4 review",
  "kind": "markdown",
  "folder": "robots/vla",
  "entry": "index.html",
  "entryMode": "auto",
  "buildId": "abc123def456",
  "builtAt": "2026-12-10T00:00:00.000Z",
  "files": [
    { "path": "doc.md", "size": 1024, "sha256": "…", "contentType": "text/markdown; charset=utf-8" }
  ],
  "access": { "public": false, "members": true, "emails": [], "roles": [] },
  "state": { "enabled": true, "maxBytes": 262144, "write": null },
  "csp": { "mode": "strict", "scriptHashes": [], "connect": [], "images": [] }
}
```

`space` is required by `isStashManifest`; a manifest without a valid space is
ignored rather than served. The manifest is a **compiled snapshot** of the
rules, not a pointer to a database row. A permission change rewrites it and
applies immediately (with a 30-second Worker cache).

`entry` is the path served at `/s/<name>/`; `entryMode` is `auto` or `pinned`.
In `auto` mode the landing page is a pure function of the file set: root
`index.html`, else the only file, else the only document, else `""` for a
folder view (`kind: "collection"`). A pin is stored so later uploads cannot
silently move a shared link. Manifests written before `entryMode` existed are
read as `auto`.

`folder` is where the stache appears inside its space, up to four levels
(`team/robots/vla`); `""` is the root. It is deliberately **not** part of the
URL: moving a stache rewrites one string on its manifest, leaving its R2
objects, permissions, state document and `/s/<name>/` link untouched. Folders
are projections of the manifests — the registry already caches every
`IndexEntry`, so the tree is built without a second index, and a folder that
holds nothing visible simply does not exist for that viewer.

### Spaces

A space record lives at `spaces/<id>/space.json`:

```json
{
  "schemaVersion": 1,
  "id": "1984",
  "name": "1984",
  "kind": "team",
  "access": { "public": false, "members": false, "emails": ["*@1984.vc"], "roles": [] },
  "allowPublic": true,
  "search": { "enabled": false, "status": "disabled", "syncInterval": 900, "ocr": false },
  "createdAt": "2026-12-11T00:00:00.000Z",
  "createdBy": "mdp@1984.vc"
}
```

- **Personal spaces** (`kind: "personal"`) are provisioned for admins on login
  (and lazily on the spaces API). Their id is
  `personal-<sha256(lowercased email)[0..12]>`, so the address never appears in
  an API id, and their access rule names only the owner. They cannot be deleted.
- **Team spaces** (`kind: "team"`) are created and managed by global admins.
- `allowPublic` is a kill switch: a stache's `public: true` link only works when
  its space also allows public links.
- `loadSpace` mirrors `loadManifest` with a 30-second in-isolate cache, and
  `writeSpace`/`deleteSpaceRecord` invalidate it. A missing or corrupt
  `space.json` fails closed.

All read and write checks go through `shared/permissions.ts`
(`canRead`, `canWrite`, `canWriteState`). Admins read every team stache; a
personal space remains owner-only even for another admin. A future full-access
bot belongs in that one helper, not in a widened `isAdmin`.

Inside a stache, subdirectories are ordinary upload paths (up to 8 segments) and
are browsed with `?view=files`. That is a different layer: one packet with one
URL and one ACL versus many independent staches that each keep their own.

## Durable Objects

| Class | Instances | Purpose |
| --- | --- | --- |
| `StashState` | one per stache | JSON state, audit, and the live Yjs document |
| `TokenStore` | singleton | hashed API tokens, device codes, view-grant HMAC secret |
| `StashRegistry` | singleton | materialised index of `stashes/*/latest.json` and `spaces/*/space.json` |

All three are SQLite-backed. The constructor runs `CREATE TABLE IF NOT EXISTS`
on wake, so schema additions (like the editor tables) reach existing deployments
without a migration step.

`StashRegistry` scans the bucket every 15 seconds and caches both the listing and
the space records; uploads, space writes and deletes also update it directly, so
a new stache or space appears immediately rather than after the next scan. Each
listing entry also carries a compact `files` array (`path`, `size`,
`contentType`) derived from the manifest so `glob_files` needs no R2 reads; if
an older cached entry lacks it, callers fall back to the manifest. A stache
disappears when its manifest disappears.

`StashState` object ids mix in `STATE_GENERATION` (`src/clients.ts`), so a reused
stache name after a bucket wipe cannot inherit old state, audit rows or a stale
collaborative draft.

## Request flow

### Reading a public stache

1. `GET /s/<name>/` hits the Worker.
2. `loadManifest` reads `stashes/<name>/latest.json` (cached briefly), then
   `loadSpace` reads its `spaces/<space>/space.json`.
3. `canRead` sees `space.allowPublic` and `access.public`.
4. The shell page frames the content origin (or serves directly when no
   `CONTENT_ORIGIN` is configured).
5. The content response has a strict CSP and `Cache-Control: private` when the
   stache is gated.

### Reading a private stache

1. The session cookie is verified locally: Google `id_token` against Google's
   JWKS, or the broker JWT against `AUTH_URL/.well-known/jwks.json`.
2. `canRead` requires both space membership and the stache's `members`, email
   globs or roles. Global admins read any team space.
3. Unauthenticated → `401` with an explanation, not a redirect (except a browser
   navigating to the shell, which gets the sign-in flow).
4. Authenticated but not allowed → `403`.
5. Allowed → the shell is served.

### The content-origin handoff

When `CONTENT_ORIGIN` is set, private content is not reachable with just the
session cookie (that cookie is host-only on the shell). The shell:

1. signs a two-minute `open` grant (`{ stash, identity, exp }`) with an HMAC key
   from `EMBED_SECRET` or the `TokenStore`;
2. sets the iframe URL to `https://staches.example.com/_open?t=…&next=/s/<name>/`;
3. the content origin verifies the grant, sets a one-hour `HttpOnly`
   `stache-view` cookie scoped to `Path=/s/<name>/`, and redirects to the file.

The grant and cookie are signed with the same secret, so a content-origin
request never needs to call back to the shell. Public staches skip the handoff.

Uploaded HTML can never read the shell's session cookie: it is a different
origin. It can still call the `Stache.*` bridge, because the shell posts state
results back to the iframe origin explicitly.

## Markdown pipeline

- `shared/markdown.ts` turns markdown into HTML with `markdown-it`, anchors,
  footnotes and task lists, then inlines the doc CSS.
- Front matter `title` / `description` set the manifest title and description.
- `shared/doc.ts` provides the typography and TOC grid used by both uploads and
  editor saves.
- Uploading a `.md` writes the source and renders **next to it**:
  `notes/plan.md` → `notes/plan.html`, `index.md` → `index.html`. Relative `.md`
  links are rewritten to `.html`, matching a static site's pretty URLs.
- The upload and the editor share one publish step
  (`src/markdown-publish.ts`), so `stache push` and the browser produce the same
  bytes.
- Re-uploading the same path keeps the rest of the stache. The title follows the
  markdown heading/front matter; `PATCH` afterwards if you want a different one.

The rendered HTML is stored, not generated on every request. A template change
only reaches a markdown stache when it is re-saved or re-uploaded.

The folder view is generated per request from the manifest; it is not a file in
R2. It lists folders and direct files, hides generated `.html` pages behind
their `.md` source, and links each markdown row to its rendered page.

## Collaborative editor

The editor is admin-only in v1. It runs in the shell (first-party code), never
inside the content iframe.

- **Document** — `StashState` stores a compacted Yjs snapshot in `collab`, the
  append-only update log in `collab_updates`, and a debounced markdown draft in
  `collab_draft`.
- **Transport** — `GET /api/stashes/<name>/collab` upgrades to a WebSocket.
  Binary frames use `y-protocols` framing (`0` sync, `1` awareness); text frames
  are JSON control messages.
- **Seeding** — the first connection the server elects as `seeder` parses the
  `.md` into the Yjs document and uploads the initial state. Concurrent openers
  wait for `seeded` instead of double-seeding. If R2 has no source object, the
  server sends an `error` and never seeds an empty document.
- **Persistence** — every Yjs update is appended to SQLite. A local edit queues a
  debounced markdown snapshot; the DO alarm writes it, re-renders the page next
  to the source and refreshes the manifest. **Done** flushes immediately.
- **Front matter** — stripped before the editor sees the body and re-attached on
  save, so metadata survives a round trip.
- **External writes** — a `PUT …/files/doc.md` bumps `source_sha256`, resets the
  live document and broadcasts `external_update`, so open editors reload onto
  the new content.
- **Compaction** — after 120 update rows the DO compacts the log into the
  snapshot. The update log is not the source of truth; the markdown in R2 is.
- **Scheme** — the browser builds the socket URL from `window.location.protocol`,
  so an https page gets `wss:`. A plain `ws:` would be blocked as mixed content.

## AI Search

Search is **admin-only**. Each searchable space maps to one Cloudflare AI Search
instance over `spaces/<space>/` in the bound namespace
(`ai_search_namespaces`, binding `SEARCH`). Instances are provisioned lazily on
the first upload or search in a space and are idempotent under concurrent
writes.

- `SEARCH_ENABLED=1` plus the binding turns search on. Without both, spaces work
  normally and `/api/search` returns `503`.
- Creation uses `sync_interval: 900`, `cache: false` (mandatory: per-stache ACLs
  differ per caller), hybrid vector + keyword indexing, and optional OCR.
- `/api/search` batches at most 10 `instance_ids` per Cloudflare call, over-fetches
  (`limit * 3`, capped at 50), then re-checks every chunk against the current
  manifest (`space`, file still present, `canRead`) before returning it.
- Markdown sources and their rendered `.html` sibling are deduplicated into one
  hit that opens the rendered page.
- New uploads are eventually consistent (15-minute scheduled sync or a manual
  sync); deleted or narrowed staches disappear immediately via post-filtering.
- Disabling search, or deleting the space, deletes the AI Search instance so the
  extracted text is purged. No public AI Search endpoint is configured.

R2-backed instances need a Cloudflare service API token registered once per
account before runtime `create()` succeeds. Search queries are rate-limited per
identity with an optional Workers Rate Limiting binding (`SEARCH_RATE`).

## Authentication

Two modes, chosen by `AUTH_MODE` or inferred from credentials:

- **google** (default for new deployments) — Authorization Code + PKCE against
  Google. The returned `id_token` is verified locally (RS256 via Google's JWKS),
  checked for issuer, audience, expiry, verified email, nonce and optional
  hosted domain, then stored in an `__Host-stache-session` cookie. No client
  secret is trusted in the browser; the exchange happens in the Worker.
- **broker** — the original 1984 setup: an OIDC-style relying party. The broker
  exposes JWKS, authorize and token endpoints, signs ES256 JWTs with `aud` = the
  stache origin, and can attach `roles` claims. Role-based access rules only work
  in this mode.

Both modes use the same cookie, the same `getSession` contract and the same
identity shape, so the rest of the Worker does not care which one is active.
The provider token is only used during the callback; the browser gets an opaque
`stache_sess_…` id backed by `TokenStore`, so sign-in lasts a month rather than
the provider token's hour.

## Security boundaries

- Session cookie: host-only, `HttpOnly`, `SameSite=Lax`, `Secure` in production,
  thirty days. The id is random; `TokenStore` keeps only its SHA-256.
- API tokens: `stache_` prefix, stored as SHA-256, revocable, 1 hour–90 days.
- Remote MCP (`/mcp`): Bearer-only (no cookie auth), OAuth 2.1 + PKCE (`S256`) +
  DCR backed by `TokenStore`. OAuth access tokens (`stache_mcp_…`, 1 hour) are
  audience-bound to `<origin>/mcp` (rejected on `/api/*`), and refresh tokens
  (`stache_rt_…`, 30 days) rotate on use with family revocation on replay.
  File tools (`glob_files`, `grep_files`, `read_file`, `query_csv`) require
  `stache:read` plus live `canRead`; edits (`edit_file`, `write_file`,
  `edit_csv`) require `stache:write`, admin status and `canWrite`, and route
  through `applyFileChanges` (versions, markdown rendering, registry upsert).
- `grep_files` reads text bodies straight from R2 in parallel batches (no
  secondary search index to sync); `glob_files` uses the registry's cached
  file list. Both skip generated `.html` mirrors of `.md` files.
- CSRF: cookie writes need `X-Stache-CSRF: 1` and a matching `Origin`. Bearer
  writes do not, because a bearer token is not ambient.
- CSP: `default-src 'none'`, inline styles allowed, scripts only by hash or
  same-origin, `frame-ancestors 'none'`, `base-uri 'none'`. `connect-src` is
  `'self'` plus a per-stache allowlist.
- Cache: gated content is `private`; public content may be cached.
- Upload rejection: `.env`, `.dev.vars`, `.npmrc` and similar files never reach
  R2.
- Views grants: HMAC-SHA256 over a compact payload, typed by `kind` and stache,
  so an `open` grant cannot be replayed as a `view` cookie.

## Deliberate trade-offs

- **Same origin by default.** Content and session share an origin unless you set
  `CONTENT_ORIGIN`. Only admins upload in v1, so the content is trusted.
- **Bounded file history, not branches.** Replacing or deleting a path snapshots
  the previous bytes (last 10 versions); edits still replace in place.
- **Optimistic concurrency, not locks.** `If-Match` / `ifMatch` rejects stale
  writes when supplied; without it HTTP uploads are last-write-wins.
  Read-modify-write MCP tools (`edit_file`, `write_file`, `edit_csv`) always
  CAS against the manifest buildId they read: `applyFileChanges` re-reads
  `latest.json` from R2 before mutating and commits the manifest with an R2
  `onlyIf` ETag precondition, returning `409 conflict` if another writer won.
  R2 has no cross-object transaction, so file bodies are written before the
  conditional manifest commit.
- **Stash state is not versioned with files.** Re-uploads leave it alone.
- **Roles are snapshotted on tokens.** Email rules are always live.
- **One device code at a time per terminal.** The first successful poll wins.
- **A title is set once and then owned by the admin.** An upload fills an empty
  title from the document, but a later push never overwrites a rename.

## Source map

```text
src/index.ts            routing, shell/content hosts, assets
src/serve.ts            file serving, path normalization, Range
src/spaces.ts           space loading, personal provisioning, deletion
src/auth/               Google + broker auth, sessions, tokens, OAuth 2.1, view grants
src/api/                device flow, spaces, staches, folders, upload, state, search
src/mcp/                remote MCP server (/mcp), OAuth-aware protocol, file/CSV tools
src/agent-guide.ts      public /llms.txt agent guide
src/cli-script.ts       standalone zero-dependency /cli helper
src/publish.ts          shared file changes, metadata patches, publish core
src/search.ts           Cloudflare AI Search provisioning and query backend
src/durable/             StashState, TokenStore, StashRegistry
src/pages/               layout, home, frame, gate, tokens, activate, error
src/markdown-publish.ts upload/save → markdown render → conditional manifest commit
shared/                 markdown, permissions, manifests, folders, spaces, types,
                        glob, edit, csv, text-files
editor/                 TipTap + Yjs client and provider
scripts/build-editor.mjs  esbuild bundle → src/generated/
tests/                   vitest
```
