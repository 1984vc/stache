import { execFile } from "node:child_process";
import { promisify } from "node:util";
import path from "node:path";
import {
  MANIFEST_SCHEMA_VERSION,
  type StashManifest,
} from "../shared/types";
import { compileCsp, compileState, compileViewAccess } from "./config";
import { discoverStashes, type StashSource } from "./discover";
import { hashSource, BUILDER_VERSION } from "./hash";
import { collectFiles, extractScriptHashes, produceStash } from "./kinds";
import { createStore, type ObjectStore } from "./upload/store";

const exec = promisify(execFile);

export interface PublishOptions {
  root: string;
  only: string[];
  force: boolean;
  dryRun: boolean;
  local: boolean;
  install: boolean;
  keep: number;
  quiet?: boolean;
}

export interface PublishReport {
  name: string;
  status: "published" | "skipped" | "failed";
  title?: string;
  buildId?: string;
  sourceHash?: string;
  files?: number;
  bytes?: number;
  entry?: string;
  error?: string;
}

export function latestKey(name: string): string {
  return `stashes/${name}/latest.json`;
}

export function buildManifestKey(name: string, buildId: string): string {
  return `stashes/${name}/builds/${buildId}.json`;
}

export function objectKey(name: string, buildId: string, filePath: string): string {
  return `stashes/${name}/${buildId}/${filePath}`;
}

async function gitCommit(root: string): Promise<string | null> {
  try {
    const { stdout } = await exec("git", ["-C", root, "rev-parse", "--short", "HEAD"]);
    return stdout.trim() || null;
  } catch {
    return null;
  }
}

function log(enabled: boolean, message: string): void {
  if (enabled) console.log(message);
}

async function mapLimit<T>(items: T[], limit: number, fn: (item: T, index: number) => Promise<void>): Promise<void> {
  let cursor = 0;
  const workers = Array.from({ length: Math.min(limit, items.length) }, async () => {
    for (;;) {
      const index = cursor;
      cursor += 1;
      const item = items[index];
      if (item === undefined) return;
      await fn(item, index);
    }
  });
  await Promise.all(workers);
}

function makeManifest(
  source: StashSource,
  result: { entry: string; title?: string; description?: string },
  files: Awaited<ReturnType<typeof collectFiles>>,
  scriptHashes: string[],
  sourceHash: string,
  builtAt: string,
  commit: string | null,
): StashManifest {
  const csp = compileCsp(source.config);
  return {
    schemaVersion: MANIFEST_SCHEMA_VERSION,
    name: source.name,
    title: result.title?.trim() || source.config.title?.trim() || source.name,
    description: result.description?.trim() || source.config.description?.trim() || "",
    kind: source.kind,
    entry: result.entry,
    buildId: sourceHash.slice(0, 12),
    sourceHash,
    builderVersion: BUILDER_VERSION,
    builtAt,
    commit,
    tags: source.config.tags ?? [],
    files,
    access: compileViewAccess(source.config),
    state: compileState(source.config.state),
    csp: { mode: csp.mode, scriptHashes, connect: csp.connect, images: csp.images },
  };
}

export async function publish(options: PublishOptions): Promise<PublishReport[]> {
  const sources = await discoverStashes(options.root, options.only);
  const store = createStore(options.root, options.local);
  const builtAt = new Date().toISOString();
  const commit = await gitCommit(options.root);
  const verbose = !options.quiet;
  const reports: PublishReport[] = [];
  const published: StashManifest[] = [];

  log(verbose, `store ${store.label}${options.dryRun ? " (dry run)" : ""}`);
  log(verbose, `${sources.length} stash${sources.length === 1 ? "" : "es"}`);

  for (const source of sources) {
    try {
      const { hash } = await hashSource(source.dir);
      const existing = await store.getJson<StashManifest>(latestKey(source.name));

      // An upload stash lives only in R2. Never let a same-named git directory
      // overwrite it: rename the directory instead.
      if (existing?.source === "upload") {
        throw new Error(
          `an upload stash already uses this name; rename stashes/${source.name} or delete the uploaded one`,
        );
      }

      if (!options.force) {
        if (existing?.sourceHash === hash) {
          reports.push({
            name: source.name,
            status: "skipped",
            title: existing.title,
            buildId: existing.buildId,
            sourceHash: hash,
          });
          log(verbose, `· ${source.name} unchanged`);
          continue;
        }
      } else {
        log(verbose, `· ${source.name} forced`);
      }

      const outDir = path.join(options.root, ".stache", "build", source.name);
      log(verbose, `→ ${source.name} (${source.kind}) building`);
      const result = await produceStash(source, outDir, {
        builtAt,
        commit,
        install: options.install,
      });
      const files = await collectFiles(outDir);

      if (!files.some((file) => file.path === result.entry)) {
        throw new Error(`entry “${result.entry}” is not part of the build`);
      }

      const scriptHashes = await extractScriptHashes(outDir, files);
      const manifest = makeManifest(source, result, files, scriptHashes, hash, builtAt, commit);
      const bytes = files.reduce((total, file) => total + file.size, 0);

      if (!options.dryRun) {
        await mapLimit(files, 8, async (file) => {
          await store.put(
            objectKey(source.name, manifest.buildId, file.path),
            path.join(outDir, ...file.path.split("/")),
            file.contentType,
          );
        });
        await store.putJson(buildManifestKey(source.name, manifest.buildId), manifest);
        await store.putJson(latestKey(source.name), manifest);
      }

      published.push(manifest);
      reports.push({
        name: source.name,
        status: "published",
        title: manifest.title,
        buildId: manifest.buildId,
        sourceHash: hash,
        files: files.length,
        bytes,
        entry: manifest.entry,
      });
      log(
        verbose,
        `${options.dryRun ? "would publish" : "✓"} ${source.name} ${manifest.buildId} · ${files.length} files · ${(
          bytes / 1024
        ).toFixed(1)} KiB`,
      );
    } catch (error) {
      const message = error instanceof Error ? error.message : String(error);
      reports.push({ name: source.name, status: "failed", error: message });
      log(verbose, `✗ ${source.name}: ${message}`);
    }
  }

  if (!options.dryRun && options.keep > 0) {
    for (const manifest of published) {
      try {
        const removed = await pruneStash(store, manifest.name, options.keep, manifest.buildId);
        if (removed > 0) log(verbose, `  pruned ${removed} object${removed === 1 ? "" : "s"} from ${manifest.name}`);
      } catch (error) {
        log(verbose, `  prune failed for ${manifest.name}: ${(error as Error).message}`);
      }
    }
  }

  return reports;
}

export async function pruneStash(
  store: ObjectStore,
  name: string,
  keep: number,
  currentBuildId: string,
): Promise<number> {
  const objects = await store.list(`stashes/${name}/`);
  if (!objects.length) return 0;

  const prefix = `stashes/${name}/`;
  const builds = new Map<string, number>();
  for (const object of objects) {
    const rest = object.key.slice(prefix.length);
    const match = rest.match(/^([a-f0-9]{12})\//);
    if (!match) continue;
    const id = match[1] as string;
    const uploaded = Date.parse(object.uploaded ?? "") || 0;
    builds.set(id, Math.max(builds.get(id) ?? 0, uploaded));
  }

  const ordered = [...builds.entries()].sort((a, b) => b[1] - a[1]).map(([id]) => id);
  const keepSet = new Set(ordered.slice(0, Math.max(keep, 1)));
  keepSet.add(currentBuildId);

  let removed = 0;
  for (const object of objects) {
    const rest = object.key.slice(prefix.length);
    const buildMatch = rest.match(/^([a-f0-9]{12})\//);
    if (buildMatch && !keepSet.has(buildMatch[1] as string)) {
      await store.delete(object.key);
      removed += 1;
      continue;
    }
    const manifestMatch = rest.match(/^builds\/([a-f0-9]{12})\.json$/);
    if (manifestMatch && !keepSet.has(manifestMatch[1] as string)) {
      await store.delete(object.key);
      removed += 1;
    }
  }
  return removed;
}

export async function pruneAll(options: { root: string; local: boolean; keep: number; only: string[] }): Promise<void> {
  const sources = await discoverStashes(options.root, options.only);
  const store = createStore(options.root, options.local);
  for (const source of sources) {
    const latest = await store.getJson<StashManifest>(latestKey(source.name));
    if (!latest) continue;
    const removed = await pruneStash(store, source.name, options.keep, latest.buildId);
    console.log(`${source.name}: pruned ${removed}`);
  }
}
