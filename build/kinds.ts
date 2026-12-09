import { execFile } from "node:child_process";
import { promisify } from "node:util";
import { existsSync } from "node:fs";
import { copyFile, mkdir, readFile, rm } from "node:fs/promises";
import path from "node:path";
import { createHash } from "node:crypto";
import type { StashFile } from "../shared/types";
import { StashError } from "./config";
import { contentTypeFor } from "../shared/content-types";
import { inlineScriptBodies } from "../shared/inline-scripts";
import { walkFiles } from "./hash";
import { renderMarkdownStash } from "./markdown/render";
import type { StashSource } from "./discover";

const exec = promisify(execFile);

const MAX_FILES = 2000;
const MAX_TOTAL_BYTES = 200 * 1024 * 1024;

export interface BuildResult {
  entry: string;
  title?: string;
  description?: string;
}

async function run(command: string, args: string[], cwd: string): Promise<void> {
  try {
    await exec(command, args, { cwd, env: { ...process.env, CI: "1" }, maxBuffer: 32 * 1024 * 1024 });
  } catch (error) {
    const failure = error as { stdout?: string; stderr?: string; message?: string };
    const detail = [failure.stdout, failure.stderr].filter(Boolean).join("\n").trim();
    throw new Error(`${command} ${args.join(" ")} failed${detail ? `:\n${detail}` : ""}`);
  }
}

function packageManager(dir: string): { install: string; args: string[]; run: string } {
  if (existsSync(path.join(dir, "pnpm-lock.yaml"))) {
    return { install: "pnpm", args: ["install", "--frozen-lockfile"], run: "pnpm" };
  }
  if (existsSync(path.join(dir, "yarn.lock"))) {
    return { install: "yarn", args: ["install", "--frozen-lockfile"], run: "yarn" };
  }
  if (existsSync(path.join(dir, "bun.lockb")) || existsSync(path.join(dir, "bun.lock"))) {
    return { install: "bun", args: ["install", "--frozen-lockfile"], run: "bun" };
  }
  if (existsSync(path.join(dir, "package-lock.json"))) {
    return { install: "npm", args: ["ci"], run: "npm" };
  }
  return { install: "npm", args: ["install", "--no-audit", "--no-fund"], run: "npm" };
}

async function copyTree(source: string, destination: string): Promise<void> {
  const files = await walkFiles(source);
  for (const file of files) {
    const target = path.join(destination, ...file.rel.split("/"));
    await mkdir(path.dirname(target), { recursive: true });
    await copyFile(file.abs, target);
  }
}

async function buildApp(source: StashSource, outDir: string, install: boolean): Promise<BuildResult> {
  const pkgFile = path.join(source.dir, "package.json");
  if (!existsSync(pkgFile)) throw new StashError("kind is app but there is no package.json", source.name);
  const pkg = JSON.parse(await readFile(pkgFile, "utf8")) as { scripts?: Record<string, string> };
  if (!pkg.scripts?.build && !source.config.build?.command) {
    throw new StashError("package.json has no build script", source.name);
  }

  const pm = packageManager(source.dir);
  if (install && source.config.build?.install !== "none") {
    await run(pm.install, pm.args, source.dir);
  }

  const outputDir = path.resolve(source.dir, source.config.build?.output ?? "dist");
  if (outputDir !== path.resolve(source.dir) && outputDir.startsWith(path.resolve(source.dir) + path.sep)) {
    await rm(outputDir, { recursive: true, force: true });
  }

  const script = source.config.build?.command ?? "build";
  await run(pm.run, ["run", script], source.dir);

  if (!existsSync(outputDir)) {
    throw new StashError(`build finished but ${path.relative(source.dir, outputDir) || "."} does not exist`, source.name);
  }
  await copyTree(outputDir, outDir);
  return { entry: source.entry, title: source.config.title, description: source.config.description };
}

async function buildStatic(source: StashSource, outDir: string): Promise<BuildResult> {
  const files = await walkFiles(source.dir);
  for (const file of files) {
    if (file.rel === "stash.yaml") continue;
    const target = path.join(outDir, ...file.rel.split("/"));
    await mkdir(path.dirname(target), { recursive: true });
    await copyFile(file.abs, target);
  }
  return { entry: source.entry, title: source.config.title, description: source.config.description };
}

async function buildFile(source: StashSource, outDir: string): Promise<BuildResult> {
  const target = path.join(outDir, ...source.entry.split("/"));
  await mkdir(path.dirname(target), { recursive: true });
  await copyFile(path.join(source.dir, ...source.entry.split("/")), target);
  return { entry: source.entry, title: source.config.title, description: source.config.description };
}

export async function produceStash(
  source: StashSource,
  outDir: string,
  options: { builtAt: string; commit: string | null; install: boolean },
): Promise<BuildResult> {
  await rm(outDir, { recursive: true, force: true });
  await mkdir(outDir, { recursive: true });

  switch (source.kind) {
    case "app":
      return buildApp(source, outDir, options.install);
    case "static":
      return buildStatic(source, outDir);
    case "file":
      return buildFile(source, outDir);
    case "markdown": {
      const result = await renderMarkdownStash({
        dir: source.dir,
        outDir,
        stash: source.name,
        config: source.config,
        builtAt: options.builtAt,
        commit: options.commit,
      });
      return result;
    }
  }
}

export async function collectFiles(outDir: string): Promise<StashFile[]> {
  const files = await walkFiles(outDir);
  if (files.length > MAX_FILES) {
    throw new Error(`build produced ${files.length} files; the limit is ${MAX_FILES}`);
  }

  let total = 0;
  const result: StashFile[] = [];
  for (const file of files) {
    total += file.size;
    if (total > MAX_TOTAL_BYTES) {
      throw new Error(`build is larger than ${Math.round(MAX_TOTAL_BYTES / 1024 / 1024)} MB`);
    }
    const data = await readFile(file.abs);
    result.push({
      path: file.rel,
      size: data.byteLength,
      sha256: createHash("sha256").update(data).digest("hex"),
      contentType: contentTypeFor(file.rel),
    });
  }
  return result;
}

/** CSP hashes for inline <script> blocks in built HTML. */
export async function extractScriptHashes(outDir: string, files: StashFile[]): Promise<string[]> {
  const hashes = new Set<string>();
  for (const file of files) {
    if (!file.path.endsWith(".html")) continue;
    const html = await readFile(path.join(outDir, ...file.path.split("/")), "utf8");
    for (const body of inlineScriptBodies(html)) {
      hashes.add(`sha256-${createHash("sha256").update(body, "utf8").digest("base64")}`);
    }
  }
  return [...hashes];
}
