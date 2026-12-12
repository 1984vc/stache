import { escapeHtml, html } from "../http";
import type { Identity, StashFile, StashManifest } from "../../shared/types";
import { htmlPathForMarkdown, isGeneratedMarkdownPath, isMarkdownPath } from "../../shared/upload";
import { PAGE_CSP, page } from "./layout";

function size(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KiB`;
  return `${(bytes / 1024 / 1024).toFixed(1)} MiB`;
}

function typeLabel(file: StashFile): string {
  if (isMarkdownPath(file.path)) return "Markdown";
  if (/\.x?html?$/i.test(file.path)) return "HTML";
  if (/\.pdf$/i.test(file.path)) return "PDF";
  const extension = /\.([a-z0-9]+)$/i.exec(file.path)?.[1];
  return extension ? extension.toUpperCase() : "File";
}

function stashPath(manifest: StashManifest, path: string): string {
  const encoded = path
    .split("/")
    .filter(Boolean)
    .map(encodeURIComponent)
    .join("/");
  return `/s/${encodeURIComponent(manifest.name)}/${encoded}`;
}

function fileHref(manifest: StashManifest, file: StashFile): string {
  // Markdown rows open the rendered page, not the raw source.
  const target = isMarkdownPath(file.path) ? htmlPathForMarkdown(file.path) : file.path;
  return stashPath(manifest, target);
}

function dirHref(manifest: StashManifest, dir: string): string {
  const base = stashPath(manifest, dir);
  return `${base}${dir ? "/" : ""}?view=files`;
}

function parentDirs(dir: string): { name: string; path: string }[] {
  if (!dir) return [];
  const segments = dir.split("/").filter(Boolean);
  return segments.map((name, index) => ({
    name,
    path: segments.slice(0, index + 1).join("/"),
  }));
}

/**
 * The folder view: every folder and file in a stache, with breadcrumbs.
 *
 * It is the landing page for a collection, the `?view=files` escape hatch, and
 * the fallback for a directory that has no `index.html`. Markdown rows link to
 * their rendered `.html` sibling and the generated page itself is hidden, so
 * `notes.md` appears once in the list.
 */
export function renderStashListing(
  manifest: StashManifest,
  session: Identity | null,
  frameAncestor?: string,
  dir = "",
): Response {
  const normalized = dir.replace(/^\/+|\/+$/g, "");
  const prefix = normalized ? `${normalized}/` : "";
  const visible = manifest.files.filter((file) => !isGeneratedMarkdownPath(manifest.files, file.path));

  const folders = new Map<string, number>();
  const files: StashFile[] = [];
  for (const file of visible) {
    if (!file.path.startsWith(prefix)) continue;
    const rest = file.path.slice(prefix.length);
    const slash = rest.indexOf("/");
    if (slash === -1) {
      files.push(file);
    } else {
      const name = rest.slice(0, slash);
      folders.set(name, (folders.get(name) ?? 0) + 1);
    }
  }

  const folderRows = [...folders.entries()]
    .sort(([a], [b]) => a.localeCompare(b))
    .map(
      ([name, count]) => `<tr>
  <td><a class="folder" href="${escapeHtml(dirHref(manifest, `${prefix}${name}`))}">${escapeHtml(name)}/</a></td>
  <td class="mono">Folder</td>
  <td style="text-align:right;color:var(--muted)">${count} file${count === 1 ? "" : "s"}</td>
</tr>`,
    )
    .join("\n");

  const fileRows = files
    .slice()
    .sort((a, b) => a.path.localeCompare(b.path))
    .map((file) => {
      const label = file.path.slice(prefix.length);
      // Markdown rows open the rendered page. The row keeps the `.md` name —
      // showing the generated `.html` path next to it only confused people —
      // and the Type column already says Markdown.
      const renderedHint = isMarkdownPath(file.path) ? ' title="Opens the rendered page"' : "";
      return `<tr>
  <td><a href="${escapeHtml(fileHref(manifest, file))}"${renderedHint}>${escapeHtml(label)}</a></td>
  <td class="mono">${escapeHtml(typeLabel(file))}</td>
  <td style="text-align:right;color:var(--muted)">${escapeHtml(size(file.size))}</td>
</tr>`;
    })
    .join("\n");

  const rows = folderRows + (folderRows && fileRows ? "\n" : "") + fileRows;
  const crumbs = [
    `<a href="${escapeHtml(dirHref(manifest, ""))}">${escapeHtml(manifest.title || manifest.name)}</a>`,
    ...parentDirs(normalized).map((part) => `<a href="${escapeHtml(dirHref(manifest, part.path))}">${escapeHtml(part.name)}</a>`),
  ].join(' <span style="color:#3c3c48">/</span> ');

  const heading = normalized ? (normalized.split("/").pop() ?? normalized) : "Files";
  const landing =
    normalized === "" && manifest.entry
      ? `<p class="lede">This stache opens on <a href="${escapeHtml(stashPath(manifest, manifest.entry))}">${escapeHtml(manifest.entry)}</a>. Everything in it is below.</p>`
      : normalized === ""
        ? `<p class="lede">${manifest.description ? escapeHtml(manifest.description) : "Files in this stache."}</p>`
        : `<p class="lede">Files in <code>${escapeHtml(normalized)}/</code>.</p>`;

  const body = `<div style="font-size:12.5px;color:var(--muted);margin-bottom:16px">${crumbs}</div>
<h1>${escapeHtml(heading)}</h1>
${landing}
<div class="panel">
  <table>
    <thead><tr><th>Name</th><th>Type</th><th style="text-align:right">Size</th></tr></thead>
    <tbody>${rows || `<tr><td colspan="3" style="color:var(--muted)">No files${normalized ? " in this folder" : ""} yet.</td></tr>`}</tbody>
  </table>
</div>
<p style="color:var(--muted);font-size:13px">Admins upload a folder with <code>stache push &lt;folder&gt; --to ${escapeHtml(manifest.name)}</code>.</p>
<script src="/assets/location.js?listing=1" defer></script>`;

  const csp = frameAncestor
    ? PAGE_CSP.replace("frame-ancestors 'none'", `frame-ancestors ${frameAncestor}`)
    : PAGE_CSP;

  return html(
    // Inside the frame the shell already draws the header, nav and footer.
    // Rendering this page's own bar again put a second "stache / api / tokens
    // / sign out" row right under the shell bar.
    page({ title: `${manifest.title || manifest.name} · files · stache`, body, session, chrome: !frameAncestor }),
    { headers: { "content-security-policy": csp } },
    { frameable: Boolean(frameAncestor) },
  );
}
