# Self-hosting stache

This is the long version of the README's quickstart steps. It assumes you are
comfortable with a terminal and have (or can create) a Cloudflare account.

## What you need

- A Cloudflare account with Workers and R2 enabled. SQLite-backed Durable
  Objects are used for state and live editing; check the current plan limits if
  you expect heavy use.
- A domain on Cloudflare if you want a custom hostname. A `workers.dev`
  hostname works without one.
- A Google Cloud project. A Google Workspace account lets you use an **Internal**
  OAuth consent screen and restrict sign-in to your domain.
- Node 22 for the build and deploy scripts.

## 1. Cloudflare

```bash
npm install
npx wrangler login
npx wrangler r2 bucket create stache
```

Pick a different bucket name if you like, then change `bucket_name` in
`wrangler.jsonc` and `STACHE_BUCKET_NAME` in `vars` to match.

## 2. Configure the Worker

Edit `wrangler.jsonc`:

```jsonc
"name": "stache",                 // your Worker name
"r2_buckets": [{ "binding": "STACHE_BUCKET", "bucket_name": "stache" }],
"vars": {
  "ENVIRONMENT": "production",
  "AUTH_MODE": "google",
  "ADMIN_EMAILS": "you@example.com",
  "GOOGLE_HD": "example.com",
  "STACHE_BUCKET_NAME": "stache"
}
```

- `ADMIN_EMAILS` is a comma-separated list of email globs. **Empty means
  nobody**: nobody can create, upload or delete. Set yourself first.
- `ADMIN_ROLES` works only with broker mode; Google tokens have no app roles.
- `GOOGLE_HD` restricts sign-in to that Workspace domain (checked against the
  `hd` claim in the `id_token`).
- `SIGNIN_EMAILS` restricts by glob instead, e.g. `*@example.com,contractor@other.com`.
  If neither `GOOGLE_HD` nor `SIGNIN_EMAILS` is set, any verified Google account
  can sign in — fine for a public instance, usually wrong for a company one.
- `PUBLIC_ORIGIN` is optional. When unset, redirect URIs and links use the
  request origin. Set it when the Worker is reachable at more than one name.

## 3. Deploy once for a hostname

```bash
npm run deploy
```

Wrangler prints the `workers.dev` URL. Sign-in will not work until the Google
credentials are set; that is expected. If you plan to use a custom domain,
you can add it in the `routes` block now and deploy again, or do it later.

## 4. Google OAuth

In [Google Cloud Console](https://console.cloud.google.com/):

1. Create or select a project.
2. **APIs & Services → OAuth consent screen.** Choose **Internal** for a
   Workspace org, or **External** and add test users while the app is unverified.
   The scopes `openid`, `email` and `profile` are non-sensitive; you do not need
   verification for them.
3. **APIs & Services → Credentials → Create credentials → OAuth client ID →
   Web application.**
4. Add authorized redirect URIs. One per hostname you will use:

   ```text
   https://stache.<your-subdomain>.workers.dev/auth/callback
   https://stache.example.com/auth/callback
   http://localhost:8787/auth/callback        # optional, for local Google tests
   ```

5. Copy the client ID and client secret.

The Worker uses Authorization Code + PKCE, verifies the returned `id_token`
against Google's JWKS, and stores it in an `__Host-` cookie. It never trusts an
unverified email.

## 5. Secrets and first sign-in

```bash
npx wrangler secret put GOOGLE_CLIENT_ID
npx wrangler secret put GOOGLE_CLIENT_SECRET
```

If Wrangler says the Worker does not exist yet, run `npm run deploy` first, then
set the secrets. Secrets take effect on the next request; no redeploy is needed.

Optional:

```bash
npx wrangler secret put EMBED_SECRET
```

`EMBED_SECRET` fixes the HMAC key used for short-lived view grants between the
shell and the content origin. If you leave it unset, one is generated and kept
in the `TokenStore` Durable Object.

Open the deployment and sign in with Google. The first sign-in should be an
address in `ADMIN_EMAILS`, which shows the **New doc** button.

If sign-in fails with `redirect_uri_mismatch`, the URI in Google does not match
`<origin>/auth/callback` exactly. If it says sign-in is not configured, the
Google secrets or `AUTH_MODE` are missing.

## 6. Custom domain

Add the zone to the same Cloudflare account, then add routes:

```jsonc
"routes": [
  { "pattern": "stache.example.com", "custom_domain": true }
]
```

Set `PUBLIC_ORIGIN` to `https://stache.example.com`, update the Google redirect
URI, and redeploy. `custom_domain: true` creates the DNS record and certificate
for you.

**Cloudflare Access.** If the zone has a default-deny Access policy, requests
will be answered with `403` / `error code: 1050` before they reach the Worker.
stache does its own authentication and permissions, so the hostname needs an
Access application with a **Bypass** policy for everyone (or no Access app at
all). If you want Access as an extra network gate, bypass at least
`/auth/callback`, `/llms.txt`, `/cli`, `/api/auth/device*`, `/mcp`,
`/.well-known/oauth-protected-resource*`, `/.well-known/oauth-authorization-server`,
`/oauth/*` and the public `/s/*` routes — otherwise the device flow, OAuth 2.1
MCP clients and agents cannot reach them.

## Separate content origin (recommended for untrusted authors)

By default a stache is served from the same origin as the session cookie, which
means an uploaded HTML artifact can read the page around it. That is acceptable
when only admins upload. If that stops being true, split content onto a second
hostname:

```jsonc
"routes": [
  { "pattern": "stache.example.com", "custom_domain": true },
  { "pattern": "staches.example.com", "custom_domain": true }
],
"vars": {
  "PUBLIC_ORIGIN": "https://stache.example.com",
  "CONTENT_ORIGIN": "https://staches.example.com"
}
```

How it works:

- The shell at `stache.example.com` frames content from `staches.example.com`.
- Private content is handed off with a two-minute signed `/_open` token in the
  iframe URL; the content origin sets a one-hour `HttpOnly` `stache-view` cookie
  scoped to `Path=/s/<name>/`.
- The `Stache.*` state bridge runs over `postMessage` between the two origins.
- Uploaded HTML never gets the session cookie, because it is a different origin.

Both hostnames need the same Access bypass treatment. External links in HTML
staches are rewritten at serve time to open in a new tab.

## Remote MCP and OAuth 2.1

stache serves a remote, stateless Streamable HTTP MCP server at
`https://<origin>/mcp` for MCP clients (Claude, Claude Code, OpenCode, Codex and
Cursor). No extra secrets or bindings are needed: OAuth 2.1 + PKCE, RFC 9728 /
8414 discovery, dynamic client registration and rotating refresh tokens live in
the existing `TokenStore` Durable Object. Clients either complete the browser
OAuth flow automatically or send `Authorization: Bearer $STACHE_TOKEN`.
Browser session cookies are never accepted on `/mcp`. Connected OAuth clients
can be revoked from `/settings/tokens` or with `POST /oauth/revoke`; see
[`docs/api.md`](api.md) for the full tool list and OAuth details.

## Sign-in policy and the first admin

Three gates, in order:

1. **Can this Google account sign in at all?** `GOOGLE_HD` / `SIGNIN_EMAILS`.
   Unset means any verified Google account.
2. **Can this account manage staches?** `ADMIN_EMAILS` / `ADMIN_ROLES`.
   Unset means nobody.
3. **Can this account view/write a particular stache?** The stache's own
   `access` and `state.write` rules.

Removing an address from `ADMIN_EMAILS` takes effect on the next request; no
token revocation is needed for admin rights. Browser sessions last 30 days:
the cookie holds an opaque id in `TokenStore`, and logout revokes it. The
provider token is used only during the callback and never reaches the browser.

## Continuous deploy

[`.github/workflows/deploy.yml`](../.github/workflows/deploy.yml) typechecks,
tests and deploys on every push to `main`. A fork without Cloudflare credentials
skips the deploy step and still passes CI.

| Name | Kind | Purpose |
| --- | --- | --- |
| `CLOUDFLARE_API_TOKEN` | repository secret | Account-owned token with **Workers Editor** on the Worker, plus **Workers Routes Write** if you use a custom domain |
| `CLOUDFLARE_ACCOUNT_ID` | repository variable | The account to deploy to |
| `WRANGLER_CONFIG` | repository variable | Optional config file; defaults to `wrangler.jsonc` |

Workers Editor is scoped to a Worker's **script tag**, not its name. If you
delete and recreate the Worker, reissue the token. The maintainers' deployment
sets `WRANGLER_CONFIG=wrangler.1984.vc.jsonc`.

## Local Google sign-in (optional)

Local development uses `/dev/login` and never calls Google while `DEV_AUTH=1`.
To exercise the real flow locally, add `http://localhost:8787/auth/callback` to
your OAuth client, put the credentials in `.dev.vars`, and remove `DEV_AUTH`.
The session cookie is not `Secure` in development, which is required on http.

## Daily state backup

Both `wrangler.jsonc` and `wrangler.1984.vc.jsonc` include a daily cron trigger
(`0 3 * * *`). Each run copies every stache's `StashState` JSON document to R2:

```text
backups/state/<space>/<name>/<YYYY-MM-DD>.json
```

The file records `name`, `space`, `title`, `buildId`, `savedAt` and the full
`{ value, version, updatedAt, updatedBy }` state document. Files and manifests
already live in R2, so backing up the bucket (or just the `backups/state/`
prefix) captures the Durable Object state too. No extra bindings or secrets are
needed; change the time in `triggers.crons` if you want a different daily
window.

## Upgrades

- Deploying code is safe: Durable Objects run `CREATE TABLE IF NOT EXISTS` on
  wake, so new tables appear without a migration.
- Stache content is not touched by a deploy. Manifests and files live in R2.
- Markdown HTML is rendered at upload/save time. A template change only reaches
  existing markdown after the doc is re-saved or re-uploaded.
- `src/generated/editor-assets.ts` is generated and gitignored; the npm scripts
  rebuild it. A direct `wrangler deploy` without npm will ship the previous
  bundle, so use `npm run deploy`.

## Troubleshooting

| Symptom | Cause |
| --- | --- |
| `403` / `error code: 1050` | Cloudflare Access is intercepting the hostname; add a Bypass app |
| `redirect_uri_mismatch` | Google's redirect URI must be exactly `<origin>/auth/callback` |
| `Sign-in is not configured` | Google secrets missing, or broker mode without `AUTH_URL` |
| `Access denied` after choosing an account | `GOOGLE_HD` or `SIGNIN_EMAILS` rejected the address |
| Sign-in works, but no New doc button | the address is not in `ADMIN_EMAILS` |
| Editor opens blank and says Reconnecting | content must be served over https and the socket follows the page scheme; check the browser console for a blocked `ws:` |
| `No access to the specified service` on deploy | the API token is keyed to an old Worker script tag; reissue it |
| CLI cannot reach a private hostname | Cloudflare Access is blocking `/api/auth/device`; bypass it or use a service token |

## Removing a deployment

Deleting the Worker stops serving, but R2 objects and Durable Object storage are
separate and bill separately. To remove everything, delete the Worker, the R2
bucket, and the Durable Object namespaces/storage from the dashboard. Export
anything you want to keep from R2 first.
