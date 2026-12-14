# Spaces and AI Search

Spaces are the top-level containers in stache: a personal space for each admin
and team spaces for shared work. Every stache belongs to exactly one space.
Virtual folders still organize staches *inside* a space, and stache URLs stay
flat and permanent (`/s/<slug>/`).

Each searchable space maps to its own Cloudflare AI Search instance over that
space's prefix in the existing R2 bucket.

## Design rules

1. **R2 stays the source of truth.** Space definitions live at
   `spaces/<id>/space.json`; manifests stay at `stashes/<name>/latest.json`.
   `StashRegistry` caches both and self-heals on rescan.
2. **Flat URLs, required space.** Every stache has a required `space` field,
   while its URL remains `/s/<slug>/` with globally unique names and the default
   4-character suffix (`--exact` opts out). No `General` or legacy space.
3. **Space membership is a hard read boundary.** Per-stache access rules only
   narrow visibility inside a space. Explicit `public: true` links bypass space
   membership when the space allows public links (`allowPublic: true`), and are
   never listed publicly.
4. **Admin-only uploads.** Creating, uploading, moving, and deleting staches
   remains admin-only. That keeps the same-origin default safe without requiring
   `CONTENT_ORIGIN`. Non-admins can only read, write app state where
   `state.write` permits, and (later) edit markdown docs explicitly opened for
   collaboration.
5. **Fail closed.** Missing or corrupt `space.json`, empty access rules, and
   unauthenticated listing/search requests all deny access.
6. **Zero anonymous listings.** Unauthenticated `/` renders a sign-in page;
   unauthenticated `/api/spaces`, `/api/stashes`, and `/api/search` return
   `401`. Public staches remain reachable by direct URL (`/s/<slug>/`).

## Storage layout

```text
spaces/<space>/space.json                     # space record (personal or team)
spaces/<space>/stashes/<name>/files/<path>    # stache payload, always
stashes/<name>/latest.json                    # global catalog entry (required `space`)
```

Keeping `latest.json` flat and name-addressed preserves O(1) serving at
`/s/<slug>/`, `stache get <slug>`, view grants, and the registry scan. Moving a
stache between spaces in the future copies its payload prefix and updates
`manifest.space` without breaking its URL.

All payload reads, writes, and deletes route through `manifestBase(manifest)`
(`spaces/${manifest.space}/stashes/${manifest.name}/files`), including:

- `src/serve.ts` (file serving)
- `src/api/upload.ts` (file uploads, file deletes, and `handleDeleteStash`, which
  deletes both `stashes/<name>/latest.json` and `spaces/<space>/stashes/<name>/`)
- `src/markdown-publish.ts` (rendered markdown writes)
- `src/durable/state.ts` (`readSource` for the collaborative editor)

### Space record (`spaces/<id>/space.json`)

```json
{
  "schemaVersion": 1,
  "id": "1984",
  "name": "1984",
  "kind": "team",
  "access": {
    "public": false,
    "members": false,
    "emails": ["*@1984.vc"],
    "roles": []
  },
  "allowPublic": true,
  "search": {
    "enabled": true,
    "status": "pending",
    "syncInterval": 900,
    "ocr": false
  },
  "createdAt": "2026-12-11T00:00:00.000Z",
  "createdBy": "mdp@1984.vc"
}
```

- **Personal spaces** (`kind: "personal"`):
  - Provisioned only for **admins** (non-admins cannot upload, so they only see
    team spaces they belong to).
  - Deterministic opaque ID: `personal-<sha256(email.trim().toLowerCase()).slice(0, 12)>`,
    so email addresses never appear in API IDs or AI Search instance names.
  - Display name `"Personal"`, `access.emails = [ownerEmail]`, strictly
    owner-only.
  - Created idempotently via `ensurePersonalSpace(env, identity)` on login and
    lazily on `GET /api/spaces` or `--space me` (covering `DEV_AUTH`, API
    tokens, and post-wipe logins).
  - Cannot be deleted via the API.
- **Team spaces** (`kind: "team"`):
  - Created and managed by global admins.
  - Slug ID matching `SPACE_ID_RE` (same safe slug rules as stache names,
    disallowing reserved `me` and `personal-*`).
  - Membership uses email globs and broker roles (`CompiledAccess`). Google
    `id_token` carries no groups; Google Groups sync is a later phase.

### Manifest and index additions

`StashManifest` and `IndexEntry` gain a required `space: string` field.
`isStashManifest` rejects manifests without a valid `space`.

## Permission model

All read and write checks go through shared helpers in `shared/permissions.ts`
so future service/bot access (e.g. a full-access bot identity or role) can be
wired in one place.

```ts
canRead(manifest, space, identity, isAdmin) =
  (space.allowPublic && manifest.access.public) ||
  (space.kind === "team" && isAdmin) ||
  (spaceAllows(space, identity) && accessAllows(manifest.access, identity));

canWrite(space, identity, isAdmin) =
  isAdmin && (space.kind === "team" || spaceAllows(space, identity));
```

Key rules:

- **Personal spaces are owner-only.** Even another global admin cannot read or
  write someone else's personal space.
- **Team spaces are admin-managed.** Global admins can read, create, update,
  delete, and move folders in any team space.
- **`members: true` inside a space** means "any member of this space" (not any
  signed-in user). The same applies to `manifest.state.write`: if
  `state.write.members` is true on a public stache inside a team space, writing
  state still requires `spaceAllows(space, identity)`.
- **`allowPublic: false` is enforced on both write and read.** Flipping
  `allowPublic` to `false` on a team space immediately disables existing public
  links in that space as well as blocking new ones.
- **Future bot access.** When a bot needs access to everything (including
  personal spaces), add a single explicit superuser/service check to `canRead`
  and `canWrite` rather than widening `isAdmin`.

### Space caching and revocation

`loadSpace(env, id)` mirrors `loadManifest` with a 30-second in-isolate cache
and explicit invalidation on `PATCH` / `DELETE`. Removing a user from a space
takes effect within 30 seconds on the shell/API (and up to the 1-hour
`stache-view` cookie TTL on the content origin, matching existing manifest ACL
behavior). If `space.json` is missing or unreadable, access fails closed.

## Cloudflare AI Search

AI Search is an **admin-only** feature. It searches passages across the staches
the admin can read (including their own Personal space, never another admin's).
Non-admins get `403` from `/api/search`; search is not exposed to space members.

Cloudflare AI Search indexes an R2 bucket by prefix. Each searchable space gets
its own AI Search instance over `spaces/<space>/` in a single namespace.

### Instance configuration and lazy provisioning

When `SEARCH_ENABLED=1` and the `SEARCH` binding is present:

- New spaces are created with `search.enabled = true` and `search.status = "pending"`.
- The AI Search instance is **provisioned lazily** on the first upload or first
  search in that space, then `space.json` updates to `search.status = "ready"`.
  Provisioning is idempotent (an already-exists/409 response is treated as
  ready) to handle concurrent first writes/searches.
- If `SEARCH_ENABLED` is not set, spaces still work normally and search UI/API
  stay hidden/disabled.

```ts
SEARCH.create({
  id: `space-${space.id}`,
  type: "r2",
  source: env.STACHE_BUCKET_NAME,
  source_params: { prefix: `spaces/${space.id}/` },
  sync_interval: 900, // 15 min (Cloudflare minimum)
  cache: false,       // mandatory: per-stache ACLs differ per user
  index_method: { vector: true, keyword: true },
  reranking: false,
  use_ocr: space.search.ocr,
});
```

- **Cache must stay `false`.** AI Search caches similar queries per instance by
  default, which would leak narrowed per-stache results across users in the same
  space.
- **No public AI Search endpoint.** The Worker binding is the only query path.
- **Retrieval only in v1.** Do not use `chatCompletions()` directly against AI
  Search, because it generates answers before chunks can be post-filtered.

### Query flow (`GET /api/search`)

1. Authenticate (`401` if anonymous) and require an admin (`403` otherwise).
2. Resolve target space(s):
   - If `space` is provided, verify the caller can see it (`404` otherwise) and
     that search is enabled/ready.
   - If omitted ("All spaces"), collect all searchable spaces where the caller
     is a member (or owner of their personal space).
3. Query AI Search in batches of up to 10 `instance_ids` (Cloudflare's per-call
   namespace limit) with `Promise.all`, over-fetching (`Math.min(limit * 3, 50)`)
   so post-filtering and deduplication don't under-fill results. Cap fan-out
   (e.g. 50 spaces max; require `?space=` above that).
4. For each returned chunk:
   - Parse `chunk.item.key` (`spaces/<space>/stashes/<name>/files/<path>`).
   - Load the current manifest and space.
   - Drop the chunk if the manifest is missing, if `manifest.space !== keySpace`
     (stale chunk after a future cross-space move), if `!canRead(...)`, or if
     `<path>` is no longer in `manifest.files`.
   - Apply optional `stash` and `folder` filters.
5. Deduplicate markdown source (`.md`) vs. generated `.html` pairs by
   `(stash, path stem)` and map hits to the served URL
   (`notes/plan.md` → `/s/<name>/notes/plan.html`).
6. Sort merged hits by score and slice to `limit`.
### Sync, purge, limits, and privacy

- **Eventual consistency:** New uploads appear after the 15-minute scheduled
  sync or a manual `POST /api/spaces/:id/search/sync` (30-second Cloudflare
  cooldown). Deletes and narrowed ACLs take effect **immediately** via
  post-filtering.
- **Disable + purge:** Setting `search.enabled = false` deletes the AI Search
  instance so extracted text is purged rather than retained.
- **Service API token:** R2-backed AI Search instances require a registered
  Cloudflare service API token once per account (via dashboard or Wrangler)
  before runtime `SEARCH.create` succeeds.
- **File size limits:** Cloudflare AI Search indexes up to 4 MiB for non-PDF
  files and 10 MiB for text/PDF with OCR. Larger stache uploads (up to 50 MiB)
  still serve normally but are skipped by search.
- **Storage and cost:** AI Search stores extracted text separately from R2.
  Paid Workers plans include 5,000 instances ($0.10/month above 5,000), 10
  GB-month storage, 5M ingestion tokens, and 1k semantic + 1k full-text queries.
  Free plans allow 100 instances.
- **Rate limiting:** `GET /api/search` uses an optional Workers Rate Limiting
  binding (`SEARCH_RATE`). Search is admin-only, which is the first line of cost
  control; sync is admin-only and has a 30-second cooldown.

## API, UI, CLI, and agent guide

### HTTP API

```text
GET    /api/spaces                         401 anon; visible spaces + counts + search state
POST   /api/spaces                         admin creates a team space
PATCH  /api/spaces/:id                     admin updates name, access, allowPublic, search
DELETE /api/spaces/:id[?force=1]           admin deletes empty team space (or all contents with force=1)
GET    /api/spaces/:id/search              search index status/counts
POST   /api/spaces/:id/search/sync         trigger manual sync

GET    /api/stashes[?space=<id>&folder=]   401 anon; stashes + folders (scoped to space if given)
POST   /api/stashes { ..., space }         admin creates stache; defaults to "me" (personal)
POST   /api/folders/move { space, from, to } admin moves folder within one space

GET    /api/search?q=&space=&stash=&folder=&limit=   401 anon; 403 non-admin; filtered passages
```

- Unknown or invisible spaces return `404`, not `403`.
- Deleting a space with `?force=1` deletes `spaces/<id>/space.json` **first**
  (failing closed immediately), then deletes all manifests in that space, all
  R2 objects under `spaces/<id>/`, registry entries, and the AI Search instance.
- `stache push --to <existing>` inherits the stache's space; passing a
  conflicting `--space` returns `400`.

### UI

- **Anonymous `/`:** a clean sign-in page (no staches or spaces listed). A
  non-browser client that asks for markdown still gets `/llms.txt`.
- **Signed-in `/`:** Space switcher (`All spaces`, `Personal` for admins, plus
  visible team spaces) with counts. Selecting a space scopes folders and "New
  doc"; "All spaces" groups cards by space and filters titles across all.
- **Frame header:** `Space / folder` breadcrumb with space chip linking back to
  that space on `/`.
- **Search:** Admin-only. Keep instant client-side title filter; pressing Enter
  opens `/search?q=…&space=…` for AI Search passages with space, folder, file,
  snippet, and score. Never fire AI Search on keystrokes.

### CLI

```bash
stache spaces                                   # list visible spaces, ids, counts, search state
stache ls [--space <id>] [--folders]            # list staches / folders
stache push report.pdf --space 1984 --folder robots/vla
stache push notes.md                            # defaults to --space me (personal)
stache mv <name> <folder>                       # moves folder within the stache's space
stache mv-folder --space 1984 <from> <to>       # moves folder subtree within one space
stache search "vla calibration" [--space 1984] [--json]   # admin-only
```

### Agent guide and MCP

`src/agent-guide.ts` (served at `/llms.txt`, `/AGENTS.md`, etc.) and the MCP
server instructions at `/mcp` lead with spaces before folders:
`list_spaces` → `list_stashes` / `GET /api/stashes?space=<id>` → `publish_stache`
or `push --space <id>`. They also cover the coding-agent tools (`glob_files`,
`grep_files`, `read_file`, `edit_file`, `write_file`, `query_csv`, `edit_csv`),
`ifMatch` CAS, versions/comments, remote OAuth 2.1/Bearer auth, and admin-only
search (eventual consistency: up to 15 minutes for new uploads, immediate for
deletes/ACL changes). `stache mcp` prints the endpoint; the CLI guide is at
`/cli`.

## Legacy removal and reset checklist

Existing alpha staches and links are disposable. Do not add migration shims or
dual-path code.

### Remove during Phase 1

- `space: ""` / optional `space` fallbacks in manifests, registry, and API
- Legacy `stashes/<name>/files/` hardcoded paths (replace with `manifestBase`)
- Old `doc.md` → `index.html` generated-doc cleanup in `src/markdown-publish.ts`
  and `src/api/upload.ts`

### Production reset before the combined Phase 1+2 deploy

1. Add `STATE_GENERATION` (e.g. `"v2"`) to `stateStub` in `src/clients.ts`
   (`idFromName(`${gen}:${name}`)`) so reused exact names cannot inherit old
   `StashState` JSON, audit logs, or Yjs docs.
2. Register the AI Search service API token once for the account (R2-backed
   instances require it). `wrangler`/the dashboard creates it automatically on
   the first R2-backed instance; verify with
   `GET /accounts/<account>/ai-search/tokens`.
3. Delete every AI Search instance in the bound namespace (at least every
   `space-*` instance). A reused space id must not inherit old extracted text.
4. Deploy the combined Phase 1+2 Worker with the `SEARCH` namespace binding and
   `SEARCH_ENABLED=1`.
5. Empty the R2 bucket (`1984-stache`).
6. `StashRegistry` self-heals on next scan; admin personal spaces provision on
   next login or API call with search `pending`, and the first upload provisions
   the AI Search instance.
7. Optionally reset `TokenStore` and re-authenticate CLI tokens.
8. Old `/s/<slug>/` links return `404`; no redirects.
9. Smoke test: sign in as an admin, create a stache, upload a Markdown file,
   sync search, query it, and confirm a non-admin gets `403` from `/api/search`.

## Implementation phases

### Phase 1 — Spaces (clean model, UI, CLI, reset)

- `Space` type and validation (`shared/spaces.ts`), required `space` on
  `StashManifest` and `IndexEntry`
- `loadSpace` / `invalidateSpace`, `ensurePersonalSpace`, `StashRegistry` space
  storage & scan
- Unified `canRead` / `canWrite` in `shared/permissions.ts` (`allowPublic` on
  read + write, personal owner-only, `state.write` space-scoped)
- Route all R2 payload access through `manifestBase(manifest)`
- `/api/spaces` CRUD, `?space=` on `/api/stashes`, required `space` on
  `/api/folders/move`, `401` on anonymous `/api/stashes` and `/api/spaces`
- Anonymous sign-in-only `/`, signed-in space switcher, space management UI,
  frame space chip
- CLI `spaces`, `--space`, updated `mv-folder`, updated `src/agent-guide.ts`
- `STATE_GENERATION` in `src/clients.ts`, legacy cleanup, tests, prod reset

### Phase 2 — AI Search

- `SearchBackend` interface (`CloudflareSearchBackend` + in-memory fake for
  tests), `SEARCH` binding and `SEARCH_ENABLED` env var
- Lazy idempotent instance provisioning on first upload/search, delete instance
  on disable or space deletion
- `GET /api/search` (admin-only, 10-instance batching, over-fetch, post-filter,
  markdown dedupe), `GET /api/spaces/:id/search`,
  `POST /api/spaces/:id/search/sync`
- Search page UI (admin-only), CLI `stache search`, rate limiting, ops/cost/privacy
  docs, prod smoke test

### Phase 3 — Optional polish

- Per-stache `edit` rule for non-admin markdown collaborative editing
- Full-access bot/service identity hook in `canRead`/`canWrite`
- Filtered answer synthesis (retrieve → post-filter → Workers AI)
- Google Groups sync for team space membership
- Copy/move stache between spaces (preserving `/s/<slug>/`)

## Acceptance checks

- Non-member cannot see a team space in `/api/spaces`, `/api/stashes`, folders,
  or `/api/search` (direct requests return `404`).
- An admin cannot read or write another admin's personal space.
- Anonymous `/` shows sign-in; anonymous `/api/spaces`, `/api/stashes`, and
  `/api/search` return `401`; public staches still serve at `/s/<slug>/`.
- Setting `allowPublic: false` on a space immediately blocks public links in
  that space.
- A non-admin gets `403` from `/api/search` even inside a space they belong to.
- A narrowed stache never appears in search results even when AI Search returns
  its chunk.
- A deleted stache disappears from search results immediately via post-filter.
- AI Search `cache` is always `false` and no public AI Search endpoint is
  configured.
- Folder moves require `space` and cannot cross spaces.
