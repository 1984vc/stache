import { escapeHtml, html } from "../http";
import type { Identity } from "../../shared/types";
import { page } from "./layout";

/**
 * The OAuth consent form POSTs to `/oauth/authorize` and receives a 302
 * redirect to the client's external `redirect_uri` (e.g. `https://claude.ai`,
 * `http://127.0.0.1:<port>`, or a native app scheme). Chromium and WebKit
 * enforce CSP `form-action` on post-submit redirects, so `form-action 'self'`
 * silently blocks the redirect after the request is already consumed.
 */
const CONSENT_CSP =
  "default-src 'none'; style-src 'unsafe-inline'; img-src 'self' data:; " +
  "script-src 'self'; connect-src 'self'; " +
  "base-uri 'none'; frame-ancestors 'none'";

export interface OAuthConsentView {
  requestId: string;
  clientName: string;
  redirectUri: string;
  scope: string;
  admin: boolean;
  error?: string | null;
}

function describePermissions(scope: string, admin: boolean): string {
  const parts = new Set(scope.split(/\s+/).filter(Boolean));
  if (!parts.has("stache:write")) {
    return "Read staches and state your account can see.";
  }
  if (admin) {
    return "Read, publish, update and delete staches, search, manage state and add review comments as your admin account.";
  }
  return "Read staches your account can see, add review comments, and write state where granted.";
}

export function renderOAuthConsent(
  session: Identity,
  view: OAuthConsentView,
  status = 200,
): Response {
  const errorBlock = view.error
    ? `<div class="notice" style="border-color:#4a2226;background:#1a1012"><p style="margin:0;color:#f08a8a">${escapeHtml(view.error)}</p></div>`
    : "";

  const body = `<h1>Connect ${escapeHtml(view.clientName)}</h1>
<p class="lede">An MCP client is asking to connect to stache as <strong>${escapeHtml(session.email)}</strong>${view.admin ? ' <span class="badge">admin</span>' : ""}.</p>
${errorBlock}
<div class="panel">
  <h2>Access requested</h2>
  <p style="margin:8px 0 12px">${escapeHtml(describePermissions(view.scope, view.admin))}</p>
  <p style="margin:0 0 16px;color:var(--muted);font-size:13px">Redirects back to <code class="mono">${escapeHtml(view.redirectUri)}</code>. You can revoke this client any time from <a href="/settings/tokens">API tokens</a>.</p>
  <form method="post" action="/oauth/authorize" class="row" style="margin:0;gap:10px">
    <input type="hidden" name="req" value="${escapeHtml(view.requestId)}">
    <button class="btn" type="submit" name="decision" value="approve">Approve</button>
    <button class="btn ghost" type="submit" name="decision" value="deny">Deny</button>
  </form>
</div>`;

  const response = html(page({ title: "Approve MCP client · stache", body, session }), {
    status,
    headers: { "content-security-policy": CONSENT_CSP },
  });
  // Preserve window.opener for popup-based OAuth clients (e.g. Claude web).
  response.headers.set("cross-origin-opener-policy", "unsafe-none");
  return response;
}
