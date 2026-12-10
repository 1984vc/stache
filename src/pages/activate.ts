import { escapeHtml, html } from "../http";
import type { Identity } from "../../shared/types";
import type { DeviceInfo } from "../durable/tokens";
import { PAGE_CSP, page } from "./layout";

function formatTtl(seconds: number): string {
  if (seconds >= 86400) {
    const days = Math.round(seconds / 86400);
    return `${days} day${days === 1 ? "" : "s"}`;
  }
  const hours = Math.max(1, Math.round(seconds / 3600));
  return `${hours} hour${hours === 1 ? "" : "s"}`;
}

export function renderActivateForm(
  session: Identity,
  code: string,
  error: string | null,
  status: number,
  device: DeviceInfo | null = null,
): Response {
  const errorBlock = error
    ? `<div class="notice" style="border-color:#4a2226;background:#1a1012"><p style="margin:0;color:#f08a8a">${escapeHtml(error)}</p></div>`
    : "";
  const detail = device
    ? `<p style="margin:10px 0 0">This will create a token named <strong>${escapeHtml(device.name)}</strong> for <strong>${escapeHtml(session.email)}</strong>, valid for ${escapeHtml(formatTtl(device.ttlSeconds))}.</p>`
    : "";

  const body = `<h1>Connect a terminal</h1>
<p class="lede">A command on your machine is asking to act as you. Approving creates a personal access token for stache — it can read and upload staches your account can access.</p>
${errorBlock}
<div class="panel">
  <h2>Approval code</h2>
  <form method="post" action="/activate" class="row" style="margin-top:12px">
    <div style="flex:1;min-width:220px">
      <label for="code">Code from your terminal</label>
      <input id="code" type="text" name="code" value="${escapeHtml(code)}" placeholder="ABCD-EFGH" autocomplete="off" spellcheck="false" style="width:100%;font-family:var(--mono);letter-spacing:.08em">
    </div>
    <button class="btn" type="submit">Approve</button>
  </form>
  ${detail}
</div>
<p class="lede" style="margin-top:20px">Only approve a code you just started. If you did not run a command, close this page.</p>`;

  return html(page({ title: "Approve a token · stache", body, session }), {
    status,
    headers: { "content-security-policy": PAGE_CSP },
  });
}

export function renderActivateDone(
  session: Identity,
  created: { token: string; name: string; expiresAt: string },
  origin: string,
): Response {
  const body = `<h1>Connected</h1>
<p class="lede">Return to your terminal — it will pick the token up on its next poll. The token is also shown below in case you need to copy it by hand.</p>
<div class="panel">
  <h2>${escapeHtml(created.name)}</h2>
  <p style="margin:6px 0 12px">Expires ${escapeHtml(created.expiresAt.slice(0, 10))}. Acts as ${escapeHtml(session.email)}.</p>
  <div class="token"><code>${escapeHtml(created.token)}</code><button class="btn ghost" type="button" data-copy="${escapeHtml(created.token)}">Copy</button></div>
</div>
<div class="panel">
  <h2>Use it</h2>
  <pre class="token" style="margin:10px 0 0">curl -s -H "Authorization: Bearer &lt;token&gt;" \\
  ${escapeHtml(origin)}/api/stashes</pre>
</div>
<p><a class="btn ghost" href="/settings/tokens">Manage tokens</a></p>`;

  return html(page({ title: "Connected · stache", body, session }), {
    headers: { "content-security-policy": PAGE_CSP },
  });
}
