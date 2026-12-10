import { readFile } from "node:fs/promises";
import path from "node:path";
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
  url?: string;
  to?: string;
  name?: string;
  title?: string;
  as?: string;
  public: boolean;
  exact: boolean;
  json: boolean;
  ttl: number;
}

const DEFAULT_TTL_SECONDS = 30 * 24 * 60 * 60;

const USAGE = `stache — put a file on a stache server and get a URL

Usage:
  npm run stache -- <command> [args...] [flags]

Commands:
  login                Approve a token in the browser and store it locally.
  logout               Forget the stored token.
  whoami               Show the account the stored token acts as.
  push <file...>       Create a stache (or --to one) and upload files.
  rm <name>            Delete a stache and its files.

Flags:
  --to <name>          Push into an existing stache.
  --name <name>        Seed for a new stache's slug; a short suffix is added.
  --exact              Keep --name verbatim (valid and free only).
  --title <text>       Title when creating a stache.
  --public             Make the new stache public instead of members-only.
  --as <path>          Store a single upload under this path.
  --url <origin>       stache origin (default http://localhost:8787; override with STACHE_URL).
  --ttl <duration>     Token lifetime for login: 24h, 7d, 30d (default 30d).
  --json               Machine-readable output.

Environment:
  STACHE_URL, STACHE_TOKEN                      origin and token override
`;

function parse(argv: string[]): { command: string; names: string[]; flags: Flags } {
  const flags: Flags = {
    public: false,
    exact: false,
    json: false,
    ttl: DEFAULT_TTL_SECONDS,
  };
  const positional: string[] = [];

  for (let index = 0; index < argv.length; index += 1) {
    const arg = argv[index] as string;
    switch (arg) {
      case "--json":
        flags.json = true;
        break;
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
  console.log(`${result.stashes.length} stache${result.stashes.length === 1 ? "" : "s"} visible`);
  for (const stash of result.stashes.slice(0, 20)) {
    console.log(`  ${stash.name.padEnd(24)} ${stash.kind.padEnd(9)} ${stash.access.public ? "public" : "private"}`);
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
  if (!name) throw new Error("rm needs a stache name");
  const token = await readStoredToken();
  if (!token) throw new Error("Not signed in. Run `npm run stache -- login`, or set STACHE_TOKEN.");
  await deleteStash(baseUrl(flags.url), token, name);
  console.log(`deleted ${name}`);
  return 0;
}

export async function runCli(argv: string[]): Promise<number> {
  const { command, names, flags } = parse(argv);

  switch (command) {
    case "help":
      console.log(USAGE);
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
    default:
      console.error(`unknown command “${command}”\n`);
      console.log(USAGE);
      return 2;
  }
}
