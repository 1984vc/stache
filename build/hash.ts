import { createHash } from "node:crypto";
import { readFile, readdir, stat } from "node:fs/promises";
import path from "node:path";

export const BUILDER_VERSION = "3";

const IGNORED_DIRS = new Set([".git", "node_modules", "dist", ".stache", ".wrangler", ".next", ".cache"]);
const IGNORED_FILES = new Set([".DS_Store"]);
/** Never upload credentials that happen to sit next to a stash. */
const SECRET_FILES = new Set([".env", ".dev.vars", ".npmrc", ".netrc", ".git-credentials"]);

function isSecretFile(name: string): boolean {
  return SECRET_FILES.has(name) || name.startsWith(".env.") || name.startsWith(".dev.vars.");
}

export interface WalkedFile {
  rel: string;
  abs: string;
  size: number;
}

export async function walkFiles(root: string, options: { skipDirs?: Set<string> } = {}): Promise<WalkedFile[]> {
  const files: WalkedFile[] = [];

  async function visit(dir: string, prefix: string): Promise<void> {
    const entries = await readdir(dir, { withFileTypes: true });
    for (const entry of entries) {
      const rel = prefix ? `${prefix}/${entry.name}` : entry.name;
      const abs = path.join(dir, entry.name);
      if (entry.isSymbolicLink()) continue;
      if (entry.isDirectory()) {
        if (IGNORED_DIRS.has(entry.name) || options.skipDirs?.has(entry.name)) continue;
        await visit(abs, rel);
        continue;
      }
      if (!entry.isFile()) continue;
      if (IGNORED_FILES.has(entry.name) || isSecretFile(entry.name) || entry.name.endsWith(".log")) continue;
      const info = await stat(abs);
      files.push({ rel, abs, size: info.size });
    }
  }

  await visit(root, "");
  files.sort((a, b) => (a.rel < b.rel ? -1 : a.rel > b.rel ? 1 : 0));
  return files;
}

export interface SourceHash {
  hash: string;
  files: WalkedFile[];
}

/**
 * Content hash of a stash source directory plus the builder version. Two
 * checkouts with the same bytes produce the same hash; `dist/` and
 * `node_modules/` are never part of it. Changing the markdown template or the
 * builder bumps BUILDER_VERSION and therefore every stash.
 */
export async function hashSource(dir: string): Promise<SourceHash> {
  const files = await walkFiles(dir);
  const outer = createHash("sha256");
  outer.update(`stache-builder:${BUILDER_VERSION}\n`);

  for (const file of files) {
    const data = await readFile(file.abs);
    const digest = createHash("sha256").update(data).digest("hex");
    outer.update(`${file.rel}\u0000${digest}\u0000${data.byteLength}\n`);
  }

  return { hash: outer.digest("hex"), files };
}
