import { escapeHtml, html, json, wantsHtml } from "../http";
import { describeAccess } from "../../shared/permissions";
import type { StashManifest } from "../../shared/types";
import { PAGE_CSP, page } from "./layout";

export interface GateOptions {
  request: Request;
  manifest: StashManifest;
  origin: string;
  targetPath: string;
  /** e.g. "Sign in with Google"; provider-neutral when a broker is in use. */
  loginLabel?: string;
}

/**
 * Rendered when an unauthenticated visitor (human browser, headless browser,
 * or agent) requests a private stache. Instead of silently 302-redirecting
 * straight to Google OAuth, we return 401 and explain both who can access it
 * and how an agent can authenticate via the device flow.
 */
export function unauthorizedStashResponse(options: GateOptions): Response {
  const { request, manifest, origin, targetPath, loginLabel = "Sign in" } = options;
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
  <a class="btn" href="${escapeHtml(loginPath)}">${escapeHtml(loginLabel)}</a>
  <a class="btn ghost" href="/">Back to staches</a>
</p>
<div class="panel">
  <h2>Are you an AI agent?</h2>
  <p style="margin-bottom:12px">Do not follow the Google login button. Check <code>$STACHE_TOKEN</code> or <code>~/.config/stache/token</code> first. If you do not have a token yet, install the zero-dep <code>stache</code> CLI and run <code>stache login</code> (a human matching <strong>${escapeHtml(accessSummary)}</strong> approves once for 30 days), or connect the remote MCP server at <code>${escapeHtml(origin)}/mcp</code> (OAuth 2.1 or Bearer). Full guide: <a href="/llms.txt">${escapeHtml(guideUrl)}</a>.</p>
  <pre class="token" style="margin:0;white-space:pre-wrap"># 1. Install the standalone CLI (Linux / Node 18+, no repo needed)
mkdir -p ~/.local/bin
curl -fsSL ${escapeHtml(origin)}/cli -o ~/.local/bin/stache &amp;&amp; chmod +x ~/.local/bin/stache

# 2. Sign in once (saves a 30-day token to ~/.config/stache/token)
stache login

# 3. Read this stache
stache get "${escapeHtml(fullUrl)}"</pre>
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
        cli: `${origin}/cli`,
        guide: guideUrl,
        mcp: `${origin}/mcp`,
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
    `- **Standalone CLI:** ${origin}/cli`,
    `- **Remote MCP:** ${origin}/mcp (Streamable HTTP; OAuth 2.1 or Bearer)`,
    `- **Agent guide:** ${guideUrl}`,
    "",
    "## How an agent can read this stache",
    "",
    "First check `$STACHE_TOKEN` or `~/.config/stache/token`. If you do not have a token yet, install the standalone CLI (saves a 30-day token to `~/.config/stache/token` shared across sessions):",
    "",
    "```bash",
    "mkdir -p ~/.local/bin",
    `curl -fsSL ${origin}/cli -o ~/.local/bin/stache && chmod +x ~/.local/bin/stache`,
    "stache login",
    `stache get "${fullUrl}"`,
    "```",
    "",
    `Or use raw \`curl\` (ask a human matching \`${accessSummary}\` to approve the device URL, then save the token to \`~/.config/stache/token\`):`,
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
