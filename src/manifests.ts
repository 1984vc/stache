import type { Env } from "./env";
import type { IndexEntry, StashManifest } from "../shared/types";
import { STASH_NAME_RE } from "../shared/types";
import { isStashManifest, manifestKey } from "../shared/manifest";
import { registryStub } from "./clients";

const CACHE_TTL_MS = 30_000;

interface CacheEntry<T> {
  at: number;
  value: T | null;
}

const manifestCache = new Map<string, CacheEntry<StashManifest>>();

export function isValidStashName(name: string): boolean {
  return STASH_NAME_RE.test(name);
}

export async function loadManifest(
  env: Env,
  name: string,
  options: { fresh?: boolean } = {},
): Promise<StashManifest | null> {
  if (!isValidStashName(name)) return null;

  const cached = manifestCache.get(name);
  if (!options.fresh && cached && Date.now() - cached.at < CACHE_TTL_MS) return cached.value;

  try {
    const object = await env.STACHE_BUCKET.get(manifestKey(name));
    if (!object) {
      manifestCache.set(name, { at: Date.now(), value: null });
      return null;
    }
    const parsed = (await object.json()) as unknown;
    const value = isStashManifest(parsed) ? parsed : null;
    manifestCache.set(name, { at: Date.now(), value });
    return value;
  } catch (error) {
    console.error("manifest load failed", name, error instanceof Error ? error.message : error);
    return cached?.value ?? null;
  }
}

export function invalidateManifest(name: string): void {
  manifestCache.delete(name);
}

/**
 * The listing comes from the registry Durable Object, which materialises
 * `stashes/<name>/latest.json` from R2. R2 itself is the source of truth.
 */
export async function loadIndex(env: Env): Promise<IndexEntry[]> {
  try {
    return await registryStub(env).list();
  } catch (error) {
    console.error("index load failed", error instanceof Error ? error.message : error);
    return [];
  }
}
