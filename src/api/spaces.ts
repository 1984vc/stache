import type { Env } from "../env";
import type { AuthContext } from "../auth/identity";
import type { Space } from "../../shared/types";
import { isSameOrigin, json } from "../http";
import { isAdmin } from "../admin";
import { loadIndex } from "../manifests";
import {
  deleteSpaceContents,
  deleteSpaceRecord,
  ensurePersonalSpace,
  listSpaces,
  loadSpace,
  resolveTeamSpaceId,
  searchEnabled,
  writeSpace,
} from "../spaces";
import { canRead, canSeeSpace } from "../../shared/permissions";
import {
  createTeamSpace,
  defaultSpaceSearch,
  isPersonalSpaceId,
  spaceSummary,
} from "../../shared/spaces";
import { deleteSearchInstance } from "../search";
import { compileAccessInput, StashError } from "../../shared/config";
import { readJson } from "./body";

function unauthorized(): Response {
  return json(
    { error: "unauthorized", message: "Sign in to manage spaces.", login: "/auth/login" },
    { status: 401 },
  );
}

function forbidden(message: string): Response {
  return json({ error: "forbidden", message }, { status: 403 });
}

function badRequest(message: string): Response {
  return json({ error: "bad_request", message }, { status: 400 });
}

function csrfDenied(request: Request, env: Env, auth: AuthContext): Response | null {
  if (auth.via !== "cookie" && auth.via !== "dev") return null;
  if (isSameOrigin(request, env) && request.headers.get("x-stache-csrf") === "1") return null;
  return json(
    { error: "forbidden", message: "Cross-origin or missing CSRF header." },
    { status: 403 },
  );
}

export interface SpaceView extends Space {
  accessSummary: string;
  count: number;
  url: string;
  deletable: boolean;
}

function spaceView(space: Space, count: number): SpaceView {
  return {
    ...space,
    accessSummary: spaceSummary(space),
    count,
    url: `/?space=${encodeURIComponent(space.id)}`,
    deletable: space.kind !== "personal",
  };
}

/**
 * GET /api/spaces — every space the caller can see, with stache counts.
 *
 * Personal spaces appear only for their owner; team spaces appear for members
 * and for global admins. Anonymous callers get 401.
 */
export async function handleSpaceList(env: Env, auth: AuthContext): Promise<Response> {
  const identity = auth.identity;
  if (!identity) return unauthorized();
  const admin = isAdmin(env, identity);

  // Lazily provision an admin's personal space (covers tokens and post-wipe logins).
  if (admin) {
    try {
      await ensurePersonalSpace(env, identity);
    } catch (error) {
      console.error("personal space provisioning failed", error instanceof Error ? error.message : error);
    }
  }

  const index = await loadIndex(env);
  const spaces = (await listSpaces(env)).filter((space) => canSeeSpace(space, identity, admin));

  const views = spaces
    .map((space) => {
      const count = index.filter(
        (entry) => entry.space === space.id && canRead(entry, space, identity, admin),
      ).length;
      return spaceView(space, count);
    })
    .sort((a, b) => {
      if (a.kind !== b.kind) return a.kind === "personal" ? -1 : 1;
      return a.name.localeCompare(b.name) || a.id.localeCompare(b.id);
    });

  return json({
    spaces: views,
    signedIn: true,
    admin,
    viewer: { email: identity.email, name: identity.name ?? null, admin },
  });
}

/** POST /api/spaces — admin creates a team space. */
export async function handleCreateSpace(
  request: Request,
  env: Env,
  auth: AuthContext,
): Promise<Response> {
  const identity = auth.identity;
  if (!identity) return unauthorized();
  if (!isAdmin(env, identity)) return forbidden("Only stache admins can create spaces.");
  const csrf = csrfDenied(request, env, auth);
  if (csrf) return csrf;

  let body: Record<string, unknown>;
  try {
    body = await readJson(request);
  } catch (error) {
    if (error instanceof StashError) return badRequest(error.message);
    throw error;
  }

  const name = typeof body.name === "string" ? body.name.trim() : "";
  if (!name) return badRequest("name is required");
  if (name.length > 80) return badRequest("name must be 80 characters or fewer");

  const requestedId = typeof body.id === "string" ? body.id.trim() : "";
  const id = resolveTeamSpaceId(requestedId || undefined, name);
  if (!id) return badRequest("id must be a safe lowercase slug (letters, digits, . _ -)");
  if (isPersonalSpaceId(id)) return badRequest("personal- ids are reserved for personal spaces");

  if (await loadSpace(env, id)) {
    return json({ error: "conflict", message: `Space “${id}” already exists.` }, { status: 409 });
  }

  let access;
  try {
    access = compileAccessInput(body.access) ?? { public: false, members: false, emails: [], roles: [] };
  } catch (error) {
    if (error instanceof StashError) return badRequest(error.message);
    throw error;
  }
  if (body.allowPublic !== undefined && typeof body.allowPublic !== "boolean") {
    return badRequest("allowPublic must be true or false");
  }

  const enabled = searchEnabled(env);
  const searchInput =
    body.search && typeof body.search === "object" && !Array.isArray(body.search)
      ? (body.search as { ocr?: unknown })
      : {};
  const search = defaultSpaceSearch(enabled);
  if (enabled && searchInput.ocr === true) search.ocr = true;

  const space = createTeamSpace({
    id,
    name,
    access,
    allowPublic: body.allowPublic !== false,
    search,
    createdBy: identity.email,
  });
  await writeSpace(env, space);

  return json(spaceView(space, 0), { status: 201 });
}

/** PATCH /api/spaces/:id — rename, change access, or toggle search. */
export async function handleUpdateSpace(
  request: Request,
  env: Env,
  id: string,
  auth: AuthContext,
): Promise<Response> {
  const identity = auth.identity;
  if (!identity) return unauthorized();
  if (!isAdmin(env, identity)) return forbidden("Only stache admins can update spaces.");
  const csrf = csrfDenied(request, env, auth);
  if (csrf) return csrf;

  const space = await loadSpace(env, id);
  if (!space) return json({ error: "not_found" }, { status: 404 });
  if (space.kind === "personal") return forbidden("Personal spaces are managed by their owner's login.");
  const wasSearchEnabled = space.search.enabled;

  let body: Record<string, unknown>;
  try {
    body = await readJson(request);
  } catch (error) {
    if (error instanceof StashError) return badRequest(error.message);
    throw error;
  }

  const previousInstanceId = space.search.instanceId;
  try {
    if (body.name !== undefined) {
      if (typeof body.name !== "string" || !body.name.trim()) {
        return badRequest("name must be a non-empty string");
      }
      if (body.name.trim().length > 80) return badRequest("name must be 80 characters or fewer");
      space.name = body.name.trim();
    }
    if (body.access !== undefined) {
      const access = compileAccessInput(body.access);
      if (!access) return badRequest("access must be a mapping");
      space.access = access;
    }
    if (body.allowPublic !== undefined) {
      if (typeof body.allowPublic !== "boolean") return badRequest("allowPublic must be true or false");
      space.allowPublic = body.allowPublic;
    }
    if (body.search !== undefined) {
      if (!body.search || typeof body.search !== "object" || Array.isArray(body.search)) {
        return badRequest("search must be a mapping");
      }
      const raw = body.search as { enabled?: unknown; ocr?: unknown };
      if (raw.enabled !== undefined && typeof raw.enabled !== "boolean") {
        return badRequest("search.enabled must be true or false");
      }
      if (raw.ocr !== undefined && typeof raw.ocr !== "boolean") {
        return badRequest("search.ocr must be true or false");
      }
      if (raw.enabled === false) {
        space.search = {
          ...space.search,
          enabled: false,
          status: "disabled",
          instanceId: undefined,
          lastSyncAt: undefined,
        };
      } else if (raw.enabled === true) {
        if (!searchEnabled(env)) {
          return badRequest("search is not configured on this server");
        }
        space.search = {
          ...space.search,
          enabled: true,
          status: space.search.status === "ready" ? "ready" : "pending",
        };
      }
      if (raw.ocr === true) space.search.ocr = true;
      if (raw.ocr === false) space.search.ocr = false;
    }
  } catch (error) {
    if (error instanceof StashError) return badRequest(error.message);
    throw error;
  }

  // Disabling search deletes the instance so extracted text is purged.
  if (wasSearchEnabled && !space.search.enabled) {
    await deleteSearchInstance(env, {
      ...space,
      search: { ...space.search, instanceId: previousInstanceId },
    });
  }

  await writeSpace(env, space);
  const index = await loadIndex(env);
  const count = index.filter(
    (entry) => entry.space === space.id && canRead(entry, space, identity, isAdmin(env, identity)),
  ).length;
  return json(spaceView(space, count));
}

/**
 * DELETE /api/spaces/:id[?force=1] — remove a team space.
 *
 * `space.json` goes first so a failure halfway through fails closed: callers
 * cannot see the space while its remaining objects are cleaned up.
 */
export async function handleDeleteSpace(
  request: Request,
  env: Env,
  id: string,
  auth: AuthContext,
): Promise<Response> {
  const identity = auth.identity;
  if (!identity) return unauthorized();
  if (!isAdmin(env, identity)) return forbidden("Only stache admins can delete spaces.");
  const csrf = csrfDenied(request, env, auth);
  if (csrf) return csrf;

  const space = await loadSpace(env, id);
  if (!space) return json({ error: "not_found" }, { status: 404 });
  if (space.kind === "personal") return forbidden("Personal spaces cannot be deleted.");

  const url = new URL(request.url);
  const force = url.searchParams.get("force") === "1";
  const index = await loadIndex(env);
  const owned = index.filter((entry) => entry.space === space.id);
  if (owned.length > 0 && !force) {
    return json(
      {
        error: "conflict",
        message: `This space still holds ${owned.length} stache${owned.length === 1 ? "" : "s"}. Pass force=1 to delete them.`,
        stashes: owned.length,
      },
      { status: 409 },
    );
  }

  await deleteSpaceRecord(env, space.id);
  if (space.search.enabled) {
    await deleteSearchInstance(env, space);
  }
  const removed = await deleteSpaceContents(env, space);
  return json({ deleted: true, id: space.id, ...removed });
}
