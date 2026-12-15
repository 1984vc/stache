import type { Env } from "./env";
import type { StashFile, StashManifest } from "../shared/types";
import {
  frontMatterBlock,
  renderMarkdownSource,
  type RenderedMarkdown,
} from "../shared/markdown";
import {
  indexEntryFor,
  isStashManifest,
  manifestBase,
  manifestIdentity,
  manifestKey,
  shareKey,
} from "../shared/manifest";
import type { StashShare } from "../shared/types";
import { deriveEntry, deriveKind, isMarkdownPath } from "../shared/upload";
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

export interface WriteManifestOptions {
  /**
   * When set, only commit if `latest.json` in R2 still has this buildId. The
   * final put also uses that object's ETag as an R2 conditional write, so a
   * concurrent writer is rejected rather than overwritten.
   */
  expectedBuildId?: string | null;
}

export type WriteManifestOutcome =
  | { ok: true }
  | { ok: false; conflict: true; buildId: string | null; updatedAt: string | null };

function shareFromManifest(manifest: StashManifest): StashShare {
  return {
    schemaVersion: 1,
    slug: manifest.name,
    path: manifest.rootPath ?? "",
    title: manifest.title,
    description: manifest.description,
    kind:
      manifest.kind === "collection" || manifest.kind === "file" || manifest.kind === "static" ||
      manifest.kind === "markdown" || manifest.kind === "app"
        ? manifest.kind
        : "auto",
    entry: manifest.entry,
    entryMode: manifest.entryMode ?? "auto",
    tags: manifest.tags,
    access: manifest.access,
    state: manifest.state,
    csp: manifest.csp,
    ...(manifest.provenance ? { provenance: manifest.provenance } : {}),
    createdAt: manifest.builtAt,
    updatedAt: new Date().toISOString(),
    builtAt: manifest.builtAt,
  };
}

export async function writeStashManifest(
  env: Env,
  manifest: StashManifest,
  options: WriteManifestOptions = {},
): Promise<WriteManifestOutcome> {
  if (manifest.rootPath !== undefined) {
    const nextBuildId = (await sha256Hex(manifestIdentity(manifest))).slice(0, 12);
    const nextBuiltAt = new Date().toISOString();
    manifest.buildId = nextBuildId;
    manifest.builtAt = nextBuiltAt;
    const existing = await env.STACHE_BUCKET.get(shareKey(manifest.name));
    let createdAt = nextBuiltAt;
    if (existing) {
      try {
        const parsed = (await existing.json()) as Partial<StashShare>;
        if (typeof parsed.createdAt === "string") createdAt = parsed.createdAt;
      } catch {
        /* ignore corrupt previous metadata */
      }
    }
    const share = { ...shareFromManifest(manifest), createdAt, updatedAt: nextBuiltAt, builtAt: nextBuiltAt };
    await env.STACHE_BUCKET.put(shareKey(manifest.name), JSON.stringify(share, null, 2) + "\n", {
      httpMetadata: { contentType: "application/json" },
    });
    invalidateManifest(manifest.name);
    return { ok: true };
  }
  const expected = options.expectedBuildId ?? null;
  let onlyIf: { etagMatches: string } | undefined;
  if (expected) {
    const currentObject = await env.STACHE_BUCKET.get(manifestKey(manifest.name));
    if (!currentObject) {
      invalidateManifest(manifest.name);
      return { ok: false, conflict: true, buildId: null, updatedAt: null };
    }
    const parsed = (await currentObject.json()) as unknown;
    const current = isStashManifest(parsed) ? parsed : null;
    if (!current || current.buildId !== expected) {
      invalidateManifest(manifest.name);
      return {
        ok: false,
        conflict: true,
        buildId: current?.buildId ?? null,
        updatedAt: current?.builtAt ?? null,
      };
    }
    if (typeof currentObject.etag === "string" && currentObject.etag) {
      onlyIf = { etagMatches: currentObject.etag };
    }
  }

  const nextBuildId = (await sha256Hex(manifestIdentity(manifest))).slice(0, 12);
  const nextBuiltAt = new Date().toISOString();
  const body = JSON.stringify({ ...manifest, buildId: nextBuildId, builtAt: nextBuiltAt }, null, 2) + "\n";
  const result = await env.STACHE_BUCKET.put(
    manifestKey(manifest.name),
    body,
    {
      httpMetadata: { contentType: "application/json" },
      ...(onlyIf ? { onlyIf } : {}),
    },
  );
  if (result === null) {
    invalidateManifest(manifest.name);
    const latestObject = await env.STACHE_BUCKET.get(manifestKey(manifest.name));
    let latest: StashManifest | null = null;
    if (latestObject) {
      const parsed = (await latestObject.json()) as unknown;
      latest = isStashManifest(parsed) ? parsed : null;
    }
    return {
      ok: false,
      conflict: true,
      buildId: latest?.buildId ?? null,
      updatedAt: latest?.builtAt ?? null,
    };
  }
  manifest.buildId = nextBuildId;
  manifest.builtAt = nextBuiltAt;
  invalidateManifest(manifest.name);
  try {
    await registryStub(env).upsert(indexEntryFor(manifest));
  } catch (error) {
    // The listing is a cache over R2; the registry scan will pick this up.
    console.error("registry upsert failed", error instanceof Error ? error.message : error);
  }
  return { ok: true };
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
    const file = await makeStashFile(write.path, write.bytes, write.contentType);
    await env.STACHE_BUCKET.put(`${manifestBase(manifest)}/${write.path}`, write.bytes, {
      httpMetadata: { contentType: write.contentType },
      customMetadata: { sha256: file.sha256 },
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
