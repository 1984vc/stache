import type { Env } from "./env";
import type { MaybeIdentity, Space } from "../shared/types";
import {
  createPersonalSpace,
  defaultSpaceSearch,
  isSpace,
  isValidSpaceId,
  slugifySpaceId,
} from "../shared/spaces";
import { SPACE_SCHEMA_VERSION } from "../shared/types";
import { canSeeSpace } from "../shared/permissions";
import { invalidateManifest, loadIndex } from "./manifests";
import { registryStub } from "./clients";
import { isAdmin } from "./admin";

const CACHE_TTL_MS = 30_000;

interface CacheEntry {
  at: number;
  value: Space | null;
}

const spaceCache = new Map<string, CacheEntry>();

function spaceKey(id: string): string {
  return `spaces/${id}/space.json`;
}

/** Synthetic root space backing the filesystem-backed staches (`space: "fs"`). */
export function fsRootSpace(env: Env): Space {
  return {
    schemaVersion: SPACE_SCHEMA_VERSION,
    id: "fs",
    name: "Filesystem",
    kind: "team",
    access: { public: true, members: false, emails: [], roles: [] },
    allowPublic: true,
    search: defaultSpaceSearch(searchEnabled(env)),
    createdAt: "2026-12-15T00:00:00.000Z",
    createdBy: "system",
  };
}

export async function loadSpace(env: Env, id: string): Promise<Space | null> {
  if (id === "fs") return fsRootSpace(env);
  if (!isValidSpaceId(id)) return null;

  const cached = spaceCache.get(id);
  if (cached && Date.now() - cached.at < CACHE_TTL_MS) return cached.value;

  try {
    const object = await env.STACHE_BUCKET.get(spaceKey(id));
    if (!object) {
      spaceCache.set(id, { at: Date.now(), value: null });
      return null;
    }
    const parsed = (await object.json()) as unknown;
    const value = isSpace(parsed) && parsed.id === id ? parsed : null;
    spaceCache.set(id, { at: Date.now(), value });
    return value;
  } catch (error) {
    console.error("space load failed", id, error instanceof Error ? error.message : error);
    return cached?.value ?? null;
  }
}

export function invalidateSpace(id: string): void {
  spaceCache.delete(id);
}

/** Every space record, via the registry cache with a direct R2 fallback. */
export async function listSpaces(env: Env): Promise<Space[]> {
  try {
    const spaces = await registryStub(env).listSpaces();
    const valid = spaces.filter((space) => isSpace(space) && isValidSpaceId(space.id));
    if (valid.length > 0) return valid;
  } catch (error) {
    console.error("space list failed", error instanceof Error ? error.message : error);
  }
  return scanSpaces(env);
}

async function scanSpaces(env: Env): Promise<Space[]> {
  const ids = new Set<string>();
  let cursor: string | undefined;
  for (;;) {
    const page = await env.STACHE_BUCKET.list({ prefix: "spaces/", delimiter: "/", cursor });
    for (const prefix of page.delimitedPrefixes ?? []) {
      const id = prefix.slice("spaces/".length).replace(/\/$/, "");
      if (isValidSpaceId(id)) ids.add(id);
    }
    if (!page.truncated || !page.cursor) break;
    cursor = page.cursor;
  }
  const found = await Promise.all([...ids].map((id) => loadSpace(env, id)));
  return found.filter((space): space is Space => Boolean(space));
}

export async function writeSpace(env: Env, space: Space): Promise<void> {
  await env.STACHE_BUCKET.put(spaceKey(space.id), JSON.stringify(space, null, 2) + "\n", {
    httpMetadata: { contentType: "application/json" },
  });
  invalidateSpace(space.id);
  try {
    await registryStub(env).upsertSpace(space);
  } catch (error) {
    console.error("space registry upsert failed", error instanceof Error ? error.message : error);
  }
}

export async function deleteSpaceRecord(env: Env, id: string): Promise<void> {
  await env.STACHE_BUCKET.delete(spaceKey(id));
  invalidateSpace(id);
  try {
    await registryStub(env).removeSpace(id);
  } catch (error) {
    console.error("space registry remove failed", error instanceof Error ? error.message : error);
  }
}

/** Search is on only when the Worker has the binding and the env var asks for it. */
export function searchEnabled(env: Env): boolean {
  return env.SEARCH_ENABLED === "1" && Boolean(env.SEARCH);
}

export async function personalSpaceId(email: string): Promise<string> {
  const digest = await crypto.subtle.digest(
    "SHA-256",
    new TextEncoder().encode(email.trim().toLowerCase()),
  );
  const hex = [...new Uint8Array(digest)]
    .map((byte) => byte.toString(16).padStart(2, "0"))
    .join("");
  return `personal-${hex.slice(0, 12)}`;
}

/**
 * Provision the caller's personal space if it does not exist yet.
 *
 * Only admins get one: stache writes are admin-only, so a non-admin's personal
 * space would be empty and invisible to them anyway. Idempotent, so login, the
 * spaces API and `--space me` can all call it.
 */
export async function ensurePersonalSpace(env: Env, identity: MaybeIdentity): Promise<Space | null> {
  if (!identity || !isAdmin(env, identity)) return null;
  const id = await personalSpaceId(identity.email);
  const existing = await loadSpace(env, id);
  if (existing?.kind === "personal" && existing.id === id) return existing;
  const space = createPersonalSpace({
    id,
    email: identity.email,
    search: defaultSpaceSearch(searchEnabled(env)),
  });
  await writeSpace(env, space);
  return space;
}

/**
 * Resolve a `space` request parameter. `null`, `""` and `"me"` mean the
 * caller's personal space; anything else is a real space id.
 */
export async function resolveSpace(
  env: Env,
  identity: MaybeIdentity,
  param: string | null | undefined,
): Promise<Space | null> {
  const requested = (param ?? "").trim();
  if (requested === "" || requested === "me") return ensurePersonalSpace(env, identity);
  return loadSpace(env, requested);
}

/** Team space ids are caller-supplied or derived from the display name. */
export function resolveTeamSpaceId(requested: string | undefined, name: string): string | null {
  if (requested) return isValidSpaceId(requested) ? requested : null;
  return slugifySpaceId(name) || null;
}

export async function visibleSpaces(
  env: Env,
  identity: MaybeIdentity,
  admin: boolean,
): Promise<Space[]> {
  const spaces = await listSpaces(env);
  return spaces
    .filter((space) => canSeeSpace(space, identity, admin))
    .sort((a, b) => {
      if (a.kind !== b.kind) return a.kind === "personal" ? -1 : 1;
      return a.name.localeCompare(b.name) || a.id.localeCompare(b.id);
    });
}

export interface SpaceCount {
  space: Space;
  count: number;
}

/** Visible spaces with how many staches the caller can read in each. */
export async function spacesWithCounts(
  env: Env,
  identity: MaybeIdentity,
  admin: boolean,
): Promise<SpaceCount[]> {
  const spaces = await visibleSpaces(env, identity, admin);
  const index = await loadIndex(env);
  return spaces.map((space) => ({
    space,
    count: index.filter((entry) => entry.space === space.id).length,
  }));
}

async function deletePrefix(env: Env, prefix: string): Promise<number> {
  let cursor: string | undefined;
  let removed = 0;
  for (;;) {
    const page = await env.STACHE_BUCKET.list({ prefix, cursor });
    for (const object of page.objects) {
      await env.STACHE_BUCKET.delete(object.key);
      removed += 1;
    }
    if (!page.truncated || !page.cursor) break;
    cursor = page.cursor;
  }
  return removed;
}

/**
 * Delete everything a space owns. `space.json` is removed first by the API so
 * a crash halfway through leaves it failing closed instead of half-visible.
 */
export async function deleteSpaceContents(
  env: Env,
  space: Space,
): Promise<{ stashes: number; objects: number }> {
  let index;
  try {
    // Force a scan: a stale registry row must not leave a manifest behind.
    index = await registryStub(env).list(true);
  } catch {
    index = await loadIndex(env);
  }
  const owned = index.filter((entry) => entry.space === space.id);

  let stashes = 0;
  let objects = 0;
  for (const entry of owned) {
    objects += await deletePrefix(env, `stashes/${entry.name}/`);
    invalidateManifest(entry.name);
    try {
      await registryStub(env).remove(entry.name);
    } catch (error) {
      console.error("registry remove failed", entry.name, error instanceof Error ? error.message : error);
    }
    stashes += 1;
  }

  // The payload and the space record live under one prefix, so this also
  // catches files for manifests the scan missed.
  objects += await deletePrefix(env, `spaces/${space.id}/`);
  return { stashes, objects };
}
