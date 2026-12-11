import { escapeHtml, html } from "../http";
import type { Identity, Space } from "../../shared/types";
import type { SearchData } from "../api/search";
import { PAGE_CSP, page } from "./layout";

function formatScore(score: number): string {
  return `${Math.round(score * 100)}%`;
}

function folderLabel(folder: string): string {
  return folder ? `${folder}/` : "/";
}

export interface SearchPageOptions {
  query: string;
  space: string | null;
  spaces: Space[];
  data: SearchData | null;
  problem: string | null;
  session: Identity;
}

/**
 * Admin-only AI Search results.
 *
 * Search is deliberately a full page instead of firing on every keystroke: the
 * index query costs money, and the home filter already covers titles instantly.
 */
export function renderSearchPage(options: SearchPageOptions): Response {
  const { query, space, spaces, data, problem, session } = options;
  const spaceOptions = spaces
    .map(
      (item) =>
        `<option value="${escapeHtml(item.id)}"${item.id === space ? " selected" : ""}>${escapeHtml(
          item.name,
        )}</option>`,
    )
    .join("\n      ");

  const form = `<form class="toolbar search-form" method="get" action="/search">
  <input type="search" name="q" value="${escapeHtml(query)}" placeholder="Ask your staches…" aria-label="Search query" autofocus>
  <select name="space" aria-label="Space">
    <option value=""${space ? "" : " selected"}>All spaces</option>
    ${spaceOptions}
  </select>
  <button class="btn" type="submit">Search</button>
</form>`;

  const errors =
    data && data.errors.length
      ? `<div class="notice">
  <h2>Some spaces could not be searched</h2>
  <p>${data.errors
    .map((error) => `${escapeHtml(error.instanceId)}: ${escapeHtml(error.message)}`)
    .join("<br>")}</p>
</div>`
      : "";

  const hits =
    data && data.hits.length
      ? `<div class="hits">${data.hits
          .map(
            (hit) => `<a class="card hit" href="${escapeHtml(hit.url)}">
  <div class="card-top">
    <h2>${escapeHtml(hit.title)}</h2>
    <div class="badges">
      <span class="badge space-badge">${escapeHtml(hit.spaceName)}</span>
      <span class="badge">${escapeHtml(folderLabel(hit.folder))}</span>
      <span class="badge">${escapeHtml(formatScore(hit.score))}</span>
    </div>
  </div>
  <p>${escapeHtml(hit.snippet || "No preview.")}</p>
  <div class="meta">
    <span>${escapeHtml(hit.path)}</span>
    <span class="sep"></span>
    <span>${escapeHtml(hit.stash)}</span>
  </div>
</a>`,
          )
          .join("\n")}</div>`
      : "";

  const results = !query
    ? `<div class="empty" data-empty>
  <p>Search passages across the staches you can read.</p>
  <p style="margin-top:10px">New uploads appear after the 15-minute sync; deletes and narrowed access apply immediately.</p>
</div>`
    : problem
      ? `<div class="notice">
  <h2>Search failed</h2>
  <p>${escapeHtml(problem)}</p>
</div>`
      : data && data.hits.length === 0
        ? `<div class="empty" data-empty>
  <p>No passages matched “${escapeHtml(query)}”.</p>
  <p style="margin-top:10px">Try fewer words, or sync a space from its admin controls.</p>
</div>`
        : hits;

  const heading = query ? `Results for “${query}”` : "Search";
  const body = `${form}
<h1>${escapeHtml(heading)}</h1>
<p class="lede">${
    data && data.count
      ? `${data.count} result${data.count === 1 ? "" : "s"} across ${
          data.spaces.length
        } space${data.spaces.length === 1 ? "" : "s"}.`
      : "AI Search passages from your staches. Admins only."
  }</p>
${errors}
${results}
<p class="agent-hint">Search is admin-only. <a href="/">Back to staches</a></p>`;

  return html(page({ title: `${query ? `${query} · ` : ""}search · stache`, body, session }), {
    headers: { "content-security-policy": PAGE_CSP },
  });
}
