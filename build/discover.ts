import { existsSync } from "node:fs";
import { readdir } from "node:fs/promises";
import path from "node:path";
import { STASH_NAME_RE, type StashKind } from "../shared/types";
import { StashError, detectKind, readStashConfig, type StashYaml } from "./config";

export interface StashSource {
  name: string;
  dir: string;
  config: StashYaml;
  kind: StashKind;
  /** Path a bare `/s/<name>/` serves, relative to the built output. */
  entry: string;
}

const IGNORED_NAMES = new Set(["stash.yaml", "README.md", "readme.md", ".gitignore", ".DS_Store"]);

async function singleFile(dir: string, stash: string): Promise<string> {
  const entries = await readdir(dir, { withFileTypes: true });
  const files = entries
    .filter((entry) => entry.isFile() && !entry.name.startsWith(".") && !IGNORED_NAMES.has(entry.name))
    .map((entry) => entry.name);
  if (files.length === 1) return files[0] as string;
  throw new StashError(
    `kind is "file" but the directory has ${files.length} candidate files; set \`entry:\``,
    stash,
  );
}

function defaultEntry(kind: StashKind): string {
  if (kind === "file") return "";
  return "index.html";
}

export async function loadStash(dir: string, name: string): Promise<StashSource> {
  if (!STASH_NAME_RE.test(name)) {
    throw new StashError(
      "name must be lowercase letters, digits, dots, dashes or underscores (max 64, no leading/trailing punctuation)",
      name,
    );
  }
  const config = await readStashConfig(dir, name);
  const kind = await detectKind(dir, config, name);
  let fileEntry = "";
  if (kind === "file") {
    fileEntry = config.entry ?? (await singleFile(dir, name));
    if (!existsSync(path.join(dir, fileEntry))) {
      throw new StashError(`entry “${fileEntry}” does not exist`, name);
    }
  }
  return {
    name,
    dir,
    config,
    kind,
    entry: kind === "file" ? fileEntry : (config.entry ?? defaultEntry(kind)),
  };
}

export async function discoverStashes(root: string, only: string[] = []): Promise<StashSource[]> {
  const stashesDir = path.join(root, "stashes");
  if (!existsSync(stashesDir)) return [];
  const entries = await readdir(stashesDir, { withFileTypes: true });
  const names = entries
    .filter((entry) => entry.isDirectory() && !entry.name.startsWith(".") && !entry.name.startsWith("_"))
    .map((entry) => entry.name)
    .sort();

  const wanted = only.length ? new Set(only) : null;
  const sources: StashSource[] = [];
  for (const name of names) {
    if (wanted && !wanted.has(name)) continue;
    sources.push(await loadStash(path.join(stashesDir, name), name));
  }

  if (wanted) {
    const found = new Set(sources.map((source) => source.name));
    for (const name of wanted) {
      if (!found.has(name)) throw new StashError(`no stash directory at stashes/${name}`, name);
    }
  }

  return sources;
}
