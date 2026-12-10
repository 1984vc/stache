import { html } from "../http";
import { PAGE_CSP, page } from "./layout";
import type { Identity } from "../../shared/types";

export function errorPage(
  status: number,
  title: string,
  message: string,
  session: Identity | null,
): Response {
  const body = `<div class="err-status">${status}</div>
<h1>${escapeTitle(title)}</h1>
<p class="lede">${escapeTitle(message)}</p>
<p><a class="btn ghost" href="/">Back to staches</a></p>`;
  return html(page({ title: `${title} · stache`, body, session }), {
    status,
    headers: { "content-security-policy": PAGE_CSP },
  });
}

function escapeTitle(value: string): string {
  return value
    .replace(/&/g, "&amp;")
    .replace(/</g, "&lt;")
    .replace(/>/g, "&gt;")
    .replace(/"/g, "&quot;");
}
