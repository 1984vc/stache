import { escapeHtml, html, requestOrigin } from "../http";
import type { Env } from "../env";
import type { Identity } from "../../shared/types";
import type { TokenSummary } from "../durable/tokens";
import { PAGE_CSP, page } from "./layout";

function date(iso: string | null): string {
  if (!iso) return "—";
  const parsed = Date.parse(iso);
  return Number.isFinite(parsed) ? new Date(parsed).toISOString().slice(0, 10) : "—";
}

function state(token: TokenSummary): string {
  if (token.revokedAt) return `<span class="badge">revoked</span>`;
  if (token.expiresAt && Date.parse(token.expiresAt) <= Date.now()) {
    return `<span class="badge">expired</span>`;
  }
  return `<span class="badge public">active</span>`;
}

export function renderTokens(
  request: Request,
  env: Env,
  session: Identity,
  tokens: TokenSummary[],
  created: { name: string; token: string } | null = null,
  error: string | null = null,
): Response {
  const origin = requestOrigin(request, env);

  const createdBlock = created
    ? `<div class="notice">
  <h2>Token created</h2>
  <p>Copy it now. It is shown once and stored only as a hash.</p>
  <div class="token"><code>${escapeHtml(created.token)}</code><button class="btn ghost" type="button" data-copy="${escapeHtml(created.token)}">Copy</button></div>
</div>`
    : "";

  const errorBlock = error
    ? `<div class="notice" style="border-color:#4a2226;background:#1a1012"><p style="margin:0;color:#f08a8a">${escapeHtml(error)}</p></div>`
    : "";

  const rows = tokens.length
    ? tokens
        .map(
          (token) => `<tr>
  <td>${escapeHtml(token.name)}</td>
  <td class="mono">${escapeHtml(token.prefix)}…</td>
  <td>${escapeHtml(date(token.createdAt))}</td>
  <td>${escapeHtml(token.expiresAt ? date(token.expiresAt) : "never")}</td>
  <td>${state(token)}</td>
  <td style="text-align:right">
    ${
      token.revokedAt
        ? ""
        : `<form method="post" action="/settings/tokens/${encodeURIComponent(token.id)}/revoke" style="margin:0">
             <button class="btn danger" type="submit">Revoke</button>
           </form>`
    }
  </td>
</tr>`,
        )
        .join("\n")
    : `<tr><td colspan="6" style="color:var(--muted)">No tokens yet.</td></tr>`;

  const body = `<h1>API tokens</h1>
<p class="lede">A token acts as you. Use it from an agent, a script or a bot to read state, or to write state where your account is allowed to. Admins can also create, update and delete staches with one.</p>
${errorBlock}
${createdBlock}
<div class="panel">
  <h2>Sign in from a terminal</h2>
  <p style="margin:8px 0 10px">Install the standalone CLI (Node 18+, no checkout needed) and approve the short code it prints. Saves a 30-day token to <code>~/.config/stache/token</code>.</p>
  <pre class="token" style="margin:0;white-space:pre-wrap">mkdir -p ~/.local/bin
curl -fsSL ${escapeHtml(origin)}/cli -o ~/.local/bin/stache &amp;&amp; chmod +x ~/.local/bin/stache
stache login</pre>
</div>
<div class="panel">
  <h2>Read a stache's state</h2>
  <pre class="token" style="margin:10px 0 0">curl -s \\
  -H "Authorization: Bearer $STACHE_TOKEN" \\
  ${escapeHtml(origin)}/api/stashes/&lt;stache&gt;/state</pre>
</div>
<div class="panel">
  <h2>Create a token</h2>
  <form method="post" action="/settings/tokens" class="row" style="margin-top:12px">
    <div style="flex:1;min-width:200px">
      <label for="token-name">What is it for?</label>
      <input id="token-name" type="text" name="name" placeholder="scraper, laptop, agent…" maxlength="80" style="width:100%">
    </div>
    <div>
      <label for="token-ttl">Expires</label>
      <select id="token-ttl" name="ttl" style="background:var(--panel);border:1px solid var(--line);color:var(--text);border-radius:9px;padding:10px 13px;font:inherit;font-size:14px">
        <option value="86400">1 day</option>
        <option value="604800">7 days</option>
        <option value="2592000" selected>30 days</option>
        <option value="0">Never</option>
      </select>
    </div>
    <button class="btn" type="submit">Create</button>
  </form>
</div>
<div class="panel">
  <h2>Your tokens</h2>
  <table style="margin-top:12px">
    <thead><tr><th>Name</th><th>Prefix</th><th>Created</th><th>Expires</th><th>State</th><th></th></tr></thead>
    <tbody>${rows}</tbody>
  </table>
</div>`;

  return html(page({ title: "API tokens · stache", body, session }), {
    headers: { "content-security-policy": PAGE_CSP },
  });
}
