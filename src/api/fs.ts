import type { Env } from "../env";
import type { AuthContext } from "../auth/identity";
import type { StashShare } from "../../shared/types";
import { isAdmin } from "../admin";
import { isSameOrigin, json } from "../http";
import { MAX_UPLOAD_BYTES } from "../../shared/upload";
import {
  FsError,
  copyFsPath,
  deleteFsPath,
  fsListDir,
  fsMkdir,
  fsParentPath,
  fsStat,
  listShares,
  moveFsPath,
  normalizeFsPath,
  normalizeFsContentType,
  readFsFile,
  shareDirectory,
  unshareDirectory,
  updateShare,
  writeFsFile,
  type ShareInput,
} from "../fs";
import { readJson, stringField } from "./body";
import { StashError } from "../../shared/config";
import { describeAccess } from "../../shared/permissions";

function requireAdmin(env: Env, auth: AuthContext): Response | null {
  if (!auth.identity) {
    return json({ error: "unauthorized", message: "Sign in as an admin to use the filesystem." }, { status: 401 });
  }
  if (!isAdmin(env, auth.identity)) {
    return json({ error: "forbidden", message: "Only stache admins can use the filesystem." }, { status: 403 });
  }
  return null;
}

function mutationAllowed(request: Request, env: Env, auth: AuthContext): Response | null {
  if (auth.via !== "bearer" && !isSameOrigin(request, env)) {
    return json({ error: "forbidden", message: "Cross-origin writes are not allowed." }, { status: 403 });
  }
  if ((auth.via === "cookie" || auth.via === "dev") && request.headers.get("x-stache-csrf") !== "1") {
    return json({ error: "csrf", message: "Missing X-Stache-CSRF header." }, { status: 403 });
  }
  return null;
}

function pathError(): Response {
  return json({ error: "bad_request", message: "That path is not valid." }, { status: 400 });
}

function fsErrorResponse(error: unknown): Response {
  if (error instanceof FsError) {
    return json({ error: error.code, message: error.message }, { status: error.status });
  }
  if (error instanceof StashError) {
    return json({ error: "bad_request", message: error.message }, { status: 400 });
  }
  throw error;
}

function shareSummary(share: StashShare) {
  return {
    slug: share.slug,
    path: `/${share.path}`,
    title: share.title,
    description: share.description,
    kind: share.kind,
    entry: share.entry,
    entryMode: share.entryMode,
    tags: share.tags,
    access: share.access,
    accessSummary: describeAccess(share.access),
    state: share.state,
    csp: share.csp,
    url: `/s/${share.slug}/`,
    createdAt: share.createdAt,
    updatedAt: share.updatedAt,
  };
}

function apiPath(path: string): string {
  return path ? `/${path}` : "/";
}

export async function handleFsApi(
  request: Request,
  env: Env,
  url: URL,
  parts: string[],
  auth: AuthContext,
): Promise<Response> {
  const denied = requireAdmin(env, auth);
  if (denied) return denied;

  const method = request.method.toUpperCase();
  const action = parts[2] ?? "";
  const mutating = method !== "GET" && method !== "HEAD";
  if (mutating) {
    const blocked = mutationAllowed(request, env, auth);
    if (blocked) return blocked;
  }

  try {
    if (action === "list" || (action === "" && method === "GET")) {
      const path = normalizeFsPath(url.searchParams.get("path") ?? "/", { allowRoot: true });
      if (path === null) return pathError();
      const entries = await fsListDir(env, path);
      const shares = await listShares(env);
      const share = shares.find((item) => item.path === path) ?? null;
      return json({
        path: apiPath(path),
        parent: path ? apiPath(fsParentPath(path)) : null,
        share: share ? shareSummary(share) : null,
        entries: entries.map((entry) => ({
          ...entry,
          path: apiPath(entry.path),
          shared: entry.type === "dir" ? Boolean(entry.share) : false,
        })),
      });
    }

    if (action === "stat") {
      const path = normalizeFsPath(url.searchParams.get("path") ?? "/", { allowRoot: true });
      if (path === null) return pathError();
      const stat = await fsStat(env, path);
      if (!stat) return json({ error: "not_found", message: `No path at ${apiPath(path)}.` }, { status: 404 });
      let shareInfo: ReturnType<typeof shareSummary> | null = null;
      if (stat.type === "dir" && stat.share) {
        const found = (await listShares(env)).find((item) => item.slug === stat.share);
        if (found) shareInfo = shareSummary(found);
      }
      return json({ ...stat, path: apiPath(path), shareInfo });
    }

    if (action === "file") {
      const path = normalizeFsPath(url.searchParams.get("path") ?? "", { allowRoot: false });
      if (path === null) return pathError();
      if (method === "GET" || method === "HEAD") {
        const stat = await fsStat(env, path);
        if (!stat || stat.type !== "file") {
          return json({ error: "not_found", message: `No file at ${apiPath(path)}.` }, { status: 404 });
        }
        if (method === "HEAD") {
          return new Response(null, {
            status: 200,
            headers: {
              "content-type": stat.contentType,
              "content-length": String(stat.size),
              etag: `"${stat.sha256.slice(0, 32)}"`,
            },
          });
        }
        const range = request.headers.get("range") ?? undefined;
        const object = await readFsFile(env, path, range ? { range: new Headers({ range }) } : undefined);
        if (!object) {
          return json({ error: "not_found", message: `No file at ${apiPath(path)}.` }, { status: 404 });
        }
        const headers = new Headers({
          "content-type": normalizeFsContentType(object.httpMetadata?.contentType, path),
          "content-length": String(object.size),
          etag: `"${stat.sha256.slice(0, 32)}"`,
          "cache-control": "private, no-store",
          "x-content-type-options": "nosniff",
        });
        return new Response(object.body, { status: 200, headers });
      }
      if (method === "PUT") {
        const bytes = new Uint8Array(await request.arrayBuffer());
        if (bytes.byteLength > MAX_UPLOAD_BYTES) {
          return json({ error: "too_large", maxBytes: MAX_UPLOAD_BYTES }, { status: 413 });
        }
        const contentType = request.headers.get("content-type");
        const result = await writeFsFile(env, path, bytes, contentType);
        return json({
          file: {
            path: apiPath(path),
            size: result.size,
            sha256: result.sha256,
            contentType: result.contentType,
          },
        });
      }
      return json({ error: "method_not_allowed" }, { status: 405, headers: { allow: "GET, HEAD, PUT" } });
    }

    if (action === "dir") {
      if (method !== "POST") return json({ error: "method_not_allowed" }, { status: 405, headers: { allow: "POST" } });
      const body = await readJson(request);
      const path = normalizeFsPath(body.path, { allowRoot: false });
      if (path === null) return pathError();
      await fsMkdir(env, path);
      return json({ created: true, path: apiPath(path) }, { status: 201 });
    }

    if (action === "move") {
      if (method !== "POST") return json({ error: "method_not_allowed" }, { status: 405, headers: { allow: "POST" } });
      const body = await readJson(request);
      const from = normalizeFsPath(body.from, { allowRoot: false });
      const to = normalizeFsPath(body.to, { allowRoot: false });
      if (from === null || to === null || !from || !to) return pathError();
      const result = await moveFsPath(env, from, to);
      return json({ ok: true, from: apiPath(from), to: apiPath(to), ...result });
    }

    if (action === "copy") {
      if (method !== "POST") return json({ error: "method_not_allowed" }, { status: 405, headers: { allow: "POST" } });
      const body = await readJson(request);
      const from = normalizeFsPath(body.from, { allowRoot: false });
      const to = normalizeFsPath(body.to, { allowRoot: false });
      if (from === null || to === null || !from || !to) return pathError();
      const result = await copyFsPath(env, from, to, { recursive: body.recursive === true });
      return json({ ok: true, from: apiPath(from), to: apiPath(to), ...result });
    }

    if (action === "" && method === "DELETE") {
      const path = normalizeFsPath(url.searchParams.get("path") ?? "", { allowRoot: false });
      if (path === null || !path) return pathError();
      const recursive = url.searchParams.get("recursive") === "1" || url.searchParams.get("recursive") === "true";
      const result = await deleteFsPath(env, path, { recursive });
      return json({ deleted: true, path: apiPath(path), ...result });
    }

    return json({ error: "not_found" }, { status: 404 });
  } catch (error) {
    return fsErrorResponse(error);
  }
}

export async function handleSharesApi(
  request: Request,
  env: Env,
  url: URL,
  parts: string[],
  auth: AuthContext,
): Promise<Response> {
  const denied = requireAdmin(env, auth);
  if (denied) return denied;
  const method = request.method.toUpperCase();
  const mutating = method !== "GET" && method !== "HEAD";
  if (mutating) {
    const blocked = mutationAllowed(request, env, auth);
    if (blocked) return blocked;
  }
  try {
    if (parts.length === 2) {
      if (method === "GET") {
        const shares = await listShares(env);
        return json({ shares: shares.map(shareSummary) });
      }
      if (method === "POST") {
        const body = await readJson(request);
        const path = body.path;
        if (typeof path !== "string") {
          return json({ error: "bad_request", message: "path is required." }, { status: 400 });
        }
        const input: ShareInput = body;
        const result = await shareDirectory(env, path, input, auth.identity?.email ?? "admin");
        return json({ share: shareSummary(result.share), created: result.created }, { status: result.created ? 201 : 200 });
      }
      return json({ error: "method_not_allowed" }, { status: 405, headers: { allow: "GET, POST" } });
    }
    const id = decodeURIComponent(parts[2] ?? "");
    if (parts.length === 3) {
      if (method === "GET") {
        const share = (await listShares(env)).find((item) => item.slug === id);
        if (!share) return json({ error: "not_found" }, { status: 404 });
        return json({ share: shareSummary(share) });
      }
      if (method === "PATCH") {
        const body = await readJson(request);
        const share = await updateShare(env, id, body as ShareInput, auth.identity?.email ?? "admin");
        return json({ share: shareSummary(share) });
      }
      if (method === "DELETE") {
        const share = await unshareDirectory(env, id);
        return json({ deleted: true, slug: share.slug, path: apiPath(share.path) });
      }
      return json({ error: "method_not_allowed" }, { status: 405, headers: { allow: "GET, PATCH, DELETE" } });
    }
    return json({ error: "not_found" }, { status: 404 });
  } catch (error) {
    return fsErrorResponse(error);
  }
}
