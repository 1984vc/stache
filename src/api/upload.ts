import type { Env } from "../env";
import type { AuthContext } from "../auth/identity";
import { isSameOrigin, json } from "../http";
import { describeAccess } from "../../shared/permissions";
import { invalidateManifest, loadManifest } from "../manifests";
import { registryStub } from "../clients";
import { isAdmin } from "../admin";
import { indexEntryFor } from "../../shared/manifest";
import { contentTypeFor } from "../../shared/content-types";
import { inlineScriptBodies } from "../../shared/inline-scripts";
import {
  MAX_UPLOAD_BYTES,
  decodeUploadPath,
  deriveEntry,
  deriveKind,
  isMarkdownPath,
  randomSuffix,
  slugifyName,
  suffixedName,
  titleFromFilename,
} from "../../shared/upload";
import {
  MEMBERS_ONLY,
  StashError,
  compileAccessInput,
} from "../../shared/config";
import {
  createMarkdown,
  firstHeading,
  renderMarkdownPage,
  splitSimpleFrontMatter,
} from "../../shared/markdown";
import {
  DEFAULT_MAX_STATE_BYTES,
  MANIFEST_SCHEMA_VERSION,
  STASH_NAME_RE,
  type CompiledAccess,
  type StashFile,
  type StashManifest,
} from "../../shared/types";

const MAX_FILES = 500;
const MAX_TOTAL_BYTES = 500 * 1024 * 1024;
const MAX_JSON_BYTES = 64 * 1024;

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

async function readJson(request: Request): Promise<Record<string, unknown>> {
  const declared = Number(request.headers.get("content-length") ?? "0");
  if (Number.isFinite(declared) && declared > MAX_JSON_BYTES) {
    throw new StashError("that request body is too large");
  }
  const text = await request.text();
  if (text.trim() === "") return {};
  if (new TextEncoder().encode(text).byteLength > MAX_JSON_BYTES) {
    throw new StashError("that request body is too large");
  }
  let parsed: unknown;
  try {
    parsed = JSON.parse(text);
  } catch {
    throw new StashError("the body is not valid JSON");
  }
  if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) {
    throw new StashError("the body must be a JSON object");
  }
  return parsed as Record<string, unknown>;
}

function stringField(value: unknown, field: string, max = 300): string | undefined {
  if (value === undefined) return undefined;
  if (typeof value !== "string") throw new StashError(`${field} must be a string`);
  const trimmed = value.trim();
  if (trimmed.length > max) throw new StashError(`${field} is longer than ${max} characters`);
  return trimmed;
}

async function sha256Hex(data: ArrayBuffer | Uint8Array | string): Promise<string> {
  const bytes = typeof data === "string" ? new TextEncoder().encode(data) : data;
  const digest = await crypto.subtle.digest("SHA-256", bytes as BufferSource);
  return [...new Uint8Array(digest)].map((byte) => byte.toString(16).padStart(2, "0")).join("");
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


function requireAdmin(env: Env, manifest: StashManifest, auth: AuthContext): Response | null {
  if (!auth.identity) return unauthorized();
  if (!isAdmin(env, auth.identity)) {
    return forbidden("Only stache admins can create, update or delete staches.");
  }
  return null;
}

function manifestIdentity(manifest: StashManifest): string {
  return JSON.stringify({
    name: manifest.name,
    title: manifest.title,
    description: manifest.description,
    kind: manifest.kind,
    entry: manifest.entry,
    access: manifest.access,
    state: manifest.state,
    files: manifest.files
      .map((file) => `${file.path}\u0000${file.sha256}\u0000${file.contentType}`)
      .sort(),
  });
}

async function writeManifest(env: Env, manifest: StashManifest): Promise<void> {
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
    // The listing is a cache over R2; the scan will pick this up.
    console.error("registry upsert failed", error instanceof Error ? error.message : error);
  }
}

function withFile(files: StashFile[], file: StashFile): StashFile[] {
  return [...files.filter((existing) => existing.path !== file.path), file].sort((a, b) =>
    a.path.localeCompare(b.path),
  );
}

async function makeFile(path: string, bytes: Uint8Array, contentType: string): Promise<StashFile> {
  return {
    path,
    size: bytes.byteLength,
    sha256: await sha256Hex(bytes),
    contentType,
  };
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

    const manifest: StashManifest = {
      schemaVersion: MANIFEST_SCHEMA_VERSION,
      name,
      title,
      description,
      kind: "file",
      entry: "",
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
      csp: { mode: "strict", scriptHashes: [], connect: [], images: [] },
    };

    await writeManifest(env, manifest);

    return json(
      {
        name,
        title: manifest.title,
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

  const path = decodeUploadPath(rawPathname);
  if (!path) return badRequest("That file path is not valid.");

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
  const additional = isMarkdownPath(path) && path !== "index.html" ? 1 : 0;
  if (!currentPaths.has(path) && manifest.files.length + additional >= MAX_FILES) {
    return json({ error: "too_many_files", maxFiles: MAX_FILES }, { status: 413 });
  }
  const total = manifest.files.reduce((sum, file) => sum + file.size, 0);
  if (total + bytes.byteLength > MAX_TOTAL_BYTES) {
    return json({ error: "too_large", maxBytes: MAX_TOTAL_BYTES }, { status: 413 });
  }

  const writes: { path: string; bytes: Uint8Array; contentType: string }[] = [];
  let files = [...manifest.files];
  let kind = manifest.kind;
  let entry = manifest.entry;
  let title = manifest.title;
  let description = manifest.description;
  const scriptHashes = new Set(manifest.csp.scriptHashes);

  if (isMarkdownPath(path)) {
    const source = new TextDecoder().decode(bytes);
    const { data, content } = splitSimpleFrontMatter(source);
    const docTitle = (data.title ?? "").trim() || firstHeading(content) || titleFromFilename(path);
    const docDescription = (data.description ?? "").trim();
    const rendered = renderMarkdownPage({
      md: createMarkdown({ stash: name }),
      source: content,
      stash: name,
      siteTitle: docTitle,
      description: docDescription || description,
      pageTitle: docTitle,
      pages: [],
      currentPath: "index.html",
      builtAt: manifest.builtAt,
    });
    const htmlBytes = new TextEncoder().encode(rendered.html);

    const sourceFile = await makeFile(path, bytes, "text/markdown; charset=utf-8");
    const pageFile = await makeFile("index.html", htmlBytes, "text/html; charset=utf-8");
    writes.push({ path, bytes, contentType: sourceFile.contentType });
    writes.push({ path: "index.html", bytes: htmlBytes, contentType: pageFile.contentType });
    files = withFile(withFile(files, sourceFile), pageFile);
    kind = "markdown";
    entry = "index.html";
    // A markdown document is now the primary content, so its title wins.
    // PATCH the stash afterwards if you want a different one.
    title = docTitle;
    if (docDescription) description = docDescription;
  } else {
    const contentType = normalizeContentType(request.headers.get("content-type"), path);
    if (contentType.startsWith("text/html")) {
      const html = new TextDecoder().decode(bytes);
      for (const body of inlineScriptBodies(html)) {
        scriptHashes.add(`sha256-${await sha256Base64(body)}`);
      }
    }
    const file = await makeFile(path, bytes, contentType);
    writes.push({ path, bytes, contentType });
    files = withFile(files, file);
    kind = deriveKind(path, kind);
    entry = deriveEntry(files, path === "index.html" ? "index.html" : manifest.entry);
    if (!title) title = titleFromFilename(path);
  }

  if (files.length > MAX_FILES) {
    return json({ error: "too_many_files", maxFiles: MAX_FILES }, { status: 413 });
  }

  const base = `stashes/${manifest.name}/files`;
  for (const write of writes) {
    await env.STACHE_BUCKET.put(`${base}/${write.path}`, write.bytes, {
      httpMetadata: { contentType: write.contentType },
    });
  }

  manifest.files = files;
  manifest.kind = kind;
  manifest.entry = entry;
  manifest.title = title;
  manifest.description = description;
  manifest.csp = { ...manifest.csp, scriptHashes: [...scriptHashes] };
  await writeManifest(env, manifest);

  return json(
    {
      name: manifest.name,
      url: stashUrl(manifest.name),
      buildId: manifest.buildId,
      kind: manifest.kind,
      entry: manifest.entry,
      files: manifest.files.map((file) => ({
        path: file.path,
        size: file.size,
        contentType: file.contentType,
      })),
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

  const path = decodeUploadPath(rawPathname);
  if (!path) return badRequest("That file path is not valid.");
  if (!manifest.files.some((file) => file.path === path)) {
    return json({ error: "not_found", message: `No file “${path}”.` }, { status: 404 });
  }

  await env.STACHE_BUCKET.delete(`stashes/${manifest.name}/files/${path}`);

  manifest.files = manifest.files.filter((file) => file.path !== path);
  manifest.entry = deriveEntry(manifest.files, manifest.entry);
  if (manifest.files.length === 0) manifest.kind = "file";
  await writeManifest(env, manifest);

  return json({
    name: manifest.name,
    entry: manifest.entry,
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
    const tags = Array.isArray(body.tags)
      ? body.tags.filter((tag): tag is string => typeof tag === "string").map((tag) => tag.trim()).filter(Boolean).slice(0, 12)
      : undefined;
    const access = compileAccessInput(body.access);

    if (title !== undefined) manifest.title = title;
    if (description !== undefined) manifest.description = description;
    if (tags !== undefined) manifest.tags = tags;
    if (access) manifest.access = access;
    if (body.public === true) manifest.access = { ...manifest.access, public: true };
    if (body.public === false) manifest.access = { ...manifest.access, public: false };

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

    await writeManifest(env, manifest);
  } catch (error) {
    if (error instanceof StashError) return badRequest(error.message);
    throw error;
  }

  return json({
    name: manifest.name,
    title: manifest.title,
    description: manifest.description,
    tags: manifest.tags,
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
  if (auth.via === "cookie" || auth.via === "dev") {
    if (!isSameOrigin(request, env) || request.headers.get("x-stache-csrf") !== "1") {
      return forbidden("Cross-origin or missing CSRF header on cookie delete.");
    }
  }

  let cursor: string | undefined;
  let removed = 0;
  for (;;) {
    const page = await env.STACHE_BUCKET.list({ prefix: `stashes/${name}/`, cursor });
    for (const object of page.objects) {
      await env.STACHE_BUCKET.delete(object.key);
      removed += 1;
    }
    if (!page.truncated || !page.cursor) break;
    cursor = page.cursor;
  }

  invalidateManifest(name);
  try {
    await registryStub(env).remove(name);
  } catch (error) {
    console.error("registry remove failed", error instanceof Error ? error.message : error);
  }

  return json({ deleted: true, name, objects: removed });
}
