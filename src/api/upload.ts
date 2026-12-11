import type { Env } from "../env";
import type { AuthContext } from "../auth/identity";
import { isSameOrigin, json } from "../http";
import { describeAccess, canWrite } from "../../shared/permissions";
import { invalidateManifest, loadManifest } from "../manifests";
import { loadSpace, resolveSpace } from "../spaces";
import { ensureSearchInstance } from "../search";
import { registryStub, stateStub } from "../clients";
import { isAdmin } from "../admin";
import { contentTypeFor } from "../../shared/content-types";
import { inlineScriptBodies } from "../../shared/inline-scripts";
import { manifestBase } from "../../shared/manifest";
import {
  MAX_UPLOAD_BYTES,
  decodeUploadPath,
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
} from "../../shared/upload";
import {
  MEMBERS_ONLY,
  StashError,
  compileAccessInput,
  compileCspInput,
} from "../../shared/config";
import {
  DEFAULT_MAX_STATE_BYTES,
  MANIFEST_SCHEMA_VERSION,
  STASH_NAME_RE,
  type CompiledAccess,
  type StashFile,
  type StashManifest,
} from "../../shared/types";
import {
  makeStashFile,
  renderMarkdownSource,
  withStashFile,
  writeStashManifest,
} from "../markdown-publish";
import { folderField, readJson, stringField } from "./body";
import { createVersion } from "../versions";
import { parseIfMatch } from "../../shared/versions";

const MAX_FILES = 500;
const MAX_TOTAL_BYTES = 500 * 1024 * 1024;

function forbidden(message: string): Response {
  return json({ error: "forbidden", message }, { status: 403 });
}

function unauthorized(): Response {
  return json(
    { error: "unauthorized", message: "Sign in or use a token to upload.", login: "/auth/login" },
    { status: 401 },
  );
}

function badRequest(message: string): Response {
  return json({ error: "bad_request", message }, { status: 400 });
}

async function sha256Base64(value: string): Promise<string> {
  const digest = await crypto.subtle.digest("SHA-256", new TextEncoder().encode(value));
  let binary = "";
  for (const byte of new Uint8Array(digest)) binary += String.fromCharCode(byte);
  return btoa(binary);
}

function normalizeContentType(header: string | null, path: string): string {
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


export function requireAdmin(env: Env, manifest: StashManifest, auth: AuthContext): Response | null {
  if (!auth.identity) return unauthorized();
  if (!isAdmin(env, auth.identity)) {
    return forbidden("Only stache admins can create, update or delete staches.");
  }
  return null;
}

/**
 * Stache writes are admin-only *and* scoped to a space, so an admin cannot
 * touch another account's personal space.
 */
export async function requireWritableSpace(
  env: Env,
  manifest: StashManifest,
  auth: AuthContext,
): Promise<Response | null> {
  if (!auth.identity) return unauthorized();
  const space = await loadSpace(env, manifest.space);
  if (!space) return json({ error: "not_found", message: "This stache's space is missing." }, { status: 404 });
  if (!canWrite(space, auth.identity, isAdmin(env, auth.identity))) {
    return forbidden("You cannot write in this space.");
  }
  return null;
}

async function allocateName(env: Env, seed: string, exact: boolean): Promise<string> {
  if (exact && STASH_NAME_RE.test(seed) && !(await loadManifest(env, seed))) return seed;
  const base = slugifyName(seed);
  for (let attempt = 0; attempt < 12; attempt += 1) {
    const candidate = suffixedName(base, randomSuffix());
    if (STASH_NAME_RE.test(candidate) && !(await loadManifest(env, candidate))) return candidate;
  }
  throw new StashError("could not find a free stache name; try a different one");
}

function stashUrl(name: string): string {
  return `/s/${name}/`;
}

/**
 * POST /api/stashes — create an R2-backed stash and return its slug.
 *
 * A name is only used verbatim when the caller explicitly supplies a valid,
 * free one. Otherwise the slug gets a four-character suffix, because "LP docs"
 * will otherwise collide with every other "LP docs".
 */
export async function handleCreateStash(
  request: Request,
  env: Env,
  auth: AuthContext,
): Promise<Response> {
  const identity = auth.identity;
  if (!identity) return unauthorized();
  if (!isAdmin(env, identity)) {
    return forbidden("Only stache admins can create staches.");
  }

  let body: Record<string, unknown>;
  try {
    body = await readJson(request);
  } catch (error) {
    if (error instanceof StashError) return badRequest(error.message);
    throw error;
  }

  try {
    const requestedName = stringField(body.name, "name", 64) ?? "";
    const requestedSeed = stringField(body.seed, "seed", 64) ?? "";
    const title = stringField(body.title, "title") ?? "";
    const description = stringField(body.description, "description", 1000) ?? "";
    const folder = folderField(body.folder) ?? "";
    const requestedSpace = stringField(body.space, "space", 64);
    const space = await resolveSpace(env, identity, requestedSpace);
    if (!space) {
      return json({ error: "not_found", message: "No such space." }, { status: 404 });
    }
    if (!canWrite(space, identity, true)) {
      return forbidden("You cannot create staches in this space.");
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

    // A name is a seed, not a lease on a URL: even a supplied name gets the
    // four-character suffix unless the caller asks for it verbatim with
    // `exact: true`. That stops the fifth "LP docs" from squatting the slug.
    const seed = requestedName || requestedSeed || title || "stache";
    const name = await allocateName(env, seed, exact);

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
      tags: [],
      files: [],
      access,
      state: {
        enabled: true,
        maxBytes: DEFAULT_MAX_STATE_BYTES,
        // The creator may write state; everyone else must be granted it.
        write: { public: false, members: false, emails: [identity.email], roles: [] },
      },
      csp: { ...csp, scriptHashes: [] },
    };

    await writeStashManifest(env, manifest);

    return json(
      {
        name,
        space: manifest.space,
        title: manifest.title,
        folder: manifest.folder ?? "",
        url: stashUrl(name),
        upload: { method: "PUT", path: `/api/stashes/${name}/files/<path>` },
        source: "upload",
        visibility: access.public ? "public" : "private",
      },
      { status: 201 },
    );
  } catch (error) {
    if (error instanceof StashError) return badRequest(error.message);
    throw error;
  }
}

/**
 * PUT /api/stashes/<name>/files/<path> — store one file and make it live.
 *
 * Markdown is rendered with the shared doc template. HTML keeps
 * its inline scripts, with their hashes added to the stash CSP. Everything
 * else is served as-is (PDFs, images, zips).
 */
export async function handleUpload(
  request: Request,
  env: Env,
  name: string,
  rawPathname: string,
  auth: AuthContext,
): Promise<Response> {
  if (!auth.identity) return unauthorized();
  const manifest = await loadManifest(env, name);
  if (!manifest) return json({ error: "not_found" }, { status: 404 });
  const denied = requireAdmin(env, manifest, auth);
  if (denied) return denied;
  const spaceDenied = await requireWritableSpace(env, manifest, auth);
  if (spaceDenied) return spaceDenied;

  const path = decodeUploadPath(rawPathname);
  if (!path) return badRequest("That file path is not valid.");

  // Optional compare-and-swap: an agent can say "only overwrite the build I
  // read" and get a 409 instead of silently clobbering a newer human edit.
  const ifMatch = parseIfMatch(request.headers.get("if-match"));
  if (ifMatch && ifMatch !== manifest.buildId) {
    return json(
      {
        error: "conflict",
        message: "This stache changed since you read it.",
        buildId: manifest.buildId,
        updatedAt: manifest.builtAt,
      },
      { status: 409 },
    );
  }

  const declared = Number(request.headers.get("content-length") ?? "0");
  if (Number.isFinite(declared) && declared > MAX_UPLOAD_BYTES) {
    return json({ error: "too_large", maxBytes: MAX_UPLOAD_BYTES }, { status: 413 });
  }

  const bytes = new Uint8Array(await request.arrayBuffer());
  if (bytes.byteLength === 0) return badRequest("The file is empty.");
  if (bytes.byteLength > MAX_UPLOAD_BYTES) {
    return json({ error: "too_large", maxBytes: MAX_UPLOAD_BYTES }, { status: 413 });
  }

  const currentPaths = new Set(manifest.files.map((file) => file.path));
  const nextPaths = new Set(currentPaths);
  nextPaths.add(path);
  if (isMarkdownPath(path)) nextPaths.add(htmlPathForMarkdown(path));
  const additions = [...nextPaths].filter((candidate) => !currentPaths.has(candidate)).length;
  if (manifest.files.length + additions > MAX_FILES) {
    return json({ error: "too_many_files", maxFiles: MAX_FILES }, { status: 413 });
  }
  const total = manifest.files.reduce((sum, file) => sum + file.size, 0);
  if (total + bytes.byteLength > MAX_TOTAL_BYTES) {
    return json({ error: "too_large", maxBytes: MAX_TOTAL_BYTES }, { status: 413 });
  }

  const base = manifestBase(manifest);
  const entryMode = manifest.entryMode ?? "auto";
  const writes: { path: string; bytes: Uint8Array; contentType: string }[] = [];
  let files = [...manifest.files];
  let kind = manifest.kind;
  let entry = manifest.entry;
  let title = manifest.title;
  let description = manifest.description;
  const scriptHashes = new Set(manifest.csp.scriptHashes);

  if (isMarkdownPath(path)) {
    const source = new TextDecoder().decode(bytes);
    const rendered = renderMarkdownSource({
      stash: name,
      path,
      source,
      description,
      builtAt: new Date().toISOString(),
    });
    for (const write of rendered.files) {
      const file = await makeStashFile(write.path, write.bytes, write.contentType);
      writes.push(write);
      files = withStashFile(files, file);
    }
    // The document names the stache when it has no title yet. A title given at
    // create time, with PATCH, or in the browser is never overwritten by a
    // later upload; rename with `PATCH /api/stashes/<slug>`.
    if (!title) title = rendered.title;
    if (rendered.description) description = rendered.description;
  } else {
    const contentType = normalizeContentType(request.headers.get("content-type"), path);
    let documentTitle = "";
    if (contentType.startsWith("text/html")) {
      const html = new TextDecoder().decode(bytes);
      documentTitle = titleFromHtml(html);
      for (const body of inlineScriptBodies(html)) {
        scriptHashes.add(`sha256-${await sha256Base64(body)}`);
      }
    }
    const file = await makeStashFile(path, bytes, contentType);
    writes.push({ path, bytes, contentType });
    files = withStashFile(files, file);
    // A single-file report usually has a real `<title>` even when it is stored
    // as `index.html`; only fall back to the filename when it does not.
    if (!title) title = documentTitle || titleFromFilename(path);
  }

  if (files.length > MAX_FILES) {
    return json({ error: "too_many_files", maxFiles: MAX_FILES }, { status: 413 });
  }

  // History: an overwrite snapshots the bytes it replaces, so a bad iteration
  // is always one click away from the previous good version. Bounded at 10;
  // never triggered by editor keystrokes.
  let versionId: string | null = null;
  if (manifest.files.some((file) => file.path === path)) {
    const version = await createVersion(env, manifest, {
      paths: [path],
      createdBy: auth.identity.email,
      reason: "overwrite",
    });
    versionId = version?.id ?? null;
  }

  for (const write of writes) {
    await env.STACHE_BUCKET.put(`${base}/${write.path}`, write.bytes, {
      httpMetadata: { contentType: write.contentType },
    });
  }

  manifest.files = files;
  manifest.entryMode = entryMode;
  manifest.entry = deriveEntry(files, entry, entryMode);
  manifest.kind = deriveKind(files, manifest.entry, kind);
  manifest.title = title;
  manifest.description = description;
  manifest.csp = { ...manifest.csp, scriptHashes: [...scriptHashes] };
  await writeStashManifest(env, manifest);

  // First upload in a space provisions its AI Search instance. Failures are
  // recorded on the space and never block the upload itself.
  try {
    const space = await loadSpace(env, manifest.space);
    if (space) await ensureSearchInstance(env, space);
  } catch (error) {
    console.error("search provision failed", error instanceof Error ? error.message : error);
  }

  if (isMarkdownPath(path)) {
    // A CLI/API push replaced the source under a live editor. Drop the Yjs
    // document so the next open re-seeds from the new markdown.
    try {
      const sha256 = manifest.files.find((file) => file.path === path)?.sha256 ?? "";
      await stateStub(env, manifest.name).onExternalMarkdownUpdate(sha256);
    } catch (error) {
      console.error(
        "collab reset failed",
        error instanceof Error ? error.message : error,
      );
    }
  }

  return json(
    {
      name: manifest.name,
      space: manifest.space,
      folder: manifest.folder ?? "",
      url: stashUrl(manifest.name),
      buildId: manifest.buildId,
      kind: manifest.kind,
      entry: manifest.entry,
      entryMode: manifest.entryMode ?? "auto",
      files: manifest.files.map((file) => ({
        path: file.path,
        size: file.size,
        contentType: file.contentType,
      })),
      versionId,
    },
    { status: 200 },
  );
}

/** DELETE /api/stashes/<name>/files/<path> */
export async function handleDeleteFile(
  _request: Request,
  env: Env,
  name: string,
  rawPathname: string,
  auth: AuthContext,
): Promise<Response> {
  if (!auth.identity) return unauthorized();
  const manifest = await loadManifest(env, name);
  if (!manifest) return json({ error: "not_found" }, { status: 404 });
  const denied = requireAdmin(env, manifest, auth);
  if (denied) return denied;
  const spaceDenied = await requireWritableSpace(env, manifest, auth);
  if (spaceDenied) return spaceDenied;

  const path = decodeUploadPath(rawPathname);
  if (!path) return badRequest("That file path is not valid.");
  if (!manifest.files.some((file) => file.path === path)) {
    return json({ error: "not_found", message: `No file “${path}”.` }, { status: 404 });
  }

  const base = manifestBase(manifest);
  const removedPaths = [path];
  // Deleting a `.md` source also removes the page rendered from it; leaving a
  // stale `.html` behind would keep serving content the admin deleted.
  if (isMarkdownPath(path)) {
    const rendered = htmlPathForMarkdown(path);
    if (manifest.files.some((file) => file.path === rendered)) removedPaths.push(rendered);
  }

  const version = await createVersion(env, manifest, {
    paths: removedPaths,
    createdBy: auth.identity.email,
    reason: "delete",
  });

  for (const removed of removedPaths) {
    await env.STACHE_BUCKET.delete(`${base}/${removed}`);
  }

  manifest.files = manifest.files.filter((file) => !removedPaths.includes(file.path));
  const entryMode = manifest.entryMode ?? "auto";
  if (entryMode === "pinned" && manifest.entry && removedPaths.includes(manifest.entry)) {
    // The pinned landing page is gone; go back to deriving it.
    manifest.entryMode = "auto";
  }
  manifest.entry = deriveEntry(manifest.files, manifest.entry, manifest.entryMode ?? "auto");
  manifest.kind = deriveKind(manifest.files, manifest.entry, manifest.kind);
  await writeStashManifest(env, manifest);

  return json({
    name: manifest.name,
    entry: manifest.entry,
    entryMode: manifest.entryMode ?? "auto",
    removed: removedPaths,
    versionId: version?.id ?? null,
    files: manifest.files.map((file) => ({ path: file.path, size: file.size })),
  });
}

/** PATCH /api/stashes/<name> — title, description and view access. */
export async function handleUpdateStash(
  request: Request,
  env: Env,
  name: string,
  auth: AuthContext,
): Promise<Response> {
  if (!auth.identity) return unauthorized();
  const manifest = await loadManifest(env, name);
  if (!manifest) return json({ error: "not_found" }, { status: 404 });
  const denied = requireAdmin(env, manifest, auth);
  if (denied) return denied;
  const spaceDenied = await requireWritableSpace(env, manifest, auth);
  if (spaceDenied) return spaceDenied;
  if (auth.via === "cookie" || auth.via === "dev") {
    if (!isSameOrigin(request, env) || request.headers.get("x-stache-csrf") !== "1") {
      return forbidden("Cross-origin or missing CSRF header on cookie update.");
    }
  }

  let body: Record<string, unknown>;
  try {
    body = await readJson(request);
  } catch (error) {
    if (error instanceof StashError) return badRequest(error.message);
    throw error;
  }

  try {
    const title = stringField(body.title, "title");
    const description = stringField(body.description, "description", 1000);
    const folder = folderField(body.folder);
    const tags = Array.isArray(body.tags)
      ? body.tags.filter((tag): tag is string => typeof tag === "string").map((tag) => tag.trim()).filter(Boolean).slice(0, 12)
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
        // An empty pinned entry means "always show the folder view".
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

    await writeStashManifest(env, manifest);
  } catch (error) {
    if (error instanceof StashError) return badRequest(error.message);
    throw error;
  }

  return json({
    name: manifest.name,
    space: manifest.space,
    title: manifest.title,
    description: manifest.description,
    folder: manifest.folder ?? "",
    tags: manifest.tags,
    entry: manifest.entry,
    entryMode: manifest.entryMode ?? "auto",
    access: manifest.access,
    accessSummary: describeAccess(manifest.access),
    state: manifest.state,
    url: stashUrl(manifest.name),
  });
}

/** DELETE /api/stashes/<name> — the stash and every object under it. */
export async function handleDeleteStash(
  request: Request,
  env: Env,
  name: string,
  auth: AuthContext,
): Promise<Response> {
  if (!auth.identity) return unauthorized();
  const manifest = await loadManifest(env, name);
  if (!manifest) return json({ error: "not_found" }, { status: 404 });
  const denied = requireAdmin(env, manifest, auth);
  if (denied) return denied;
  const spaceDenied = await requireWritableSpace(env, manifest, auth);
  if (spaceDenied) return spaceDenied;
  if (auth.via === "cookie" || auth.via === "dev") {
    if (!isSameOrigin(request, env) || request.headers.get("x-stache-csrf") !== "1") {
      return forbidden("Cross-origin or missing CSRF header on cookie delete.");
    }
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

  invalidateManifest(name);
  try {
    await registryStub(env).remove(name);
  } catch (error) {
    console.error("registry remove failed", error instanceof Error ? error.message : error);
  }

  return json({ deleted: true, name, space: manifest.space, objects });
}
