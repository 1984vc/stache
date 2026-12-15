import type { Env } from "../env";
import type { AuthContext } from "../auth/identity";
import type { Identity, MaybeIdentity, Space, StashManifest } from "../../shared/types";
import { isSameOrigin, json } from "../http";
import { isAdmin } from "../admin";
import { loadManifest } from "../manifests";
import {
  ensurePersonalSpace,
  fsRootSpace,
  loadSpace,
  resolveSpace,
  searchEnabled,
  visibleSpaces,
  writeSpace,
} from "../spaces";
import { listShares } from "../fs";
import { canRead, canSeeSpace } from "../../shared/permissions";
import { isMarkdownPath, htmlPathForMarkdown } from "../../shared/upload";
import { folderIsWithin } from "../../shared/folders";
import {
  ensureSearchInstance,
  searchBackend,
  searchInstanceName,
  type AiSearchError,
} from "../search";
import { STASH_NAME_RE } from "../../shared/types";
import { isValidSpaceId } from "../../shared/spaces";
import { renderSearchPage } from "../pages/search";

const KEY_RE = /^spaces\/([^/]+)\/stashes\/([^/]+)\/files\/(.+)$/;
const MAX_SPACES = 50;
const MAX_LIMIT = 50;
const SYNC_COOLDOWN_MS = 30_000;

export interface SearchParams {
  q: string;
  space: string | null;
  stash: string | null;
  folder: string | null;
  limit: number;
}

export interface SearchHit {
  space: string;
  spaceName: string;
  stash: string;
  title: string;
  folder: string;
  path: string;
  url: string;
  score: number;
  snippet: string;
}

export interface SearchError {
  instanceId: string;
  message: string;
}

export interface SearchData {
  query: string;
  hits: SearchHit[];
  count: number;
  spaces: { id: string; name: string }[];
  errors: SearchError[];
}

export type SearchOutcome =
  | { ok: true; data: SearchData }
  | { ok: false; status: number; error: string; message: string };

/** Parse an AI Search R2 source key: `spaces/<space>/stashes/<name>/files/<path>`. */
export function parseSearchKey(
  key: string,
): { space: string; stash: string; path: string } | null {
  const match = KEY_RE.exec(key);
  if (!match) return null;
  const space = match[1] as string;
  const stash = match[2] as string;
  const path = match[3] as string;
  if (!isValidSpaceId(space) || !STASH_NAME_RE.test(stash) || !path) return null;
  return { space, stash, path };
}

/**
 * Which path a hit should open and what identifies it for deduplication.
 *
 * AI Search indexes both the `.md` source and the rendered `.html` page. A
 * search result should open the rendered page, and the pair should count once.
 */
export function resultTarget(
  manifest: StashManifest,
  path: string,
): { key: string; served: string } {
  if (isMarkdownPath(path)) {
    return { key: `${manifest.name}:${htmlPathForMarkdown(path)}`, served: htmlPathForMarkdown(path) };
  }
  if (/\.html?$/i.test(path)) {
    const source = manifest.files.find(
      (file) => isMarkdownPath(file.path) && htmlPathForMarkdown(file.path) === path,
    );
    if (source) return { key: `${manifest.name}:${path}`, served: path };
  }
  return { key: `${manifest.name}:${path}`, served: path };
}

function stashUrl(name: string, path: string): string {
  const encoded = path
    .split("/")
    .filter(Boolean)
    .map(encodeURIComponent)
    .join("/");
  return `/s/${encodeURIComponent(name)}/${encoded}`;
}

function snippet(text: string | undefined): string {
  if (!text) return "";
  const flat = text.replace(/\s+/g, " ").trim();
  return flat.length > 360 ? `${flat.slice(0, 357)}…` : flat;
}

function chunks<T>(items: T[], size: number): T[][] {
  const out: T[][] = [];
  for (let index = 0; index < items.length; index += size) {
    out.push(items.slice(index, index + size));
  }
  return out;
}

async function searchRateAllowed(env: Env, identity: Identity): Promise<boolean> {
  if (!env.SEARCH_RATE) return true;
  try {
    return (await env.SEARCH_RATE.limit({ key: `search:${identity.email.toLowerCase()}` })).success;
  } catch (error) {
    // A rate-limit outage must not take search down; the caller is an admin.
    console.error("search rate limit failed", error instanceof Error ? error.message : error);
    return true;
  }
}

/**
 * Run a permission-filtered AI Search query across the caller's spaces.
 *
 * Search is admin-only. Even so, every returned chunk is re-checked against the
 * current manifest and space, so a narrowed or deleted stache disappears
 * immediately instead of waiting for the next index sync.
 */
export async function runSearch(
  env: Env,
  identity: MaybeIdentity,
  params: SearchParams,
): Promise<SearchOutcome> {
  const backend = searchBackend(env);
  if (!identity || !isAdmin(env, identity)) {
    return { ok: false, status: 403, error: "forbidden", message: "Search is admin-only." };
  }
  if (!backend) {
    return {
      ok: false,
      status: 503,
      error: "search_disabled",
      message: "Search is not configured on this server.",
    };
  }

  const fsShares = await listShares(env);
  if (fsShares.length > 0) {
    return runFsSearch(env, identity, params, backend, fsShares);
  }

  let targets: Space[];
  if (params.space) {
    const space = await resolveSpace(env, identity, params.space);
    if (!space || !canSeeSpace(space, identity, true)) {
      return { ok: false, status: 404, error: "not_found", message: "No such space." };
    }
    if (!space.search.enabled) {
      return {
        ok: false,
        status: 404,
        error: "search_disabled",
        message: "Search is not enabled in this space.",
      };
    }
    targets = [space];
  } else {
    targets = (await visibleSpaces(env, identity, true)).filter((space) => space.search.enabled);
    if (targets.length > MAX_SPACES) {
      return {
        ok: false,
        status: 400,
        error: "too_many_spaces",
        message: `Choose a space; there are more than ${MAX_SPACES} searchable spaces.`,
      };
    }
  }

  const errors: SearchError[] = [];
  const prepared = await Promise.all(
    targets.map(async (space) => {
      const ready = await ensureSearchInstance(env, space);
      if (ready?.search.instanceId) return ready;
      const reloaded = await loadSpace(env, space.id);
      errors.push({
        instanceId: searchInstanceName(space.id),
        message: reloaded?.search.lastError ?? "Could not provision this space's search index.",
      });
      return null;
    }),
  );

  const searchable = prepared.filter(
    (space): space is Space => Boolean(space?.search.instanceId),
  );
  const spaceByInstance = new Map(
    searchable.map((space) => [space.search.instanceId as string, space]),
  );

  if (searchable.length === 0) {
    return {
      ok: true,
      data: { query: params.q, hits: [], count: 0, spaces: [], errors },
    };
  }

  const overFetch = Math.min(Math.max(params.limit * 3, params.limit), 50);
  const results = await Promise.allSettled(
    chunks([...spaceByInstance.keys()], 10).map((batch) =>
      backend.search(batch, params.q, overFetch),
    ),
  );

  const hits = new Map<string, SearchHit>();
  for (const result of results) {
    if (result.status === "rejected") {
      errors.push({
        instanceId: "search",
        message: result.reason instanceof Error ? result.reason.message : String(result.reason),
      });
      continue;
    }
    for (const searchError of result.value.errors as AiSearchError[]) {
      errors.push({
        instanceId: searchError.instance_id ?? "search",
        message: searchError.message ?? "Search failed.",
      });
    }

    for (const chunk of result.value.chunks) {
      const key = chunk.item?.key;
      if (!key) continue;
      const parsed = parseSearchKey(key);
      if (!parsed) continue;

      const space = spaceByInstance.get(chunk.instance_id ?? parsed.space);
      if (!space || space.id !== parsed.space) continue;

      const manifest = await loadManifest(env, parsed.stash);
      if (!manifest || manifest.space !== space.id) continue;
      if (!manifest.files.some((file) => file.path === parsed.path)) continue;
      if (!canRead(manifest, space, identity, true)) continue;
      if (params.stash && manifest.name !== params.stash) continue;
      if (params.folder && !folderIsWithin(manifest.folder ?? "", params.folder)) continue;

      const target = resultTarget(manifest, parsed.path);
      const score = typeof chunk.score === "number" ? chunk.score : 0;
      const current = hits.get(target.key);
      if (current && current.score >= score) continue;

      hits.set(target.key, {
        space: space.id,
        spaceName: space.name,
        stash: manifest.name,
        title: manifest.title || manifest.name,
        folder: manifest.folder ?? "",
        path: target.served,
        url: stashUrl(manifest.name, target.served),
        score,
        snippet: snippet(chunk.text),
      });
    }
  }

  const sorted = [...hits.values()].sort((a, b) => b.score - a.score).slice(0, params.limit);
  return {
    ok: true,
    data: {
      query: params.q,
      hits: sorted,
      count: sorted.length,
      spaces: searchable.map((space) => ({ id: space.id, name: space.name })),
      errors,
    },
  };
}

async function runFsSearch(
  env: Env,
  identity: MaybeIdentity,
  params: SearchParams,
  backend: NonNullable<ReturnType<typeof searchBackend>>,
  shares: Awaited<ReturnType<typeof listShares>>,
): Promise<SearchOutcome> {
  if (params.space && params.space !== "fs") {
    return { ok: false, status: 404, error: "not_found", message: "No such space." };
  }
  const space = await ensureSearchInstance(env, {
    ...fsRootSpace(env),
    search: { ...fsRootSpace(env).search, enabled: true },
  });
  if (!space?.search.instanceId) {
    return {
      ok: false,
      status: 502,
      error: "search_unavailable",
      message: space?.search.lastError ?? "Could not provision the filesystem search index.",
    };
  }
  const overFetch = Math.min(Math.max(params.limit * 3, params.limit), 50);
  const result = await backend.search([space.search.instanceId], params.q, overFetch);
  const errors: SearchError[] = (result.errors ?? []).map((error) => ({
    instanceId: error.instance_id ?? space.search.instanceId ?? "search",
    message: error.message ?? "Search failed.",
  }));
  const sortedShares = [...shares].sort((a, b) => b.path.length - a.path.length);
  const hits = new Map<string, SearchHit>();
  for (const chunk of result.chunks ?? []) {
    const key = chunk.item?.key ?? "";
    if (!key.startsWith("fs/files/")) continue;
    const fullPath = key.slice("fs/files/".length);
    if (!fullPath) continue;
    const share = sortedShares.find((item) =>
      item.path === "" ? true : fullPath.startsWith(`${item.path}/`),
    );
    if (!share) continue;
    const relation = share.path ? fullPath.slice(share.path.length + 1) : fullPath;
    const manifest = await loadManifest(env, share.slug);
    if (!manifest) continue;
    if (!manifest.files.some((file) => file.path === relation)) continue;
    if (params.stash && manifest.name !== params.stash) continue;
    if (params.folder) {
      const folder = params.folder.replace(/^\/+|\/+$/g, "");
      if (folder && !fullPath.startsWith(`${folder}/`) && fullPath !== folder) continue;
    }
    const target = resultTarget(manifest, relation);
    const score = typeof chunk.score === "number" ? chunk.score : 0;
    const current = hits.get(target.key);
    if (current && current.score >= score) continue;
    hits.set(target.key, {
      space: "fs",
      spaceName: "Filesystem",
      stash: manifest.name,
      title: manifest.title || manifest.name,
      folder: "",
      path: target.served,
      url: stashUrl(manifest.name, target.served),
      score,
      snippet: snippet(chunk.text),
    });
  }
  const sorted = [...hits.values()].sort((a, b) => b.score - a.score).slice(0, params.limit);
  return {
    ok: true,
    data: {
      query: params.q,
      hits: sorted,
      count: sorted.length,
      spaces: [{ id: "fs", name: "Filesystem" }],
      errors,
    },
  };
}

function unauthorized(): Response {
  return json(
    { error: "unauthorized", message: "Sign in to search.", login: "/auth/login" },
    { status: 401 },
  );
}

function forbidden(): Response {
  return json({ error: "forbidden", message: "Search is admin-only." }, { status: 403 });
}

function csrfDenied(request: Request, env: Env, auth: AuthContext): Response | null {
  if (auth.via !== "cookie" && auth.via !== "dev") return null;
  if (isSameOrigin(request, env) && request.headers.get("x-stache-csrf") === "1") return null;
  return json(
    { error: "forbidden", message: "Cross-origin or missing CSRF header." },
    { status: 403 },
  );
}

/** GET /api/search?q=&space=&stash=&folder=&limit= — admin-only. */
export async function handleSearch(
  request: Request,
  env: Env,
  auth: AuthContext,
): Promise<Response> {
  const identity = auth.identity;
  if (!identity) return unauthorized();
  if (!isAdmin(env, identity)) return forbidden();
  if (!searchEnabled(env)) {
    return json(
      { error: "search_disabled", message: "Search is not configured on this server." },
      { status: 503 },
    );
  }
  if (!(await searchRateAllowed(env, identity))) {
    return json({ error: "rate_limited", message: "Too many searches; try again shortly." }, {
      status: 429,
      headers: { "retry-after": "60" },
    });
  }

  const url = new URL(request.url);
  const query = (url.searchParams.get("q") ?? "").trim();
  if (!query) {
    return json({ error: "bad_request", message: "q is required." }, { status: 400 });
  }
  if (query.length > 500) {
    return json({ error: "bad_request", message: "q must be 500 characters or fewer." }, { status: 400 });
  }
  const rawLimit = Number(url.searchParams.get("limit") ?? "10");
  const limit = Number.isFinite(rawLimit) ? Math.min(Math.max(Math.floor(rawLimit), 1), MAX_LIMIT) : 10;

  const outcome = await runSearch(env, identity, {
    q: query,
    space: url.searchParams.get("space"),
    stash: url.searchParams.get("stash"),
    folder: url.searchParams.get("folder"),
    limit,
  });
  if (!outcome.ok) {
    return json({ error: outcome.error, message: outcome.message }, { status: outcome.status });
  }
  return json(outcome.data);
}

/** GET /api/spaces/:id/search — index status and counts (admin-only). */
export async function handleSearchStatus(
  _request: Request,
  env: Env,
  id: string,
  auth: AuthContext,
): Promise<Response> {
  const identity = auth.identity;
  if (!identity) return unauthorized();
  if (!isAdmin(env, identity)) return forbidden();

  const space = await loadSpace(env, id);
  if (!space || !canSeeSpace(space, identity, true)) {
    return json({ error: "not_found" }, { status: 404 });
  }

  const backend = searchBackend(env);
  let stats = null;
  if (backend && space.search.instanceId) {
    try {
      stats = await backend.stats(space.search.instanceId);
    } catch (error) {
      return json(
        {
          error: "search_unavailable",
          message: error instanceof Error ? error.message : "Could not read search status.",
        },
        { status: 502 },
      );
    }
  }

  return json({
    space: { id: space.id, name: space.name, kind: space.kind },
    enabled: space.search.enabled,
    status: space.search.status,
    instanceId: space.search.instanceId ?? searchInstanceName(space.id),
    lastSyncAt: space.search.lastSyncAt ?? null,
    lastError: space.search.lastError ?? null,
    stats,
  });
}

/** POST /api/spaces/:id/search/sync — trigger a manual index job (admin-only). */
export async function handleSearchSync(
  request: Request,
  env: Env,
  id: string,
  auth: AuthContext,
): Promise<Response> {
  const identity = auth.identity;
  if (!identity) return unauthorized();
  if (!isAdmin(env, identity)) return forbidden();
  const csrf = csrfDenied(request, env, auth);
  if (csrf) return csrf;

  const space = await loadSpace(env, id);
  if (!space || !canSeeSpace(space, identity, true)) {
    return json({ error: "not_found" }, { status: 404 });
  }
  if (!space.search.enabled) {
    return json(
      { error: "search_disabled", message: "Search is not enabled in this space." },
      { status: 409 },
    );
  }
  const backend = searchBackend(env);
  if (!backend) {
    return json(
      { error: "search_disabled", message: "Search is not configured on this server." },
      { status: 503 },
    );
  }

  const last = space.search.lastSyncAt ? Date.parse(space.search.lastSyncAt) : 0;
  if (Number.isFinite(last) && Date.now() - last < SYNC_COOLDOWN_MS) {
    const retryAfter = Math.ceil((SYNC_COOLDOWN_MS - (Date.now() - last)) / 1000);
    return json(
      { error: "rate_limited", message: `Wait ${retryAfter}s before syncing again.`, retryAfter },
      { status: 429, headers: { "retry-after": String(retryAfter) } },
    );
  }

  const ready = await ensureSearchInstance(env, space);
  if (!ready?.search.instanceId) {
    return json(
      {
        error: "search_unavailable",
        message: ready?.search.lastError ?? "Could not provision this space's search index.",
      },
      { status: 502 },
    );
  }

  try {
    await backend.sync(ready.search.instanceId);
  } catch (error) {
    return json(
      {
        error: "search_unavailable",
        message: error instanceof Error ? error.message : "Could not start a sync.",
      },
      { status: 502 },
    );
  }

  const updated: Space = {
    ...ready,
    search: { ...ready.search, status: "ready", lastSyncAt: new Date().toISOString() },
  };
  await writeSpace(env, updated);
  return json({
    ok: true,
    space: space.id,
    instanceId: updated.search.instanceId,
    lastSyncAt: updated.search.lastSyncAt,
  });
}

/** GET /search?q=&space= — admin-only server-rendered search page. */
export async function handleSearchPage(
  request: Request,
  env: Env,
  session: Identity,
): Promise<Response> {
  const url = new URL(request.url);
  const query = (url.searchParams.get("q") ?? "").trim();
  const spaceParam = url.searchParams.get("space");
  const fsShares = await listShares(env);
  const spaces = fsShares.length > 0 ? [fsRootSpace(env)] : await visibleSpaces(env, session, true);

  let data: SearchData | null = null;
  let problem: string | null = null;
  if (query) {
    const outcome = await runSearch(env, session, {
      q: query,
      space: spaceParam,
      stash: url.searchParams.get("stash"),
      folder: url.searchParams.get("folder"),
      limit: 20,
    });
    if (outcome.ok) data = outcome.data;
    else problem = outcome.message;
  }

  // `space=me` should render as the caller's Personal space, not the raw id.
  let selected = spaceParam;
  if (selected === "me") {
    const personal = await ensurePersonalSpace(env, session);
    selected = personal?.id ?? null;
  }

  return renderSearchPage({
    query,
    space: selected,
    spaces,
    data,
    problem,
    session,
  });
}
