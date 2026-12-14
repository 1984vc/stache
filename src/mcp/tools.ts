import type { Env } from "../env";
import type { Identity, Space, StashManifest } from "../../shared/types";
import { hasScope, type AuthContext } from "../auth/identity";
import { isAdmin } from "../admin";
import { canRead, canSeeSpace, canWrite, canWriteState, describeAccess } from "../../shared/permissions";
import { loadIndex, loadManifest } from "../manifests";
import { loadSpace, resolveSpace, visibleSpaces } from "../spaces";
import { normalizeFolderPath, summarizeFolders } from "../../shared/folders";
import { manifestBase } from "../../shared/manifest";
import { isMarkdownPath, sanitizeUploadPath } from "../../shared/upload";
import { stateStub } from "../clients";
import { runSearch } from "../api/search";
import {
  MAX_COMMENTS_PER_STACHE,
  fileExistsForComment,
  normalizeCommentInput,
} from "../../shared/comments";
import { isVersionId } from "../../shared/versions";
import { listVersions, restoreVersion } from "../versions";
import {
  applyFileChanges,
  applyMetadataPatch,
  createAndPublishStash,
  deleteStashObjects,
  type PublishFileInput,
} from "../publish";
import { writeStashManifest } from "../markdown-publish";
import { StashError } from "../../shared/config";
import { renderAgentGuide } from "../agent-guide";

const MAX_MCP_FILES = 50;
const MAX_MCP_TOTAL_BYTES = 10 * 1024 * 1024;
const MAX_READ_TEXT_BYTES = 256 * 1024;

export interface McpToolAnnotations {
  readOnlyHint?: boolean;
  destructiveHint?: boolean;
  idempotentHint?: boolean;
  openWorldHint?: boolean;
}

export interface McpToolDefinition {
  name: string;
  description: string;
  inputSchema: Record<string, unknown>;
  annotations?: McpToolAnnotations;
}

export interface McpToolResult {
  content: { type: "text"; text: string }[];
  isError?: boolean;
}

export interface McpResourceDefinition {
  uri: string;
  name: string;
  description: string;
  mimeType: string;
}

export interface McpResourceTemplate {
  uriTemplate: string;
  name: string;
  description: string;
  mimeType?: string;
}

const FILE_INPUT_SCHEMA = {
  type: "object",
  properties: {
    path: {
      type: "string",
      description: "Relative path inside the stache, e.g. 'notes.md', 'index.html', or 'assets/chart.svg'.",
    },
    content: {
      type: "string",
      description: "File contents as UTF-8 text (default) or base64 when encoding is 'base64'.",
    },
    encoding: {
      type: "string",
      enum: ["utf8", "base64"],
      description: "Content encoding; defaults to 'utf8'. Use 'base64' for binary files like PNG or PDF.",
    },
    contentType: {
      type: "string",
      description: "Optional MIME type; inferred from the file extension when omitted.",
    },
  },
  required: ["path", "content"],
};

const PROVENANCE_SCHEMA = {
  type: "object",
  description: "Optional publishing provenance recorded on the stache manifest.",
  properties: {
    agent: { type: "string", description: "Agent or workflow name (max 120 chars)." },
    sourceUrl: { type: "string", description: "Optional http(s) URL to the source thread, PR or job." },
  },
};

export const MCP_TOOLS: McpToolDefinition[] = [
  {
    name: "list_spaces",
    description:
      "List spaces you can access (your Personal space and visible Team spaces), with stache counts, search status, and your admin status.",
    inputSchema: { type: "object", properties: {} },
    annotations: { readOnlyHint: true, openWorldHint: false },
  },
  {
    name: "list_staches",
    description:
      "List staches you can read and their virtual folder tree. Check existing folders before publishing a new stache.",
    inputSchema: {
      type: "object",
      properties: {
        space: { type: "string", description: "Optional space id, or 'me' for your Personal space." },
        folder: { type: "string", description: "Optional folder path filter (e.g. 'robots/vla'; '' for root)." },
        limit: { type: "integer", minimum: 1, maximum: 200, description: "Max staches to return (default 50)." },
      },
    },
    annotations: { readOnlyHint: true, openWorldHint: false },
  },
  {
    name: "get_stache",
    description:
      "Get full metadata for a stache: space, folder, title, buildId, landing page, files, access, state flags, provenance, and open review comments.",
    inputSchema: {
      type: "object",
      properties: {
        name: { type: "string", description: "Stache slug (e.g. 'q4-review-a3f9')." },
        includeComments: {
          type: "boolean",
          description: "Include open review comments in the response (default false; open count is always included).",
        },
      },
      required: ["name"],
    },
    annotations: { readOnlyHint: true, openWorldHint: false },
  },
  {
    name: "read_file",
    description:
      "Read a text file from a stache (Markdown, HTML, JSON, SVG, CSV, code). For binary files like PDFs or images, returns metadata and URL.",
    inputSchema: {
      type: "object",
      properties: {
        name: { type: "string", description: "Stache slug." },
        path: {
          type: "string",
          description: "Relative file path. Omit to read the single markdown/text source file when unambiguous.",
        },
      },
      required: ["name"],
    },
    annotations: { readOnlyHint: true, openWorldHint: false },
  },
  {
    name: "search_staches",
    description: "Admin-only AI Search across staches you can read. Returns ranked passages with URLs and snippets.",
    inputSchema: {
      type: "object",
      properties: {
        query: { type: "string", description: "Natural-language or keyword query (max 500 chars)." },
        space: { type: "string", description: "Optional space id or 'me'." },
        stash: { type: "string", description: "Optional stache slug to search within." },
        folder: { type: "string", description: "Optional folder prefix filter." },
        limit: { type: "integer", minimum: 1, maximum: 50, description: "Max hits (default 10)." },
      },
      required: ["query"],
    },
    annotations: { readOnlyHint: true, openWorldHint: false },
  },
  {
    name: "publish_stache",
    description:
      "One-shot create and publish a new stache with one or more files (admin-only). Markdown files (.md) are automatically rendered to styled HTML next to their source. Returns the permanent /s/<slug>/ URL.",
    inputSchema: {
      type: "object",
      properties: {
        title: { type: "string", description: "Human-facing title shown in listings and the toolbar." },
        files: {
          type: "array",
          items: FILE_INPUT_SCHEMA,
          minItems: 1,
          maxItems: MAX_MCP_FILES,
          description: "One or more files to publish.",
        },
        space: { type: "string", description: "Target space id, or 'me' for your Personal space (default 'me')." },
        name: { type: "string", description: "Optional slug seed (gets a 4-char suffix unless exact: true)." },
        exact: { type: "boolean", description: "Keep `name` verbatim if valid and free (default false)." },
        description: { type: "string", description: "Short summary (max 1000 chars)." },
        folder: { type: "string", description: "Virtual folder path inside the space (up to 4 levels)." },
        tags: { type: "array", items: { type: "string" }, description: "Up to 12 short tags." },
        public: { type: "boolean", description: "Set true for anonymous link access (requires space allowPublic)." },
        access: {
          type: "object",
          description: "Optional fine-grained access rule: { public?, members?, emails?, roles? }.",
        },
        csp: {
          type: "object",
          description: "Optional CSP config: { mode?: 'artifact'|'strict'|'relaxed'|'off', connect?, images? }.",
        },
        entry: { type: "string", description: "Optional pinned landing file path ('' pins folder view)." },
        entryMode: { type: "string", enum: ["auto", "pinned"] },
        state: {
          type: "object",
          description: "Optional state config: { enabled?: boolean, write?: boolean | accessRule }.",
        },
        provenance: PROVENANCE_SCHEMA,
      },
      required: ["files"],
    },
    annotations: { readOnlyHint: false, destructiveHint: false, idempotentHint: false, openWorldHint: false },
  },
  {
    name: "update_stache",
    description:
      "Update an existing stache's metadata and/or upload or delete files (admin-only). Overwritten/deleted files are snapshotted into version history. Pass ifMatch with the buildId you read to prevent clobbering concurrent edits.",
    inputSchema: {
      type: "object",
      properties: {
        name: { type: "string", description: "Stache slug." },
        ifMatch: { type: "string", description: "Optional buildId for compare-and-swap conflict detection." },
        title: { type: "string" },
        description: { type: "string" },
        folder: { type: "string", description: "Move within the same space ('' moves to root)." },
        tags: { type: "array", items: { type: "string" } },
        public: { type: "boolean" },
        access: { type: "object" },
        state: { type: "object" },
        entry: { type: "string" },
        entryMode: { type: "string", enum: ["auto", "pinned"] },
        csp: { type: "object" },
        provenance: PROVENANCE_SCHEMA,
        files: {
          type: "array",
          items: FILE_INPUT_SCHEMA,
          maxItems: MAX_MCP_FILES,
          description: "Files to add or overwrite.",
        },
        deleteFiles: {
          type: "array",
          items: { type: "string" },
          description: "Relative file paths to remove.",
        },
      },
      required: ["name"],
    },
    annotations: { readOnlyHint: false, destructiveHint: false, openWorldHint: false },
  },
  {
    name: "delete_stache",
    description: "Permanently delete a stache and all its files (admin-only).",
    inputSchema: {
      type: "object",
      properties: {
        name: { type: "string", description: "Stache slug." },
      },
      required: ["name"],
    },
    annotations: { readOnlyHint: false, destructiveHint: true, openWorldHint: false },
  },
  {
    name: "get_state",
    description: "Read a stache's JSON state document ({ value, version, updatedAt, updatedBy }).",
    inputSchema: {
      type: "object",
      properties: {
        name: { type: "string", description: "Stache slug." },
      },
      required: ["name"],
    },
    annotations: { readOnlyHint: true, openWorldHint: false },
  },
  {
    name: "patch_state",
    description:
      "Write a stache's JSON state: apply an RFC 7396 merge `patch`, replace with `value`, or `reset: true`. Optional `ifMatch` version integer for compare-and-swap.",
    inputSchema: {
      type: "object",
      properties: {
        name: { type: "string", description: "Stache slug." },
        patch: { type: "object", description: "RFC 7396 JSON merge patch object." },
        value: { description: "Full replacement JSON value (mutually exclusive with patch/reset)." },
        reset: { type: "boolean", description: "Set true to reset state to null." },
        ifMatch: { type: "integer", description: "Optional expected state version for compare-and-swap." },
      },
      required: ["name"],
    },
    annotations: { readOnlyHint: false, destructiveHint: false, openWorldHint: false },
  },
  {
    name: "list_comments",
    description: "List review comments on a stache (open notes by default, or all with includeResolved: true).",
    inputSchema: {
      type: "object",
      properties: {
        name: { type: "string", description: "Stache slug." },
        includeResolved: { type: "boolean", description: "Include resolved comments (default false)." },
      },
      required: ["name"],
    },
    annotations: { readOnlyHint: true, openWorldHint: false },
  },
  {
    name: "add_comment",
    description: "Add a review comment on a stache (optionally pointing at a file and heading/quote anchor).",
    inputSchema: {
      type: "object",
      properties: {
        name: { type: "string", description: "Stache slug." },
        body: { type: "string", description: "Comment text (max 4000 chars)." },
        file: { type: "string", description: "Optional relative file path in the stache." },
        anchor: { type: "string", description: "Optional heading or quoted text." },
      },
      required: ["name", "body"],
    },
    annotations: { readOnlyHint: false, destructiveHint: false, openWorldHint: false },
  },
  {
    name: "resolve_comment",
    description: "Resolve or reopen a review comment on a stache.",
    inputSchema: {
      type: "object",
      properties: {
        name: { type: "string", description: "Stache slug." },
        id: { type: "string", description: "Comment id." },
        resolved: { type: "boolean", description: "true to resolve, false to reopen." },
      },
      required: ["name", "id", "resolved"],
    },
    annotations: { readOnlyHint: false, destructiveHint: false, idempotentHint: true, openWorldHint: false },
  },
  {
    name: "list_versions",
    description: "List saved version snapshots for a stache (up to 10, newest first).",
    inputSchema: {
      type: "object",
      properties: {
        name: { type: "string", description: "Stache slug." },
      },
      required: ["name"],
    },
    annotations: { readOnlyHint: true, openWorldHint: false },
  },
  {
    name: "restore_version",
    description: "Restore a saved version snapshot (admin-only; snapshots the current files first so it is undoable).",
    inputSchema: {
      type: "object",
      properties: {
        name: { type: "string", description: "Stache slug." },
        versionId: { type: "string", description: "Version id from list_versions." },
      },
      required: ["name", "versionId"],
    },
    annotations: { readOnlyHint: false, destructiveHint: false, openWorldHint: false },
  },
];

export const MCP_RESOURCES: McpResourceDefinition[] = [
  {
    uri: "stache://guide",
    name: "stache Agent Guide",
    description: "Conventions, spaces, folders, publishing and state guide for this stache server.",
    mimeType: "text/markdown",
  },
];

export const MCP_RESOURCE_TEMPLATES: McpResourceTemplate[] = [
  {
    uriTemplate: "stache://{name}/{path}",
    name: "Stache file",
    description: "Read a text file stored inside a stache you have permission to view.",
  },
];

function ok(data: unknown): McpToolResult {
  return { content: [{ type: "text", text: JSON.stringify(data, null, 2) }] };
}

function err(code: string, message: string, extra?: Record<string, unknown>): McpToolResult {
  return {
    isError: true,
    content: [{ type: "text", text: JSON.stringify({ error: code, message, ...extra }, null, 2) }],
  };
}

function asString(value: unknown): string | undefined {
  return typeof value === "string" ? value : undefined;
}

function isTextContentType(contentType: string, path: string): boolean {
  const lower = contentType.toLowerCase();
  if (lower.startsWith("text/")) return true;
  if (
    lower.includes("application/json") ||
    lower.includes("application/javascript") ||
    lower.includes("application/xml") ||
    lower.includes("image/svg+xml") ||
    lower.includes("application/x-yaml") ||
    lower.includes("application/yaml")
  ) {
    return true;
  }
  return /\.(md|markdown|txt|html?|css|js|mjs|cjs|ts|tsx|jsx|json|svg|xml|csv|ya?ml|toml|sql|sh|py|rb|go|rs)$/i.test(
    path,
  );
}

function decodeBase64(value: string): Uint8Array | null {
  try {
    const clean = value.replace(/\s+/g, "");
    const binary = atob(clean);
    const bytes = new Uint8Array(binary.length);
    for (let i = 0; i < binary.length; i += 1) bytes[i] = binary.charCodeAt(i);
    return bytes;
  } catch {
    return null;
  }
}

function parseFileInputs(raw: unknown): { ok: true; files: PublishFileInput[] } | { ok: false; message: string } {
  if (!Array.isArray(raw)) return { ok: false, message: "files must be an array." };
  if (raw.length > MAX_MCP_FILES) {
    return { ok: false, message: `At most ${MAX_MCP_FILES} files may be sent per call.` };
  }
  const files: PublishFileInput[] = [];
  let total = 0;
  for (const item of raw) {
    if (!item || typeof item !== "object" || Array.isArray(item)) {
      return { ok: false, message: "Each entry in files must be an object with path and content." };
    }
    const obj = item as Record<string, unknown>;
    const path = asString(obj.path)?.trim() ?? "";
    const content = asString(obj.content);
    const encoding = asString(obj.encoding) ?? "utf8";
    const contentType = asString(obj.contentType) ?? null;
    if (!path) return { ok: false, message: "Each file must include a non-empty path." };
    if (content === undefined) return { ok: false, message: `File “${path}” is missing content.` };
    let bytes: Uint8Array;
    if (encoding === "base64") {
      const decoded = decodeBase64(content);
      if (!decoded) return { ok: false, message: `File “${path}” has invalid base64 content.` };
      bytes = decoded;
    } else if (encoding === "utf8") {
      bytes = new TextEncoder().encode(content);
    } else {
      return { ok: false, message: `Unsupported encoding “${encoding}” on file “${path}”.` };
    }
    total += bytes.byteLength;
    if (total > MAX_MCP_TOTAL_BYTES) {
      return {
        ok: false,
        message: `Total uploaded size exceeds ${MAX_MCP_TOTAL_BYTES} bytes per MCP call.`,
      };
    }
    files.push({ path, bytes, contentType });
  }
  return { ok: true, files };
}

async function loadReadable(
  env: Env,
  name: string,
  identity: Identity,
): Promise<{ manifest: StashManifest; space: Space } | McpToolResult> {
  const manifest = await loadManifest(env, name);
  if (!manifest) return err("not_found", `No stache named “${name}”.`);
  const space = await loadSpace(env, manifest.space);
  if (!space) return err("not_found", `No stache named “${name}”.`);
  if (!canRead(manifest, space, identity, isAdmin(env, identity))) {
    return err("forbidden", "You do not have access to this stache.");
  }
  return { manifest, space };
}

async function loadWritable(
  env: Env,
  name: string,
  auth: AuthContext,
  identity: Identity,
): Promise<{ manifest: StashManifest; space: Space } | McpToolResult> {
  if (!hasScope(auth, "stache:write")) {
    return err("insufficient_scope", "This token only has stache:read access.");
  }
  if (!isAdmin(env, identity)) {
    return err("forbidden", "Only stache admins can publish, update or delete staches.");
  }
  const manifest = await loadManifest(env, name);
  if (!manifest) return err("not_found", `No stache named “${name}”.`);
  const space = await loadSpace(env, manifest.space);
  if (!space) return err("not_found", "This stache's space is missing.");
  if (!canWrite(space, identity, true)) {
    return err("forbidden", "You cannot write in this space.");
  }
  return { manifest, space };
}

function defaultReadPath(manifest: StashManifest): string | null {
  const md = manifest.files.filter((f) => isMarkdownPath(f.path));
  if (md.length === 1) return md[0]!.path;
  if (manifest.entry && manifest.files.some((f) => f.path === manifest.entry)) {
    return manifest.entry;
  }
  if (manifest.files.length === 1) return manifest.files[0]!.path;
  return null;
}

export async function readStashTextFile(
  env: Env,
  origin: string,
  manifest: StashManifest,
  requestedPath?: string,
): Promise<
  | {
      ok: true;
      path: string;
      contentType: string;
      size: number;
      binary: boolean;
      text?: string;
      url: string;
    }
  | { ok: false; code: string; message: string }
> {
  const chosen = requestedPath?.trim()
    ? sanitizeUploadPath(requestedPath.trim().replace(/^\/+/, ""))
    : defaultReadPath(manifest);
  if (!chosen) {
    return {
      ok: false,
      code: "bad_request",
      message: requestedPath
        ? "That file path is not valid."
        : "Multiple files exist; pass `path` explicitly.",
    };
  }
  const meta = manifest.files.find((f) => f.path === chosen);
  if (!meta) return { ok: false, code: "not_found", message: `No file “${chosen}” in this stache.` };

  const encodedPath = chosen.split("/").map(encodeURIComponent).join("/");
  const url = `${origin}/s/${encodeURIComponent(manifest.name)}/${encodedPath}`;
  if (!isTextContentType(meta.contentType, chosen)) {
    return { ok: true, path: chosen, contentType: meta.contentType, size: meta.size, binary: true, url };
  }
  if (meta.size > MAX_READ_TEXT_BYTES) {
    return {
      ok: false,
      code: "too_large",
      message: `File “${chosen}” is ${meta.size} bytes (max ${MAX_READ_TEXT_BYTES} for inline read). Fetch ${url} instead.`,
    };
  }
  const obj = await env.STACHE_BUCKET.get(`${manifestBase(manifest)}/${chosen}`);
  if (!obj) return { ok: false, code: "not_found", message: `File “${chosen}” is missing from storage.` };
  const text = await obj.text();
  return {
    ok: true,
    path: chosen,
    contentType: meta.contentType,
    size: meta.size,
    binary: false,
    text,
    url,
  };
}

export async function callMcpTool(
  env: Env,
  origin: string,
  auth: AuthContext,
  toolName: string,
  rawArgs: Record<string, unknown>,
): Promise<McpToolResult> {
  const identity = auth.identity;
  if (!identity) return err("unauthorized", "Bearer token required.");
  if (!hasScope(auth, "stache:read")) {
    return err("insufficient_scope", "Token does not grant stache:read.");
  }

  const admin = isAdmin(env, identity);

  switch (toolName) {
    case "list_spaces": {
      const spaces = await visibleSpaces(env, identity, admin);
      const index = await loadIndex(env);
      const spaceById = new Map(spaces.map((space) => [space.id, space]));
      const counts = new Map<string, number>();
      for (const item of index) {
        const space = spaceById.get(item.space);
        if (space && canRead(item, space, identity, admin)) {
          counts.set(item.space, (counts.get(item.space) ?? 0) + 1);
        }
      }
      return ok({
        viewer: {
          email: identity.email,
          name: identity.name ?? null,
          admin,
          scope: auth.scope ?? "stache:read stache:write",
        },
        spaces: spaces.map((space) => ({
          id: space.id,
          name: space.name,
          kind: space.kind,
          allowPublic: space.allowPublic,
          search: space.search,
          count: counts.get(space.id) ?? 0,
        })),
      });
    }

    case "list_staches": {
      const spaceParam = asString(rawArgs.space)?.trim() ?? null;
      const folderParam = rawArgs.folder === undefined ? null : asString(rawArgs.folder);
      if (rawArgs.folder !== undefined && folderParam === undefined) {
        return err("bad_request", "folder must be a string.");
      }
      const requestedFolder = folderParam === null ? null : normalizeFolderPath(folderParam);
      if (folderParam !== null && requestedFolder === null) {
        return err("bad_request", "folder must be up to four safe path segments.");
      }

      const rawLimit = typeof rawArgs.limit === "number" ? rawArgs.limit : 50;
      const limit = Math.min(Math.max(Math.floor(rawLimit) || 50, 1), 200);

      let current: Space | null = null;
      if (spaceParam) {
        current = await resolveSpace(env, identity, spaceParam);
        if (!current || !canSeeSpace(current, identity, admin)) {
          return err("not_found", `No space “${spaceParam}”.`);
        }
      }

      const spaces = await visibleSpaces(env, identity, admin);
      const spaceById = new Map(spaces.map((space) => [space.id, space]));
      const index = await loadIndex(env);
      const visible = index
        .filter((stash) => {
          if (current && stash.space !== current.id) return false;
          const space = spaceById.get(stash.space);
          return Boolean(space) && canRead(stash, space as Space, identity, admin);
        })
        .sort((a, b) => Date.parse(b.builtAt) - Date.parse(a.builtAt));

      const filtered = visible.filter(
        (stash) => requestedFolder === null || (stash.folder ?? "") === requestedFolder,
      );
      return ok({
        space: current ? current.id : null,
        folder: requestedFolder,
        total: filtered.length,
        folders: summarizeFolders(visible),
        staches: filtered.slice(0, limit).map((stash) => ({
          name: stash.name,
          space: stash.space,
          spaceName: spaceById.get(stash.space)?.name ?? stash.space,
          title: stash.title,
          description: stash.description,
          kind: stash.kind,
          folder: stash.folder ?? "",
          tags: stash.tags,
          buildId: stash.buildId,
          builtAt: stash.builtAt,
          visibility: stash.access.public ? "public" : "private",
          url: `${origin}/s/${stash.name}/`,
        })),
      });
    }

    case "get_stache": {
      const name = asString(rawArgs.name)?.trim();
      if (!name) return err("bad_request", "name is required.");
      const loaded = await loadReadable(env, name, identity);
      if ("content" in loaded) return loaded;
      const { manifest, space } = loaded;
      let comments: Awaited<ReturnType<ReturnType<typeof stateStub>["listComments"]>> = [];
      try {
        comments = await stateStub(env, name).listComments();
      } catch {
        comments = [];
      }
      const openComments = comments.filter((c) => c.resolvedAt === null);
      return ok({
        name: manifest.name,
        space: manifest.space,
        spaceName: space.name,
        title: manifest.title,
        description: manifest.description,
        kind: manifest.kind,
        folder: manifest.folder ?? "",
        entry: manifest.entry,
        entryMode: manifest.entryMode ?? "auto",
        tags: manifest.tags,
        buildId: manifest.buildId,
        builtAt: manifest.builtAt,
        url: `${origin}/s/${manifest.name}/`,
        files: manifest.files.map((file) => ({
          path: file.path,
          size: file.size,
          contentType: file.contentType,
        })),
        access: {
          visibility: manifest.access.public ? "public" : "private",
          summary: describeAccess(manifest.access),
        },
        state: {
          enabled: manifest.state.enabled,
          maxBytes: manifest.state.maxBytes,
          writable: canWriteState(manifest.state, space, identity),
        },
        canWrite: canWrite(space, identity, admin),
        ...(manifest.provenance ? { provenance: manifest.provenance } : {}),
        openComments: openComments.length,
        ...(rawArgs.includeComments === true ? { comments: openComments } : {}),
      });
    }

    case "read_file": {
      const name = asString(rawArgs.name)?.trim();
      if (!name) return err("bad_request", "name is required.");
      const loaded = await loadReadable(env, name, identity);
      if ("content" in loaded) return loaded;
      const read = await readStashTextFile(env, origin, loaded.manifest, asString(rawArgs.path));
      if (!read.ok) return err(read.code, read.message);
      return ok({
        name: loaded.manifest.name,
        buildId: loaded.manifest.buildId,
        path: read.path,
        contentType: read.contentType,
        size: read.size,
        binary: read.binary,
        url: read.url,
        ...(read.text !== undefined ? { content: read.text } : {}),
      });
    }

    case "search_staches": {
      const query = asString(rawArgs.query)?.trim() ?? "";
      if (!query) return err("bad_request", "query is required.");
      if (query.length > 500) return err("bad_request", "query must be at most 500 characters.");
      const rawLimit = typeof rawArgs.limit === "number" ? rawArgs.limit : 10;
      const limit = Math.min(Math.max(Math.floor(rawLimit) || 10, 1), 50);
      const folderRaw = asString(rawArgs.folder);
      const folder = folderRaw ? normalizeFolderPath(folderRaw) : null;
      if (folderRaw && folder === null) return err("bad_request", "folder path is not valid.");

      const outcome = await runSearch(env, identity, {
        q: query,
        space: asString(rawArgs.space)?.trim() || null,
        stash: asString(rawArgs.stash)?.trim() || null,
        folder,
        limit,
      });
      if (!outcome.ok) return err(outcome.error, outcome.message);
      return ok({
        ...outcome.data,
        hits: outcome.data.hits.map((hit) => ({ ...hit, url: `${origin}${hit.url}` })),
      });
    }

    case "publish_stache": {
      if (!hasScope(auth, "stache:write")) {
        return err("insufficient_scope", "This token only has stache:read access.");
      }
      if (!admin) return err("forbidden", "Only stache admins can publish staches.");

      const parsedFiles = parseFileInputs(rawArgs.files);
      if (!parsedFiles.ok) return err("bad_request", parsedFiles.message);
      if (parsedFiles.files.length === 0) {
        return err("bad_request", "At least one file is required to publish a stache.");
      }

      const created = await createAndPublishStash(env, identity, rawArgs, parsedFiles.files);
      if (!created.ok) return err(created.error, created.message);
      const { manifest } = created;
      return ok({
        name: manifest.name,
        space: manifest.space,
        title: manifest.title,
        description: manifest.description,
        folder: manifest.folder ?? "",
        kind: manifest.kind,
        entry: manifest.entry,
        entryMode: manifest.entryMode ?? "auto",
        buildId: manifest.buildId,
        visibility: manifest.access.public ? "public" : "private",
        url: `${origin}/s/${manifest.name}/`,
        files: manifest.files.map((f) => ({ path: f.path, size: f.size, contentType: f.contentType })),
        ...(manifest.provenance ? { provenance: manifest.provenance } : {}),
      });
    }

    case "update_stache": {
      const name = asString(rawArgs.name)?.trim();
      if (!name) return err("bad_request", "name is required.");
      const loaded = await loadWritable(env, name, auth, identity);
      if ("content" in loaded) return loaded;

      let uploads: PublishFileInput[] = [];
      if (rawArgs.files !== undefined) {
        const parsedFiles = parseFileInputs(rawArgs.files);
        if (!parsedFiles.ok) return err("bad_request", parsedFiles.message);
        uploads = parsedFiles.files;
      }

      let deletePaths: string[] = [];
      if (rawArgs.deleteFiles !== undefined) {
        if (!Array.isArray(rawArgs.deleteFiles) || !rawArgs.deleteFiles.every((p) => typeof p === "string")) {
          return err("bad_request", "deleteFiles must be an array of file paths.");
        }
        deletePaths = rawArgs.deleteFiles;
      }

      const metadataKeys = [
        "title",
        "description",
        "folder",
        "tags",
        "public",
        "access",
        "state",
        "entry",
        "entryMode",
        "csp",
        "provenance",
      ] as const;
      const metadataPatch: Record<string, unknown> = {};
      for (const key of metadataKeys) {
        if (rawArgs[key] !== undefined) metadataPatch[key] = rawArgs[key];
      }
      const hasMeta = Object.keys(metadataPatch).length > 0;

      if (uploads.length === 0 && deletePaths.length === 0) {
        if (!hasMeta) return err("bad_request", "Provide files, deleteFiles, or metadata fields to update.");
        const ifMatch = asString(rawArgs.ifMatch);
        if (ifMatch && ifMatch.replace(/^W\//i, "").replace(/^"|"$/g, "") !== loaded.manifest.buildId) {
          return err("conflict", "This stache changed since you read it.", {
            buildId: loaded.manifest.buildId,
            updatedAt: loaded.manifest.builtAt,
          });
        }
        try {
          applyMetadataPatch(loaded.manifest, metadataPatch);
          await writeStashManifest(env, loaded.manifest);
        } catch (error) {
          if (error instanceof StashError) return err("bad_request", error.message);
          throw error;
        }
        const updated = loaded.manifest;
        return ok({
          name: updated.name,
          space: updated.space,
          title: updated.title,
          description: updated.description,
          folder: updated.folder ?? "",
          entry: updated.entry,
          entryMode: updated.entryMode ?? "auto",
          buildId: updated.buildId,
          visibility: updated.access.public ? "public" : "private",
          url: `${origin}/s/${updated.name}/`,
          ...(updated.provenance ? { provenance: updated.provenance } : {}),
        });
      }

      const applied = await applyFileChanges(env, loaded.manifest, identity.email, {
        uploads,
        deletePaths,
        ifMatch: asString(rawArgs.ifMatch) ?? null,
        metadataPatch: hasMeta ? metadataPatch : undefined,
      });
      if (!applied.ok) {
        return err(applied.error, applied.message, {
          ...(applied.buildId ? { buildId: applied.buildId } : {}),
          ...(applied.updatedAt ? { updatedAt: applied.updatedAt } : {}),
        });
      }
      const updated = applied.manifest;
      return ok({
        name: updated.name,
        space: updated.space,
        title: updated.title,
        description: updated.description,
        folder: updated.folder ?? "",
        kind: updated.kind,
        entry: updated.entry,
        entryMode: updated.entryMode ?? "auto",
        buildId: updated.buildId,
        versionId: applied.versionId,
        removed: applied.removed,
        visibility: updated.access.public ? "public" : "private",
        url: `${origin}/s/${updated.name}/`,
        files: updated.files.map((f) => ({ path: f.path, size: f.size, contentType: f.contentType })),
        ...(updated.provenance ? { provenance: updated.provenance } : {}),
      });
    }

    case "delete_stache": {
      const name = asString(rawArgs.name)?.trim();
      if (!name) return err("bad_request", "name is required.");
      const loaded = await loadWritable(env, name, auth, identity);
      if ("content" in loaded) return loaded;
      return ok(await deleteStashObjects(env, loaded.manifest));
    }

    case "get_state": {
      const name = asString(rawArgs.name)?.trim();
      if (!name) return err("bad_request", "name is required.");
      const loaded = await loadReadable(env, name, identity);
      if ("content" in loaded) return loaded;
      if (!loaded.manifest.state.enabled) {
        return err("state_disabled", "This stache does not have state enabled.");
      }
      return ok(await stateStub(env, name).get());
    }

    case "patch_state": {
      if (!hasScope(auth, "stache:write")) {
        return err("insufficient_scope", "This token only has stache:read access.");
      }
      const name = asString(rawArgs.name)?.trim();
      if (!name) return err("bad_request", "name is required.");
      const loaded = await loadReadable(env, name, identity);
      if ("content" in loaded) return loaded;
      const { manifest, space } = loaded;
      if (!manifest.state.enabled) {
        return err("state_disabled", "This stache does not have state enabled.");
      }
      if (!canWriteState(manifest.state, space, identity)) {
        return err("forbidden", "Your account may read this stache but may not write its state.");
      }

      const stub = stateStub(env, name);
      if (rawArgs.reset === true) {
        return ok(await stub.reset(identity.email));
      }

      const hasPatch = rawArgs.patch !== undefined;
      const hasValue = rawArgs.value !== undefined;
      if (hasPatch === hasValue) {
        return err("bad_request", "Provide exactly one of `patch`, `value`, or `reset: true`.");
      }
      if (hasPatch && (!rawArgs.patch || typeof rawArgs.patch !== "object" || Array.isArray(rawArgs.patch))) {
        return err("bad_request", "patch must be a JSON object.");
      }

      const payload = JSON.stringify(hasPatch ? rawArgs.patch : rawArgs.value);
      if (new TextEncoder().encode(payload).byteLength > manifest.state.maxBytes) {
        return err("too_large", `State exceeds ${manifest.state.maxBytes} bytes.`);
      }
      const ifMatch = typeof rawArgs.ifMatch === "number" && Number.isFinite(rawArgs.ifMatch)
        ? Math.floor(rawArgs.ifMatch)
        : null;
      const input = {
        json: payload,
        actor: identity.email,
        maxBytes: manifest.state.maxBytes,
        ifMatch,
      };
      const outcome = hasPatch ? await stub.patch(input) : await stub.put(input);
      if (outcome.ok) return ok(outcome.doc);
      if (outcome.reason === "conflict") {
        return err("conflict", "State version changed; re-read and retry.", { current: outcome.doc });
      }
      if (outcome.reason === "rate_limited") {
        return err("rate_limited", "Too many state writes; try again shortly.", {
          retryAfter: outcome.retryAfterSeconds,
        });
      }
      if (outcome.reason === "too_large") {
        return err("too_large", `State exceeds ${manifest.state.maxBytes} bytes.`);
      }
      return err("bad_request", "State write failed.");
    }

    case "list_comments": {
      const name = asString(rawArgs.name)?.trim();
      if (!name) return err("bad_request", "name is required.");
      const loaded = await loadReadable(env, name, identity);
      if ("content" in loaded) return loaded;
      const all = await stateStub(env, name).listComments();
      const open = all.filter((c) => c.resolvedAt === null).length;
      const comments = rawArgs.includeResolved === true ? all : all.filter((c) => c.resolvedAt === null);
      return ok({ comments, total: all.length, open });
    }

    case "add_comment": {
      if (!hasScope(auth, "stache:write")) {
        return err("insufficient_scope", "This token only has stache:read access.");
      }
      const name = asString(rawArgs.name)?.trim();
      if (!name) return err("bad_request", "name is required.");
      const loaded = await loadReadable(env, name, identity);
      if ("content" in loaded) return loaded;
      const parsed = normalizeCommentInput(rawArgs);
      if (!parsed.ok) return err("bad_request", parsed.message);
      const paths = loaded.manifest.files.map((f) => f.path);
      if (!fileExistsForComment(parsed.value.file, paths)) {
        return err("bad_request", `No file “${parsed.value.file}” in this stache.`);
      }
      const comment = await stateStub(env, name).addComment({
        id: crypto.randomUUID(),
        file: parsed.value.file,
        anchor: parsed.value.anchor,
        body: parsed.value.body,
        authorEmail: identity.email,
        authorName: identity.name || identity.email,
      });
      if (!comment) {
        return err("too_many_comments", `This stache already has ${MAX_COMMENTS_PER_STACHE} notes.`);
      }
      return ok({ comment });
    }

    case "resolve_comment": {
      if (!hasScope(auth, "stache:write")) {
        return err("insufficient_scope", "This token only has stache:read access.");
      }
      const name = asString(rawArgs.name)?.trim();
      const id = asString(rawArgs.id)?.trim();
      if (!name || !id) return err("bad_request", "name and id are required.");
      if (typeof rawArgs.resolved !== "boolean") {
        return err("bad_request", "resolved must be true or false.");
      }
      const loaded = await loadReadable(env, name, identity);
      if ("content" in loaded) return loaded;
      const updated = await stateStub(env, name).setCommentResolved(id, rawArgs.resolved, identity.email);
      if (!updated) return err("not_found", `No comment “${id}”.`);
      return ok({ comment: updated });
    }

    case "list_versions": {
      const name = asString(rawArgs.name)?.trim();
      if (!name) return err("bad_request", "name is required.");
      const loaded = await loadReadable(env, name, identity);
      if ("content" in loaded) return loaded;
      const versions = await listVersions(env, loaded.manifest);
      return ok({ name, buildId: loaded.manifest.buildId, versions });
    }

    case "restore_version": {
      const name = asString(rawArgs.name)?.trim();
      const versionId = asString(rawArgs.versionId)?.trim();
      if (!name || !versionId) return err("bad_request", "name and versionId are required.");
      if (!isVersionId(versionId)) return err("bad_request", "Invalid versionId.");
      const loaded = await loadWritable(env, name, auth, identity);
      if ("content" in loaded) return loaded;
      const restored = await restoreVersion(env, loaded.manifest, versionId, identity.email);
      if (!restored) return err("not_found", `No version “${versionId}”.`);
      return ok({
        name: loaded.manifest.name,
        restored: versionId,
        files: restored.files,
        buildId: restored.buildId,
        url: `${origin}/s/${loaded.manifest.name}/`,
      });
    }

    default:
      return err("unknown_tool", `Unknown tool “${toolName}”.`);
  }
}

export async function readMcpResource(
  env: Env,
  origin: string,
  auth: AuthContext,
  uri: string,
): Promise<
  | { ok: true; contents: { uri: string; mimeType: string; text: string }[] }
  | { ok: false; code: number; message: string }
> {
  if (!auth.identity) return { ok: false, code: -32600, message: "Unauthorized." };
  if (!hasScope(auth, "stache:read")) {
    return { ok: false, code: -32600, message: "Token does not grant stache:read." };
  }

  if (uri === "stache://guide") {
    return {
      ok: true,
      contents: [
        {
          uri,
          mimeType: "text/markdown; charset=utf-8",
          text: renderAgentGuide(origin),
        },
      ],
    };
  }

  if (uri.startsWith("stache://")) {
    const rest = uri.slice("stache://".length);
    const slash = rest.indexOf("/");
    if (slash <= 0 || slash === rest.length - 1) {
      return { ok: false, code: -32602, message: "Resource URI must be stache://<name>/<path>." };
    }
    let name: string;
    let path: string;
    try {
      name = decodeURIComponent(rest.slice(0, slash));
      path = decodeURIComponent(rest.slice(slash + 1));
    } catch {
      return { ok: false, code: -32602, message: "Malformed resource URI encoding." };
    }
    const loaded = await loadReadable(env, name, auth.identity);
    if ("content" in loaded) {
      return { ok: false, code: -32002, message: `Cannot read stache “${name}”.` };
    }
    const read = await readStashTextFile(env, origin, loaded.manifest, path);
    if (!read.ok) return { ok: false, code: -32002, message: read.message };
    if (read.binary || read.text === undefined) {
      return {
        ok: false,
        code: -32002,
        message: `File “${read.path}” is binary (${read.contentType}); open ${read.url}.`,
      };
    }
    return {
      ok: true,
      contents: [{ uri, mimeType: read.contentType, text: read.text }],
    };
  }

  return { ok: false, code: -32002, message: `Unknown resource URI “${uri}”.` };
}
