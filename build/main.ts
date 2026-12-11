import { readFile, readdir, stat } from "node:fs/promises";
import path from "node:path";
import { contentTypeFor } from "../shared/content-types";
import { MAX_UPLOAD_BYTES, titleFromFilename } from "../shared/upload";
import {
  baseUrl,
  clearStoredToken,
  createStash,
  deleteStash,
  deviceLogin,
  getStash,
  listSpaces,
  listStashes,
  moveFolder,
  patchStash,
  readStoredToken,
  searchStashes,
  uploadFile,
  writeStoredToken,
} from "./api";

interface Flags {
  url?: string;
  to?: string;
  name?: string;
  title?: string;
  as?: string;
  entry?: string;
  folder?: string;
  space?: string;
  public: boolean;
  exact: boolean;
  files: boolean;
  folders: boolean;
  auto: boolean;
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
  spaces               List spaces and their stache counts.
  search <query>       Admin-only AI Search (--space <id>, --json).
  ls [--space <id>]    List staches, or the folder tree with --folders.
  push <path...>       Create a stache (or --to one) and upload files or folders.
  files <name>         List a stache's files, space and landing page.
  entry <name>         Pin the landing page: --entry <path> | --files | --auto.
  mv <name> <folder>   Move a stache into a folder; the URL stays the same.
  mv-folder --space <id> <from> <to>  Rename a folder within one space.
  rm <name>            Delete a stache and its files.

Flags:
  --space <id>         Space for a new stache, ls, or mv-folder ("me" = Personal).
  --to <name>          Push into an existing stache.
  --name <name>        Seed for a new stache's slug; a short suffix is added.
  --exact              Keep --name verbatim (valid and free only).
  --title <text>       Title when creating a stache.
  --public             Make the new stache public instead of members-only.
  --as <path>          Store a single upload under this path.
  --entry <path>       Pin this file as the landing page (entry command).
  --files              Pin the folder view as the landing page (entry command).
  --auto               Derive the landing page from the files (entry command).
  --folder <path>      Folder for a new stache, or the folder ls lists.
  --folders            Print the folder tree.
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
    files: false,
    folders: false,
    auto: false,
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
      case "--as":
      case "--entry":
      case "--folder":
      case "--space": {
        const value = argv[index + 1];
        if (!value) throw new Error(`${arg} needs a value`);
        const key = arg.slice(2) as
          | "url"
          | "to"
          | "name"
          | "title"
          | "as"
          | "entry"
          | "folder"
          | "space";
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
      case "--files":
        flags.files = true;
        break;
      case "--folders":
        flags.folders = true;
        break;
      case "--auto":
        flags.auto = true;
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
  console.log(`${result.stashes.length} stache${result.stashes.length === 1 ? "" : "s"} visible in ${result.spaces.length} space${result.spaces.length === 1 ? "" : "s"}`);
  for (const stash of result.stashes.slice(0, 20)) {
    const folder = stash.folder ? `${stash.folder}/` : "/";
    console.log(
      `  ${stash.name.padEnd(24)} ${stash.kind.padEnd(9)} ${(stash.access.public ? "public" : "private").padEnd(8)} ${stash.space.padEnd(16)} ${folder}`,
    );
  }
  return 0;
}

async function spaces(flags: Flags): Promise<number> {
  const base = baseUrl(flags.url);
  const token = await readStoredToken();
  if (!token) throw new Error("Not signed in. Run `npm run stache -- login`, or set STACHE_TOKEN.");
  const list = await listSpaces(base, token);
  if (list.length === 0) {
    console.log("(no spaces yet)");
    return 0;
  }
  for (const space of list) {
    console.log(
      `${space.id.padEnd(28)} ${space.kind.padEnd(9)} ${String(space.count).padStart(4)}  ${space.name}${
        space.kind === "personal" ? "  (personal)" : `  [${space.accessSummary}]`
      }  search ${space.search?.enabled ? space.search.status : "off"}`,
    );
  }
  return 0;
}

async function search(query: string | undefined, flags: Flags): Promise<number> {
  if (!query) throw new Error("search needs a query");
  const token = await readStoredToken();
  if (!token) throw new Error("Not signed in. Run `npm run stache -- login`, or set STACHE_TOKEN.");
  const base = baseUrl(flags.url);
  const result = await searchStashes(base, token, query, flags.space);
  if (flags.json) {
    console.log(JSON.stringify(result, null, 2));
    return 0;
  }
  if (result.hits.length === 0) {
    console.log("(no matches)");
    return 0;
  }
  for (const hit of result.hits) {
    console.log(
      `${`${Math.round(hit.score * 100)}%`.padStart(4)}  ${hit.title}  ${base}${hit.url}`,
    );
    console.log(
      `      ${[hit.spaceName, hit.folder ? `${hit.folder}/` : "/", hit.path].join(" ")}`,
    );
    if (hit.snippet) console.log(`      ${hit.snippet}`);
  }
  for (const error of result.errors) {
    console.error(`warning: ${error.instanceId}: ${error.message}`);
  }
  return 0;
}

async function list(flags: Flags): Promise<number> {
  const base = baseUrl(flags.url);
  const token = await readStoredToken();
  const result = await listStashes(base, token, flags.folder, flags.space);

  if (flags.folders) {
    if (result.folders.length === 0) {
      console.log("(no folders yet)");
      return 0;
    }
    for (const folder of result.folders) {
      console.log(`${String(folder.count).padStart(4)}  ${folder.path}/`);
    }
    return 0;
  }

  for (const stash of result.stashes) {
    const folder = stash.folder ? `${stash.folder}/` : "/";
    console.log(
      `${stash.name.padEnd(24)} ${stash.kind.padEnd(9)} ${(stash.access.public ? "public" : "private").padEnd(8)} ${stash.space.padEnd(16)} ${folder.padEnd(20)} ${base}/s/${encodeURIComponent(stash.name)}/`,
    );
  }
  return 0;
}

interface PendingUpload {
  file: string;
  uploadPath: string;
  bytes?: Uint8Array;
}

async function collectUploads(input: string, base: string, out: PendingUpload[]): Promise<void> {
  const info = await stat(input);
  if (info.isDirectory()) {
    const entries = (await readdir(input, { withFileTypes: true })).sort((a, b) => a.name.localeCompare(b.name));
    for (const entry of entries) {
      if (entry.name.startsWith(".")) {
        console.error(`skipped hidden ${path.join(input, entry.name)}`);
        continue;
      }
      await collectUploads(path.join(input, entry.name), base, out);
    }
    return;
  }
  if (!info.isFile()) {
    console.error(`skipped ${input}`);
    return;
  }
  out.push({
    file: input,
    uploadPath: path.relative(base, input).split(path.sep).join("/"),
  });
}

function prettyName(value: string): string {
  const words = value.replace(/[-_]+/g, " ").trim();
  return words ? words.charAt(0).toUpperCase() + words.slice(1) : "";
}

function htmlTitle(source: string): string {
  const match = /<title\b[^>]*>([\s\S]*?)<\/title>/i.exec(source);
  return match ? (match[1] ?? "").replace(/\s+/g, " ").trim().slice(0, 300) : "";
}

async function push(inputs: string[], flags: Flags): Promise<number> {
  if (inputs.length === 0) throw new Error("push needs at least one file or folder");
  if (flags.as && inputs.length > 1) throw new Error("--as only works with a single file");
  if (flags.to && flags.folder !== undefined) {
    throw new Error(`--folder only applies to a new stache; use \`npm run stache -- mv ${flags.to} <folder>\``);
  }
  if (flags.to && flags.space) {
    throw new Error("--space only applies to a new stache; an existing stache keeps its space");
  }

  const base = baseUrl(flags.url);
  const token = await readStoredToken();
  if (!token) throw new Error("Not signed in. Run `npm run stache -- login`, or set STACHE_TOKEN.");

  const uploads: PendingUpload[] = [];
  let folderSeed = "";
  for (const input of inputs) {
    const info = await stat(input);
    if (info.isDirectory()) {
      if (flags.as) throw new Error("--as only works with a single file");
      if (!folderSeed) folderSeed = path.basename(path.resolve(input));
      await collectUploads(input, input, uploads);
    } else if (info.isFile()) {
      uploads.push({ file: input, uploadPath: flags.as ?? path.basename(input) });
    } else {
      console.error(`skipped ${input}`);
    }
  }
  if (uploads.length === 0) throw new Error("nothing to upload");
  uploads.sort((a, b) => a.uploadPath.localeCompare(b.uploadPath));

  for (const upload of uploads) {
    const bytes = new Uint8Array(await readFile(upload.file));
    if (bytes.byteLength === 0) throw new Error(`${upload.file} is empty`);
    if (bytes.byteLength > MAX_UPLOAD_BYTES) {
      throw new Error(`${upload.file} is ${formatBytes(bytes.byteLength)}; the upload limit is ${formatBytes(MAX_UPLOAD_BYTES)}`);
    }
    upload.bytes = bytes;
  }

  let name = flags.to ?? null;
  if (!name) {
    let title = flags.title;
    if (!title) {
      for (const upload of uploads) {
        if (!/\.html?$/i.test(upload.uploadPath)) continue;
        title = htmlTitle(new TextDecoder().decode((upload.bytes as Uint8Array).subarray(0, 262144)));
        if (title) break;
      }
    }
    if (!title && folderSeed) title = prettyName(folderSeed);
    const first = uploads[0] as PendingUpload;
    const created = await createStash(base, token, {
      name: flags.name,
      seed: flags.name ? undefined : folderSeed || titleFromFilename(first.uploadPath) || undefined,
      exact: flags.exact,
      title,
      folder: flags.folder,
      space: flags.space ?? "me",
      public: flags.public,
    });
    name = created.name;
    console.log(`created  ${name}  ${base}${created.url}  space ${created.space}${created.folder ? `  folder ${created.folder}` : ""}`);
  }

  let landing = "";
  for (const upload of uploads) {
    const result = await uploadFile(
      base,
      token,
      name,
      upload.uploadPath,
      upload.bytes as Uint8Array,
      contentTypeFor(upload.uploadPath),
    );
    landing = result.entry;
    const uploaded = result.files.find((entry) => entry.path === upload.uploadPath);
    console.log(`uploaded ${upload.uploadPath}  ${uploaded ? formatBytes(uploaded.size) : ""}`.trimEnd());
  }

  if (landing) console.log(`\nlanding  ${base}/s/${name}/${landing}`);
  else console.log(`\nlanding  ${base}/s/${name}/?view=files`);
  if (flags.space) console.log(`space    ${flags.space}`);
  if (flags.folder) console.log(`folder   ${flags.folder}`);
  console.log(`live at ${base}/s/${name}/`);
  return 0;
}

async function files(name: string | undefined, flags: Flags): Promise<number> {
  if (!name) throw new Error("files needs a stache name");
  const base = baseUrl(flags.url);
  const token = await readStoredToken();
  const stash = await getStash(base, token, name);
  const entry = stash.entry;
  console.log(`kind     ${stash.kind === "collection" ? "files" : stash.kind}`);
  console.log(`space    ${stash.space}`);
  console.log(`folder   ${stash.folder || "/"}`);
  console.log(`landing  ${entry ? `${base}/s/${name}/${entry}` : `${base}/s/${name}/?view=files`}`);
  console.log(`mode     ${stash.entryMode ?? "auto"}\n`);
  for (const file of stash.files) {
    const marker = file.path === entry ? "*" : " ";
    console.log(`${marker} ${file.path.padEnd(46)} ${formatBytes(file.size).padStart(9)}  ${file.contentType}`);
  }
  return 0;
}

async function entry(name: string | undefined, flags: Flags): Promise<number> {
  if (!name) throw new Error("entry needs a stache name");
  const chosen = [flags.entry !== undefined, flags.files, flags.auto].filter(Boolean).length;
  if (chosen === 0) throw new Error("entry needs --entry <path>, --files or --auto");
  if (chosen > 1) throw new Error("use only one of --entry, --files or --auto");
  const token = await readStoredToken();
  if (!token) throw new Error("Not signed in. Run `npm run stache -- login`, or set STACHE_TOKEN.");
  const body =
    flags.entry !== undefined
      ? { entryMode: "pinned", entry: flags.entry }
      : flags.files
        ? { entryMode: "pinned", entry: "" }
        : { entryMode: "auto" };
  const base = baseUrl(flags.url);
  const stash = await patchStash(base, token, name, body);
  if (stash.entry) console.log(`landing  ${base}/s/${name}/${stash.entry}`);
  else console.log(`landing  ${base}/s/${name}/?view=files`);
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

async function mv(name: string | undefined, folder: string | undefined, flags: Flags): Promise<number> {
  if (!name || folder === undefined) {
    throw new Error("mv needs a stache name and a folder (use / to move it back to the root)");
  }
  const token = await readStoredToken();
  if (!token) throw new Error("Not signed in. Run `npm run stache -- login`, or set STACHE_TOKEN.");
  const base = baseUrl(flags.url);
  const stash = await patchStash(base, token, name, { folder: folder === "/" ? "" : folder });
  console.log(`moved    ${stash.name} -> ${stash.folder || "/"}`);
  console.log(`url      ${base}/s/${encodeURIComponent(stash.name)}/`);
  return 0;
}

async function mvFolder(from: string | undefined, to: string | undefined, flags: Flags): Promise<number> {
  if (!from || to === undefined) {
    throw new Error("mv-folder needs a source folder and a destination (use / to move it to the root)");
  }
  if (!flags.space) throw new Error("mv-folder needs --space <id>; folders never cross spaces");
  const token = await readStoredToken();
  if (!token) throw new Error("Not signed in. Run `npm run stache -- login`, or set STACHE_TOKEN.");
  const result = await moveFolder(baseUrl(flags.url), token, flags.space, from, to === "/" ? "" : to);
  console.log(
    `moved    ${result.moved} stache${result.moved === 1 ? "" : "s"} ${from}/ -> ${result.to ? `${result.to}/` : "/"}  in ${result.space}`,
  );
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
    case "spaces":
      return spaces(flags);
    case "search":
      return search(names.join(" ").trim(), flags);
    case "ls":
      return list(flags);
    case "push":
      return push(names, flags);
    case "files":
      return files(names[0], flags);
    case "entry":
      return entry(names[0], flags);
    case "mv":
      return mv(names[0], names[1], flags);
    case "mv-folder":
      return mvFolder(names[0], names[1], flags);
    case "rm":
      return rm(names[0], flags);
    default:
      console.error(`unknown command “${command}”\n`);
      console.log(USAGE);
      return 2;
  }
}
