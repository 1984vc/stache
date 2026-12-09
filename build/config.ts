import { existsSync } from "node:fs";
import { readdir, readFile } from "node:fs/promises";
import path from "node:path";
import { parse as parseYaml } from "yaml";
import type { StashKind } from "../shared/types";
import {
  CSP_MODES,
  STASH_KINDS,
  StashError,
  asStringArray,
  type AccessYaml,
  type StashYaml,
} from "../shared/config";

export {
  CSP_MODES,
  STASH_KINDS,
  StashError,
  compileAccess,
  compileAccessInput,
  compileCsp,
  compileState,
  compileViewAccess,
} from "../shared/config";
export type { AccessYaml, StateYaml, StashYaml } from "../shared/config";

export function parseStashYaml(source: string, stash: string): StashYaml {
  let parsed: unknown;
  try {
    parsed = parseYaml(source) ?? {};
  } catch (error) {
    throw new StashError(`stash.yaml is not valid YAML: ${(error as Error).message}`, stash);
  }
  if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) {
    throw new StashError("stash.yaml must be a mapping", stash);
  }
  const raw = parsed as Record<string, unknown>;

  for (const field of ["access", "state", "markdown", "build"] as const) {
    const value = raw[field];
    if (value !== undefined && (typeof value !== "object" || value === null || Array.isArray(value))) {
      throw new StashError(`${field} must be a mapping`, stash);
    }
  }

  if (raw.kind !== undefined && !STASH_KINDS.includes(raw.kind as StashKind)) {
    throw new StashError(`kind must be one of ${STASH_KINDS.join(", ")}`, stash);
  }
  if (raw.entry !== undefined && typeof raw.entry !== "string") {
    throw new StashError("entry must be a string", stash);
  }
  if (raw.title !== undefined && typeof raw.title !== "string") {
    throw new StashError("title must be a string", stash);
  }
  if (raw.description !== undefined && typeof raw.description !== "string") {
    throw new StashError("description must be a string", stash);
  }
  if (raw.security !== undefined && typeof raw.security !== "object") {
    throw new StashError("security must be a mapping", stash);
  }
  const security = (raw.security ?? {}) as Record<string, unknown>;
  if (security.csp !== undefined && !CSP_MODES.includes(security.csp as (typeof CSP_MODES)[number])) {
    throw new StashError(`security.csp must be one of ${CSP_MODES.join(", ")}`, stash);
  }
  if (security.connect !== undefined && !Array.isArray(security.connect)) {
    throw new StashError("security.connect must be a list of origins", stash);
  }
  if (security.images !== undefined && !Array.isArray(security.images)) {
    throw new StashError("security.images must be a list of origins", stash);
  }

  return {
    title: raw.title as string | undefined,
    description: raw.description as string | undefined,
    kind: raw.kind as StashKind | undefined,
    entry: raw.entry as string | undefined,
    tags: asStringArray(raw.tags, "tags"),
    access: raw.access as AccessYaml | undefined,
    state: raw.state as StashYaml["state"],
    markdown: raw.markdown as StashYaml["markdown"],
    security: security as StashYaml["security"],
    build: raw.build as StashYaml["build"],
  };
}

export async function readStashConfig(dir: string, stash: string): Promise<StashYaml> {
  const file = path.join(dir, "stash.yaml");
  if (!existsSync(file)) return {};
  return parseStashYaml(await readFile(file, "utf8"), stash);
}

export async function detectKind(dir: string, config: StashYaml, stash: string): Promise<StashKind> {
  if (config.kind) return config.kind;

  const packageFile = path.join(dir, "package.json");
  if (existsSync(packageFile)) {
    try {
      const pkg = JSON.parse(await readFile(packageFile, "utf8")) as { scripts?: Record<string, string> };
      if (pkg.scripts?.build) return "app";
    } catch {
      throw new StashError("package.json is not valid JSON", stash);
    }
  }

  if (existsSync(path.join(dir, "index.md"))) return "markdown";
  if (existsSync(path.join(dir, "index.html"))) return "static";

  const ignored = new Set(["stash.yaml", "README.md", "readme.md", ".gitignore", ".DS_Store"]);
  const candidates = (await readdir(dir, { withFileTypes: true }))
    .filter((entry) => entry.isFile() && !entry.name.startsWith(".") && !ignored.has(entry.name))
    .map((entry) => entry.name);
  if (candidates.length === 1) return "file";

  throw new StashError(
    "cannot infer kind; add package.json + build script, index.md, index.html, a single file, or set `kind:`",
    stash,
  );
}
