import { escapeHtml, html } from "../http";
import { accessAllows } from "../../shared/permissions";
import type { Identity, IndexEntry } from "../../shared/types";
import { PAGE_CSP, page } from "./layout";

function kindLabel(kind: IndexEntry["kind"]): string {
  return kind === "collection" ? "files" : kind;
}

function relativeTime(iso: string): string {
  const then = Date.parse(iso);
  if (!Number.isFinite(then)) return "unknown";
  const seconds = Math.max(0, Math.round((Date.now() - then) / 1000));
  if (seconds < 60) return "just now";
  const minutes = Math.round(seconds / 60);
  if (minutes < 60) return `${minutes}m ago`;
  const hours = Math.round(minutes / 60);
  if (hours < 24) return `${hours}h ago`;
  const days = Math.round(hours / 24);
  if (days < 30) return `${days}d ago`;
  return new Date(then).toISOString().slice(0, 10);
}

export function renderHome(
  index: IndexEntry[] | null,
  session: Identity | null,
  admin = false,
): Response {
  const all = index ?? [];
  const visible = all
    .filter((stash) => accessAllows(stash.access, session))
    .sort((a, b) => Date.parse(b.builtAt) - Date.parse(a.builtAt));

  const hiddenCount = all.length - visible.length;

  const cards = visible
    .map((stash) => {
      const search = [stash.name, stash.title, stash.description, ...stash.tags]
        .join(" ")
        .toLowerCase();
      return `<a class="card" href="/s/${encodeURIComponent(stash.name)}/" data-stash data-search="${escapeHtml(search)}">
  <div class="card-top">
    <h2>${escapeHtml(stash.title || stash.name)}</h2>
    <div class="badges">
      <span class="badge ${stash.access.public ? "public" : "private"}">${stash.access.public ? "public" : "private"}</span>
      <span class="badge">${escapeHtml(kindLabel(stash.kind))}</span>
    </div>
  </div>
  <p>${escapeHtml(stash.description || "No description.")}</p>
  <div class="meta">
    <span>/${escapeHtml(stash.name)}/</span>
    <span class="sep"></span>
    <span>updated ${escapeHtml(relativeTime(stash.builtAt))}</span>
  </div>
</a>`;
    })
    .join("\n");

  const empty =
    visible.length > 0
      ? ""
      : `<div class="empty">
  <p>No staches${session ? "" : " are visible to you"} yet.</p>
  <p style="margin-top:10px">Push one from a terminal with <code>stache push &lt;file&gt;</code>.</p>
</div>`;

  const hint =
    !session && hiddenCount > 0
      ? `<div class="notice">
  <h2>${hiddenCount} private stache${hiddenCount === 1 ? "" : "s"}</h2>
  <p>Sign in to see ${hiddenCount === 1 ? "it" : "them"}.</p>
  <a class="btn" href="/auth/login">Sign in</a>
</div>`
      : "";

  const filter =
    visible.length > 3
      ? `<input type="search" placeholder="Filter staches…" data-filter aria-label="Filter staches">`
      : "";

  const newDoc = admin
    ? `<button class="btn" type="button" data-new-doc>New doc</button>`
    : "";

  const toolbar =
    newDoc || filter
      ? `<div class="toolbar">${newDoc}${filter}</div>`
      : "";

  const body = `<h1>Staches</h1>
<p class="lede">Small artifacts, decks, PDFs and docs. Upload a file, get a URL. Every stache keeps a little state that a bot with a token can read.</p>
<p class="agent-hint">Agents: fetch <a href="/llms.txt">/llms.txt</a> for the create, upload and auth commands.</p>
${hint}
${toolbar}
<div class="grid">${cards}</div>
${empty}`;

  return html(page({ title: "Staches · stache", body, session }), {
    headers: { "content-security-policy": PAGE_CSP },
  });
}
