import type { Env } from "./env";
import type { StashFile, StashManifest } from "../shared/types";
import {
  frontMatterBlock,
  renderMarkdownSource,
  type RenderedMarkdown,
} from "../shared/markdown";
import { indexEntryFor } from "../shared/manifest";
import { deriveEntry, deriveKind, isMarkdownPath, looksLikeGeneratedDoc } from "../shared/upload";
import { invalidateManifest } from "./manifests";
import { registryStub } from "./clients";

/**
 * Shared markdown publishing.
 *
 * Uploads (`PUT /api/stashes/<name>/files/<md>`) and the collaborative editor's
 * R2 flusher both need the same behaviour: render the doc template, write the
 * `.md` and the generated `index.html`, refresh the manifest and the registry
 * listing. Keeping it in one module is what makes `stache push` and the browser
 * editor produce byte-identical output.
 */

export async function sha256Hex(data: Uint8Array | string): Promise<string> {
  const bytes = typeof data === "string" ? new TextEncoder().encode(data) : data;
  const digest = await crypto.subtle.digest("SHA-256", bytes);
  return [...new Uint8Array(digest)].map((byte) => byte.toString(16).padStart(2, "0")).join("");
}

export async function makeStashFile(
  path: string,
  bytes: Uint8Array,
  contentType: string,
): Promise<StashFile> {
  return { path, size: bytes.byteLength, sha256: await sha256Hex(bytes), contentType };
}

export function withStashFile(files: StashFile[], file: StashFile): StashFile[] {
  return [...files.filter((existing) => existing.path !== file.path), file].sort((a, b) =>
    a.path.localeCompare(b.path),
  );
}

function manifestIdentity(manifest: StashManifest): string {
  return JSON.stringify({
    name: manifest.name,
    title: manifest.title,
    description: manifest.description,
    kind: manifest.kind,
    folder: manifest.folder ?? "",
    entry: manifest.entry,
    entryMode: manifest.entryMode ?? "auto",
    access: manifest.access,
    state: manifest.state,
    files: manifest.files
      .map((file) => `${file.path}\u0000${file.sha256}\u0000${file.contentType}`)
      .sort(),
  });
}

export async function writeStashManifest(env: Env, manifest: StashManifest): Promise<void> {
  manifest.buildId = (await sha256Hex(manifestIdentity(manifest))).slice(0, 12);
  manifest.builtAt = new Date().toISOString();
  await env.STACHE_BUCKET.put(
    `stashes/${manifest.name}/latest.json`,
    JSON.stringify(manifest, null, 2) + "\n",
    { httpMetadata: { contentType: "application/json" } },
  );
  invalidateManifest(manifest.name);
  try {
    await registryStub(env).upsert(indexEntryFor(manifest));
  } catch (error) {
    // The listing is a cache over R2; the registry scan will pick this up.
    console.error("registry upsert failed", error instanceof Error ? error.message : error);
  }
}

/** The `.md` file a markdown stache's editor reads and writes. */
export function markdownSourceFile(manifest: StashManifest): StashFile | null {
  const markdown = manifest.files.filter(
    (file) => isMarkdownPath(file.path) && file.path !== "index.html",
  );
  if (markdown.length === 0) return null;
  const named = markdown.find((file) => /^(readme|index)\.(md|markdown)$/i.test(file.path));
  return named ?? (markdown[0] as StashFile);
}

export { frontMatterBlock, renderMarkdownSource, type RenderedMarkdown };

/**
 * Overwrite a markdown stache's source and entry page from an edited body.
 *
 * `frontmatter` is prepended verbatim; the editor only ever owns the body.
 */
export async function publishMarkdownBody(
  env: Env,
  manifest: StashManifest,
  path: string,
  body: string,
  frontmatter: string,
): Promise<{ sha256: string; buildId: string; size: number }> {
  const normalizedBody = body.replace(/\r\n/g, "\n");
  const withBody = normalizedBody.endsWith("\n") ? normalizedBody : `${normalizedBody}\n`;
  // Keep a blank line between the front matter and the body, the way a human
  // would write it, so repeated editor saves are stable.
  const source = frontmatter ? `${frontmatter}\n${withBody}` : withBody;
  const builtAt = new Date().toISOString();

  // The editor may be the first write after the renderer moved from
  // `doc.md → index.html` to `doc.html`. Drop that stale generated page before
  // deriving the new landing page, or it would keep winning.
  if (
    (manifest.entryMode ?? "auto") === "auto" &&
    manifest.kind === "markdown" &&
    manifest.entry === "index.html" &&
    !manifest.files.some((file) => file.path === "index.md") &&
    manifest.files.some((file) => file.path === "index.html")
  ) {
    try {
      const legacy = await env.STACHE_BUCKET.get(`stashes/${manifest.name}/files/index.html`);
      if (legacy && looksLikeGeneratedDoc(await legacy.text())) {
        await env.STACHE_BUCKET.delete(`stashes/${manifest.name}/files/index.html`);
        manifest.files = manifest.files.filter((file) => file.path !== "index.html");
        manifest.entry = "";
      }
    } catch (error) {
      console.error(
        "legacy markdown cleanup failed",
        error instanceof Error ? error.message : error,
      );
    }
  }

  const rendered = renderMarkdownSource({
    stash: manifest.name,
    path,
    source,
    description: manifest.description,
    builtAt,
  });

  let files = manifest.files;
  for (const write of rendered.files) {
    const file = await makeStashFile(write.path, write.bytes, write.contentType);
    files = withStashFile(files, file);
  }

  for (const write of rendered.files) {
    await env.STACHE_BUCKET.put(`stashes/${manifest.name}/files/${write.path}`, write.bytes, {
      httpMetadata: { contentType: write.contentType },
    });
  }

  manifest.files = files;
  const entryMode = manifest.entryMode ?? "auto";
  manifest.entry = deriveEntry(files, manifest.entry, entryMode);
  manifest.kind = deriveKind(files, manifest.entry, manifest.kind);
  if (!manifest.title.trim()) manifest.title = rendered.title;
  if (!manifest.description.trim()) manifest.description = rendered.description;

  await writeStashManifest(env, manifest);

  const sourceFile = files.find((file) => file.path === path);
  return {
    sha256: sourceFile?.sha256 ?? (await sha256Hex(source)),
    buildId: manifest.buildId,
    size: new TextEncoder().encode(source).byteLength,
  };
}
