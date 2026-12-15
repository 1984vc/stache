import type { Env } from "./env";
import type { IndexEntry, StashManifest } from "../shared/types";
import { STASH_NAME_RE, MANIFEST_SCHEMA_VERSION } from "../shared/types";
import { indexEntryFor, isStashManifest, manifestIdentity, manifestKey } from "../shared/manifest";
import { registryStub } from "./clients";
import {
  filesForShare,
  loadShare,
  listShares,
  manifestFieldsForShare,
  sha256Hex,
} from "./fs";

const CACHE_TTL_MS = 30_000;

interface CacheEntry<T> {
  at: number;
  value: T | null;
}

const manifestCache = new Map<string, CacheEntry<StashManifest>>();

export function isValidStashName(name: string): boolean {
  return STASH_NAME_RE.test(name);
}

async function loadFsManifest(env: Env, name: string): Promise<StashManifest | null> {
  const share = await loadShare(env, name);
  if (!share) return null;
  const files = await filesForShare(env, share);
  const { entry, kind } = manifestFieldsForShare(share, files);
  const latestActivity = share.updatedAt ?? share.builtAt ?? new Date().toISOString();
  const manifest: StashManifest = {
    schemaVersion: MANIFEST_SCHEMA_VERSION,
    name: share.slug,
    space: "fs",
    rootPath: share.path,
    title: share.title || share.slug,
    description: share.description,
    kind,
    folder: "",
    entry,
    entryMode: share.entryMode ?? "auto",
    buildId: "",
    builtAt: share.builtAt ?? latestActivity,
    tags: share.tags,
    files,
    access: share.access,
    state: share.state,
    csp: share.csp,
    ...(share.provenance ? { provenance: share.provenance } : {}),
  };
  manifest.buildId = (await sha256Hex(manifestIdentity(manifest))).slice(0, 12);
  return manifest;
}

export async function loadManifest(
  env: Env,
  name: string,
  options: { fresh?: boolean } = {},
): Promise<StashManifest | null> {
  if (!isValidStashName(name)) return null;

  const fsShare = await loadShare(env, name);
  if (fsShare) return loadFsManifest(env, name);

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
 * The listing comes from R2 share records (the filesystem tree) with a legacy
 * registry fallback for pre-filesystem data. R2 itself is the source of truth.
 */
export async function loadIndex(env: Env): Promise<IndexEntry[]> {
  try {
    const shares = await listShares(env);
    if (shares.length > 0) {
      const manifests = await Promise.all(shares.map((share) => loadFsManifest(env, share.slug)));
      return manifests
        .filter((manifest): manifest is StashManifest => Boolean(manifest))
        .map(indexEntryFor);
    }
  } catch (error) {
    console.error("filesystem share scan failed", error instanceof Error ? error.message : error);
  }
  try {
    return await registryStub(env).list();
  } catch (error) {
    console.error("index load failed", error instanceof Error ? error.message : error);
    return [];
  }
}
