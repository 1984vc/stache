import { escapeHtml, html } from "../http";
import type { Identity, StashManifest } from "../../shared/types";
import { PAGE_CSP, page } from "./layout";

function size(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KiB`;
  return `${(bytes / 1024 / 1024).toFixed(1)} MiB`;
}

/** Shown for an upload stash that has files but no obvious entry page. */
export function renderStashListing(
  manifest: StashManifest,
  session: Identity | null,
  frameAncestor?: string,
): Response {
  const rows = manifest.files
    .slice()
    .sort((a, b) => a.path.localeCompare(b.path))
    .map(
      (file) => `<tr>
  <td><a href="/s/${encodeURIComponent(manifest.name)}/${file.path
    .split("/")
    .map(encodeURIComponent)
    .join("/")}">${escapeHtml(file.path)}</a></td>
  <td class="mono">${escapeHtml(file.contentType)}</td>
  <td style="text-align:right">${escapeHtml(size(file.size))}</td>
</tr>`,
    )
    .join("\n");

  const body = `<h1>${escapeHtml(manifest.title || manifest.name)}</h1>
${manifest.description ? `<p class="lede">${escapeHtml(manifest.description)}</p>` : '<p class="lede">Files in this stache.</p>'}
<div class="panel">
  <table>
    <thead><tr><th>File</th><th>Type</th><th style="text-align:right">Size</th></tr></thead>
    <tbody>${rows || `<tr><td colspan="3" style="color:var(--muted)">No files yet.</td></tr>`}</tbody>
  </table>
</div>
<p style="color:var(--muted);font-size:13px">Admins upload with <code>npm run stache -- push &lt;file&gt; --to ${escapeHtml(manifest.name)}</code>.</p>`;

  const csp = frameAncestor
    ? PAGE_CSP.replace("frame-ancestors 'none'", `frame-ancestors ${frameAncestor}`)
    : PAGE_CSP;

  return html(
    page({ title: `${manifest.title || manifest.name} · stache`, body, session }),
    { headers: { "content-security-policy": csp } },
    { frameable: Boolean(frameAncestor) },
  );
}
