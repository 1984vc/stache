import { escapeHtml, html, json, wantsHtml } from "../http";
import { describeAccess } from "../../shared/permissions";
import type { StashManifest } from "../../shared/types";
import { PAGE_CSP, page } from "./layout";

export interface GateOptions {
  request: Request;
  manifest: StashManifest;
  origin: string;
  targetPath: string;
}

/**
 * Rendered when an unauthenticated visitor (human browser, headless browser,
 * or agent) requests a private stache. Instead of silently 302-redirecting
 * straight to Google OAuth, we return 401 and explain both who can access it
 * and how an agent can authenticate via the device flow.
 */
export function unauthorizedStashResponse(options: GateOptions): Response {
  const { request, manifest, origin, targetPath } = options;
  const accessSummary = describeAccess(manifest.access);
  const loginPath = `/auth/login?next=${encodeURIComponent(targetPath)}`;
  const fullUrl = `${origin}${targetPath}`;
  const guideUrl = `${origin}/llms.txt`;
  const accept = (request.headers.get("accept") || "").toLowerCase();

  const commonHeaders: Record<string, string> = {
    "www-authenticate": 'Bearer realm="stache"',
    link: `<${guideUrl}>; rel="llms"`,
    vary: "Accept",
  };

  if (wantsHtml(request)) {
    const body = `<div class="err-status">401 · private stache</div>
<h1>Sign in to view this stache</h1>
<p class="lede"><code>/s/${escapeHtml(manifest.name)}/</code> is private. Access is granted to: <strong>${escapeHtml(accessSummary)}</strong>.</p>
<p style="margin:0 0 28px;display:flex;gap:10px;flex-wrap:wrap">
  <a class="btn" href="${escapeHtml(loginPath)}">Sign in with 1984</a>
  <a class="btn ghost" href="/">Back to staches</a>
</p>
<div class="panel">
  <h2>Are you an AI agent?</h2>
  <p style="margin-bottom:12px">Do not follow the Google login button. Mint a bearer token via the device flow (a human matching <strong>${escapeHtml(accessSummary)}</strong> approves a short code), then re-fetch this URL with <code>Authorization: Bearer $STACHE_TOKEN</code>. Full guide: <a href="/llms.txt">${escapeHtml(guideUrl)}</a>.</p>
  <pre class="token" style="margin:0;white-space:pre-wrap"># 1. Start device login and show verification_uri_complete to the human
curl -s -X POST ${escapeHtml(origin)}/api/auth/device \\
  -H 'content-type: application/json' \\
  -d '{"name":"agent","ttl_seconds":2592000}'

# 2. Poll until 200 {"access_token":"stache_..."}
curl -s -X POST ${escapeHtml(origin)}/api/auth/device/token \\
  -H 'content-type: application/json' \\
  -d '{"device_code":"&lt;device_code&gt;"}'

# 3. Fetch this stache
curl -s -H "Authorization: Bearer $STACHE_TOKEN" \\
  "${escapeHtml(fullUrl)}"</pre>
</div>`;

    return html(page({ title: `Sign in · ${manifest.name} · stache`, body, session: null }), {
      status: 401,
      headers: {
        "content-security-policy": PAGE_CSP,
        ...commonHeaders,
      },
    });
  }

  if (accept.includes("application/json")) {
    return json(
      {
        error: "unauthorized",
        stache: manifest.name,
        access: accessSummary,
        message: `This stache is private (allowed: ${accessSummary}). Sign in or authenticate with a Bearer token.`,
        login: `${origin}${loginPath}`,
        guide: guideUrl,
        device_auth: `${origin}/api/auth/device`,
      },
      { status: 401, headers: commonHeaders },
    );
  }

  const markdown = [
    `# Private stache: ${manifest.name}`,
    "",
    `This stache is private and requires authentication.`,
    "",
    `- **Who can access it:** ${accessSummary}`,
    `- **Human sign-in:** ${origin}${loginPath}`,
    `- **Agent guide:** ${guideUrl}`,
    "",
    "## How an agent can read this stache",
    "",
    `Ask a human whose account matches \`${accessSummary}\` to approve a device login, then fetch this URL with the returned bearer token:`,
    "",
    "```bash",
    "# 1. Start device login and show verification_uri_complete to the human",
    `curl -s -X POST ${origin}/api/auth/device \\`,
    "  -H 'content-type: application/json' \\",
    '  -d \'{"name":"agent","ttl_seconds":2592000}\'',
    "",
    "# 2. Poll until 200 {\"access_token\":\"stache_...\"}",
    `curl -s -X POST ${origin}/api/auth/device/token \\`,
    "  -H 'content-type: application/json' \\",
    '  -d \'{"device_code":"<device_code>"}\'',
    "",
    "# 3. Fetch this stache",
    `curl -s -H "Authorization: Bearer $STACHE_TOKEN" "${fullUrl}"`,
    "```",
    "",
  ].join("\n");

  return new Response(markdown, {
    status: 401,
    headers: {
      "content-type": "text/markdown; charset=utf-8",
      "cache-control": "no-store",
      "x-content-type-options": "nosniff",
      ...commonHeaders,
    },
  });
}
