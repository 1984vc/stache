import type { Env } from "../env";
import type { MaybeIdentity, Space, StashManifest } from "../../shared/types";
import type { AuthContext } from "../auth/identity";
import { canRead } from "../../shared/permissions";
import { isSameOrigin, json } from "../http";
import { loadManifest } from "../manifests";
import { loadSpace } from "../spaces";
import { isAdmin } from "../admin";
import { stateStub } from "../clients";
import {
  MAX_COMMENTS_PER_STACHE,
  fileExistsForComment,
  normalizeCommentInput,
} from "../../shared/comments";

interface Target {
  manifest: StashManifest;
  space: Space;
}

async function loadReadableTarget(
  env: Env,
  name: string,
  identity: MaybeIdentity,
): Promise<Target | Response> {
  const manifest = await loadManifest(env, name);
  if (!manifest) return json({ error: "not_found" }, { status: 404 });
  const space = await loadSpace(env, manifest.space);
  if (!space) return json({ error: "not_found" }, { status: 404 });
  if (!canRead(manifest, space, identity, isAdmin(env, identity))) {
    return json({ error: "forbidden" }, { status: identity ? 403 : 401 });
  }
  return { manifest, space };
}

/**
 * Cookie-authenticated mutations need a header a cross-site form cannot set.
 * Bearer tokens are not ambient credentials, so they only need a same-origin
 * request (a browser page cannot add an Authorization header cross-site).
 */
function mutationAllowed(request: Request, env: Env, via: AuthContext["via"]): Response | null {
  if (!isSameOrigin(request, env)) {
    return json({ error: "forbidden", message: "Cross-origin writes are not allowed." }, { status: 403 });
  }
  if ((via === "cookie" || via === "dev") && request.headers.get("x-stache-csrf") !== "1") {
    return json({ error: "csrf", message: "Missing X-Stache-CSRF header." }, { status: 403 });
  }
  return null;
}

async function readJsonBody(request: Request): Promise<unknown> {
  const declared = Number(request.headers.get("content-length") ?? "0");
  if (Number.isFinite(declared) && declared > 64 * 1024) return undefined;
  const text = await request.text();
  if (new TextEncoder().encode(text).byteLength > 64 * 1024) return undefined;
  if (!text.trim()) return {};
  try {
    return JSON.parse(text);
  } catch {
    return undefined;
  }
}

function summarize(comments: { resolvedAt: string | null }[]): { total: number; open: number } {
  const total = comments.length;
  return { total, open: comments.filter((comment) => comment.resolvedAt === null).length };
}

/** GET /api/stashes/<name>/comments */
export async function handleCommentList(
  _request: Request,
  env: Env,
  name: string,
  identity: MaybeIdentity,
): Promise<Response> {
  // Discussion is internal even when the artifact itself is public.
  if (!identity) {
    return json({ error: "unauthorized", message: "Sign in to read review notes.", login: "/auth/login" }, { status: 401 });
  }
  const target = await loadReadableTarget(env, name, identity);
  if (target instanceof Response) return target;
  const comments = await stateStub(env, name).listComments();
  return json({ comments, ...summarize(comments) });
}

/** POST /api/stashes/<name>/comments */
export async function handleCommentCreate(
  request: Request,
  env: Env,
  name: string,
  auth: AuthContext,
): Promise<Response> {
  if (!auth.identity) {
    return json({ error: "unauthorized", message: "Sign in to comment.", login: "/auth/login" }, { status: 401 });
  }
  const target = await loadReadableTarget(env, name, auth.identity);
  if (target instanceof Response) return target;

  const denied = mutationAllowed(request, env, auth.via);
  if (denied) return denied;

  const parsed = normalizeCommentInput(await readJsonBody(request));
  if (!parsed.ok) return json({ error: "bad_request", message: parsed.message }, { status: 400 });
  const paths = target.manifest.files.map((file) => file.path);
  if (!fileExistsForComment(parsed.value.file, paths)) {
    return json({ error: "bad_request", message: `No file “${parsed.value.file}” in this stache.` }, { status: 400 });
  }

  const comment = await stateStub(env, name).addComment({
    id: crypto.randomUUID(),
    file: parsed.value.file,
    anchor: parsed.value.anchor,
    body: parsed.value.body,
    authorEmail: auth.identity.email,
    authorName: auth.identity.name || auth.identity.email,
  });
  if (!comment) {
    return json(
      { error: "too_many_comments", message: `This stache already has ${MAX_COMMENTS_PER_STACHE} notes.` },
      { status: 413 },
    );
  }
  const comments = await stateStub(env, name).listComments();
  return json({ comment, comments, ...summarize(comments) }, { status: 201 });
}

/** PATCH /api/stashes/<name>/comments/<id> — resolve or reopen. */
export async function handleCommentUpdate(
  request: Request,
  env: Env,
  name: string,
  id: string,
  auth: AuthContext,
): Promise<Response> {
  if (!auth.identity) {
    return json({ error: "unauthorized", message: "Sign in to update comments." }, { status: 401 });
  }
  const target = await loadReadableTarget(env, name, auth.identity);
  if (target instanceof Response) return target;

  const denied = mutationAllowed(request, env, auth.via);
  if (denied) return denied;

  const body = await readJsonBody(request);
  if (!body || typeof body !== "object" || Array.isArray(body)) {
    return json({ error: "bad_request", message: "A JSON object is required." }, { status: 400 });
  }
  const resolved = (body as { resolved?: unknown }).resolved;
  if (typeof resolved !== "boolean") {
    return json({ error: "bad_request", message: "resolved must be true or false." }, { status: 400 });
  }

  const comment = await stateStub(env, name).setCommentResolved(id, resolved, auth.identity.email);
  if (!comment) return json({ error: "not_found" }, { status: 404 });
  const comments = await stateStub(env, name).listComments();
  return json({ comment, comments, ...summarize(comments) });
}

/** DELETE /api/stashes/<name>/comments/<id> — the author or an admin. */
export async function handleCommentDelete(
  request: Request,
  env: Env,
  name: string,
  id: string,
  auth: AuthContext,
): Promise<Response> {
  if (!auth.identity) {
    return json({ error: "unauthorized", message: "Sign in to delete comments." }, { status: 401 });
  }
  const target = await loadReadableTarget(env, name, auth.identity);
  if (target instanceof Response) return target;

  const denied = mutationAllowed(request, env, auth.via);
  if (denied) return denied;

  const comments = await stateStub(env, name).listComments();
  const existing = comments.find((comment) => comment.id === id);
  if (!existing) return json({ error: "not_found" }, { status: 404 });
  if (existing.authorEmail !== auth.identity.email && !isAdmin(env, auth.identity)) {
    return json({ error: "forbidden", message: "Only the author or an admin can delete a note." }, { status: 403 });
  }

  await stateStub(env, name).deleteComment(id);
  const remaining = comments.filter((comment) => comment.id !== id);
  return json({ deleted: true, comments: remaining, ...summarize(remaining) });
}
