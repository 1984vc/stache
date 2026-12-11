import type { Env } from "../env";
import type { MaybeIdentity } from "../../shared/types";
import { canRead, canWriteState } from "../../shared/permissions";
import { loadManifest } from "../manifests";
import { loadSpace } from "../spaces";
import { isAdmin } from "../admin";
import { json } from "../http";
import type { AuthVia } from "../auth/identity";
import type { WriteOutcome } from "../durable/state";
import { stateStub } from "../clients";

function etag(version: number): string {
  return `"v${version}"`;
}

function docResponse(doc: { version: number }, status = 200): Response {
  return json(doc, { status, headers: { etag: etag(doc.version) } });
}

function parseIfMatch(header: string | null): number | null {
  if (!header) return null;
  const match = header.match(/(\d+)/);
  if (!match) return null;
  const value = Number(match[1]);
  return Number.isFinite(value) ? value : null;
}

function originAllowed(request: Request, env: Env): boolean {
  const origin = request.headers.get("origin");
  if (!origin) return true;
  const expected = env.PUBLIC_ORIGIN?.replace(/\/+$/, "") || new URL(request.url).origin;
  return origin === expected;
}

export async function handleState(
  request: Request,
  env: Env,
  name: string,
  identity: MaybeIdentity,
  via: AuthVia,
): Promise<Response> {
  const manifest = await loadManifest(env, name);
  if (!manifest) return json({ error: "not_found", message: "No such stache." }, { status: 404 });
  const space = await loadSpace(env, manifest.space);
  if (!space) return json({ error: "not_found", message: "No such stache." }, { status: 404 });

  if (!canRead(manifest, space, identity, isAdmin(env, identity))) {
    return json(
      { error: "forbidden", message: "You do not have access to this stache." },
      { status: identity ? 403 : 401 },
    );
  }

  if (!manifest.state.enabled) {
    return json({ error: "state_disabled", message: "This stache does not have state enabled." }, { status: 404 });
  }

  const stub = stateStub(env, name);

  if (request.method === "GET" || request.method === "HEAD") {
    const doc = await stub.get();
    return docResponse(doc);
  }

  // Everything below mutates state.
  if (!identity || !canWriteState(manifest.state, space, identity)) {
    return json(
      { error: "forbidden", message: "Your account may read this stache but may not write its state." },
      { status: 403 },
    );
  }

  if (!originAllowed(request, env)) {
    return json({ error: "forbidden", message: "Cross-origin writes are not allowed." }, { status: 403 });
  }
  // Cookie-authenticated writes need a header a cross-site form cannot set.
  // Bearer tokens are not ambient credentials, so they skip this check.
  if (via === "cookie" || via === "dev") {
    if (request.headers.get("x-stache-csrf") !== "1") {
      return json({ error: "csrf", message: "Missing X-Stache-CSRF header." }, { status: 403 });
    }
  }

  const maxBytes = manifest.state.maxBytes;

  if (request.method === "DELETE") {
    const doc = await stub.reset(identity.email);
    return docResponse(doc);
  }

  if (request.method !== "PUT" && request.method !== "PATCH") {
    return json({ error: "method_not_allowed" }, { status: 405, headers: { allow: "GET, PUT, PATCH, DELETE" } });
  }

  const declaredLength = Number(request.headers.get("content-length") ?? "0");
  if (declaredLength > maxBytes + 4096) {
    return json({ error: "too_large", maxBytes }, { status: 413 });
  }

  const text = await request.text();
  if (text.trim() === "") {
    return json({ error: "bad_request", message: "A JSON body is required." }, { status: 400 });
  }
  if (new TextEncoder().encode(text).byteLength > maxBytes) {
    return json({ error: "too_large", maxBytes }, { status: 413 });
  }

  let parsed: unknown;
  try {
    parsed = JSON.parse(text);
  } catch {
    return json({ error: "bad_request", message: "The body is not valid JSON." }, { status: 400 });
  }
  if (request.method === "PATCH" && (parsed === null || typeof parsed !== "object" || Array.isArray(parsed))) {
    return json({ error: "bad_request", message: "A merge patch must be a JSON object." }, { status: 400 });
  }

  const jsonBody = JSON.stringify(parsed);
  const ifMatch = parseIfMatch(request.headers.get("if-match"));
  const input = { json: jsonBody, actor: identity.email, maxBytes, ifMatch };

  const outcome: WriteOutcome =
    request.method === "PUT" ? await stub.put(input) : await stub.patch(input);

  if (outcome.ok) return docResponse(outcome.doc);

  const failure = outcome as Exclude<WriteOutcome, { ok: true }>;
  switch (failure.reason) {
    case "conflict":
      return json(
        { error: "conflict", message: "The state changed since you read it.", ...failure.doc },
        { status: 412, headers: { etag: etag(failure.doc.version) } },
      );
    case "too_large":
      return json(
        { error: "too_large", message: `State must stay under ${failure.maxBytes} bytes.`, maxBytes: failure.maxBytes },
        { status: 413 },
      );
    case "rate_limited":
      return json(
        { error: "rate_limited", retryAfterSeconds: failure.retryAfterSeconds },
        { status: 429, headers: { "retry-after": String(failure.retryAfterSeconds) } },
      );
    case "bad_request":
      return json({ error: "bad_request", message: failure.message }, { status: 400 });
  }
}

export async function handleAudit(
  request: Request,
  env: Env,
  name: string,
  identity: MaybeIdentity,
): Promise<Response> {
  const manifest = await loadManifest(env, name);
  if (!manifest) return json({ error: "not_found" }, { status: 404 });
  const space = await loadSpace(env, manifest.space);
  if (!space) return json({ error: "not_found" }, { status: 404 });
  if (!canRead(manifest, space, identity, isAdmin(env, identity))) {
    return json({ error: "forbidden" }, { status: identity ? 403 : 401 });
  }
  if (!manifest.state.enabled) return json({ error: "state_disabled" }, { status: 404 });

  const limit = Number(new URL(request.url).searchParams.get("limit") ?? "50");
  const stub = stateStub(env, name);
  return json({ entries: await stub.audit(Number.isFinite(limit) ? limit : 50) });
}

/**
 * GET /api/stashes/<name>/state/ws — real-time read-only state subscription
 * socket. Anyone who can read the stache can subscribe; writes still go
 * through PUT/PATCH with full CSRF/CAS/rate-limit checks.
 */
export async function handleStateWebSocket(
  request: Request,
  env: Env,
  name: string,
  identity: MaybeIdentity,
): Promise<Response> {
  if ((request.headers.get("upgrade") ?? "").toLowerCase() !== "websocket") {
    return json({ error: "upgrade_required", message: "Expected a WebSocket upgrade." }, { status: 426 });
  }
  if (!originAllowed(request, env)) {
    return json({ error: "forbidden", message: "Cross-origin WebSocket connections are not allowed." }, { status: 403 });
  }
  const manifest = await loadManifest(env, name);
  if (!manifest) return json({ error: "not_found" }, { status: 404 });
  const space = await loadSpace(env, manifest.space);
  if (!space) return json({ error: "not_found" }, { status: 404 });
  if (!canRead(manifest, space, identity, isAdmin(env, identity))) {
    return json({ error: "forbidden" }, { status: identity ? 403 : 401 });
  }
  if (!manifest.state.enabled) {
    return json({ error: "state_disabled", message: "This stache does not have state enabled." }, { status: 404 });
  }

  const headers = new Headers(request.headers);
  headers.set("x-stache-ws-kind", "state");
  return stateStub(env, name).fetch(new Request(request.url, { headers }));
}
