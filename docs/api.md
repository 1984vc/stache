# HTTP API

All routes are served by the Worker. `/api/stashes` is the canonical prefix and
`/api/staches` is an alias; the examples below use `/api/stashes`.

## Authentication

Credential families:

| Credential | Header | Notes |
| --- | --- | --- |
| Session cookie | sent by the browser | `__Host-stache-session`; 30-day opaque session, writes need `X-Stache-CSRF: 1` and a matching `Origin` |
| Personal access token | `Authorization: Bearer stache_…` | created at `/settings/tokens` or with the device flow; 30 days by default, 90 max |
| MCP OAuth token | `Authorization: Bearer stache_mcp_…` | 1-hour access token bound to `<origin>/mcp`, or 30-day rotating `stache_rt_…` refresh token; see [Remote MCP](#remote-mcp-mcp) |

A signed-in user is an `Identity`: `{ sub, email, name?, picture?, roles }`.
Tokens snapshot the roles they were created with; email rules are always live.

Device flow:

```bash
# 1. Start
curl -s -X POST https://stache.example.com/api/auth/device \
  -H 'content-type: application/json' \
  -d '{"name":"laptop","ttl_seconds":2592000}'
# → {device_code, user_code, verification_uri, verification_uri_complete, expires_in, interval}

# 2. A human opens verification_uri_complete and approves

# 3. Poll until the token is minted
curl -s -X POST https://stache.example.com/api/auth/device/token \
  -H 'content-type: application/json' \
  -d '{"device_code":"…"}'
# 202 {"status":"pending"} … 200 {"access_token":"stache_…","expires_at":"…"}
```

Codes live ten minutes and are handed out once. The CLI does this for you.

## Route table

| Method | Path | Needs | Purpose |
| --- | --- | --- | --- |
| `GET` | `/health` | none | `{ ok, service, environment }` |
| `GET` | `/llms.txt`, `/AGENTS.md`, `/agents.md`, `/agent.md`, `/agent.txt`, `/.well-known/agent.md`, `/.well-known/llms.txt` | none | Agent guide as markdown |
| `GET` | `/robots.txt` | none | Crawl policy, points at `/llms.txt` |
| `GET` | `/cli` | none | Standalone Node CLI |
| `GET` | `/sdk/v1.js` | none | Browser SDK |
| `GET` | `/auth/login?next=/` | none | Start sign-in (Google or broker) |
| `GET` | `/auth/callback` | none | OAuth callback |
| `GET`, `POST` | `/auth/logout` | none | Clear the session |
| `GET` | `/activate?code=ABCD-EFGH` | session | Approve a device code |
| `POST` | `/activate` | session + CSRF | Approve |
| `GET` | `/settings/tokens` | session | Token management page |
| `POST` | `/settings/tokens` | session + CSRF | Create a token |
| `POST` | `/settings/tokens/:id/revoke` | session + CSRF | Revoke a personal token |
| `POST` | `/settings/tokens/oauth/:id/revoke` | session + CSRF | Revoke a connected MCP OAuth client |
| `GET` | `/.well-known/oauth-protected-resource/mcp` | none | RFC 9728 Protected Resource Metadata for `/mcp` (also at `/.well-known/oauth-protected-resource`) |
| `GET` | `/.well-known/oauth-authorization-server` | none | RFC 8414 OAuth 2.1 Authorization Server Metadata |
| `POST` | `/oauth/register` | none | RFC 7591 Dynamic Client Registration for MCP clients |
| `GET`, `POST` | `/oauth/authorize` | session | OAuth 2.1 + PKCE (`S256`) consent page |
| `POST` | `/oauth/token` | client | Exchange `authorization_code` or rotate `refresh_token` |
| `POST` | `/oauth/revoke` | client | RFC 7009 token and grant revocation |
| `POST` | `/mcp` | bearer | Stateless Streamable HTTP MCP server (JSON-RPC 2.0) |
| `GET` | `/` | none | Signed-in: space switcher and stache index. Anonymous: a sign-in page (markdown for `Accept: text/markdown`) |
| `GET` | `/s/:name/` | view | Entry page in the shell |
| `GET` | `/s/:name/*` | view | Any file in the stache |
| `GET` | `/api/me` | none | `{ signedIn, viewer }` for standalone artifacts and clients |
| `GET` | `/api/fs/list?path=/dir` | admin | List filesystem directory entries |
| `GET` | `/api/fs/stat?path=/x` | admin | File/directory metadata and share status |
| `GET`, `PUT` | `/api/fs/file?path=/x` | admin | Read/stream or write a file |
| `POST` | `/api/fs/dir` | admin | Create directory (`{path}` with parents) |
| `POST` | `/api/fs/move` | admin | Move/rename `{from,to}` |
| `POST` | `/api/fs/copy` | admin | Copy `{from,to,recursive}` |
| `DELETE` | `/api/fs?path=/x&recursive=1` | admin | Delete a file or directory subtree |
| `GET` | `/api/shares` | admin | List shared directories (staches) |
| `POST` | `/api/shares` | admin | Create/update a share on `{path,...}` |
| `GET`, `PATCH`, `DELETE` | `/api/shares/:slug` | admin | Read, update or unshare a stache |
| `GET` | `/api/spaces` | session | Legacy: spaces you can see |
| `POST` | `/api/spaces` | admin | Create a team space |
| `PATCH` | `/api/spaces/:id` | admin | Name, access, `allowPublic`, search state |
| `DELETE` | `/api/spaces/:id?force=1` | admin | Delete an empty team space, or all of its staches |
| `GET` | `/api/spaces/:id/search` | admin | Search index status and counts |
| `POST` | `/api/spaces/:id/search/sync` | admin + CSRF | Trigger a manual index sync (30s cooldown) |
| `GET` | `/api/search?q=&space=&stash=&folder=&limit=` | admin | Permission-filtered AI Search passages |
| `GET` | `/api/stashes` | session | Visible stashes and the folder tree as JSON (`?space=`) |
| `POST` | `/api/stashes` | admin | Create a stache in a space (`space` defaults to `me`) |
| `GET` | `/api/stashes/:name` | view | Metadata (includes `space`, `spaceName`) |
| `PATCH` | `/api/stashes/:name` | admin | Title, description, tags, folder, access, state rules, CSP, landing page |
| `DELETE` | `/api/stashes/:name` | admin | Delete the stache and its objects |
| `POST` | `/api/folders/move` | admin | Rename or move a folder inside one space (`space` required) |
| `PUT` | `/api/stashes/:name/files/:path` | admin | Upload or replace one file |
| `DELETE` | `/api/stashes/:name/files/:path` | admin | Delete one file |
| `GET` | `/api/stashes/:name/state` | view | Read state |
| `PUT` | `/api/stashes/:name/state` | write | Replace state |
| `PATCH` | `/api/stashes/:name/state` | write | RFC 7396 merge |
| `DELETE` | `/api/stashes/:name/state` | write | Reset to `null` |
| `GET` | `/api/stashes/:name/state/audit` | view | Recent writes |
| `GET` | `/api/stashes/:name/state/ws` | view | WebSocket for real-time state updates (used by `Stache.subscribe()`) |
| `GET` | `/api/stashes/:name/collab` | admin | WebSocket (sync + awareness) |
| `POST` | `/api/stashes/:name/collab/flush` | admin | Flush the live editor to R2 |
| `GET` | `/api/stashes/:name/versions` | signed-in + view | Saved versions, newest first |
| `POST` | `/api/stashes/:name/versions` | admin + CSRF | Snapshot one file (`path`) or the whole stache |
| `POST` | `/api/stashes/:name/versions/:id/restore` | admin + CSRF | Restore a version (current bytes are snapshotted first) |
| `GET` | `/api/stashes/:name/versions/:id/files/:path` | signed-in + view | Read one file from a saved version |
| `DELETE` | `/api/stashes/:name/versions/:id` | admin + CSRF | Forget one saved version |
| `GET` | `/api/stashes/:name/comments` | signed-in + view | Review notes and `{ total, open }` |
| `POST` | `/api/stashes/:name/comments` | view + CSRF | Add a note (`{ body, file?, anchor? }`) |
| `PATCH` | `/api/stashes/:name/comments/:id` | view + CSRF | `{ resolved: true \| false }` |
| `DELETE` | `/api/stashes/:name/comments/:id` | author or admin | Delete a note |

`GET /api/stashes` returns:

```json
{
  "stashes": [
    {
      "name": "q4-review",
      "space": "1984",
      "spaceName": "1984",
      "spaceUrl": "/?space=1984",
      "title": "Q4 review",
      "description": "Numbers and next steps",
      "kind": "markdown",
      "folder": "robots/vla",
      "folderUrl": "/?space=1984&folder=robots%2Fvla",
      "tags": [],
      "buildId": "abc123",
      "builtAt": "2026-12-10T00:00:00.000Z",
      "url": "/s/q4-review/",
      "visibility": "private"
    }
  ],
  "spaces": [
    { "id": "1984", "name": "1984", "kind": "team", "allowPublic": true, "count": 1 }
  ],
  "space": "1984",
  "folders": [
    { "path": "robots", "count": 3 },
    { "path": "robots/vla", "count": 2 }
  ],
  "folder": null,
  "signedIn": true,
  "admin": true,
  "viewer": { "email": "you@example.com", "name": "You", "admin": true }
}
```

`?space=<id>` scopes the listing and folder tree to one space; omit it for all
visible spaces. `?space=me` means the caller's Personal space. `folders` only
includes folders that hold at least one stache you may see, with a recursive
count and ancestors included. `GET /api/stashes?space=1984&folder=robots/vla`
returns just that folder's staches (the `folders` tree is still complete). An
invalid folder filter is a `400`, an invisible space is a `404`. Anonymous
callers get a `401`; nothing is listed until sign-in.

## Filesystem API (admins)

The admin filesystem is rooted at `/` in R2. Admins have full access to every
path; non-admins only see shared staches (`/s/<slug>/`). Any directory can be
shared as a stache; sharing exposes its entire subtree with one access rule,
and sharing a directory inside another shared directory returns `409
nested_share` (no nested staches). Storage lives under `fs/dirs/`, `fs/files/`
and `fs/shares/<slug>.json`. See [docs/filesystem.md](filesystem.md) for the
model and examples.

| Method | Path | Purpose |
| --- | --- | --- |
| `GET` | `/api/fs/list?path=/dir` | Entries of a directory |
| `GET` | `/api/fs/stat?path=/x` | File/directory metadata and share status |
| `GET`, `PUT` | `/api/fs/file?path=/x` | Read/stream or write bytes |
| `POST` | `/api/fs/dir` | Create directory `{path}` |
| `POST` | `/api/fs/move` | `{from,to}` |
| `POST` | `/api/fs/copy` | `{from,to,recursive}` |
| `DELETE` | `/api/fs?path=/x&recursive=1` | Delete file or subtree |
| `GET`, `POST` | `/api/shares` | List or create/update a share |
| `GET`, `PATCH`, `DELETE` | `/api/shares/:slug` | Read/update/unshare a stache |

Share fields: `path`, optional `slug`/`exact`, `title`, `description`, `entry`,
`entryMode`, `kind` (`auto|app|markdown|static|file|collection`), `tags`,
`public`, `access`, `state`, `csp`. Public staches keep the `/s/<slug>/...`
URLs, state stays at `/api/stashes/<slug>/state`, and versions/comments resolve
the shared directory by slug.

## Spaces (legacy)

Spaces are the previous top-level container model; existing space-scoped data
and endpoints remain readable, but new work uses the admin filesystem and
directory shares.

- **Personal** (`kind: "personal"`) is provisioned for admins on sign-in and
  lazily on `GET /api/spaces` or `--space me`. It is owner-only, invisible to
  other admins, and cannot be deleted.
- **Team** (`kind: "team"`) is created and managed by global admins. Its access
  rules use email globs and broker roles.
- `allowPublic` is a kill switch for public links: `public: true` on a stache
  only works when its space also allows public links.
- `search` is reserved for AI Search (`enabled`, `status`, `syncInterval`,
  `ocr`); it stays disabled until the deployment configures search.

```json
POST /api/spaces
{ "id": "1984", "name": "1984", "access": { "emails": ["*@1984.vc"] }, "allowPublic": true }
```

Response `201` includes `accessSummary`, `count`, `url` and `deletable`.
`DELETE /api/spaces/:id` refuses a non-empty space (`409`) unless `?force=1`;
the space record is deleted first so a partial failure fails closed. Personal
spaces are never deletable.

## Search (admins only)

AI Search is deliberately **admin-only**: non-admins get `403`, and the UI/CLI
hide it. An admin searches the staches they can read, including their own
Personal space but never another admin's.

```bash
GET /api/search?q=vla+calibration&space=1984&limit=10
GET /api/search?q=board+deck&folder=robots&stash=q4-review-a3f9
```

- `q` is required (max 500 characters); `limit` is 1–50 (default 10).
- Omit `space` to search every space the admin can read (max 50 spaces); pass
  `space=me` for Personal.
- Results contain `space`, `spaceName`, `stash`, `title`, `folder`, `path`,
  `url`, `score` and `snippet`.
- A `.md` hit opens its rendered `.html` page, and the source/rendered pair is
  deduplicated.
- Each space has its own index. New uploads appear after the 15-minute sync or
  `POST /api/spaces/:id/search/sync`; deletes and narrowed access apply
  immediately because every hit is re-checked against the current manifest.
- `GET /api/spaces/:id/search` returns index status/counts; `POST
  …/search/sync` accepts one manual sync per 30 seconds.
- Disabling `search.enabled` on a space deletes its instance so extracted text
  is purged.

Search is off unless the deployment sets `SEARCH_ENABLED=1` and binds an AI
Search namespace (`ai_search_namespaces`). Anonymous callers get `401`; an
admin on a deployment without search gets `503`.

## Folders

Folders organize staches **inside** a space; they are never part of a stache's
URL and never cross spaces. Every stache keeps `/s/:name/` forever, so moving
one never breaks a link, copies R2 objects, or changes its permissions or state
document.

- Paths nest up to **4** levels: `team/robots/vla`.
- Paths are normalized: trimmed, lowercased, accents stripped, and spaces or
  underscores become `-`. Empty string or `/` means the root.
- A folder exists only because a stache is in it; there are no empty-folder
  objects. A folder that only holds staches you may not see is invisible.
- `PATCH /api/stashes/:name` with `{"folder":"robots/vla"}` moves one stache
  within its space; `{"folder":""}` moves it back to the root.
- `POST /api/folders/move` requires `space`, e.g.
  `{"space":"1984","from":"robots","to":"robotics"}`; `to: ""` moves it to the
  root. Every affected stache is depth-checked before the first write, so a
  rename cannot half-apply. A folder move never crosses spaces.
- Permissions and state stay with the stache and are never inherited from a
  folder.

The home page browses a folder with `/?space=1984&folder=robots/vla`. The folder
tree is derived from the manifests the caller may see, so it needs no separate
storage.

## Creating and naming

```json
POST /api/stashes
{
  "space": "1984",            // optional; defaults to "me" (Personal)
  "name": "Q4 review",        // optional; also accepts "seed"
  "title": "Q4 review",
  "description": "Numbers and next steps",
  "tags": ["board"],
  "folder": "team/robots/vla",
  "public": false,
  "exact": false,
  "access": { "members": true, "emails": ["*@example.com"] }
}
```

Response `201`:

```json
{
  "name": "q4-review-a3f9",
  "space": "1984",
  "title": "Q4 review",
  "folder": "team/robots/vla",
  "url": "/s/q4-review-a3f9/",
  "upload": { "method": "PUT", "path": "/api/stashes/q4-review-a3f9/files/<path>" },
  "source": "upload",
  "visibility": "private"
}
```

`space` must be a space the caller can write: an admin's Personal space, or a
team space. An unknown or invisible space is a `404`; a non-admin is a `403`.

Names are **seeds**, not leases. `exact: true` uses the name verbatim only when
it is a valid slug and free; otherwise the request falls back to a suffixed
slug. `exact` applies to an explicit `name`/`seed`; a title-only create always
gets a suffix.

`title` is the label people see; it is not the URL. Set it at create time, or
change it later with `PATCH /api/stashes/:name` and
`{"title": "Robot sim report"}`. An empty title displays the slug. An upload
only fills a title when the stache has none, so a rename is never undone by a
later push.

A new stache is visible to members by default. The creator gets
`state.write.emails = [their email]`; everyone else needs an explicit grant.
Admin rights do not imply state-write rights.

## Uploading files

```bash
PUT /api/stashes/:name/files/assets/logo.png
Content-Type: image/png
Authorization: Bearer …
```

- One file per request; the body is stored as-is.
- Paths may contain folders, up to 8 segments of 128 characters.
- Re-uploading a path replaces that object; other files stay.
- `.md` / `.markdown` is rendered **next to its source** with the doc template:
  `index.md` → `index.html`, `notes/plan.md` → `notes/plan.html`,
  `notes/index.md` → `notes/index.html`. The raw markdown is also served, and
  relative `.md` links in the rendered page become `.html`. Front matter
  `title`/`description` are used while the stache has no title yet.
- `.html` is served as-is; inline script hashes are added to the stache CSP. An
  omitted title is taken from the document's `<title>`.
- Limits: 50 MB per file, 500 files / 500 MB per stache.
- Uploading a `.md` into a stache that already has a live editor document resets
  that document and reloads open editors.
- Deleting a `.md` also deletes the page rendered from it.

Overwrites take an optional compare-and-swap precondition:

```bash
PUT /api/stashes/:name/files/notes.md
If-Match: "abc123def456"
```

`If-Match` accepts the manifest `buildId` (quoted, weak `W/"…"`, or bare). A
stale value returns `409` with the current `buildId` and `builtAt`, so an agent
can re-read instead of clobbering a newer human edit. Uploads without the
header keep the old last-write-wins behaviour.

### Versions

The 10 most recent snapshots are kept per stache, under
`spaces/<space>/stashes/<name>/versions/<id>/` (one `meta.json` plus the
snapshotted files). They are bounded and cheap:

- A snapshot is taken automatically **only when an existing file is replaced or
  deleted** through `PUT`/`DELETE /api/stashes/:name/files/…`, MCP file tools
  (`edit_file`, `write_file`, `edit_csv`, `update_stache`), plus an explicit
  `POST /api/stashes/:name/versions` (the browser's **Save version** button).
  No-op MCP edits return `unchanged: true` and do not create a snapshot.
- The editor never snapshots per keystroke or per debounced save.
- Restoring a version snapshots the current bytes first (reason `restore`), so a
  restore is itself undoable.
- Pruning happens on write; the manifest stays the only stache index.

```bash
GET  /api/stashes/q4-review/versions
POST /api/stashes/q4-review/versions           {"path":"notes.md","label":"before rewrite"}
POST /api/stashes/q4-review/versions/<id>/restore
```

### Comments

Review notes live in the stache's `StashState` Durable Object, not in R2: they
are discussion, not published content. Signed-in readers can read the notes and
add one (never anonymous, even for a public stache); a note may point at a file
(`file`) and a heading or text quote (`anchor`). Resolving/reopening is open to
readers, deleting is limited to the author or an admin. The frame shows a
`Comments (N)` drawer and “Copy for agent” appends the open-note count, so an
agent can pick up review feedback:

```bash
GET   /api/stashes/q4-review/comments
POST  /api/stashes/q4-review/comments  {"body":"Check the ARR chart","file":"notes.md"}
PATCH /api/stashes/q4-review/comments/<id>  {"resolved":true}
```

### Landing page and folder view

A bare `/s/:name/` is derived from the file **set**, not upload order:

```text
pinned entry?            → that path
root index.html?         → index.html
only one file?           → that file
exactly one document?    → that document (a .md lands on its .html)
otherwise                → the folder view
```

Documents are `.md` / `.markdown`, `.html` / `.htm` and `.pdf`. Images, fonts,
CSS, JS and archives never count, and a generated `.html` page is not counted as
a second document next to its `.md` source. A stache with no landing page has
`kind: "collection"`. `/s/:name/?view=files` always opens the folder view, and
every directory with files below it gets the same list instead of a 404.

Pin the landing page when a link must keep showing the same file:

```bash
PATCH /api/stashes/:name
{"entryMode": "pinned", "entry": "report.pdf"}

PATCH /api/stashes/:name
{"entryMode": "pinned", "entry": ""}          # pin the folder view

PATCH /api/stashes/:name
{"entryMode": "auto"}                          # derive it from the files
```

The entry path must exist. A `.md` path is accepted and stored as its rendered
`.html`. `entryMode` defaults to `auto` for manifests created before it existed,
so an ordinary push never silently unpins an admin's choice.

## State

```json
{
  "value": { "known": { "ada": true } },
  "version": 7,
  "updatedAt": "2026-12-09T18:18:33.491Z",
  "updatedBy": "you@example.com"
}
```

- `PUT` replaces the document; `PATCH` applies an RFC 7396 merge patch;
  `DELETE` sets it to `null`.
- The `ETag` is `"v<version>"`. Send `If-Match: "v7"` for compare-and-swap.
- A stale version returns `412` with the current document.
- Cookie-authenticated writes need `X-Stache-CSRF: 1` and a matching `Origin`.
  Bearer writes do not.
- `GET …/state/audit?limit=50` returns the last writes (500 kept).
- Limits: `state.maxBytes` (default 256 KiB, hard max 4 MiB), 120 writes per
  identity per minute.

Browser SDK:

```html
<script src="/sdk/v1.js"></script>
<script>
  const doc = await Stache.get();
  await Stache.update((value) => ({ ...value, votes: (value?.votes ?? 0) + 1 }));
  await Stache.patch({ theme: "dark" });
  const stop = Stache.subscribe((value) => render(value));
</script>
```

`Stache.update(fn)` retries `412` by re-reading and applying `fn` again.

## Errors

| Status | Error codes | Meaning |
| --- | --- | --- |
| `400` | `bad_request`, `invalid_name` | Malformed JSON, bad path or size |
| `401` | `unauthorized` | No credential, or an anonymous listing/search request |
| `403` | `forbidden`, `csrf` | Not an admin, outside the space, no access, no write grant, wrong origin/CSRF |
| `404` | `not_found`, `state_disabled` | Unknown stache, file, space or route |
| `405` | `method_not_allowed` | Wrong method; `Allow` is set |
| `412` | `conflict` | `If-Match` did not match |
| `413` | `too_large` | File or state over the limit |
| `429` | `rate_limited` | State write budget exhausted; back off |
| `500` | `server_error` | Unexpected failure |

A private stache requested without credentials returns `401`, with a markdown /
JSON / HTML body depending on `Accept`. It includes the access rule, the login
URL, the device-auth endpoint and CLI instructions. Files requested by an
anonymous browser are not redirected to a login page.

## Serving behavior

- Paths are decoded and normalized segment by segment; `..`, encoded
  separators, null bytes and backslashes are rejected.
- Directory indexes, markdown pretty URLs (`/s/x/page` → `page.html`), SPA
  fallback and `404.html` work. A directory without `index.html` gets the
  folder view, and `?view=files` forces it everywhere.
- `Range` and `If-None-Match` are supported, so PDFs and video seek.
- HTML staches are served with a strict CSP and external links rewritten to
  open in a new tab.
- In the shell, `/s/:name/?raw=1` serves the file directly (bypassing the frame)
  to signed-in viewers with access.

## Remote MCP (`/mcp`)

`POST /mcp` is a stateless Streamable HTTP MCP endpoint (JSON-RPC 2.0) served
directly by the Worker on the shell origin.

- **Auth:** `Authorization: Bearer …` only (never browser cookies). Accepts
  OAuth 2.1 `stache_mcp_…` tokens bound to `<origin>/mcp`, personal `stache_…`
  tokens, or broker JWTs in broker mode. Unauthenticated `POST`/`GET /mcp`
  returns `401` with `WWW-Authenticate: Bearer realm="stache",
  resource_metadata="<origin>/.well-known/oauth-protected-resource/mcp"`.
- **OAuth 2.1:** Supports RFC 9728 / RFC 8414 discovery, RFC 7591 Dynamic Client
  Registration, Authorization Code + PKCE (`S256`), 1-hour access tokens, and
  30-day rotating single-use refresh tokens (replay revokes the grant family).
  Connected clients can be revoked at `/settings/tokens` or via `POST /oauth/revoke`.
- **Scopes:** `stache:read` and `stache:write`. Scopes only narrow an account's
  live permissions (`canRead`, `canWrite`, `canWriteState`, `isAdmin`).
- **Tools:** `list_spaces`, `list_staches`, `get_stache`, `read_file` (with
  optional 1-based `offset`/`limit` line slicing), `glob_files`, `grep_files`,
  `edit_file`, `write_file`, `query_csv`, `edit_csv`, `search_staches`,
  `publish_stache` (one-shot create + multi-file upload with optional
  `provenance: { agent, sourceUrl }`), `update_stache` (metadata + files +
  `ifMatch`), `delete_stache`, `get_state`, `patch_state`, `list_comments`,
  `add_comment`, `resolve_comment`, `list_versions`, `restore_version`.
- **Agent file tools:** `glob_files` matches file paths from the cached
  `StashRegistry` listing (no R2 body reads; generated `.html` mirrors of `.md`
  are omitted). `grep_files` scans text files directly from R2 in parallel
  (skipping binaries, files over 1 MiB and generated `.html`; up to 400
  candidate files per call, with `truncated` and a hint when narrowed filters
  are needed). `read_file`, `edit_file`, `write_file`, `query_csv` and
  `edit_csv` are permission-checked (`canRead`/`canWrite`) and all writes route
  through `applyFileChanges` with version snapshots, auto-rendered markdown and
  optional `ifMatch` CAS. `glob_files` matching supports `*`, `**`, `?`,
  `[abc]` / `[!abc]` and `{a,b}`; patterns without `/` match basenames, and
  invalid patterns return `bad_request`. `edit_file` uses exact
  `oldString`/`newString` (unique unless `replaceAll: true`), `edits[]`, or
  `append`/`prepend`. `read_file` slices preserve CRLF line endings so copied
  text matches in `edit_file`.
  `query_csv`/`edit_csv` implement generic RFC 4180 CSV (first row is header;
  `edit_csv` supports `addColumns`, `updates` by 1-based data row, `deleteRows`,
  keyed `upsert`, and `append`; delimiter, BOM, line endings and trailing
  newline are preserved; unclosed quotes are rejected as `bad_request`).
  No-op edits return `unchanged: true` without creating a version snapshot;
  `write_file` accepts up to 10 MiB per MCP call.
- **Resources:** `stache://guide` and `stache://{name}/{path}`.

## Live editing (WebSocket)

`GET /api/stashes/:name/collab` upgrades to a WebSocket. It is admin-only and
origin-checked.

- Binary frames use `y-protocols` framing: message `0` is Yjs sync, `1` is
  awareness.
- Text frames are JSON control: `hello`, `seed`, `seeded`, `snapshot`, `flush`,
  `saved`, `external_update`, `error`.
- Exactly one connection may seed a fresh document; concurrent openers wait for
  it. If the underlying `.md` is missing from R2, the server sends an `error`
  instead of seeding an empty document.
- Markdown snapshots are debounced and written to R2 by a Durable Object alarm,
  and flushed immediately on `POST …/collab/flush` (the **Done** button).
- Front matter is stripped before the editor and re-attached on save.
