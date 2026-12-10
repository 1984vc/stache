import path from "node:path";
import { readFile } from "node:fs/promises";
import { relative } from "node:path";
import { discoverStashes } from "./discover";
import { hashSource } from "./hash";
import { collectFiles, produceStash } from "./kinds";
import { latestKey, pruneAll, publish } from "./publish";
import { createStore } from "./upload/store";
import type { StashManifest } from "../shared/types";
import { describeAccess } from "../shared/permissions";
import { compileViewAccess } from "./config";
import { contentTypeFor } from "../shared/content-types";
import { MAX_UPLOAD_BYTES, titleFromFilename } from "../shared/upload";
import {
  baseUrl,
  clearStoredToken,
  createStash,
  deleteStash,
  deviceLogin,
  listStashes,
  readStoredToken,
  uploadFile,
  writeStoredToken,
} from "./api";

interface Flags {
  force: boolean;
  dryRun: boolean;
  local: boolean;
  install: boolean;
  json: boolean;
  keep: number;
  root: string;
  url?: string;
  to?: string;
  name?: string;
  title?: string;
  as?: string;
  public: boolean;
  exact: boolean;
  ttl: number;
}

const DEFAULT_TTL_SECONDS = 7 * 24 * 60 * 60;

const USAGE = `stache — publish stashes, or push one straight to R2

Usage:
  npm run stache -- <command> [args...] [flags]

Build commands (git stashes):
  publish [names...]   Build changed stashes and upload them to R2.
  plan [names...]      Show which stashes changed, without building.
  build [names...]     Build into .stache/build/<name>/ only.
  prune [names...]     Delete old builds from R2 (keeps the newest).
  list                 List stashes and their permissions.

Direct upload (no git):
  login                Approve a token in the browser and store it locally.
  logout               Forget the stored token.
  whoami               Show the account the stored token acts as.
  push <file...>       Create a stash (or --to one) and upload files to R2.
  rm <name>            Delete an upload stash and its files.

Flags:
  --to <name>          Push into an existing upload stash.
  --name <name>        Seed for a new stash's slug; a short suffix is added.
  --exact              Keep --name verbatim (valid and free only).
  --title <text>       Title when creating a stash.
  --public             Make the new stash public instead of members-only.
  --as <path>          Store a single upload under this path.
  --url <origin>       stache origin (default https://stache.1984.vc).
  --ttl <duration>     Token lifetime for login: 24h, 7d, 30d (default 7d).
  --force              Rebuild even when the source hash is unchanged.
  --dry-run            Build and report, but do not upload.
  --local              Use wrangler's local R2 (for \`wrangler dev\`).
  --no-install         Skip npm/pnpm/yarn install for app stashes.
  --keep <n>           Builds to keep per stash (default 5).
  --json               Machine-readable output.
  --root <dir>         Repository root (default: cwd).

Environment:
  CLOUDFLARE_ACCOUNT_ID, CLOUDFLARE_API_TOKEN   for publish/prune
  STACHE_BUCKET                                 default 1984-stache
  STACHE_URL, STACHE_TOKEN                      for login/push/whoami
`;

function parse(argv: string[]): { command: string; names: string[]; flags: Flags } {
  const flags: Flags = {
    force: false,
    dryRun: false,
    local: false,
    install: true,
    json: false,
    keep: 5,
    root: process.cwd(),
    public: false,
    exact: false,
    ttl: DEFAULT_TTL_SECONDS,
  };
  const positional: string[] = [];

  for (let index = 0; index < argv.length; index += 1) {
    const arg = argv[index] as string;
    switch (arg) {
      case "--force":
        flags.force = true;
        break;
      case "--dry-run":
        flags.dryRun = true;
        break;
      case "--local":
        flags.local = true;
        break;
      case "--no-install":
        flags.install = false;
        break;
      case "--json":
        flags.json = true;
        break;
      case "--keep": {
        const value = Number(argv[index + 1]);
        if (!Number.isFinite(value) || value < 0) throw new Error("--keep needs a number");
        flags.keep = Math.floor(value);
        index += 1;
        break;
      }
      case "--root": {
        const value = argv[index + 1];
        if (!value) throw new Error("--root needs a path");
        flags.root = path.resolve(value);
        index += 1;
        break;
      }
      case "--url":
      case "--to":
      case "--name":
      case "--title":
      case "--as": {
        const value = argv[index + 1];
        if (!value) throw new Error(`${arg} needs a value`);
        const key = arg.slice(2) as "url" | "to" | "name" | "title" | "as";
        flags[key] = value;
        index += 1;
        break;
      }
      case "--public":
        flags.public = true;
        break;
      case "--exact":
        flags.exact = true;
        break;
      case "--ttl": {
        const value = argv[index + 1];
        if (!value) throw new Error("--ttl needs a duration, e.g. 24h or 7d");
        flags.ttl = parseTtl(value);
        index += 1;
        break;
      }
      case "--help":
      case "-h":
        positional.unshift("help");
        break;
      default:
        if (arg.startsWith("-")) throw new Error(`unknown flag ${arg}`);
        positional.push(arg);
    }
  }

  const command = positional.shift() ?? "help";
  return { command, names: positional, flags };
}

function parseTtl(value: string): number {
  const match = value
    .trim()
    .match(/^(\d+)\s*(s|m|h|d|w)?$/i);
  if (!match) throw new Error("--ttl must look like 24h, 7d or 3600");
  const amount = Number(match[1]);
  const unit = (match[2] ?? "d").toLowerCase() as "s" | "m" | "h" | "d" | "w";
  const multiplier = { s: 1, m: 60, h: 3600, d: 86400, w: 604800 }[unit];
  const seconds = amount * multiplier;
  return Math.min(Math.max(seconds, 3600), 90 * 86400);
}

function formatBytes(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KiB`;
  return `${(bytes / 1024 / 1024).toFixed(1)} MiB`;
}

async function login(flags: Flags): Promise<number> {
  const base = baseUrl(flags.url);
  console.log(`Signing in to ${base}`);
  const token = await deviceLogin({
    base,
    ttlSeconds: flags.ttl,
    name: "cli",
    onPrompt: ({ url, code, expiresIn }) => {
      console.log("");
      console.log(`  Open:  ${url}`);
      console.log(`  Code:  ${code}`);
      console.log("");
      console.log(`Waiting for approval (code expires in ${Math.round(expiresIn / 60)} min)…`);
    },
  });
  const file = await writeStoredToken(token.access_token);
  console.log(`\nSigned in. Token “${token.name}” expires ${token.expires_at.slice(0, 10)}.`);
  console.log(`Saved to ${file}`);
  return 0;
}

async function logout(): Promise<number> {
  const removed = await clearStoredToken();
  console.log(removed ? "Signed out." : "No stored token.");
  return 0;
}

async function whoami(flags: Flags): Promise<number> {
  const base = baseUrl(flags.url);
  const token = await readStoredToken();
  const result = await listStashes(base, token);
  if (!result.signedIn) {
    console.log("Not signed in. Run `npm run stache -- login`, or set STACHE_TOKEN.");
    return 1;
  }
  console.log(`Signed in as ${result.viewer?.email ?? "unknown"}${result.admin ? " (admin)" : ""}`);
  console.log(`${result.stashes.length} stash${result.stashes.length === 1 ? "" : "es"} visible`);
  for (const stash of result.stashes.slice(0, 20)) {
    console.log(`  ${stash.name.padEnd(24)} ${stash.kind.padEnd(9)} ${stash.source}`);
  }
  return 0;
}

async function push(files: string[], flags: Flags): Promise<number> {
  if (files.length === 0) throw new Error("push needs at least one file");
  if (flags.as && files.length > 1) throw new Error("--as only works with a single file");

  const base = baseUrl(flags.url);
  const token = await readStoredToken();
  if (!token) throw new Error("Not signed in. Run `npm run stache -- login`, or set STACHE_TOKEN.");

  let name = flags.to ?? null;
  for (const file of files) {
    const bytes = new Uint8Array(await readFile(file));
    if (bytes.byteLength === 0) throw new Error(`${file} is empty`);
    if (bytes.byteLength > MAX_UPLOAD_BYTES) {
      throw new Error(`${file} is ${formatBytes(bytes.byteLength)}; the upload limit is ${formatBytes(MAX_UPLOAD_BYTES)}`);
    }
    const uploadPath = flags.as ?? path.basename(file);

    if (!name) {
      const created = await createStash(base, token, {
        name: flags.name,
        seed: flags.name ? undefined : titleFromFilename(uploadPath),
        exact: flags.exact,
        title: flags.title,
        public: flags.public,
      });
      name = created.name;
      console.log(`created  ${name}  ${base}${created.url}`);
    }

    const result = await uploadFile(base, token, name, uploadPath, bytes, contentTypeFor(uploadPath));
    const uploaded = result.files.find((entry) => entry.path === uploadPath);
    console.log(`uploaded ${uploadPath}  ${uploaded ? formatBytes(uploaded.size) : ""}`.trimEnd());
  }

  console.log(`\nlive at ${base}/s/${name}/`);
  return 0;
}

async function rm(name: string | undefined, flags: Flags): Promise<number> {
  if (!name) throw new Error("rm needs a stash name");
  const token = await readStoredToken();
  if (!token) throw new Error("Not signed in. Run `npm run stache -- login`, or set STACHE_TOKEN.");
  await deleteStash(baseUrl(flags.url), token, name);
  console.log(`deleted ${name}`);
  return 0;
}

async function plan(root: string, names: string[], local: boolean, json: boolean): Promise<void> {
  const sources = await discoverStashes(root, names);
  const store = createStore(root, local);
  const results: { name: string; changed: boolean; hash: string; current: string | null }[] = [];

  for (const source of sources) {
    const { hash } = await hashSource(source.dir);
    const existing = await store.getJson<StashManifest>(latestKey(source.name));
    results.push({
      name: source.name,
      changed: existing?.sourceHash !== hash,
      hash,
      current: existing?.buildId ?? null,
    });
  }

  if (json) {
    console.log(JSON.stringify({ store: store.label, results }, null, 2));
    return;
  }
  for (const result of results) {
    console.log(
      `${result.changed ? "changed" : "same   "}  ${result.name.padEnd(24)} ${result.hash.slice(0, 12)}${
        result.current ? `  (live ${result.current})` : ""
      }`,
    );
  }
}

async function buildOnly(root: string, names: string[], install: boolean): Promise<void> {
  const sources = await discoverStashes(root, names);
  for (const source of sources) {
    const outDir = path.join(root, ".stache", "build", source.name);
    const result = await produceStash(source, outDir, {
      builtAt: new Date().toISOString(),
      commit: null,
      install,
    });
    const files = await collectFiles(outDir);
    console.log(`${source.name}: ${files.length} files, entry ${result.entry} → ${relative(root, outDir)}`);
  }
}

async function list(root: string, json: boolean): Promise<void> {
  const sources = await discoverStashes(root);
  if (json) {
    console.log(
      JSON.stringify(
        sources.map((source) => ({
          name: source.name,
          kind: source.kind,
          title: source.config.title ?? source.name,
          access: compileViewAccess(source.config),
        })),
        null,
        2,
      ),
    );
    return;
  }
  for (const source of sources) {
    const access = describeAccess(compileViewAccess(source.config));
    console.log(`${source.name.padEnd(24)} ${source.kind.padEnd(9)} ${access}`);
  }
}

export async function runCli(argv: string[]): Promise<number> {
  const { command, names, flags } = parse(argv);

  switch (command) {
    case "help":
      console.log(USAGE);
      return 0;

    case "plan":
      await plan(flags.root, names, flags.local, flags.json);
      return 0;

    case "build":
      await buildOnly(flags.root, names, flags.install);
      return 0;

    case "list":
      await list(flags.root, flags.json);
      return 0;

    case "login":
      return login(flags);

    case "logout":
      return logout();

    case "whoami":
      return whoami(flags);

    case "push":
      return push(names, flags);

    case "rm":
      return rm(names[0], flags);

    case "prune":
      await pruneAll({ root: flags.root, local: flags.local, keep: flags.keep, only: names });
      return 0;

    case "publish":
    case "deploy": {
      const reports = await publish({
        root: flags.root,
        only: names,
        force: flags.force,
        dryRun: flags.dryRun,
        local: flags.local,
        install: flags.install,
        keep: flags.keep,
        quiet: flags.json,
      });
      if (flags.json) {
        console.log(JSON.stringify({ reports }, null, 2));
      } else {
        const failed = reports.filter((report) => report.status === "failed");
        const published = reports.filter((report) => report.status === "published");
        const skipped = reports.filter((report) => report.status === "skipped");
        console.log(
          `\n${published.length} published, ${skipped.length} unchanged, ${failed.length} failed`,
        );
      }
      return reports.some((report) => report.status === "failed") ? 1 : 0;
    }

    default:
      console.error(`unknown command “${command}”\n`);
      console.log(USAGE);
      return 2;
  }
}
