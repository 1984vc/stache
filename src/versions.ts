import type { Env } from "./env";
import { manifestBase, manifestRoot } from "../shared/manifest";
import {
  makeStashFile,
  renderMarkdownSource,
  sha256Hex,
  withStashFile,
  writeStashManifest,
} from "./markdown-publish";
import { deriveEntry, deriveKind, isMarkdownPath } from "../shared/upload";
import {
  MAX_STASH_VERSIONS,
  cleanVersionLabel,
  isVersionId,
  newVersionId,
  sortVersions,
  versionsToPrune,
  type StashVersion,
  type StashVersionFile,
  type StashVersionReason,
} from "../shared/versions";
import type { StashManifest } from "../shared/types";
import { stateStub } from "./clients";

export interface CreateVersionOptions {
  /** Files to snapshot. Their current bytes are read from R2 before they change. */
  paths: string[];
  createdBy: string;
  reason: StashVersionReason;
  label?: string;
  buildId?: string;
}

function versionsPrefix(manifest: StashManifest): string {
  return `${manifestRoot(manifest)}/versions`;
}

function versionPrefix(manifest: StashManifest, id: string): string {
  return `${versionsPrefix(manifest)}/${id}`;
}

function fileKey(manifest: StashManifest, id: string, path: string): string {
  return `${versionPrefix(manifest, id)}/files/${path}`;
}

function validPath(path: string): boolean {
  return Boolean(path) && !path.startsWith("/") && !path.includes("..") && !path.includes("\\");
}

/** Turn `.../versions/<id>/` into `<id>`. */
function idFromPrefix(prefix: string): string {
  const trimmed = prefix.endsWith("/") ? prefix.slice(0, -1) : prefix;
  return trimmed.slice(trimmed.lastIndexOf("/") + 1);
}

async function listVersionIds(env: Env, manifest: StashManifest): Promise<string[]> {
  try {
    const page = await env.STACHE_BUCKET.list({
      prefix: `${versionsPrefix(manifest)}/`,
      delimiter: "/",
    });
    return (page.delimitedPrefixes ?? [])
      .map(idFromPrefix)
      .filter((id) => isVersionId(id));
  } catch (error) {
    console.error("version list failed", error instanceof Error ? error.message : error);
    return [];
  }
}

async function readVersion(
  env: Env,
  manifest: StashManifest,
  id: string,
): Promise<StashVersion | null> {
  if (!isVersionId(id)) return null;
  let object: R2ObjectBody | null;
  try {
    object = await env.STACHE_BUCKET.get(`${versionPrefix(manifest, id)}/meta.json`);
  } catch {
    return null;
  }
  if (!object) return null;
  try {
    const parsed = (await object.json()) as StashVersion;
    return parsed && parsed.id === id && Array.isArray(parsed.files) ? parsed : null;
  } catch {
    return null;
  }
}

/** Newest first. Reads one small `meta.json` per snapshot (bounded at 10). */
export async function listVersions(env: Env, manifest: StashManifest): Promise<StashVersion[]> {
  const ids = await listVersionIds(env, manifest);
  const versions = await Promise.all(ids.map((id) => readVersion(env, manifest, id)));
  return sortVersions(versions.filter((version): version is StashVersion => version !== null));
}

export async function getVersion(
  env: Env,
  manifest: StashManifest,
  id: string,
): Promise<StashVersion | null> {
  return readVersion(env, manifest, id);
}

export async function readVersionFile(
  env: Env,
  manifest: StashManifest,
  id: string,
  path: string,
): Promise<R2ObjectBody | null> {
  if (!isVersionId(id) || !validPath(path)) return null;
  const version = await readVersion(env, manifest, id);
  if (!version || !version.files.some((file) => file.path === path)) return null;
  try {
    return await env.STACHE_BUCKET.get(fileKey(manifest, id, path));
  } catch {
    return null;
  }
}

/**
 * Snapshot the current bytes of `paths`. Never throws into the caller's write:
 * a history miss must not block an upload. Returns null when nothing existed.
 */
export async function createVersion(
  env: Env,
  manifest: StashManifest,
  options: CreateVersionOptions,
): Promise<StashVersion | null> {
  const wanted = [...new Set(options.paths)].filter(validPath);
  if (wanted.length === 0) return null;

  const files: StashVersionFile[] = [];
  const objects: { path: string; bytes: Uint8Array; file: StashVersionFile }[] = [];
  for (const path of wanted) {
    const known = manifest.files.find((file) => file.path === path);
    if (!known) continue;
    let object: R2ObjectBody | null;
    try {
      object = await env.STACHE_BUCKET.get(`${manifestBase(manifest)}/${path}`);
    } catch {
      object = null;
    }
    if (!object) continue;
    const bytes = new Uint8Array(await object.arrayBuffer());
    const file = { ...known, size: bytes.byteLength };
    objects.push({ path, bytes, file });
    files.push(file);
  }
  if (files.length === 0) return null;

  const id = newVersionId();
  const version: StashVersion = {
    id,
    createdAt: new Date().toISOString(),
    createdBy: options.createdBy,
    reason: options.reason,
    label: cleanVersionLabel(options.label),
    buildId: options.buildId ?? manifest.buildId,
    files,
  };

  try {
    for (const object of objects) {
      await env.STACHE_BUCKET.put(fileKey(manifest, id, object.path), object.bytes, {
        httpMetadata: { contentType: object.file.contentType },
      });
    }
    await env.STACHE_BUCKET.put(
      `${versionPrefix(manifest, id)}/meta.json`,
      JSON.stringify(version, null, 2) + "\n",
      { httpMetadata: { contentType: "application/json" } },
    );
  } catch (error) {
    console.error("version snapshot failed", error instanceof Error ? error.message : error);
    return null;
  }

  await pruneVersions(env, manifest);
  return version;
}

export async function pruneVersions(env: Env, manifest: StashManifest): Promise<void> {
  const ids = await listVersionIds(env, manifest);
  for (const id of versionsToPrune(ids, MAX_STASH_VERSIONS)) {
    await deleteVersion(env, manifest, id);
  }
}

export async function deleteVersion(
  env: Env,
  manifest: StashManifest,
  id: string,
): Promise<boolean> {
  if (!isVersionId(id)) return false;
  const prefix = `${versionPrefix(manifest, id)}/`;
  try {
    let cursor: string | undefined;
    for (;;) {
      const page = await env.STACHE_BUCKET.list({ prefix, cursor });
      for (const object of page.objects) {
        await env.STACHE_BUCKET.delete(object.key);
      }
      if (!page.truncated || !page.cursor) break;
      cursor = page.cursor;
    }
  } catch (error) {
    console.error("version delete failed", error instanceof Error ? error.message : error);
    return false;
  }
  return true;
}

export interface RestoreResult {
  version: StashVersion | null;
  files: string[];
  buildId: string;
}

/**
 * Restore every file in a snapshot. The current bytes are snapshotted first
 * (reason `restore`) so a restore is itself undoable.
 */
export async function restoreVersion(
  env: Env,
  manifest: StashManifest,
  id: string,
  actor: string,
): Promise<RestoreResult | null> {
  const version = await readVersion(env, manifest, id);
  if (!version) return null;

  await createVersion(env, manifest, {
    paths: version.files.map((file) => file.path),
    createdBy: actor,
    reason: "restore",
    label: `Before restoring ${id}`,
  });

  const restored: string[] = [];
  const markdownPaths: string[] = [];
  for (const entry of version.files) {
    const object = await readVersionFile(env, manifest, id, entry.path);
    if (!object) continue;
    const bytes = new Uint8Array(await object.arrayBuffer());

    if (isMarkdownPath(entry.path)) {
      // Re-render the page from the restored source so it matches a fresh push.
      const rendered = renderMarkdownSource({
        stash: manifest.name,
        path: entry.path,
        source: new TextDecoder().decode(bytes),
        description: manifest.description,
        builtAt: new Date().toISOString(),
      });
      for (const write of rendered.files) {
        await env.STACHE_BUCKET.put(`${manifestBase(manifest)}/${write.path}`, write.bytes, {
          httpMetadata: { contentType: write.contentType },
          customMetadata: { sha256: await sha256Hex(write.bytes) },
        });
        manifest.files = withStashFile(
          manifest.files,
          await makeStashFile(write.path, write.bytes, write.contentType),
        );
      }
      markdownPaths.push(entry.path);
    } else {
      await env.STACHE_BUCKET.put(`${manifestBase(manifest)}/${entry.path}`, bytes, {
        httpMetadata: { contentType: entry.contentType },
        customMetadata: { sha256: await sha256Hex(bytes) },
      });
      manifest.files = withStashFile(
        manifest.files,
        await makeStashFile(entry.path, bytes, entry.contentType),
      );
    }
    restored.push(entry.path);
  }

  manifest.entry = deriveEntry(manifest.files, manifest.entry, manifest.entryMode ?? "auto");
  manifest.kind = deriveKind(manifest.files, manifest.entry, manifest.kind);
  await writeStashManifest(env, manifest);

  for (const path of markdownPaths) {
    const sha256 = manifest.files.find((file) => file.path === path)?.sha256 ?? "";
    try {
      await stateStub(env, manifest.name).onExternalMarkdownUpdate(sha256);
    } catch {
      /* the editor simply re-seeds next time */
    }
  }

  return { version, files: restored, buildId: manifest.buildId };
}
