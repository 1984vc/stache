# Security policy

## Reporting a vulnerability

Please **do not open a public issue** for a security problem.

Use GitHub's private vulnerability reporting:
<https://github.com/1984vc/1984-stache/security/advisories/new>.

Include the affected route or file, a reproduction, and what an attacker could
achieve. We will acknowledge it, keep you updated, and credit you in the fix
unless you prefer otherwise.

## Supported versions

Security fixes land on `main` and are deployed from there. There are no
maintained release branches yet.

## Threat model

stache is designed for a team that trusts its admins with content but not with
the server's credentials.

### Assets

- **Session cookie** — `__Host-stache-session`, `HttpOnly`, `SameSite=Lax`,
  `Secure` in production, one hour.
- **API tokens** — `stache_…`, stored as SHA-256, revocable, 1 hour–90 days.
- **Content** — R2 objects under `stashes/<name>/`.
- **State** — one JSON document in the stache's Durable Object.
- **Secrets** — Google client secret, optional `EMBED_SECRET`, Cloudflare API
  token (deploy only, never in the Worker).

### Boundaries

- **Sign-in** — Google `id_token` verified locally against Google's JWKS with
  issuer, audience, expiry, verified-email, nonce and optional `hd` checks. The
  broker mode verifies an ES256 JWT against the broker's JWKS.
- **Sign-in policy** — `GOOGLE_HD` and `SIGNIN_EMAILS` narrow who may create a
  session at all. Without either, any verified Google account can sign in; that
  is a deliberate public-instance mode, not the default for a company.
- **Admin** — `ADMIN_EMAILS` / `ADMIN_ROLES` gate create, upload, update and
  delete. Empty means nobody. Admin rights do not grant view access or state
  writes on a stache whose rules exclude them.
- **View** — `access` on the manifest: public, members, email globs, roles.
- **State write** — `state.write` on the manifest, never implied by admin.
  Anonymous writes are always rejected.
- **CSRF** — cookie writes need `X-Stache-CSRF: 1` and a matching `Origin`.
  Bearer writes do not, because they are not ambient credentials.
- **Content isolation** — with `CONTENT_ORIGIN`, uploaded HTML runs on a
  different origin from the session. Without it, content is same-origin and
  trusted; only admins can upload in v1.

### Known limitations

- **Same-origin content by default.** An uploaded HTML artifact can read the
  shell's cookies and page unless you set `CONTENT_ORIGIN`. Do that before you
  let non-admins upload.
- **Uploaded HTML can call the state bridge.** It can read and write the state
  of its own stache through `Stache.*` with the viewer's identity, subject to
  `state.write`. That is the point of stateful artifacts, but it means a stache
  is not a sandbox for untrusted code.
- **No upload malware scanning.** A stache is served, not executed by the
  server. Treat uploaded files as you would any file from a teammate.
- **The markdown editor is admin-only in v1.** Per-stache edit grants are a
  future `manifest.access` change; do not assume they exist.
- **Tokens snapshot roles.** A role removed after a token was issued stays on
  the token until it expires or is revoked. Email rules are always live.
- **Cloudflare Access is not authentication for stache.** If you use it, the
  Worker still does its own sign-in, permissions and admin checks. A bypass app
  is required for the Worker to receive requests.

## Safe defaults checklist

- Set `ADMIN_EMAILS` to real people, not `*`.
- Set `GOOGLE_HD` or `SIGNIN_EMAILS` for a private deployment.
- Set `CONTENT_ORIGIN` before allowing content from anyone you do not fully
  trust.
- Use a Cloudflare API token scoped to the Worker, not a global key.
- Keep `.dev.vars` out of git.
