import type { Env } from "../env";
import type { MaybeIdentity } from "../../shared/types";
import type { AuthContext } from "../auth/identity";
import { canRead } from "../../shared/permissions";
import { isSameOrigin, json } from "../http";
import { loadManifest } from "../manifests";
import { loadSpace } from "../spaces";
import { isAdmin } from "../admin";
import {
  createVersion,
  deleteVersion,
  getVersion,
  listVersions,
  readVersionFile,
  restoreVersion,
} from "../versions";
import { isVersionId } from "../../shared/versions";
import { requireAdmin, requireWritableSpace } from "./upload";
import { readJson, stringField } from "./body";
import { StashError } from "../../shared/config";

function mutationAllowed(request: Request, env: Env, via: AuthContext["via"]): Response | null {
  if (!isSameOrigin(request, env)) {
    return json({ error: "forbidden", message: "Cross-origin writes are not allowed." }, { status: 403 });
  }
  if ((via === "cookie" || via === "dev") && request.headers.get("x-stache-csrf") !== "1") {
    return json({ error: "csrf", message: "Missing X-Stache-CSRF header." }, { status: 403 });
  }
  return null;
}

/** GET /api/stashes/<name>/versions — newest first. */
export async function handleVersionList(
  _request: Request,
  env: Env,
  name: string,
  identity: MaybeIdentity,
): Promise<Response> {
  // Version metadata names the people who made edits, so it is never
  // anonymous, even for a public stache.
  if (!identity) {
    return json({ error: "unauthorized", message: "Sign in to read version history.", login: "/auth/login" }, { status: 401 });
  }
  const manifest = await loadManifest(env, name);
  if (!manifest) return json({ error: "not_found" }, { status: 404 });
  const space = await loadSpace(env, manifest.space);
  if (!space) return json({ error: "not_found" }, { status: 404 });
  if (!canRead(manifest, space, identity, isAdmin(env, identity))) {
    return json({ error: "forbidden" }, { status: identity ? 403 : 401 });
  }
  const versions = await listVersions(env, manifest);
  return json({ versions, buildId: manifest.buildId });
}

/**
 * POST /api/stashes/<name>/versions — take an explicit checkpoint.
 *
 * Body: `{ path?: string, label?: string }`. With `path`, only that file is
 * snapshotted (the browser editor's "Save version" button); without it the
 * whole stache is. This is the only path that creates versions on demand — the
 * editor never snapshots per keystroke.
 */
export async function handleVersionCreate(
  request: Request,
  env: Env,
  name: string,
  auth: AuthContext,
): Promise<Response> {
  const manifest = await loadManifest(env, name);
  if (!manifest) return json({ error: "not_found" }, { status: 404 });
  const denied = requireAdmin(env, manifest, auth);
  if (denied) return denied;
  const spaceDenied = await requireWritableSpace(env, manifest, auth);
  if (spaceDenied) return spaceDenied;
  const blocked = mutationAllowed(request, env, auth.via);
  if (blocked) return blocked;

  let body: Record<string, unknown>;
  let requestedPath: string | undefined;
  let label: string | undefined;
  try {
    body = await readJson(request);
    requestedPath = stringField(body.path, "path", 512);
    label = stringField(body.label, "label", 80);
  } catch (error) {
    if (error instanceof StashError) {
      return json({ error: "bad_request", message: error.message }, { status: 400 });
    }
    throw error;
  }
  if (requestedPath !== undefined && !manifest.files.some((file) => file.path === requestedPath)) {
    return json({ error: "not_found", message: `No file “${requestedPath}” in this stache.` }, { status: 404 });
  }

  const version = await createVersion(env, manifest, {
    paths: requestedPath ? [requestedPath] : manifest.files.map((file) => file.path),
    createdBy: auth.identity?.email ?? "unknown",
    reason: "manual",
    label,
  });
  if (!version) {
    return json(
      { error: "empty", message: "There is nothing to snapshot yet." },
      { status: 409 },
    );
  }
  return json({ version, versions: await listVersions(env, manifest) }, { status: 201 });
}

/** POST /api/stashes/<name>/versions/<id>/restore */
export async function handleVersionRestore(
  request: Request,
  env: Env,
  name: string,
  id: string,
  auth: AuthContext,
): Promise<Response> {
  const manifest = await loadManifest(env, name);
  if (!manifest) return json({ error: "not_found" }, { status: 404 });
  const denied = requireAdmin(env, manifest, auth);
  if (denied) return denied;
  const spaceDenied = await requireWritableSpace(env, manifest, auth);
  if (spaceDenied) return spaceDenied;
  const blocked = mutationAllowed(request, env, auth.via);
  if (blocked) return blocked;
  if (!isVersionId(id)) return json({ error: "not_found" }, { status: 404 });

  const result = await restoreVersion(env, manifest, id, auth.identity?.email ?? "unknown");
  if (!result) return json({ error: "not_found" }, { status: 404 });
  return json({
    restored: true,
    id,
    files: result.files,
    buildId: result.buildId,
    versions: await listVersions(env, manifest),
  });
}

/** GET /api/stashes/<name>/versions/<id>/files/<path> — preview a snapshot. */
export async function handleVersionFile(
  _request: Request,
  env: Env,
  name: string,
  id: string,
  rawPath: string,
  identity: MaybeIdentity,
): Promise<Response> {
  if (!identity) {
    return json({ error: "unauthorized", message: "Sign in to read version history.", login: "/auth/login" }, { status: 401 });
  }
  const manifest = await loadManifest(env, name);
  if (!manifest) return json({ error: "not_found" }, { status: 404 });
  const space = await loadSpace(env, manifest.space);
  if (!space) return json({ error: "not_found" }, { status: 404 });
  if (!canRead(manifest, space, identity, isAdmin(env, identity))) {
    return json({ error: "forbidden" }, { status: identity ? 403 : 401 });
  }
  if (!isVersionId(id)) return json({ error: "not_found" }, { status: 404 });

  const version = await getVersion(env, manifest, id);
  if (!version) return json({ error: "not_found" }, { status: 404 });
  const path = rawPath
    .split("/")
    .map((part) => {
      try {
        return decodeURIComponent(part);
      } catch {
        return part;
      }
    })
    .join("/");
  const entry = version.files.find((file) => file.path === path);
  if (!entry) return json({ error: "not_found" }, { status: 404 });
  const object = await readVersionFile(env, manifest, id, path);
  if (!object) return json({ error: "not_found" }, { status: 404 });

  const headers = new Headers({
    "content-type": entry.contentType,
    "content-length": String(object.size),
    "cache-control": "private, no-store",
    "x-content-type-options": "nosniff",
    "content-disposition": `inline; filename="${path.split("/").pop() ?? "file"}"`,
  });
  return new Response(object.body, { headers });
}

/** DELETE /api/stashes/<name>/versions/<id> */
export async function handleVersionDelete(
  request: Request,
  env: Env,
  name: string,
  id: string,
  auth: AuthContext,
): Promise<Response> {
  const manifest = await loadManifest(env, name);
  if (!manifest) return json({ error: "not_found" }, { status: 404 });
  const denied = requireAdmin(env, manifest, auth);
  if (denied) return denied;
  const spaceDenied = await requireWritableSpace(env, manifest, auth);
  if (spaceDenied) return spaceDenied;
  const blocked = mutationAllowed(request, env, auth.via);
  if (blocked) return blocked;
  if (!isVersionId(id)) return json({ error: "not_found" }, { status: 404 });

  const removed = await deleteVersion(env, manifest, id);
  if (!removed) return json({ error: "not_found" }, { status: 404 });
  return json({ deleted: true, id, versions: await listVersions(env, manifest) });
}
