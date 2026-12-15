import type { Env } from "./env";
import type { StashManifest, StateDocument } from "../shared/types";
import { isValidStashName, loadManifest } from "./manifests";
import { stateStub } from "./clients";

/** R2 prefix for the daily JSON state backups. */
export const STATE_BACKUP_PREFIX = "backups/state";

export interface StateBackupDocument {
  schemaVersion: 1;
  name: string;
  space: string;
  title: string;
  savedAt: string;
  buildId: string;
  state: StateDocument;
}

export interface StateBackupSummary {
  saved: string[];
  failed: { name: string; message: string }[];
}

function backupKey(manifest: StashManifest, savedAt: string): string {
  const date = savedAt.slice(0, 10);
  return `${STATE_BACKUP_PREFIX}/${manifest.space}/${manifest.name}/${date}.json`;
}

/**
 * Copy one stache's Durable Object state document to R2. The file is dated so
 * an external R2 backup picks up one immutable copy per day.
 */
export async function backupStashState(
  env: Env,
  manifest: StashManifest,
  now: Date = new Date(),
): Promise<string> {
  const state = await stateStub(env, manifest.name).get();
  const savedAt = now.toISOString();
  const key = backupKey(manifest, savedAt);
  const payload: StateBackupDocument = {
    schemaVersion: 1,
    name: manifest.name,
    space: manifest.space,
    title: manifest.title,
    savedAt,
    buildId: manifest.buildId,
    state,
  };
  await env.STACHE_BUCKET.put(key, JSON.stringify(payload, null, 2) + "\n", {
    httpMetadata: { contentType: "application/json" },
  });
  return key;
}

async function listStashNames(env: Env): Promise<string[]> {
  const names = new Set<string>();
  const prefix = "stashes/";
  let cursor: string | undefined;
  for (;;) {
    const page = await env.STACHE_BUCKET.list({ prefix, delimiter: "/", cursor });
    for (const item of page.delimitedPrefixes ?? []) {
      const name = item.slice(prefix.length).replace(/\/+$/, "");
      if (isValidStashName(name)) names.add(name);
    }
    if (!page.truncated || !page.cursor) break;
    cursor = page.cursor;
  }
  return [...names].sort();
}

/** Copy every stache's JSON state document to R2 once per day. */
export async function runStateBackup(
  env: Env,
  options: { now?: Date } = {},
): Promise<StateBackupSummary> {
  const now = options.now ?? new Date();
  const summary: StateBackupSummary = { saved: [], failed: [] };
  let names: string[];
  try {
    names = await listStashNames(env);
  } catch (error) {
    const message = error instanceof Error ? error.message : String(error);
    console.error("state backup scan failed", message);
    summary.failed.push({ name: "*", message });
    return summary;
  }
  for (const name of names) {
    try {
      const manifest = await loadManifest(env, name, { fresh: true });
      if (!manifest) {
        summary.failed.push({ name, message: "manifest is missing or invalid" });
        continue;
      }
      await backupStashState(env, manifest, now);
      summary.saved.push(name);
    } catch (error) {
      const message = error instanceof Error ? error.message : String(error);
      console.error("state backup failed", name, message);
      summary.failed.push({ name, message });
    }
  }
  return summary;
}
