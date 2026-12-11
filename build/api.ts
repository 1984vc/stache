import { chmod, mkdir, readFile, rm, writeFile } from "node:fs/promises";
import { homedir } from "node:os";
import path from "node:path";
import type { CompiledAccess, IndexEntry, Space } from "../shared/types";

export const DEFAULT_BASE_URL = "http://localhost:8787";

export function baseUrl(flag?: string): string {
  return (flag ?? process.env.STACHE_URL ?? DEFAULT_BASE_URL).replace(/\/+$/, "");
}

export function tokenFile(): string {
  const dir = process.env.STACHE_CONFIG_DIR ?? path.join(homedir(), ".config", "stache");
  return process.env.STACHE_TOKEN_FILE ?? path.join(dir, "token");
}

export async function readStoredToken(): Promise<string | null> {
  if (process.env.STACHE_TOKEN) return process.env.STACHE_TOKEN.trim() || null;
  try {
    const value = (await readFile(tokenFile(), "utf8")).trim();
    return value || null;
  } catch {
    return null;
  }
}

export async function writeStoredToken(token: string): Promise<string> {
  const file = tokenFile();
  await mkdir(path.dirname(file), { recursive: true });
  await writeFile(file, token + "\n", { mode: 0o600 });
  try {
    await chmod(file, 0o600);
  } catch {
    /* best effort on filesystems without modes */
  }
  return file;
}

export async function clearStoredToken(): Promise<boolean> {
  try {
    await rm(tokenFile());
    return true;
  } catch {
    return false;
  }
}

interface RequestOptions {
  token?: string | null;
  body?: unknown;
  raw?: Uint8Array;
  contentType?: string;
  method?: string;
}

export class ApiError extends Error {
  constructor(
    message: string,
    readonly status: number,
  ) {
    super(message);
    this.name = "ApiError";
  }
}

async function parseError(response: Response): Promise<string> {
  const text = await response.text();
  try {
    const body = JSON.parse(text) as { message?: string; error?: string };
    return body.message || body.error || `${response.status} ${response.statusText}`;
  } catch {
    return text.trim() || `${response.status} ${response.statusText}`;
  }
}

async function send(url: string, options: RequestOptions = {}): Promise<Response> {
  const headers: Record<string, string> = { accept: "application/json" };
  if (options.token) headers.authorization = `Bearer ${options.token}`;
  if (options.contentType) headers["content-type"] = options.contentType;

  let body: RequestInit["body"] | undefined;
  if (options.raw) body = options.raw as unknown as RequestInit["body"];
  else if (options.body !== undefined) {
    body = JSON.stringify(options.body);
    headers["content-type"] = "application/json";
  }

  return fetch(url, { method: options.method ?? (body ? "POST" : "GET"), headers, body });
}

async function jsonRequest<T>(url: string, options: RequestOptions = {}): Promise<T> {
  const response = await send(url, options);
  if (!response.ok) throw new ApiError(await parseError(response), response.status);
  return (await response.json()) as T;
}

export interface DeviceStart {
  device_code: string;
  user_code: string;
  verification_uri: string;
  verification_uri_complete: string;
  expires_in: number;
  interval: number;
}

export interface DeviceToken {
  access_token: string;
  token_type: string;
  name: string;
  expires_at: string;
}

type PollResult = DeviceToken | { status: "pending"; interval?: number };

/**
 * Device-authorization flow: the CLI shows a URL and a short code, the human
 * approves it in the browser, the CLI polls until the token appears.
 */
export async function deviceLogin(options: {
  base: string;
  ttlSeconds: number;
  name: string;
  onPrompt: (prompt: { url: string; code: string; expiresIn: number }) => void;
}): Promise<DeviceToken> {
  const started = await jsonRequest<DeviceStart>(`${options.base}/api/auth/device`, {
    body: { name: options.name, ttl_seconds: options.ttlSeconds },
  });

  options.onPrompt({
    url: started.verification_uri_complete,
    code: started.user_code,
    expiresIn: started.expires_in,
  });

  const deadline = Date.now() + started.expires_in * 1000;
  const interval = Math.max(1, started.interval || 2) * 1000;

  while (Date.now() < deadline) {
    await new Promise((resolve) => setTimeout(resolve, interval));
    const result = await jsonRequest<PollResult>(`${options.base}/api/auth/device/token`, {
      body: { device_code: started.device_code },
    });
    if ("access_token" in result) return result;
  }

  throw new Error("the code expired before it was approved; run login again");
}

export interface CreateStashInput {
  /** Seed for the slug; a four-character suffix is added unless `exact`. */
  name?: string;
  seed?: string;
  /** Keep the name verbatim when it is valid and free. */
  exact?: boolean;
  title?: string;
  description?: string;
  /** Virtual folder, e.g. `team/robots`; empty means the root. */
  folder?: string;
  /** Space id; `me` (the default) is the caller's personal space. */
  space?: string;
  public?: boolean;
  access?: CompiledAccess;
}

export interface CreateStashResult {
  name: string;
  space: string;
  title: string;
  folder?: string;
  url: string;
  visibility: string;
}

export function createStash(base: string, token: string, input: CreateStashInput): Promise<CreateStashResult> {
  return jsonRequest(`${base}/api/stashes`, { token, body: input });
}

export interface UploadResult {
  name: string;
  url: string;
  buildId: string;
  kind: string;
  entry: string;
  files: { path: string; size: number; contentType: string }[];
}

export function uploadFile(
  base: string,
  token: string,
  name: string,
  filePath: string,
  bytes: Uint8Array,
  contentType: string,
): Promise<UploadResult> {
  const encoded = filePath.split("/").map(encodeURIComponent).join("/");
  return jsonRequest(`${base}/api/stashes/${encodeURIComponent(name)}/files/${encoded}`, {
    token,
    method: "PUT",
    raw: bytes,
    contentType,
  });
}

export function deleteFile(base: string, token: string, name: string, filePath: string): Promise<unknown> {
  const encoded = filePath.split("/").map(encodeURIComponent).join("/");
  return jsonRequest(`${base}/api/stashes/${encodeURIComponent(name)}/files/${encoded}`, {
    token,
    method: "DELETE",
  });
}

export function deleteStash(base: string, token: string, name: string): Promise<unknown> {
  return jsonRequest(`${base}/api/stashes/${encodeURIComponent(name)}`, { token, method: "DELETE" });
}

export interface ListResult {
  stashes: IndexEntry[];
  spaces: {
    id: string;
    name: string;
    kind: "personal" | "team";
    allowPublic: boolean;
    search: Space["search"];
    count: number;
    url: string;
  }[];
  space: string | null;
  folders: { path: string; count: number }[];
  folder: string | null;
  signedIn: boolean;
  admin: boolean;
  viewer: { email: string; name: string | null; admin: boolean } | null;
}

export function listStashes(
  base: string,
  token: string | null,
  folder?: string,
  space?: string,
): Promise<ListResult> {
  const params = new URLSearchParams();
  if (space) params.set("space", space);
  if (folder !== undefined) params.set("folder", folder);
  const query = params.toString() ? `?${params.toString()}` : "";
  return jsonRequest(`${base}/api/stashes${query}`, { token });
}

export interface SpaceListItem extends Space {
  accessSummary: string;
  count: number;
  url: string;
  deletable: boolean;
}

export async function listSpaces(base: string, token: string): Promise<SpaceListItem[]> {
  const result = await jsonRequest<{ spaces: SpaceListItem[] }>(`${base}/api/spaces`, { token });
  return result.spaces;
}

export function createSpace(
  base: string,
  token: string,
  body: { id?: string; name: string; emails?: string[]; allowPublic?: boolean },
): Promise<SpaceListItem> {
  return jsonRequest(`${base}/api/spaces`, { token, body });
}

export function patchSpace(
  base: string,
  token: string,
  id: string,
  body: Record<string, unknown>,
): Promise<SpaceListItem> {
  return jsonRequest(`${base}/api/spaces/${encodeURIComponent(id)}`, {
    token,
    method: "PATCH",
    body,
  });
}

export function deleteSpace(base: string, token: string, id: string): Promise<unknown> {
  return jsonRequest(`${base}/api/spaces/${encodeURIComponent(id)}?force=1`, {
    token,
    method: "DELETE",
  });
}

export interface SearchHit {
  space: string;
  spaceName: string;
  stash: string;
  title: string;
  folder: string;
  path: string;
  url: string;
  score: number;
  snippet: string;
}

export interface SearchResult {
  query: string;
  hits: SearchHit[];
  count: number;
  spaces: { id: string; name: string }[];
  errors: { instanceId: string; message: string }[];
}

export function searchStashes(
  base: string,
  token: string,
  query: string,
  space?: string,
): Promise<SearchResult> {
  const params = new URLSearchParams({ q: query });
  if (space) params.set("space", space);
  return jsonRequest(`${base}/api/search?${params.toString()}`, { token });
}

export interface StashMeta {
  name: string;
  space: string;
  spaceName?: string;
  title: string;
  description: string;
  kind: string;
  folder?: string;
  entry: string;
  entryMode: "auto" | "pinned";
  files: { path: string; size: number; contentType: string }[];
}

export function getStash(base: string, token: string | null, name: string): Promise<StashMeta> {
  return jsonRequest(`${base}/api/stashes/${encodeURIComponent(name)}`, { token });
}

export function patchStash(
  base: string,
  token: string,
  name: string,
  body: Record<string, unknown>,
): Promise<StashMeta> {
  return jsonRequest(`${base}/api/stashes/${encodeURIComponent(name)}`, {
    token,
    method: "PATCH",
    body,
  });
}

export interface MoveFolderResult {
  space: string;
  from: string;
  to: string;
  moved: number;
  stashes: { name: string; folder: string }[];
}

export function moveFolder(
  base: string,
  token: string,
  space: string,
  from: string,
  to: string,
): Promise<MoveFolderResult> {
  return jsonRequest(`${base}/api/folders/move`, {
    token,
    method: "POST",
    body: { space, from, to },
  });
}
