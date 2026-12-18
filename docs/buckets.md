# Buckets, shares, and permissions

stache groups content into independent **buckets**. Sharing is layered on bucket paths as **shares**. This document describes the permission model and metadata formats; see [`docs/filesystem.md`](filesystem.md) for file/API examples.

## Concepts

| Concept | Description |
| --- | --- |
| **Instance admin** | Configured by `ADMIN_EMAILS` (email globs). Can create buckets and manage bucket metadata/admin lists. The static `STACHE_ADMIN_TOKEN` is a local-testing superuser. |
| **Bucket** | A top-level directory under `<DATA_DIR>/<slug>/` with `.stache/bucket.json`, its own admins, git history, and shares. A directory without valid metadata is ignored. |
| **Bucket admin** | Emails/globs or roles listed in `bucket.json`. Has full read/write/delete access inside that bucket, can manage shares and history, and can read `.stache` metadata. |
| **Share** | A grant in `.stache/share.json` or `.stache/shares/<slug>.json` that grants read or read/write access to a directory subtree at `/s/<bucket>/<path>/`, or to a single file when `"file"` is set. Shares are additive and may overlap/nest. |
| **Viewer grant** | A signed content-origin cookie (`stache_view`) for a specific bucket + path prefix, created via the shell `/api/open` → content `/_open` handshake. It never grants `.stache` access. |
| **Token scope** | Personal/OAuth tokens carry a scope. `full` can mutate; read-only aliases (`read`, `readonly`, `read-only`, `read_only`) block writes across HTTP, MCP, collab, and token/device actions. |

## Buckets

- Bucket slugs are lowercase letters/digits/dots/underscores/dashes, 1–64 chars, starting and ending alphanumeric.
- Instance admins create buckets via `POST /api/buckets` or `stache bucket create`; creating requires at least one admin email or role.
- Bucket metadata lives in `<bucket>/.stache/bucket.json`:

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

- `GET /api/buckets` lists buckets where the caller is a bucket admin (or all buckets for the static admin token) and includes `isAdmin` and `canCreate`.
- `GET /api/buckets/{bucket}` and `PATCH /api/buckets/{bucket}` require bucket manager rights (bucket admin or instance admin).
- `STACHE_GIT_HISTORY` (default `1`) enables a git repository in each bucket directory. Auto-commits every 60 seconds plus shutdown snapshot capture all non-ignored files including `.stache/bucket.json` and share metadata; runtime SQLite DBs are ignored.

### Cross-bucket operations

Most operations require a single `bucket` and stay inside it. `move` and `copy` can cross buckets when the caller is a bucket admin of **both** source and destination:

```json
{
  "from_bucket": "team",
  "from": "/crm/export.sqlite",
  "to_bucket": "mdp",
  "to": "/archive/export.sqlite"
}
```

Moving a directory carries its `.stache` metadata (share binding and state database); copying skips `.stache` metadata so copies are not automatically shared. Missing destination parent directories are created. Non-admins with write access can move/copy within a share but cannot move/copy the shared root itself or escape the share.

## Shares

A share is stored beside the shared content at `<shared-dir>/.stache/share.json` (the first share in a directory) or `<shared-dir>/.stache/shares/<slug>.json` (additional overlapping/coexisting shares). Sharing the root `/` puts metadata at the bucket root. For a single-file share, keep metadata in the containing directory and set `"file": "report.md"` (relative to that directory); only that file is readable via that share.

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
  "csp": { "mode": "artifact", "scriptHashes": [], "connect": [], "images": [] },
  "createdAt": "...",
  "updatedAt": "..."
}
```

Key rules:

- **URLs are path-based with a public token:** `/s/<bucket>/<path>/...` for directories and `/s/<bucket>/<path-to-file>` for single-file shares; public shares append `?share=<12-char-base36-token>` (stored as `token` in `.stache/share.json` and returned in `share.url`). Public viewer and API requests require that token (a valid visit sets a share cookie so relative links and apps work); bucket admins can preview clean paths. The share `slug` remains an internal key used by `/api/stashes/{slug}/state`, `/comments`, `/collab`, and share management endpoints; it is auto-generated with a 12-char base36 suffix and admins can override it.
- **Additive, overlapping shares.** Multiple shares can coexist in one folder (for example two single-file shares, or a public file share inside a team folder share). A path is readable/writable when any covering share grants access; shares never subtract access granted by another share. Use `POST /api/shares` with `"new": true` to add a second share on an existing path, and `POST /api/shares/{slug}/expand` to turn a single-file share into its containing folder share while keeping its token and links valid.
- **Subtree access.** Every descendant is covered by the share's access rule and write flag. A single-file share covers only its specified file; siblings and directory listings stay private unless another share covers them.
- **Write permission is explicit.** `access.write: true` lets non-admin readers edit/write/delete files inside the share and run SQLite writes/collab. They cannot delete or move the share root or touch `.stache`.
- **State writes are separate.** `state.write` controls `/api/stashes/{slug}/state` mutations and defaults to the share creator's email. Bucket admins and share writers can also write state.
- **Metadata is admin-readable only.** Story metadata under `.stache/` is hidden from public serving, non-admin listings, search, and view grants. Bucket admins can inspect it via admin filesystem APIs and MCP.
- **Deleting a share leaves files and other shares intact.** `DELETE /api/shares/{slug}` removes only that share's metadata file (`.stache/share.json` or `.stache/shares/<slug>.json`).

### Viewer URL derivation

For `/s/<bucket>/<path>`:

1. Bucket lookup matches slug or title (case-insensitive).
2. Path is validated with normal path rules (no `.stache`, `.git`, symlinks, etc.).
3. Authorization succeeds if the caller is a bucket admin or any covering share allows the caller (union of additive grants; the most specific granting share supplies viewer metadata). Unauthenticated users see a sign-in gate or `401`; authenticated unauthorized users get `403`; public shares without their token return `404` to hide the path.
4. Directories render `index.html`/`index.md`/`index.markdown`/`README.md` or a listing (`?view=files` forces listing). Single-file shares render only their target file. Markdown is rendered on the fly; `?raw=1` returns raw bytes on the content origin (when origins are split, the shell origin's `/s/...?raw=1` redirects through `/api/open`).
5. When origins are split, the shell frames the content origin through `/api/open`; the resulting `stache_view` cookie is scoped to the share's bucket + path and expires after one hour.

## Permission checks

Access is evaluated on every request:

- **Read a path:** allowed if bucket admin, or a covering share's access rule matches the identity (public, authenticated member, email glob, or role). View identities are additionally restricted to their signed bucket + path prefix.
- **Write a path:** allowed if bucket admin, or a covering share has `access.write: true` and the identity matches its access rule (inside the granted prefix for view identities). Read-only token scope always denies writes. `POST /api/fs/sync` requires write access to its sync root and restricts every batch change to that root's subtree.
- **Read/write state:** read follows share read access (or bucket admin). Write requires `state.write` match, bucket admin, or share writer, plus mutation CSRF/scope checks.
- **MCP:** Bearer-only. Actor permissions are the same as HTTP, with read-only scopes blocking all mutating tools.
- **Content origin APIs:** limited to path-scoped FS/SQLite/search/access for the viewer's grant; bucket/share/token/state/history/MCP routes are shell-only.

The static admin token (`STACHE_ADMIN_TOKEN`), when configured, grants instance-admin and bucket-admin access everywhere and is intended only for local testing. It logs a warning at startup.

## CSRF and origins

- Browser session cookies (`stache_session`) and content view grants (`stache_view`) are ambient credentials. Any mutating request using them must send `X-Stache-CSRF: 1` and, if `Origin` is present, match the expected origin (shell origin for shell routes; content origin for content-origin view requests).
- Bearer token requests do not require CSRF headers.
- OAuth consent POSTs use a signed, expiring `csrf_token` bound to the client/redirect/state/challenge fields and check `Origin`.
- WebSocket collab requires `Origin` to match the shell origin.

## Fail-closed defaults

- Empty `ADMIN_EMAILS` means nobody is an instance admin.
- Empty bucket admin lists (and no admin roles) deny bucket access.
- A share with all access flags off and no emails/roles denies everyone except bucket admins.
- Missing or corrupt `bucket.json` removes the bucket from the registry.
- A missing/unreadable share file removes the share; content reverts to admin-only.
- A view grant with a missing/unknown bucket scope is rejected.
- Token read-only scopes deny all mutations, including token management and device approval.

## Example access scenarios

| Actor | Bucket admin? | Share rule | Can read | Can write |
| --- | --- | --- | --- | --- |
| Instance admin not in bucket admins | No | none | No (unless bucket admin) | No |
| Bucket admin | Yes | none | Yes (including `.stache` read) | Yes |
| Authenticated user `*@1984.vc` | No | Restricted email glob, read-only | Yes inside share | No |
| Authenticated user `*@1984.vc` | No | Restricted email glob, write | Yes inside share | Yes inside share (not root, not `.stache`) |
| Anonymous | No | Public, read-only | Yes | No |
| Anonymous | No | Restricted | No (401/gate) | No |
| Read-only Bearer token owned by bucket admin | Yes | — | Yes | No (read-only scope) |
| Content-origin view cookie for `/s/team/crm/` | (email may be admin) | `/crm` share | Only under `/crm` in `team` | Only if share write + CSRF |
