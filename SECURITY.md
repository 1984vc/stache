# Security policy

## Reporting a vulnerability

Please **do not open a public issue** for a security problem.

Use GitHub's private vulnerability reporting:
<https://github.com/1984vc/stache/security/advisories/new>.

Include the affected route or file, a reproduction, and what an attacker could achieve. We will acknowledge it, keep you updated, and credit you in the fix unless you prefer otherwise.

## Supported versions

Security fixes land on `main` and are deployed from there. There are no maintained release branches yet.

## Threat model

stache is designed for a team that trusts its instance and bucket admins with content but not with the server's credentials.

### Assets

- **Session cookie** — `stache_session`, `HttpOnly`, `SameSite=Lax`, `Secure` in production, 30 days. Session IDs are stored as SHA-256 at rest.
- **API tokens** — `stache_…` personal tokens and `stache_at_…` / `stache_rt_…` OAuth tokens, stored hashed, revocable, with TTLs and scopes.
- **Bucket content** — plain files under `<DATA_DIR>/<bucket>/`.
- **Share metadata and state** — `.stache/share.json` and `.stache/state.db` inside shared directories.
- **Auth database** — `<DATA_DIR>/.stache/app.db`: sessions, personal tokens, device codes, OAuth clients/codes/tokens, and the signing secret.
- **Secrets** — Google client secret, broker client secret, optional `SESSION_SECRET`, `STACHE_ADMIN_TOKEN`, and deployment credentials (never in the repo).

### Boundaries

- **Sign-in** — Google `id_token` verified against Google's JWKS (issuer, audience, expiry, verified email, nonce, optional hosted domain). Broker mode verifies a JWT against the broker's JWKS. `GOOGLE_HOSTED_DOMAIN` restricts Google sign-in to a Workspace domain.
- **Instance admin** — `ADMIN_EMAILS` gates creating buckets and managing bucket metadata/admin lists. Empty means nobody. Instance admin does not automatically grant bucket content access.
- **Bucket admin** — `bucket.json` emails/roles grant full access inside that bucket and `.stache` metadata read. Fail closed when metadata is missing/invalid.
- **Share access** — public, authenticated members, email globs, or roles; plus explicit `write: true` for read & write. A share covers its whole subtree and cannot overlap/nest another share. Share read access does not imply state write (`state.write` is separate).
- **Content isolation** — with `CONTENT_ORIGIN`/`STACHE_CONTENT_LISTEN`, shared HTML runs on a different origin from the session. View handoff uses a signed 2-minute grant for a specific bucket + path prefix, exchanged for a 1-hour `stache_view` cookie. View identities cannot escape the bucket/path prefix or read `.stache`, even if their email is a bucket admin.
- **CSRF / Origin** — cookie and view mutations require `X-Stache-CSRF: 1` and matching `Origin`. OAuth consent uses a signed, expiring token bound to the request fields and checks origin. Collab WebSockets reject foreign origins.
- **SQLite sandboxing** — user SQL runs through an isolated driver/authorizer: queries are read-only; execs are auto-transactional; `ATTACH`/`DETACH`, `load_extension`, unsafe pragmas, transaction/savepoint control in user SQL, and `VACUUM INTO` are blocked.
- **Search** — hidden metadata (`.stache`, `.git`, `.env`, `.dev.vars`, `.npmrc`) is always excluded; include globs cannot bypass exclusions.
- **OAuth 2.1 / DCR** — redirect URIs are validated (no `javascript:`/`data:`/`file:`, loopback-only HTTP, no fragments/userinfo), clients/URIs are capped, and registration is rate-limited.
- **Read-only tokens** — scopes `read`, `readonly`, `read-only`, or `read_only` block mutations across HTTP, MCP tools, collab, token management, and device approval.
- **MCP** — `/mcp` is Bearer-only and never accepts browser cookies. OAuth access tokens use `stache_at_`, refresh tokens rotate and reuse revokes the family.
- **Paths** — traversal segments, symlinks, `.git`, `.env`, `.dev.vars`, `.npmrc`, and normal writes/reads of `.stache` are rejected.

### Known limitations

- **Same-origin content by default.** Without `CONTENT_ORIGIN`, hosted HTML shares an origin with the shell session and can read shell cookies. Configure two origins before serving content from anyone you do not fully trust.
- **Hosted HTML is not a sandbox for untrusted code.** A shared HTML app runs with the viewer's permissions on the content origin and can call path-scoped FS/SQLite APIs (subject to share write and CSRF). Treat it like code written by your team.
- **No malware/upload scanning.** Files are served, not executed by the server. Treat uploaded content like files from a teammate.
- **Bucket admins are powerful.** They can read/write everything in their bucket, manage shares, read `.stache` metadata, and use history restore.
- **Script runtime is in-process.** `run_js` / `/api/fs/js` is bucket-admin only and exposes just staged `fs`, `sqlite`, and `csv` bindings with a wall-clock timeout interrupt and output cap. The JavaScript engine is not an OS security boundary and has no hard heap quota; run untrusted multi-tenant code in a separate process/container if that guarantee is required.
- **Tokens snapshot roles.** Roles captured when a token/session was created stay until expiry/revocation; email globs and share/bucket rules are evaluated live.
- **Snapshots contain secrets.** Instabox/automated snapshots include `.stache/app.db` (sessions, tokens, OAuth data, signing secret) and all bucket contents.
- **Static admin token.** `STACHE_ADMIN_TOKEN` is a superuser bypass intended only for local testing; never set it in production.
- **No built-in rate limiting on `/api/*`** beyond bounded body sizes and OAuth registration limits; use a reverse proxy / Cloudflare for internet-facing throttling.
- **Integrity model.** Optimistic concurrency (`If-Match`, `expected_sha256`, script read-set validation) is supplied by clients/tools that opt in; without it, HTTP writes are last-write-wins.

## Safe defaults checklist

- Set `ADMIN_EMAILS` to real people, not `*`.
- Give buckets explicit admin emails/roles; do not leave them empty and expect access.
- Set `GOOGLE_HOSTED_DOMAIN` (or use broker roles) for a private deployment.
- Set `CONTENT_ORIGIN` + `STACHE_CONTENT_LISTEN` before hosting content from more than a tiny trusted team.
- Keep `STACHE_DATA_DIR`, `.stache/app.db`, and snapshots private; back them up securely.
- Run behind TLS (reverse proxy / Cloudflare Tunnel) so cookies are `Secure`.
- Never enable `DEV_MODE` or `STACHE_ADMIN_TOKEN` in production.
- Use read-only token scopes for agents that only need to read/search.
- Keep `.env` / `.dev.vars` out of git.
