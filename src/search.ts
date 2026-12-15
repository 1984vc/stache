import type { Env } from "./env";
import type { Space } from "../shared/types";
import { writeSpace } from "./spaces";

/**
 * Cloudflare AI Search binding surface (namespace binding).
 *
 * The deployed binding is created by `ai_search_namespaces` in wrangler.jsonc.
 * These interfaces are intentionally minimal: the Worker only creates, gets,
 * deletes, searches and triggers a sync, so tests can substitute a fake.
 */
export interface AiSearchChunk {
  score?: number;
  text?: string;
  item?: { key?: string; timestamp?: number };
  instance_id?: string;
}

export interface AiSearchError {
  instance_id?: string;
  message?: string;
}

export interface AiSearchSearchResult {
  chunks?: AiSearchChunk[];
  errors?: AiSearchError[];
}

export interface AiSearchStats {
  queued?: number;
  running?: number;
  completed?: number;
  error?: number;
  skipped?: number;
  outdated?: number;
  last_activity?: string;
  [key: string]: unknown;
}

export interface AiSearchInstance {
  search(input: {
    query: string;
    ai_search_options?: Record<string, unknown>;
  }): Promise<AiSearchSearchResult>;
  info(): Promise<Record<string, unknown>>;
  stats(): Promise<AiSearchStats>;
  jobs: {
    create(input: { description?: string }): Promise<unknown>;
  };
}

export interface AiSearchNamespace {
  create(input: Record<string, unknown>): Promise<AiSearchInstance>;
  get(name: string): AiSearchInstance;
  delete(name: string): Promise<void>;
  search(input: {
    query: string;
    ai_search_options: Record<string, unknown>;
  }): Promise<AiSearchSearchResult>;
}

export interface SearchBackend {
  /** Create the instance if needed and return its id. Idempotent. */
  ensureInstance(space: Space): Promise<string>;
  search(
    instanceIds: string[],
    query: string,
    maxResults: number,
  ): Promise<{ chunks: AiSearchChunk[]; errors: AiSearchError[] }>;
  stats(instanceId: string): Promise<AiSearchStats>;
  sync(instanceId: string): Promise<void>;
  delete(instanceId: string): Promise<void>;
}

/** AI Search ids allow lowercase letters, digits, `_` and `-` (no dots). */
export function searchInstanceName(spaceId: string): string {
  const safe = spaceId
    .toLowerCase()
    .replace(/[^a-z0-9_-]+/g, "-")
    .replace(/-+/g, "-")
    .replace(/^-|-$/g, "")
    .slice(0, 58);
  return `space-${safe || "default"}`.slice(0, 64);
}

class CloudflareSearchBackend implements SearchBackend {
  constructor(
    private readonly namespace: AiSearchNamespace,
    private readonly bucketName: string,
  ) {}

  async ensureInstance(space: Space): Promise<string> {
    const id = searchInstanceName(space.id);
    try {
      await this.namespace.create({
        id,
        type: "r2",
        source: this.bucketName,
        source_params: { prefix: space.id === "fs" ? "fs/files/" : `spaces/${space.id}/` },
        // 15 minutes is Cloudflare's minimum scheduled sync.
        sync_interval: 900,
        // Mandatory: per-stache ACLs differ per caller.
        cache: false,
        index_method: { vector: true, keyword: true },
        reranking: false,
        indexing_options: { use_ocr: space.search.ocr },
      });
    } catch (error) {
      // Concurrent first writes/searches race on create. An instance that
      // already exists is success; anything else is a real failure.
      try {
        await this.namespace.get(id).info();
      } catch {
        throw error;
      }
    }
    return id;
  }

  async search(
    instanceIds: string[],
    query: string,
    maxResults: number,
  ): Promise<{ chunks: AiSearchChunk[]; errors: AiSearchError[] }> {
    const options = {
      retrieval: { max_num_results: maxResults },
      cache: { enabled: false },
    };

    if (instanceIds.length === 1) {
      const result = await this.namespace.get(instanceIds[0] as string).search({
        query,
        ai_search_options: options,
      });
      return {
        chunks: (result.chunks ?? []).map((chunk) => ({
          ...chunk,
          instance_id: chunk.instance_id ?? instanceIds[0],
        })),
        errors: result.errors ?? [],
      };
    }

    const result = await this.namespace.search({
      query,
      ai_search_options: { ...options, instance_ids: instanceIds },
    });
    return { chunks: result.chunks ?? [], errors: result.errors ?? [] };
  }

  stats(instanceId: string): Promise<AiSearchStats> {
    return this.namespace.get(instanceId).stats();
  }

  async sync(instanceId: string): Promise<void> {
    await this.namespace.get(instanceId).jobs.create({
      description: "stache manual search sync",
    });
  }

  async delete(instanceId: string): Promise<void> {
    await this.namespace.delete(instanceId);
  }
}

export function searchBackend(env: Env): SearchBackend | null {
  if (!env.SEARCH || env.SEARCH_ENABLED !== "1") return null;
  return new CloudflareSearchBackend(env.SEARCH, env.STACHE_BUCKET_NAME);
}

/**
 * Lazily provision the space's AI Search instance. Called on the first upload
 * or first search in a space; idempotent, so concurrent callers are safe.
 *
 * Provisioning failures are recorded on the space and never block uploads or
 * normal stache serving.
 */
export async function ensureSearchInstance(env: Env, space: Space): Promise<Space | null> {
  if (!space.search.enabled) return null;
  const backend = searchBackend(env);
  if (!backend) return null;

  const desired = searchInstanceName(space.id);
  if (space.search.status === "ready" && space.search.instanceId === desired) {
    return space;
  }

  try {
    const instanceId = await backend.ensureInstance(space);
    const updated: Space = {
      ...space,
      search: {
        ...space.search,
        enabled: true,
        status: "ready",
        instanceId,
        lastError: undefined,
      },
    };
    await writeSpace(env, updated);
    return updated;
  } catch (error) {
    const message = error instanceof Error ? error.message : String(error);
    console.error("search provision failed", space.id, message);
    try {
      await writeSpace(env, {
        ...space,
        search: { ...space.search, status: "error", lastError: message.slice(0, 500) },
      });
    } catch {
      /* the space record is a cache; the next call retries */
    }
    return null;
  }
}

/** Delete the instance so extracted text is purged. Best effort. */
export async function deleteSearchInstance(env: Env, space: Space): Promise<void> {
  const backend = searchBackend(env);
  if (!backend) return;
  const instanceId = space.search.instanceId ?? searchInstanceName(space.id);
  try {
    await backend.delete(instanceId);
  } catch (error) {
    console.error(
      "search delete failed",
      space.id,
      error instanceof Error ? error.message : error,
    );
  }
}
