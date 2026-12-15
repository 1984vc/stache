import type { Env } from "./env";
import type {
  CompiledAccess,
  CompiledState,
  StashFile,
  StashKind,
  StashShare,
} from "../shared/types";
import { shareKey } from "../shared/manifest";
import { contentTypeFor } from "../shared/content-types";
import {
  compileAccessInput,
  compileCspInput,
  compileState,
  MEMBERS_ONLY,
  StashError,
} from "../shared/config";
import {
  deriveEntry,
  deriveKind,
  htmlPathForMarkdown,
  isMarkdownPath,
  randomSuffix,
  slugifyName,
  suffixedName,
} from "../shared/upload";
import { inlineScriptBodies } from "../shared/inline-scripts";
import { renderMarkdownSource } from "../shared/markdown";
import { DEFAULT_MAX_STATE_BYTES, STASH_NAME_RE } from "../shared/types";

export const FS_FILES_PREFIX = "fs/files";
export const FS_DIRS_PREFIX = "fs/dirs";
export const FS_SHARES_PREFIX = "fs/shares";

export class FsError extends Error {
  constructor(
    public readonly status: number,
    public readonly code: string,
    message: string,
  ) {
    super(message);
    this.name = "FsError";
  }
}

export async function sha256Hex(data: Uint8Array | string): Promise<string> {
  const bytes = typeof data === "string" ? new TextEncoder().encode(data) : data;
  const digest = await crypto.subtle.digest("SHA-256", bytes);
  return [...new Uint8Array(digest)].map((byte) => byte.toString(16).padStart(2, "0")).join("");
}

async function sha256Base64(value: string): Promise<string> {
  const digest = await crypto.subtle.digest("SHA-256", new TextEncoder().encode(value));
  let binary = "";
  for (const byte of new Uint8Array(digest)) binary += String.fromCharCode(byte);
  return btoa(binary);
}

export function normalizeFsPath(raw: unknown, options: { allowRoot?: boolean } = {}): string | null {
  if (typeof raw !== "string") return null;
  let value = raw;
  if (value === "" || value === "/") return options.allowRoot === false ? null : "";
  value = value.replace(/^\/+/, "").replace(/\/+$/, "");
  if (value === "") return options.allowRoot === false ? null : "";
  if (value.length > 900) return null;
  const segments = value.split("/").filter((part) => part !== "");
  const clean: string[] = [];
  for (const segment of segments) {
    if (!segment || segment.length > 128) return null;
    if (segment === "." || segment === ".." || segment.startsWith(".")) return null;
    if (/[/\\\u0000-\u001f\u007f]/.test(segment)) return null;
    if (segment.trim() !== segment) return null;
    clean.push(segment);
  }
  return clean.join("/");
}

export function fsParentPath(path: string): string {
  const at = path.lastIndexOf("/");
  return at === -1 ? "" : path.slice(0, at);
}

export function fsBaseName(path: string): string {
  return path.slice(path.lastIndexOf("/") + 1);
}

export function fsJoinPath(...parts: string[]): string {
  return parts.filter(Boolean).join("/");
}

/** True when `path` is `root` or beneath it (`""` is the root of everything). */
export function fsPathWithin(path: string, root: string): boolean {
  if (root === "") return true;
  return path === root || path.startsWith(`${root}/`);
}

export function fsPathsOverlap(a: string, b: string): boolean {
  return fsPathWithin(a, b) || fsPathWithin(b, a);
}

export function fsFileKey(path: string): string {
  return `${FS_FILES_PREFIX}/${path}`;
}

export function fsDirMetaKey(path: string): string {
  return `${FS_DIRS_PREFIX}/${path}/meta.json`;
}

export function fsDirPrefix(path: string): string {
  return path ? `${FS_DIRS_PREFIX}/${path}/` : `${FS_DIRS_PREFIX}/`;
}

export function normalizeFsContentType(header: string | null | undefined, path: string): string {
  const supplied = header?.split(";")[0]?.trim().toLowerCase() ?? "";
  const type = /^[a-z0-9.+-]+\/[a-z0-9.+-]+$/.test(supplied) ? supplied : contentTypeFor(path);
  if (
    (type.startsWith("text/") ||
      type === "application/javascript" ||
      type === "application/json" ||
      type === "image/svg+xml") &&
    !type.includes("charset")
  ) {
    return `${type}; charset=utf-8`;
  }
  return type;
}

interface FsObjectInfo {
  key: string;
  size: number;
  etag?: string;
  uploaded?: Date;
  httpMetadata?: { contentType?: string };
  customMetadata?: Record<string, string>;
}

async function listObjects(
  env: Env,
  prefix: string,
  options: { delimiter?: string } = {},
): Promise<{ objects: FsObjectInfo[]; delimitedPrefixes: string[] }> {
  const objects: FsObjectInfo[] = [];
  const prefixes: string[] = [];
  let cursor: string | undefined;
  for (;;) {
    const page = await env.STACHE_BUCKET.list({
      prefix,
      ...(options.delimiter ? { delimiter: options.delimiter } : {}),
      include: ["httpMetadata", "customMetadata"],
      cursor,
    });
    for (const object of page.objects) {
      objects.push(object as FsObjectInfo);
    }
    for (const item of page.delimitedPrefixes ?? []) prefixes.push(item);
    if (!page.truncated || !page.cursor) break;
    cursor = page.cursor;
  }
  return { objects, delimitedPrefixes: prefixes };
}

async function objectExists(env: Env, key: string): Promise<boolean> {
  return Boolean(await env.STACHE_BUCKET.head(key));
}

export async function fsDirExists(env: Env, path: string): Promise<boolean> {
  if (path === "") return true;
  return objectExists(env, fsDirMetaKey(path));
}

export async function fsFileExists(env: Env, path: string): Promise<boolean> {
  if (!path) return false;
  return objectExists(env, fsFileKey(path));
}

async function createDirMarker(env: Env, path: string): Promise<void> {
  if (path === "") return;
  const now = new Date().toISOString();
  await env.STACHE_BUCKET.put(
    fsDirMetaKey(path),
    JSON.stringify({ schemaVersion: 1, createdAt: now, updatedAt: now }, null, 2) + "\n",
    { httpMetadata: { contentType: "application/json" } },
  );
}

/** Create a directory and any missing parents. Throws on a file/name clash. */
export async function fsMkdir(env: Env, path: string): Promise<void> {
  if (path === "") throw new FsError(400, "bad_request", "The root directory already exists.");
  if (await fsFileExists(env, path)) {
    throw new FsError(409, "conflict", `A file already exists at /${path}.`);
  }
  const segments = path.split("/");
  let current = "";
  for (const segment of segments) {
    current = current ? `${current}/${segment}` : segment;
    if (await fsFileExists(env, current)) {
      throw new FsError(409, "conflict", `A file already exists at /${current}.`);
    }
    if (!(await fsDirExists(env, current))) {
      await createDirMarker(env, current);
    }
  }
}

export interface FsEntry {
  name: string;
  path: string;
  type: "dir" | "file";
  size?: number;
  contentType?: string;
  sha256?: string;
  updatedAt?: string;
  share?: string | null;
}

/** List direct children of a directory, hiding generated markdown mirrors. */
export async function fsListDir(env: Env, path: string): Promise<FsEntry[]> {
  if (!(await fsDirExists(env, path))) {
    throw new FsError(404, "not_found", `No directory at /${path}.`);
  }
  const filesPrefix = `${FS_FILES_PREFIX}/${path ? `${path}/` : ""}`;
  const filesResult = await listObjects(env, filesPrefix, { delimiter: "/" });
  const dirsResult = await listObjects(env, fsDirPrefix(path), { delimiter: "/" });

  const dirs = new Set<string>();
  for (const prefix of filesResult.delimitedPrefixes) {
    const rest = prefix.slice(filesPrefix.length).replace(/\/$/, "");
    if (rest) dirs.add(rest);
  }
  for (const prefix of dirsResult.delimitedPrefixes) {
    const rest = prefix.slice(fsDirPrefix(path).length).replace(/\/$/, "");
    if (rest) dirs.add(rest);
  }
  for (const object of dirsResult.objects) {
    if (object.key === fsDirMetaKey(path)) continue;
    const rest = object.key.slice(fsDirPrefix(path).length);
    if (rest.endsWith("/meta.json")) {
      const name = rest.slice(0, -"/meta.json".length);
      if (name && !name.includes("/")) dirs.add(name);
    }
  }

  const files = new Map<string, { object: FsObjectInfo; name: string }>();
  for (const object of filesResult.objects) {
    const name = object.key.slice(filesPrefix.length);
    if (!name || name.includes("/")) continue;
    files.set(name, { object, name });
  }
  // Hide generated markdown `.html` when its `.md` source is in the same directory.
  for (const name of [...files.keys()]) {
    if (!/\.html?$/i.test(name)) continue;
    for (const base of files.keys()) {
      if (base === name) continue;
      if (isMarkdownPath(base) && htmlPathForMarkdown(base) === name) {
        files.delete(name);
        break;
      }
    }
  }

  const shares = await listShares(env);
  const shareByPath = new Map(shares.map((share) => [share.path, share.slug]));

  const entries: FsEntry[] = [];
  for (const name of [...dirs].sort()) {
    const childPath = path ? `${path}/${name}` : name;
    entries.push({
      name,
      path: childPath,
      type: "dir",
      share: shareByPath.get(childPath) ?? null,
    });
  }
  for (const name of [...files.keys()].sort()) {
    const object = files.get(name)!.object;
    const childPath = path ? `${path}/${name}` : name;
    entries.push({
      name,
      path: childPath,
      type: "file",
      size: object.size,
      contentType: normalizeFsContentType(object.httpMetadata?.contentType, childPath),
      sha256: object.customMetadata?.sha256,
      updatedAt: object.uploaded?.toISOString?.(),
    });
  }
  return entries;
}

export interface FsFileStat {
  type: "file";
  name: string;
  path: string;
  size: number;
  contentType: string;
  sha256: string;
  updatedAt: string | null;
}

export interface FsDirStat {
  type: "dir";
  name: string;
  path: string;
  share: string | null;
}

export async function fsStat(env: Env, path: string): Promise<FsFileStat | FsDirStat | null> {
  if (path === "") return { type: "dir", name: "/", path: "", share: (await findShareAtPath(env, ""))?.slug ?? null };
  const object = await env.STACHE_BUCKET.head(fsFileKey(path));
  if (object) {
    const head = object as unknown as FsObjectInfo;
    let sha = head.customMetadata?.sha256 ?? "";
    if (!sha) {
      const body = await env.STACHE_BUCKET.get(fsFileKey(path));
      sha = body ? await sha256Hex(new Uint8Array(await body.arrayBuffer())) : "";
    }
    return {
      type: "file",
      name: fsBaseName(path),
      path,
      size: head.size,
      contentType: normalizeFsContentType(head.httpMetadata?.contentType, path),
      sha256: sha,
      updatedAt: head.uploaded?.toISOString?.() ?? null,
    };
  }
  if (await fsDirExists(env, path)) {
    const share = await findShareAtPath(env, path);
    return { type: "dir", name: fsBaseName(path), path, share: share?.slug ?? null };
  }
  return null;
}

export async function readFsFile(
  env: Env,
  path: string,
  options?: { range?: Headers },
): Promise<R2ObjectBody | null> {
  if (!path) return null;
  try {
    return await env.STACHE_BUCKET.get(fsFileKey(path), options?.range ? { range: options.range } : undefined);
  } catch {
    return null;
  }
}

async function updateAncestorShareScriptHashes(
  env: Env,
  path: string,
  html: string,
): Promise<void> {
  const share = await findAncestorShare(env, path);
  if (!share) return;
  const bodies = inlineScriptBodies(html);
  if (bodies.length === 0) return;
  const hashes = new Set(share.csp.scriptHashes);
  for (const body of bodies) hashes.add(`sha256-${await sha256Base64(body)}`);
  if (hashes.size === share.csp.scriptHashes.length) return;
  share.csp.scriptHashes = [...hashes];
  share.updatedAt = new Date().toISOString();
  await writeShare(env, share);
}

export interface WriteFsFileResult {
  path: string;
  size: number;
  sha256: string;
  contentType: string;
}

/**
 * Write a file into the filesystem. Markdown sources also render their sibling
 * `.html` page; HTML files contribute inline-script hashes to an enclosing
 * stache's CSP.
 */
export async function writeFsFile(
  env: Env,
  path: string,
  bytes: Uint8Array,
  contentType: string | null | undefined,
  options: { generated?: boolean } = {},
): Promise<WriteFsFileResult> {
  if (!path) throw new FsError(400, "bad_request", "A file path is required.");
  if (await fsDirExists(env, path)) {
    throw new FsError(409, "conflict", `A directory already exists at /${path}.`);
  }
  const parent = fsParentPath(path);
  if (parent !== "") await fsMkdir(env, parent);
  if (!(await fsDirExists(env, parent))) {
    throw new FsError(409, "conflict", `A file blocks the parent directory of /${path}.`);
  }

  const normalizedType = normalizeFsContentType(contentType, path);
  const sha256 = await sha256Hex(bytes);
  const putOptions = {
    httpMetadata: { contentType: normalizedType },
    customMetadata: {
      sha256,
      ...(options.generated ? { generated: "1" } : {}),
    },
  };
  await env.STACHE_BUCKET.put(fsFileKey(path), bytes, putOptions);

  if (!options.generated && isMarkdownPath(path)) {
    const share = await findAncestorShare(env, path);
    const rendered = renderMarkdownSource({
      stash: share?.slug ?? "stache",
      path,
      source: new TextDecoder().decode(bytes),
      description: share?.description ?? "",
      builtAt: new Date().toISOString(),
    });
    for (const output of rendered.files) {
      if (output.path === path) continue;
      const generatedSha = await sha256Hex(output.bytes);
      await env.STACHE_BUCKET.put(fsFileKey(output.path), output.bytes, {
        httpMetadata: { contentType: output.contentType },
        customMetadata: { sha256: generatedSha, generated: "1" },
      });
    }
    if (share && rendered.description && !share.description) {
      share.description = rendered.description;
      share.updatedAt = new Date().toISOString();
      await writeShare(env, share);
    }
  } else if (!options.generated && /\.html?$/i.test(path)) {
    await updateAncestorShareScriptHashes(env, path, new TextDecoder().decode(bytes));
  }

  return { path, size: bytes.byteLength, sha256, contentType: normalizedType };
}

async function copyObject(env: Env, from: string, to: string): Promise<void> {
  const object = await env.STACHE_BUCKET.get(from);
  if (!object) return;
  const bytes = new Uint8Array(await object.arrayBuffer());
  await env.STACHE_BUCKET.put(to, bytes, {
    httpMetadata: object.httpMetadata,
    customMetadata: object.customMetadata,
  });
}

/** Delete a file or directory subtree. */
export async function deleteFsPath(
  env: Env,
  path: string,
  options: { recursive?: boolean } = {},
): Promise<{ files: number; dirs: number; shares: string[] }> {
  if (path === "") throw new FsError(400, "bad_request", "Cannot delete the filesystem root.");
  const isFile = await fsFileExists(env, path);
  const isDir = await fsDirExists(env, path);
  if (!isFile && !isDir) throw new FsError(404, "not_found", `No path at /${path}.`);

  if (isDir) {
    const entries = await fsListDir(env, path);
    if (entries.length > 0 && !options.recursive) {
      throw new FsError(409, "not_empty", `Directory /${path} is not empty (pass recursive).`);
    }
  }

  let removedFiles = 0;
  let removedDirs = 0;
  if (isFile) {
    await env.STACHE_BUCKET.delete(fsFileKey(path));
    removedFiles += 1;
    if (isMarkdownPath(path)) {
      const htmlPath = htmlPathForMarkdown(path);
      if (await fsFileExists(env, htmlPath)) {
        const object = await env.STACHE_BUCKET.get(fsFileKey(htmlPath));
        if (object?.customMetadata?.generated === "1") {
          await env.STACHE_BUCKET.delete(fsFileKey(htmlPath));
          removedFiles += 1;
        }
      }
    }
  }
  if (isDir) {
    const filePrefix = `${FS_FILES_PREFIX}/${path}/`;
    const dirPrefix = `${FS_DIRS_PREFIX}/${path}/`;
    for (const prefix of [filePrefix, dirPrefix]) {
      const result = await listObjects(env, prefix);
      for (const object of result.objects) {
        await env.STACHE_BUCKET.delete(object.key);
        if (object.key.startsWith(filePrefix)) removedFiles += 1;
        else removedDirs += 1;
      }
    }
    if (await fsDirExists(env, path)) {
      await env.STACHE_BUCKET.delete(fsDirMetaKey(path));
      removedDirs += 1;
    }
  }

  const removedShares: string[] = [];
  const shares = await listShares(env);
  for (const share of shares) {
    if (isFile) continue;
    if (fsPathWithin(share.path, path)) {
      await env.STACHE_BUCKET.delete(shareKey(share.slug));
      removedShares.push(share.slug);
    }
  }
  return { files: removedFiles, dirs: removedDirs, shares: removedShares };
}

async function copyPrefix(env: Env, fromPrefix: string, toPrefix: string): Promise<void> {
  const result = await listObjects(env, fromPrefix);
  for (const object of result.objects) {
    const suffix = object.key.slice(fromPrefix.length);
    await copyObject(env, object.key, `${toPrefix}${suffix}`);
  }
}

async function deletePrefix(env: Env, prefix: string): Promise<void> {
  const result = await listObjects(env, prefix);
  for (const object of result.objects) {
    await env.STACHE_BUCKET.delete(object.key);
  }
}

export async function moveFsPath(
  env: Env,
  from: string,
  to: string,
): Promise<{ moved: number; shares: string[] }> {
  if (!from || !to) throw new FsError(400, "bad_request", "Both from and to paths are required.");
  if (from === to) return { moved: 0, shares: [] };
  if (fsPathWithin(to, from)) {
    throw new FsError(400, "bad_request", `Cannot move /${from} inside itself.`);
  }
  const fromFile = await fsFileExists(env, from);
  const fromDir = await fsDirExists(env, from);
  if (!fromFile && !fromDir) throw new FsError(404, "not_found", `No path at /${from}.`);
  if (await fsFileExists(env, to) || await fsDirExists(env, to)) {
    throw new FsError(409, "conflict", `Destination /${to} already exists.`);
  }
  const toParent = fsParentPath(to);
  await fsMkdir(env, toParent);
  if (!(await fsDirExists(env, toParent))) {
    throw new FsError(409, "conflict", `A file blocks /${toParent}.`);
  }

  let moved = 0;
  if (fromFile) {
    const object = await env.STACHE_BUCKET.get(fsFileKey(from));
    if (!object) throw new FsError(404, "not_found", `No file at /${from}.`);
    const bytes = new Uint8Array(await object.arrayBuffer());
    await env.STACHE_BUCKET.put(fsFileKey(to), bytes, {
      httpMetadata: object.httpMetadata,
      customMetadata: object.customMetadata,
    });
    await env.STACHE_BUCKET.delete(fsFileKey(from));
    moved += 1;
    // Keep a generated markdown page beside a moved `.md` source.
    if (isMarkdownPath(from) && isMarkdownPath(to)) {
      const oldHtml = htmlPathForMarkdown(from);
      const newHtml = htmlPathForMarkdown(to);
      if (await fsFileExists(env, oldHtml)) {
        await copyObject(env, fsFileKey(oldHtml), fsFileKey(newHtml));
        await env.STACHE_BUCKET.delete(fsFileKey(oldHtml));
        moved += 1;
      }
    }
  } else {
    const fromFiles = `${FS_FILES_PREFIX}/${from}/`;
    const toFiles = `${FS_FILES_PREFIX}/${to}/`;
    const before = await listObjects(env, fromFiles);
    await copyPrefix(env, fromFiles, toFiles);
    await deletePrefix(env, fromFiles);
    moved += before.objects.length;

    const fromDirs = `${FS_DIRS_PREFIX}/${from}/`;
    const toDirs = `${FS_DIRS_PREFIX}/${to}/`;
    await copyPrefix(env, fromDirs, toDirs);
    await deletePrefix(env, fromDirs);
    await createDirMarker(env, to);
  }

  const updatedShares: string[] = [];
  const shares = await listShares(env);
  for (const share of shares) {
    if (fsPathWithin(share.path, from)) {
      const suffix = share.path.slice(from.length);
      share.path = `${to}${suffix}`;
      share.updatedAt = new Date().toISOString();
      await writeShare(env, share);
      updatedShares.push(share.slug);
    }
  }
  return { moved, shares: updatedShares };
}

export async function copyFsPath(
  env: Env,
  from: string,
  to: string,
  options: { recursive?: boolean } = {},
): Promise<{ copied: number }> {
  if (!from || !to) throw new FsError(400, "bad_request", "Both from and to paths are required.");
  if (from === to) return { copied: 0 };
  if (fsPathWithin(to, from)) {
    throw new FsError(400, "bad_request", `Cannot copy /${from} inside itself.`);
  }
  const fromFile = await fsFileExists(env, from);
  const fromDir = await fsDirExists(env, from);
  if (!fromFile && !fromDir) throw new FsError(404, "not_found", `No path at /${from}.`);
  if (await fsFileExists(env, to) || await fsDirExists(env, to)) {
    throw new FsError(409, "conflict", `Destination /${to} already exists.`);
  }
  const toParent = fsParentPath(to);
  await fsMkdir(env, toParent);
  if (!(await fsDirExists(env, toParent))) {
    throw new FsError(409, "conflict", `A file blocks /${toParent}.`);
  }
  if (fromFile) {
    await copyObject(env, fsFileKey(from), fsFileKey(to));
    let copied = 1;
    if (isMarkdownPath(from) && isMarkdownPath(to)) {
      const oldHtml = htmlPathForMarkdown(from);
      const newHtml = htmlPathForMarkdown(to);
      if (await fsFileExists(env, oldHtml)) {
        await copyObject(env, fsFileKey(oldHtml), fsFileKey(newHtml));
        copied += 1;
      }
    }
    return { copied };
  }
  const entries = await fsListDir(env, from);
  if (entries.length > 0 && !options.recursive) {
    throw new FsError(409, "not_empty", `Directory /${from} is not empty (pass recursive).`);
  }
  const fromFiles = `${FS_FILES_PREFIX}/${from}/`;
  const toFiles = `${FS_FILES_PREFIX}/${to}/`;
  const before = await listObjects(env, fromFiles);
  await copyPrefix(env, fromFiles, toFiles);
  await copyPrefix(env, `${FS_DIRS_PREFIX}/${from}/`, `${FS_DIRS_PREFIX}/${to}/`);
  await createDirMarker(env, to);
  return { copied: before.objects.length };
}

// ---------------------------------------------------------------------------
// Shares
// ---------------------------------------------------------------------------

export function isStashShare(value: unknown): value is StashShare {
  if (!value || typeof value !== "object") return false;
  const share = value as Partial<StashShare>;
  return (
    share.schemaVersion === 1 &&
    typeof share.slug === "string" &&
    STASH_NAME_RE.test(share.slug) &&
    typeof share.path === "string" &&
    typeof share.title === "string" &&
    Boolean(share.access) &&
    Boolean(share.state) &&
    Boolean(share.csp)
  );
}

export async function loadShare(env: Env, slug: string): Promise<StashShare | null> {
  if (!STASH_NAME_RE.test(slug)) return null;
  try {
    const object = await env.STACHE_BUCKET.get(shareKey(slug));
    if (!object) return null;
    const parsed = (await object.json()) as unknown;
    return isStashShare(parsed) ? parsed : null;
  } catch {
    return null;
  }
}

export async function listShares(env: Env): Promise<StashShare[]> {
  const result = await listObjects(env, `${FS_SHARES_PREFIX}/`);
  const shares: StashShare[] = [];
  for (const object of result.objects) {
    const name = object.key.slice(`${FS_SHARES_PREFIX}/`.length);
    if (!name.endsWith(".json") || name.includes("/")) continue;
    const slug = name.slice(0, -".json".length);
    if (!STASH_NAME_RE.test(slug)) continue;
    const share = await loadShare(env, slug);
    if (share) shares.push(share);
  }
  return shares.sort((a, b) => a.slug.localeCompare(b.slug));
}

export async function writeShare(env: Env, share: StashShare): Promise<void> {
  await env.STACHE_BUCKET.put(shareKey(share.slug), JSON.stringify(share, null, 2) + "\n", {
    httpMetadata: { contentType: "application/json" },
  });
}

export async function findShareAtPath(env: Env, path: string): Promise<StashShare | null> {
  const shares = await listShares(env);
  return shares.find((share) => share.path === path) ?? null;
}

export async function findAncestorShare(env: Env, path: string): Promise<StashShare | null> {
  const shares = await listShares(env);
  return (
    shares.find((share) => share.path !== path && fsPathWithin(path, share.path)) ??
    shares.find((share) => share.path === path) ??
    null
  );
}

export async function resolveShare(env: Env, pathOrSlug: string): Promise<StashShare | null> {
  const raw = pathOrSlug.trim();
  if (!raw) return null;
  if (raw.startsWith("/")) {
    const path = normalizeFsPath(raw);
    return path === null ? null : findShareAtPath(env, path);
  }
  const bySlug = await loadShare(env, raw);
  if (bySlug) return bySlug;
  const path = normalizeFsPath(raw);
  return path === null ? null : findShareAtPath(env, path);
}

async function collectScriptHashes(env: Env, rootPath: string): Promise<string[]> {
  const files = await listFsFilesRecursive(env, rootPath);
  const hashes = new Set<string>();
  for (const file of files) {
    if (!/\.html?$/i.test(file.path)) continue;
    const object = await env.STACHE_BUCKET.get(fsFileKey(file.fullPath));
    if (!object) continue;
    const html = await object.text();
    for (const body of inlineScriptBodies(html)) hashes.add(`sha256-${await sha256Base64(body)}`);
  }
  return [...hashes];
}

export interface ShareInput {
  slug?: unknown;
  title?: unknown;
  description?: unknown;
  entry?: unknown;
  entryMode?: unknown;
  kind?: unknown;
  tags?: unknown;
  access?: unknown;
  public?: unknown;
  state?: unknown;
  csp?: unknown;
  exact?: unknown;
}

const SHARE_KINDS = ["auto", "app", "markdown", "static", "file", "collection"] as const;

function parseShareKind(value: unknown): StashKind | "auto" {
  if (value === undefined) return "auto";
  if (typeof value !== "string" || !SHARE_KINDS.includes(value as (typeof SHARE_KINDS)[number])) {
    throw new FsError(400, "bad_request", `kind must be one of ${SHARE_KINDS.join(", ")}.`);
  }
  return value as StashKind | "auto";
}

function parseTags(value: unknown): string[] | undefined {
  if (value === undefined) return undefined;
  if (!Array.isArray(value) || !value.every((item) => typeof item === "string")) {
    throw new FsError(400, "bad_request", "tags must be an array of strings.");
  }
  return value.map((tag) => tag.trim()).filter(Boolean).slice(0, 12);
}

function parseEntryField(value: unknown): string | undefined {
  if (value === undefined) return undefined;
  if (value === null || value === "") return "";
  const path = normalizeFsPath(value);
  if (path === null) throw new FsError(400, "bad_request", "entry must be a relative file path or empty.");
  return path;
}

async function uniqueShareSlug(env: Env, path: string, exact: boolean): Promise<string> {
  const base = slugifyName(fsBaseName(path) || "files");
  if (exact && STASH_NAME_RE.test(base) && !(await loadShare(env, base))) return base;
  for (let attempt = 0; attempt < 25; attempt += 1) {
    const suffix = randomSuffix();
    const candidate = exact ? base : suffixedName(base, suffix);
    if (STASH_NAME_RE.test(candidate) && !(await loadShare(env, candidate))) return candidate;
  }
  throw new FsError(500, "server_error", "Could not allocate a unique stache slug.");
}

function applyShareInput(
  existing: StashShare | null,
  input: ShareInput,
  actor: string,
): StashShare {
  const now = new Date().toISOString();
  const base: StashShare = existing ?? {
    schemaVersion: 1,
    slug: "",
    path: "",
    title: "",
    description: "",
    kind: "auto",
    entry: "",
    entryMode: "auto",
    tags: [],
    access: { ...MEMBERS_ONLY },
    state: {
      enabled: true,
      maxBytes: DEFAULT_MAX_STATE_BYTES,
      write: actor
        ? { public: false, members: false, emails: [actor], roles: [] }
        : null,
    },
    csp: { mode: "artifact", scriptHashes: [], connect: [], images: [] },
    createdAt: now,
    updatedAt: now,
  };

  if (input.title !== undefined) {
    if (typeof input.title !== "string") throw new FsError(400, "bad_request", "title must be a string.");
    base.title = input.title.trim().slice(0, 300);
  }
  if (input.description !== undefined) {
    if (typeof input.description !== "string") {
      throw new FsError(400, "bad_request", "description must be a string.");
    }
    base.description = input.description.trim().slice(0, 1000);
  }
  if (input.kind !== undefined) base.kind = parseShareKind(input.kind);
  if (input.tags !== undefined) base.tags = parseTags(input.tags) ?? [];
  const entry = parseEntryField(input.entry);
  if (entry !== undefined) base.entry = entry;
  if (input.entryMode !== undefined) {
    if (input.entryMode !== "auto" && input.entryMode !== "pinned") {
      throw new FsError(400, "bad_request", "entryMode must be auto or pinned.");
    }
    base.entryMode = input.entryMode;
  } else if (entry !== undefined && existing === null) {
    base.entryMode = "pinned";
  } else if (entry !== undefined && entry !== "" && existing?.entry !== entry) {
    base.entryMode = "pinned";
  }
  if (input.access !== undefined) {
    try {
      const compiled = compileAccessInput(input.access);
      if (compiled) base.access = compiled;
    } catch (error) {
      if (error instanceof StashError) throw new FsError(400, "bad_request", error.message);
      throw error;
    }
  }
  if (input.public !== undefined) {
    if (typeof input.public !== "boolean") throw new FsError(400, "bad_request", "public must be true or false.");
    base.access = { ...base.access, public: input.public };
  }
  if (input.state !== undefined) {
    try {
      base.state = compileState(input.state as Parameters<typeof compileState>[0]);
    } catch (error) {
      if (error instanceof StashError) throw new FsError(400, "bad_request", error.message);
      throw error;
    }
  }
  if (input.csp !== undefined) {
    try {
      const next = compileCspInput(input.csp, {
        mode: base.csp.mode,
        connect: base.csp.connect,
        images: base.csp.images,
      });
      base.csp = { ...base.csp, ...next };
    } catch (error) {
      if (error instanceof StashError) throw new FsError(400, "bad_request", error.message);
      throw error;
    }
  }
  return base;
}

export async function shareDirectory(
  env: Env,
  inputPath: unknown,
  input: ShareInput,
  actor: string,
): Promise<{ share: StashShare; created: boolean }> {
  const path = normalizeFsPath(inputPath, { allowRoot: true });
  if (path === null) throw new FsError(400, "bad_request", "That directory path is not valid.");
  if (!(await fsDirExists(env, path))) {
    throw new FsError(404, "not_found", `No directory at /${path}.`);
  }

  const existing = await findShareAtPath(env, path);
  if (existing) {
    if (input.slug !== undefined) {
      if (typeof input.slug !== "string" || !STASH_NAME_RE.test(input.slug)) {
        throw new FsError(400, "bad_request", "slug is not valid.");
      }
      if (input.slug !== existing.slug) {
        throw new FsError(409, "conflict", `Directory is already shared as “${existing.slug}”.`);
      }
    }
    const next = applyShareInput(existing, input, actor);
    if (!next.csp.scriptHashes.length) {
      next.csp.scriptHashes = await collectScriptHashes(env, path);
    }
    next.updatedAt = new Date().toISOString();
    if (!next.title) next.title = fsBaseName(path) || "Files";
    await writeShare(env, next);
    return { share: next, created: false };
  }

  const shares = await listShares(env);
  for (const share of shares) {
    if (fsPathsOverlap(path, share.path)) {
      throw new FsError(
        409,
        "nested_share",
        `Cannot share /${path}: it overlaps existing stache “${share.slug}” at /${share.path}. Staches cannot be nested.`,
      );
    }
  }

  let slug: string;
  if (input.slug !== undefined) {
    if (typeof input.slug !== "string" || !STASH_NAME_RE.test(input.slug)) {
      throw new FsError(400, "bad_request", "slug must be a lowercase URL-safe slug.");
    }
    if (await loadShare(env, input.slug)) {
      throw new FsError(409, "conflict", `Slug “${input.slug}” is already in use.`);
    }
    slug = input.slug;
  } else {
    slug = await uniqueShareSlug(env, path, input.exact === true);
  }

  const now = new Date().toISOString();
  const share = applyShareInput(null, input, actor);
  share.slug = slug;
  share.path = path;
  share.createdAt = now;
  share.updatedAt = now;
  if (!share.title) share.title = fsBaseName(path) || "Files";
  share.csp.scriptHashes = await collectScriptHashes(env, path);
  await writeShare(env, share);
  return { share, created: true };
}

export async function updateShare(
  env: Env,
  pathOrSlug: string,
  input: ShareInput,
  actor: string,
): Promise<StashShare> {
  const share = await resolveShare(env, pathOrSlug);
  if (!share) throw new FsError(404, "not_found", `No shared stache at “${pathOrSlug}”.`);
  if (input.slug !== undefined && input.slug !== share.slug) {
    throw new FsError(409, "conflict", "Changing a stache slug is not supported.");
  }
  const next = applyShareInput(share, input, actor);
  next.updatedAt = new Date().toISOString();
  await writeShare(env, next);
  return next;
}

export async function unshareDirectory(env: Env, pathOrSlug: string): Promise<StashShare> {
  const share = await resolveShare(env, pathOrSlug);
  if (!share) throw new FsError(404, "not_found", `No shared stache at “${pathOrSlug}”.`);
  await env.STACHE_BUCKET.delete(shareKey(share.slug));
  return share;
}

export interface FsFileEntry {
  path: string;
  fullPath: string;
  size: number;
  sha256: string;
  contentType: string;
  updatedAt?: string;
}

/** All files beneath a directory (relative paths). */
export async function listFsFilesRecursive(env: Env, rootPath: string): Promise<FsFileEntry[]> {
  const prefix = rootPath ? `${FS_FILES_PREFIX}/${rootPath}/` : `${FS_FILES_PREFIX}/`;
  const result = await listObjects(env, prefix);
  const entries: FsFileEntry[] = [];
  for (const object of result.objects) {
    const relative = object.key.slice(prefix.length);
    if (!relative) continue;
    let sha = object.customMetadata?.sha256 ?? "";
    if (!sha) {
      try {
        const body = await env.STACHE_BUCKET.get(object.key);
        sha = body ? await sha256Hex(new Uint8Array(await body.arrayBuffer())) : "";
      } catch {
        sha = "";
      }
    }
    entries.push({
      path: relative,
      fullPath: rootPath ? `${rootPath}/${relative}` : relative,
      size: object.size,
      sha256: sha || (object.etag ? object.etag.replace(/"/g, "").padEnd(64, "0").slice(0, 64) : "0".repeat(64)),
      contentType: normalizeFsContentType(object.httpMetadata?.contentType, relative),
      updatedAt: object.uploaded?.toISOString?.(),
    });
  }
  return entries.sort((a, b) => a.path.localeCompare(b.path));
}

export interface ShareManifestFile extends StashFile {
  path: string;
}

export async function filesForShare(env: Env, share: StashShare): Promise<ShareManifestFile[]> {
  const files = await listFsFilesRecursive(env, share.path);
  return files.map((file) => ({
    path: file.path,
    size: file.size,
    sha256: file.sha256,
    contentType: file.contentType,
  }));
}

export function manifestFieldsForShare(
  share: StashShare,
  files: StashFile[],
): {
  entry: string;
  kind: StashKind;
} {
  const entryMode = share.entryMode ?? "auto";
  const entry = deriveEntry(files, share.entry, entryMode);
  const baseKind =
    share.kind !== "auto" && share.kind !== "collection" && share.kind !== "file"
      ? share.kind
      : "file";
  const kind = deriveKind(files, entry, baseKind);
  return { entry, kind };
}
