import type { Env } from "../env";
import type { AuthContext } from "../auth/identity";
import { isSameOrigin, json } from "../http";
import { describeAccess, canWrite } from "../../shared/permissions";
import { loadManifest } from "../manifests";
import { loadSpace } from "../spaces";
import { isAdmin } from "../admin";
import { MAX_UPLOAD_BYTES, decodeUploadPath } from "../../shared/upload";
import { StashError } from "../../shared/config";
import type { StashManifest } from "../../shared/types";
import { writeStashManifest } from "../markdown-publish";
import { readJson } from "./body";
import {
  applyFileChanges,
  applyMetadataPatch,
  createAndPublishStash,
  deleteStashObjects,
} from "../publish";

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

function stashUrl(name: string): string {
  return `/s/${name}/`;
}

export function requireAdmin(env: Env, _manifest: StashManifest, auth: AuthContext): Response | null {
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

  const created = await createAndPublishStash(env, identity, body);
  if (!created.ok) {
    return json(
      { error: created.error, message: created.message },
      { status: created.status },
    );
  }
  const { manifest } = created;
  return json(
    {
      name: manifest.name,
      space: manifest.space,
      title: manifest.title,
      folder: manifest.folder ?? "",
      url: stashUrl(manifest.name),
      upload: { method: "PUT", path: `/api/stashes/${manifest.name}/files/<path>` },
      source: "upload",
      visibility: manifest.access.public ? "public" : "private",
      ...(manifest.provenance ? { provenance: manifest.provenance } : {}),
    },
    { status: 201 },
  );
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

  const declared = Number(request.headers.get("content-length") ?? "0");
  if (Number.isFinite(declared) && declared > MAX_UPLOAD_BYTES) {
    return json({ error: "too_large", maxBytes: MAX_UPLOAD_BYTES }, { status: 413 });
  }

  const bytes = new Uint8Array(await request.arrayBuffer());
  if (bytes.byteLength === 0) return badRequest("The file is empty.");
  if (bytes.byteLength > MAX_UPLOAD_BYTES) {
    return json({ error: "too_large", maxBytes: MAX_UPLOAD_BYTES }, { status: 413 });
  }

  const applied = await applyFileChanges(env, manifest, auth.identity.email, {
    uploads: [{ path, bytes, contentType: request.headers.get("content-type") }],
    ifMatch: request.headers.get("if-match"),
  });
  if (!applied.ok) {
    const payload: Record<string, unknown> = {
      error: applied.error,
      message: applied.message,
    };
    if (applied.buildId !== undefined) payload.buildId = applied.buildId;
    if (applied.updatedAt !== undefined) payload.updatedAt = applied.updatedAt;
    if (applied.maxBytes !== undefined) payload.maxBytes = applied.maxBytes;
    if (applied.maxFiles !== undefined) payload.maxFiles = applied.maxFiles;
    return json(payload, { status: applied.status });
  }

  const updated = applied.manifest;
  return json(
    {
      name: updated.name,
      space: updated.space,
      folder: updated.folder ?? "",
      url: stashUrl(updated.name),
      buildId: updated.buildId,
      kind: updated.kind,
      entry: updated.entry,
      entryMode: updated.entryMode ?? "auto",
      files: updated.files.map((file) => ({
        path: file.path,
        size: file.size,
        contentType: file.contentType,
      })),
      versionId: applied.versionId,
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

  const applied = await applyFileChanges(env, manifest, auth.identity.email, {
    deletePaths: [path],
  });
  if (!applied.ok) {
    return json({ error: applied.error, message: applied.message }, { status: applied.status });
  }

  return json({
    name: applied.manifest.name,
    entry: applied.manifest.entry,
    entryMode: applied.manifest.entryMode ?? "auto",
    removed: applied.removed,
    versionId: applied.versionId,
    files: applied.manifest.files.map((file) => ({ path: file.path, size: file.size })),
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
    applyMetadataPatch(manifest, body);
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
    ...(manifest.provenance ? { provenance: manifest.provenance } : {}),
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

  return json(await deleteStashObjects(env, manifest));
}
