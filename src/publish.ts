import type { Env } from "./env";
import { canWrite } from "../shared/permissions";
import { invalidateManifest, loadManifest } from "./manifests";
import { loadSpace, resolveSpace } from "./spaces";
import { ensureSearchInstance } from "./search";
import { registryStub, stateStub } from "./clients";
import { contentTypeFor } from "../shared/content-types";
import { inlineScriptBodies } from "../shared/inline-scripts";
import { manifestBase, shareKey } from "../shared/manifest";
import { deleteFsPath } from "./fs";
import {
  MAX_UPLOAD_BYTES,
  deriveEntry,
  deriveKind,
  htmlPathForMarkdown,
  isMarkdownPath,
  randomSuffix,
  sanitizeUploadPath,
  slugifyName,
  suffixedName,
  titleFromFilename,
  titleFromHtml,
} from "../shared/upload";
import {
  MEMBERS_ONLY,
  StashError,
  compileAccessInput,
  compileCspInput,
} from "../shared/config";
import {
  DEFAULT_MAX_STATE_BYTES,
  MANIFEST_SCHEMA_VERSION,
  STASH_NAME_RE,
  type CompiledAccess,
  type Identity,
  type StashFile,
  type StashManifest,
  type StashProvenance,
} from "../shared/types";
import {
  makeStashFile,
  renderMarkdownSource,
  withStashFile,
  writeStashManifest,
} from "./markdown-publish";
import { folderField, stringField } from "./api/body";
import { createVersion } from "./versions";
import { parseIfMatch } from "../shared/versions";

export const MAX_FILES = 500;
export const MAX_TOTAL_BYTES = 500 * 1024 * 1024;

export interface PublishFileInput {
  path: string;
  bytes: Uint8Array;
  contentType?: string | null;
}

export type FileChangeOutcome =
  | {
      ok: true;
      manifest: StashManifest;
      versionId: string | null;
      removed: string[];
    }
  | {
      ok: false;
      status: number;
      error: string;
      message: string;
      buildId?: string;
      updatedAt?: string;
      maxBytes?: number;
      maxFiles?: number;
    };

async function sha256Base64(value: string): Promise<string> {
  const digest = await crypto.subtle.digest("SHA-256", new TextEncoder().encode(value));
  let binary = "";
  for (const byte of new Uint8Array(digest)) binary += String.fromCharCode(byte);
  return btoa(binary);
}

export function normalizeContentType(header: string | null | undefined, path: string): string {
  const supplied = header?.split(";")[0]?.trim().toLowerCase() ?? "";
  const type = /^[a-z0-9.+-]+\/[a-z0-9.+-]+$/.test(supplied) ? supplied : contentTypeFor(path);
  if (
    (type.startsWith("text/") ||
      type === "application/javascript" ||
      type === "application/json" ||
      type === "image/svg+xml") &&
    !type.includes("charset")
  ) {
    return `${type}; charset=utf-8`;
  }
  return type;
}

export function normalizeProvenance(raw: unknown): StashProvenance | undefined {
  if (raw === undefined || raw === null) return undefined;
  if (typeof raw !== "object" || Array.isArray(raw)) {
    throw new StashError("provenance must be an object");
  }
  const obj = raw as Record<string, unknown>;
  const agent = stringField(obj.agent, "provenance.agent", 120);
  const sourceUrlRaw = stringField(obj.sourceUrl, "provenance.sourceUrl", 500);
  let sourceUrl: string | undefined;
  if (sourceUrlRaw) {
    let parsed: URL;
    try {
      parsed = new URL(sourceUrlRaw);
    } catch {
      throw new StashError("provenance.sourceUrl must be a valid http(s) URL");
    }
    if (parsed.protocol !== "https:" && parsed.protocol !== "http:") {
      throw new StashError("provenance.sourceUrl must use http or https");
    }
    sourceUrl = parsed.toString();
  }
  if (!agent && !sourceUrl) return undefined;
  const out: StashProvenance = {};
  if (agent) out.agent = agent;
  if (sourceUrl) out.sourceUrl = sourceUrl;
  return out;
}

export async function allocateStashName(env: Env, seed: string, exact: boolean): Promise<string> {
  if (exact && STASH_NAME_RE.test(seed) && !(await loadManifest(env, seed))) return seed;
  const base = slugifyName(seed);
  for (let attempt = 0; attempt < 12; attempt += 1) {
    const candidate = suffixedName(base, randomSuffix());
    if (STASH_NAME_RE.test(candidate) && !(await loadManifest(env, candidate))) return candidate;
  }
  throw new StashError("could not find a free stache name; try a different one");
}

export function applyMetadataPatch(manifest: StashManifest, body: Record<string, unknown>): void {
  const title = stringField(body.title, "title");
  const description = stringField(body.description, "description", 1000);
  const folder = folderField(body.folder);
  const tags = Array.isArray(body.tags)
    ? body.tags
        .filter((tag): tag is string => typeof tag === "string")
        .map((tag) => tag.trim())
        .filter(Boolean)
        .slice(0, 12)
    : undefined;
  const access = compileAccessInput(body.access);
  if (
    body.entryMode !== undefined &&
    body.entryMode !== "auto" &&
    body.entryMode !== "pinned"
  ) {
    throw new StashError("entryMode must be auto or pinned");
  }
  if (body.entry !== undefined && typeof body.entry !== "string") {
    throw new StashError("entry must be a file path");
  }
  if (body.provenance !== undefined) {
    const provenance = normalizeProvenance(body.provenance);
    if (provenance) manifest.provenance = provenance;
    else delete manifest.provenance;
  }

  if (title !== undefined) manifest.title = title;
  if (description !== undefined) manifest.description = description;
  if (folder !== undefined) manifest.folder = folder;
  if (tags !== undefined) manifest.tags = tags;
  if (access) manifest.access = access;
  if (body.public === true) manifest.access = { ...manifest.access, public: true };
  if (body.public === false) manifest.access = { ...manifest.access, public: false };

  if (typeof body.entry === "string") {
    const requested = body.entry.trim();
    if (requested === "") {
      manifest.entry = "";
      manifest.entryMode = "pinned";
    } else {
      const sanitized = sanitizeUploadPath(requested.replace(/^\/+/, ""));
      if (!sanitized) throw new StashError("entry must be a valid file path");
      const target = isMarkdownPath(sanitized) ? htmlPathForMarkdown(sanitized) : sanitized;
      if (!manifest.files.some((file) => file.path === target)) {
        throw new StashError(`No file “${requested}” in this stache.`);
      }
      manifest.entry = target;
      manifest.entryMode = "pinned";
    }
  } else if (body.entryMode === "auto") {
    manifest.entryMode = "auto";
    manifest.entry = deriveEntry(manifest.files, null, "auto");
  } else if (body.entryMode === "pinned") {
    if (manifest.entry && !manifest.files.some((file) => file.path === manifest.entry)) {
      throw new StashError("that pinned entry no longer exists in this stache");
    }
    manifest.entryMode = "pinned";
  }
  manifest.kind = deriveKind(manifest.files, manifest.entry, manifest.kind);

  if (body.state !== undefined) {
    if (!body.state || typeof body.state !== "object" || Array.isArray(body.state)) {
      throw new StashError("state must be a mapping");
    }
    const raw = body.state as { enabled?: unknown; write?: unknown };
    if (raw.enabled !== undefined && typeof raw.enabled !== "boolean") {
      throw new StashError("state.enabled must be true or false");
    }
    let write = manifest.state.write;
    if (raw.write === true) write = { ...MEMBERS_ONLY };
    else if (raw.write === false || raw.write === null) write = null;
    else if (raw.write !== undefined) {
      if (typeof raw.write !== "object" || Array.isArray(raw.write)) {
        throw new StashError("state.write must be true, false or a mapping");
      }
      write = compileAccessInput(raw.write, "state.write") ?? null;
    }
    const enabled = typeof raw.enabled === "boolean" ? raw.enabled : manifest.state.enabled;
    manifest.state = { ...manifest.state, enabled, write: enabled ? write : null };
  }

  if (body.csp !== undefined) {
    const nextCsp = compileCspInput(body.csp, {
      mode: manifest.csp.mode,
      connect: manifest.csp.connect,
      images: manifest.csp.images,
    });
    manifest.csp = { ...manifest.csp, ...nextCsp };
  }
}

/**
 * Apply one or more file uploads and/or deletions to a stache manifest,
 * updating R2, taking one bounded version snapshot if existing files are
 * overwritten or deleted, and writing the updated manifest.
 */
export async function applyFileChanges(
  env: Env,
  manifest: StashManifest,
  actorEmail: string,
  options: {
    uploads?: PublishFileInput[];
    deletePaths?: string[];
    ifMatch?: string | null;
    metadataPatch?: Record<string, unknown>;
    snapshotExisting?: boolean;
  },
): Promise<FileChangeOutcome> {
  const ifMatch = parseIfMatch(options.ifMatch ?? null);
  if (ifMatch && ifMatch !== manifest.buildId) {
    return {
      ok: false,
      status: 409,
      error: "conflict",
      message: "This stache changed since you read it.",
      buildId: manifest.buildId,
      updatedAt: manifest.builtAt,
    };
  }
  const expectedBuildId = ifMatch;
  if (ifMatch) {
    // Re-read latest.json from R2 so a read-modify-write against a manifest
    // that changed since it was loaded cannot silently overwrite it.
    const fresh = await loadManifest(env, manifest.name, { fresh: true });
    if (!fresh || fresh.buildId !== ifMatch) {
      return {
        ok: false,
        status: 409,
        error: "conflict",
        message: "This stache changed since you read it.",
        ...(fresh ? { buildId: fresh.buildId, updatedAt: fresh.builtAt } : {}),
      };
    }
  }

  const uploads = options.uploads ?? [];
  const deletePaths = options.deletePaths ?? [];

  const sanitizedUploads: PublishFileInput[] = [];
  for (const item of uploads) {
    const path = sanitizeUploadPath(item.path.replace(/^\/+/, ""));
    if (!path) {
      return { ok: false, status: 400, error: "bad_request", message: `Invalid file path “${item.path}”.` };
    }
    if (item.bytes.byteLength === 0) {
      return { ok: false, status: 400, error: "bad_request", message: `File “${path}” is empty.` };
    }
    if (item.bytes.byteLength > MAX_UPLOAD_BYTES) {
      return {
        ok: false,
        status: 413,
        error: "too_large",
        message: `File “${path}” exceeds the ${MAX_UPLOAD_BYTES} byte limit.`,
        maxBytes: MAX_UPLOAD_BYTES,
      };
    }
    sanitizedUploads.push({ path, bytes: item.bytes, contentType: item.contentType });
  }

  const removedSet = new Set<string>();
  const existingPaths = new Set(manifest.files.map((file) => file.path));
  for (const rawDelete of deletePaths) {
    const path = sanitizeUploadPath(rawDelete.replace(/^\/+/, ""));
    if (!path) {
      return { ok: false, status: 400, error: "bad_request", message: `Invalid delete path “${rawDelete}”.` };
    }
    if (!existingPaths.has(path)) {
      return { ok: false, status: 404, error: "not_found", message: `No file “${path}”.` };
    }
    removedSet.add(path);
    if (isMarkdownPath(path)) {
      const rendered = htmlPathForMarkdown(path);
      if (existingPaths.has(rendered)) removedSet.add(rendered);
    }
  }

  const base = manifestBase(manifest);
  const writes: { path: string; bytes: Uint8Array; contentType: string; sha256: string }[] = [];
  const updatedMarkdownPaths: string[] = [];
  let files: StashFile[] = manifest.files.filter((file) => !removedSet.has(file.path));
  let title = manifest.title;
  let description = manifest.description;
  const scriptHashes = new Set(manifest.csp.scriptHashes);
  const nowIso = new Date().toISOString();

  for (const item of sanitizedUploads) {
    // Re-uploading a path supersedes any delete for the same path.
    removedSet.delete(item.path);
    if (isMarkdownPath(item.path)) {
      removedSet.delete(htmlPathForMarkdown(item.path));
      updatedMarkdownPaths.push(item.path);
      const source = new TextDecoder().decode(item.bytes);
      const rendered = renderMarkdownSource({
        stash: manifest.name,
        path: item.path,
        source,
        description,
        builtAt: nowIso,
      });
      for (const write of rendered.files) {
        const file = await makeStashFile(write.path, write.bytes, write.contentType);
        writes.push({ ...write, sha256: file.sha256 });
        files = withStashFile(files, file);
      }
      if (!title) title = rendered.title;
      if (rendered.description) description = rendered.description;
    } else {
      const contentType = normalizeContentType(item.contentType, item.path);
      let documentTitle = "";
      if (contentType.startsWith("text/html")) {
        const html = new TextDecoder().decode(item.bytes);
        documentTitle = titleFromHtml(html);
        for (const body of inlineScriptBodies(html)) {
          scriptHashes.add(`sha256-${await sha256Base64(body)}`);
        }
      }
      const file = await makeStashFile(item.path, item.bytes, contentType);
      writes.push({ path: item.path, bytes: item.bytes, contentType, sha256: file.sha256 });
      files = withStashFile(files, file);
      if (!title) title = documentTitle || titleFromFilename(item.path);
    }
  }

  if (files.length > MAX_FILES) {
    return {
      ok: false,
      status: 413,
      error: "too_many_files",
      message: `A stache may have at most ${MAX_FILES} files.`,
      maxFiles: MAX_FILES,
    };
  }
  const totalBytes = files.reduce((sum, file) => sum + file.size, 0);
  if (totalBytes > MAX_TOTAL_BYTES) {
    return {
      ok: false,
      status: 413,
      error: "too_large",
      message: `Total stache size exceeds ${MAX_TOTAL_BYTES} bytes.`,
      maxBytes: MAX_TOTAL_BYTES,
    };
  }

  // Validate optional metadata patch before mutating R2 so invalid metadata
  // cannot leave half-applied file writes behind.
  const nextManifest: StashManifest = {
    ...manifest,
    files,
    title,
    description,
    csp: { ...manifest.csp, scriptHashes: [...scriptHashes] },
  };
  const removed = [...removedSet];
  const entryMode = nextManifest.entryMode ?? "auto";
  if (entryMode === "pinned" && nextManifest.entry && removed.includes(nextManifest.entry)) {
    nextManifest.entryMode = "auto";
  }
  nextManifest.entry = deriveEntry(nextManifest.files, nextManifest.entry, nextManifest.entryMode ?? "auto");
  nextManifest.kind = deriveKind(nextManifest.files, nextManifest.entry, nextManifest.kind);

  if (options.metadataPatch) {
    try {
      applyMetadataPatch(nextManifest, options.metadataPatch);
    } catch (error) {
      if (error instanceof StashError) {
        return { ok: false, status: 400, error: "bad_request", message: error.message };
      }
      throw error;
    }
  }

  // Snapshot replaced or deleted files into one bounded version before mutating R2.
  let versionId: string | null = null;
  if (options.snapshotExisting !== false) {
    const toSnapshot = new Set<string>();
    for (const item of sanitizedUploads) {
      if (existingPaths.has(item.path)) toSnapshot.add(item.path);
    }
    for (const path of removed) {
      if (existingPaths.has(path)) toSnapshot.add(path);
    }
    if (toSnapshot.size > 0) {
      const reason = sanitizedUploads.length > 0 ? "overwrite" : "delete";
      const version = await createVersion(env, manifest, {
        paths: [...toSnapshot],
        createdBy: actorEmail,
        reason,
      });
      versionId = version?.id ?? null;
    }
  }

  for (const write of writes) {
    await env.STACHE_BUCKET.put(`${base}/${write.path}`, write.bytes, {
      httpMetadata: { contentType: write.contentType },
      customMetadata: { sha256: write.sha256 },
    });
  }
  for (const path of removed) {
    await env.STACHE_BUCKET.delete(`${base}/${path}`);
  }

  Object.assign(manifest, nextManifest);
  const written = await writeStashManifest(env, manifest, { expectedBuildId });
  if (!written.ok) {
    return {
      ok: false,
      status: 409,
      error: "conflict",
      message: "This stache changed since you read it.",
      ...(written.buildId ? { buildId: written.buildId } : {}),
      ...(written.updatedAt ? { updatedAt: written.updatedAt } : {}),
    };
  }

  if (writes.length > 0) {
    try {
      const space = await loadSpace(env, manifest.space);
      if (space) await ensureSearchInstance(env, space);
    } catch (error) {
      console.error("search provision failed", error instanceof Error ? error.message : error);
    }
  }

  if (updatedMarkdownPaths.length > 0) {
    try {
      const last = updatedMarkdownPaths[updatedMarkdownPaths.length - 1];
      const sha256 = manifest.files.find((file) => file.path === last)?.sha256 ?? "";
      await stateStub(env, manifest.name).onExternalMarkdownUpdate(sha256);
    } catch (error) {
      console.error("collab reset failed", error instanceof Error ? error.message : error);
    }
  }

  return { ok: true, manifest, versionId, removed };
}

export type CreatePublishOutcome =
  | { ok: true; manifest: StashManifest }
  | {
      ok: false;
      status: number;
      error: string;
      message: string;
      maxBytes?: number;
      maxFiles?: number;
    };

/**
 * Create a new stache and optionally upload its initial files in one step.
 * Used by both `POST /api/stashes` and MCP `publish_stache`.
 */
export async function createAndPublishStash(
  env: Env,
  identity: Identity,
  body: Record<string, unknown>,
  uploads: PublishFileInput[] = [],
): Promise<CreatePublishOutcome> {
  try {
    const requestedName = stringField(body.name, "name", 64) ?? "";
    const requestedSeed = stringField(body.seed, "seed", 64) ?? "";
    const title = stringField(body.title, "title") ?? "";
    const description = stringField(body.description, "description", 1000) ?? "";
    const folder = folderField(body.folder) ?? "";
    const tags = Array.isArray(body.tags)
      ? body.tags
          .filter((tag): tag is string => typeof tag === "string")
          .map((tag) => tag.trim())
          .filter(Boolean)
          .slice(0, 12)
      : [];
    const requestedSpace = stringField(body.space, "space", 64);
    const space = await resolveSpace(env, identity, requestedSpace);
    if (!space) {
      return { ok: false, status: 404, error: "not_found", message: "No such space." };
    }
    if (!canWrite(space, identity, true)) {
      return {
        ok: false,
        status: 403,
        error: "forbidden",
        message: "You cannot create staches in this space.",
      };
    }
    if (body.exact !== undefined && typeof body.exact !== "boolean") {
      throw new StashError("exact must be true or false");
    }
    const exact = body.exact === true;

    let access: CompiledAccess;
    const compiled = compileAccessInput(body.access);
    if (compiled) {
      access = compiled;
    } else if (body.public === true) {
      access = { ...MEMBERS_ONLY, public: true };
    } else {
      access = { ...MEMBERS_ONLY };
    }

    const provenance = normalizeProvenance(body.provenance);
    const seed = requestedName || requestedSeed || title || "stache";
    const name = await allocateStashName(env, seed, exact);
    const csp = compileCspInput(body.csp, { mode: "artifact", connect: [], images: [] });

    const manifest: StashManifest = {
      schemaVersion: MANIFEST_SCHEMA_VERSION,
      name,
      space: space.id,
      title,
      description,
      kind: "file",
      folder,
      entry: "",
      entryMode: "auto",
      buildId: "",
      builtAt: new Date().toISOString(),
      tags,
      files: [],
      access,
      state: {
        enabled: true,
        maxBytes: DEFAULT_MAX_STATE_BYTES,
        write: { public: false, members: false, emails: [identity.email], roles: [] },
      },
      csp: { ...csp, scriptHashes: [] },
      ...(provenance ? { provenance } : {}),
    };

    if (uploads.length === 0) {
      await writeStashManifest(env, manifest);
      return { ok: true, manifest };
    }

    const postPatch: Record<string, unknown> = {};
    if (body.entry !== undefined) postPatch.entry = body.entry;
    if (body.entryMode !== undefined) postPatch.entryMode = body.entryMode;
    if (body.state !== undefined) postPatch.state = body.state;

    const applied = await applyFileChanges(env, manifest, identity.email, {
      uploads,
      metadataPatch: Object.keys(postPatch).length > 0 ? postPatch : undefined,
      snapshotExisting: false,
    });
    if (!applied.ok) return applied;
    return { ok: true, manifest: applied.manifest };
  } catch (error) {
    if (error instanceof StashError) {
      return { ok: false, status: 400, error: "bad_request", message: error.message };
    }
    throw error;
  }
}

export async function deleteStashObjects(
  env: Env,
  manifest: StashManifest,
): Promise<{ deleted: true; name: string; space: string; objects: number }> {
  if (manifest.rootPath !== undefined) {
    let objects = 0;
    if (manifest.rootPath) {
      try {
        const removed = await deleteFsPath(env, manifest.rootPath, { recursive: true });
        objects = removed.files + removed.dirs;
      } catch (error) {
        console.error("fs delete failed", manifest.rootPath, error instanceof Error ? error.message : error);
      }
    }
    await env.STACHE_BUCKET.delete(shareKey(manifest.name));
    invalidateManifest(manifest.name);
    try {
      await registryStub(env).remove(manifest.name);
    } catch (error) {
      console.error("registry remove failed", error instanceof Error ? error.message : error);
    }
    return { deleted: true, name: manifest.name, space: manifest.space, objects };
  }
  let objects = 0;
  for (const prefix of [
    `stashes/${manifest.name}/`,
    `spaces/${manifest.space}/stashes/${manifest.name}/`,
  ]) {
    let cursor: string | undefined;
    for (;;) {
      const page = await env.STACHE_BUCKET.list({ prefix, cursor });
      for (const object of page.objects) {
        await env.STACHE_BUCKET.delete(object.key);
        objects += 1;
      }
      if (!page.truncated || !page.cursor) break;
      cursor = page.cursor;
    }
  }

  invalidateManifest(manifest.name);
  try {
    await registryStub(env).remove(manifest.name);
  } catch (error) {
    console.error("registry remove failed", error instanceof Error ? error.message : error);
  }

  return { deleted: true, name: manifest.name, space: manifest.space, objects };
}
