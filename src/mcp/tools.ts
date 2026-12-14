import type { Env } from "../env";
import type { Identity, IndexEntry, IndexFile, Space, StashManifest } from "../../shared/types";
import { hasScope, type AuthContext } from "../auth/identity";
import { isAdmin } from "../admin";
import { canRead, canSeeSpace, canWrite, canWriteState, describeAccess } from "../../shared/permissions";
import { loadIndex, loadManifest } from "../manifests";
import { loadSpace, resolveSpace, visibleSpaces } from "../spaces";
import { folderIsWithin, normalizeFolderPath, summarizeFolders } from "../../shared/folders";
import { manifestBase } from "../../shared/manifest";
import {
  isGeneratedMarkdownPath,
  isMarkdownPath,
  markdownOutputPaths,
  markdownSourceFor,
  sanitizeUploadPath,
} from "../../shared/upload";
import { stateStub } from "../clients";
import { runSearch } from "../api/search";
import {
  MAX_COMMENTS_PER_STACHE,
  fileExistsForComment,
  normalizeCommentInput,
} from "../../shared/comments";
import { isVersionId, parseIfMatch } from "../../shared/versions";
import { listVersions, restoreVersion } from "../versions";
import {
  applyFileChanges,
  applyMetadataPatch,
  createAndPublishStash,
  deleteStashObjects,
  normalizeContentType,
  type FileChangeOutcome,
  type PublishFileInput,
} from "../publish";
import { sha256Hex, writeStashManifest } from "../markdown-publish";
import { StashError } from "../../shared/config";
import { renderAgentGuide } from "../agent-guide";
import { compileGlob, GlobPatternError } from "../../shared/glob";
import { applyTextEdits, splitTextLines } from "../../shared/edit";
import {
  CsvParseError,
  editCsv,
  parseCsv,
  queryCsv,
  serializeCsv,
  type CsvDocument,
} from "../../shared/csv";
import {
  MAX_CSV_BYTES,
  MAX_EDIT_FILE_BYTES,
  MAX_GREP_FILES,
  MAX_GREP_FILE_BYTES,
  MAX_GREP_LINE_CHARS,
  MAX_READ_SLICE_BYTES,
  MAX_READ_TEXT_BYTES,
  MAX_SLICE_SOURCE_BYTES,
  isTextContentType,
} from "../../shared/text-files";

const MAX_MCP_FILES = 50;
const MAX_MCP_TOTAL_BYTES = 10 * 1024 * 1024;
const MAX_READ_LINES = 2000;
const DEFAULT_READ_LINES = 200;
const GREP_BATCH_SIZE = 16;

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
      "Read a text file from a stache (Markdown, HTML, JSON, SVG, CSV, code). Use offset/limit (1-based line numbers) to read a slice of a large file. For binary files like PDFs or images, returns metadata and URL.",
    inputSchema: {
      type: "object",
      properties: {
        name: { type: "string", description: "Stache slug." },
        path: {
          type: "string",
          description: "Relative file path. Omit to read the single markdown/text source file when unambiguous.",
        },
        offset: {
          type: "integer",
          minimum: 1,
          description: "Optional 1-based first line to return. Omit for the whole file.",
        },
        limit: {
          type: "integer",
          minimum: 1,
          maximum: MAX_READ_LINES,
          description: `Optional max lines to return when slicing (default ${DEFAULT_READ_LINES}, max ${MAX_READ_LINES}).`,
        },
      },
      required: ["name"],
    },
    annotations: { readOnlyHint: true, openWorldHint: false },
  },
  {
    name: "glob_files",
    description:
      "Find files across staches by glob pattern (e.g. '**/*.md', 'data/*.csv', '*.json'). Patterns without '/' match basenames; generated .html mirrors of .md files are omitted. Returns paths, sizes, content types and URLs. Fast: uses the cached stache listing and reads no file contents.",
    inputSchema: {
      type: "object",
      properties: {
        pattern: {
          type: "string",
          description: "Glob pattern supporting *, **, ?, [abc] and {a,b}. Defaults to '**/*'.",
        },
        space: {
          type: "string",
          description: "Optional space id, or 'me' for your Personal space. Omit to search all visible spaces.",
        },
        stash: { type: "string", description: "Optional stache slug to search within." },
        folder: {
          type: "string",
          description: "Optional folder prefix filter on staches (e.g. 'robots/vla').",
        },
        limit: {
          type: "integer",
          minimum: 1,
          maximum: 1000,
          description: "Max matches to return (default 200).",
        },
      },
    },
    annotations: { readOnlyHint: true, openWorldHint: false },
  },
  {
    name: "grep_files",
    description:
      "Search text files for a regular expression (or literal string) across staches you can read. Scans R2 directly, skipping binary files, files over 1 MiB and generated .html mirrors of .md. Returns matches with stache, path, 1-based line/column, line text and URL. Narrow with space, stash, folder or include; unfiltered spaces may stop after 400 candidate files (use search_staches for semantic search).",
    inputSchema: {
      type: "object",
      properties: {
        pattern: {
          type: "string",
          description: "JavaScript regular expression, or a literal string when literal: true.",
        },
        space: {
          type: "string",
          description: "Optional space id, or 'me' for your Personal space. Omit to search all visible spaces.",
        },
        stash: { type: "string", description: "Optional stache slug to search within." },
        folder: {
          type: "string",
          description: "Optional folder prefix filter on staches (e.g. 'robots/vla').",
        },
        include: {
          type: "string",
          description: "Optional glob on file paths, e.g. '*.md' or 'notes/**/*.json'.",
        },
        literal: { type: "boolean", description: "Treat pattern as a literal string (default false)." },
        ignoreCase: { type: "boolean", description: "Case-insensitive match (default false)." },
        limit: {
          type: "integer",
          minimum: 1,
          maximum: 500,
          description: "Max matches to return (default 100, max 500).",
        },
      },
      required: ["pattern"],
    },
    annotations: { readOnlyHint: true, openWorldHint: false },
  },
  {
    name: "edit_file",
    description:
      "Edit a text file in place with exact string replacement (admin-only; requires stache:write). Familiar coding-agent semantics: oldString must match exactly once unless replaceAll is true, or pass edits[] to apply several edits in order, or append/prepend. Creates a bounded version snapshot and keeps R2 as the source of truth. No-op edits return unchanged: true without creating a version. Pass ifMatch (buildId) to detect concurrent changes.",
    inputSchema: {
      type: "object",
      properties: {
        name: { type: "string", description: "Stache slug." },
        path: { type: "string", description: "Relative path of an existing text file." },
        oldString: {
          type: "string",
          description: "Exact text to replace; must appear exactly once unless replaceAll: true.",
        },
        newString: { type: "string", description: "Replacement text (may be empty to delete)." },
        replaceAll: { type: "boolean", description: "Replace every occurrence of oldString (default false)." },
        edits: {
          type: "array",
          description: "Apply several exact replacements in order.",
          items: {
            type: "object",
            properties: {
              oldString: { type: "string" },
              newString: { type: "string" },
              replaceAll: { type: "boolean" },
            },
            required: ["oldString", "newString"],
          },
        },
        append: {
          type: "string",
          description: "Text to append at the end of the file (cannot be mixed with other edit modes).",
        },
        prepend: {
          type: "string",
          description: "Text to prepend at the start of the file (cannot be mixed with other edit modes).",
        },
        ifMatch: { type: "string", description: "Optional buildId for compare-and-swap conflict detection." },
      },
      required: ["name", "path"],
    },
    annotations: { readOnlyHint: false, destructiveHint: false, idempotentHint: false, openWorldHint: false },
  },
  {
    name: "write_file",
    description:
      "Create or overwrite a text file in an existing stache (admin-only; requires stache:write). Markdown (.md) is automatically rendered to .html next to the source. Overwrites are snapshotted into version history; writing identical content returns unchanged: true without a snapshot. Content is capped at 10 MiB per MCP call. Pass ifMatch (buildId) to prevent clobbering concurrent edits; use publish_stache to create a new stache.",
    inputSchema: {
      type: "object",
      properties: {
        name: { type: "string", description: "Stache slug." },
        path: { type: "string", description: "Relative path inside the stache, e.g. 'notes.md' or 'data/rows.csv'." },
        content: { type: "string", description: "Full UTF-8 file contents." },
        contentType: {
          type: "string",
          description: "Optional MIME type; inferred from the file extension when omitted.",
        },
        ifMatch: { type: "string", description: "Optional buildId for compare-and-swap conflict detection." },
      },
      required: ["name", "path", "content"],
    },
    annotations: { readOnlyHint: false, destructiveHint: false, idempotentHint: false, openWorldHint: false },
  },
  {
    name: "query_csv",
    description:
      "Query a CSV/TSV file in a stache: returns header columns, rows as objects and their 1-based data row numbers (for edit_csv). Supports offset/limit paging, column projection and simple AND filters. The first row is the header; RFC 4180 quoting is supported.",
    inputSchema: {
      type: "object",
      properties: {
        name: { type: "string", description: "Stache slug." },
        path: { type: "string", description: "Relative path of a CSV/TSV file." },
        offset: {
          type: "integer",
          minimum: 0,
          description: "Zero-based offset into matching data rows (default 0).",
        },
        limit: {
          type: "integer",
          minimum: 1,
          maximum: 500,
          description: "Max rows to return (default 50, max 500).",
        },
        columns: {
          type: "array",
          items: { type: "string" },
          description: "Optional subset/order of columns to return.",
        },
        filters: {
          type: "array",
          description: "Optional AND filters; all conditions must match.",
          items: {
            type: "object",
            properties: {
              column: { type: "string" },
              equals: { type: "string" },
              notEquals: { type: "string" },
              contains: { type: "string" },
              startsWith: { type: "string" },
              endsWith: { type: "string" },
              empty: { type: "boolean" },
              caseSensitive: { type: "boolean", description: "Defaults to false (case-insensitive)." },
            },
            required: ["column"],
          },
        },
        delimiter: {
          type: "string",
          description: "Optional single-character delimiter; defaults to ',' (or tab for .tsv).",
        },
      },
      required: ["name", "path"],
    },
    annotations: { readOnlyHint: true, openWorldHint: false },
  },
  {
    name: "edit_csv",
    description:
      "Edit a CSV/TSV file in place (admin-only; requires stache:write): add columns, update rows by 1-based data row number, delete rows, upsert rows by key column(s), and/or append rows. Preserves RFC 4180 quoting, delimiter, BOM, line endings and trailing newline; malformed CSV is rejected. Operations run in order: addColumns, updates, deleteRows, upsert, append. No-op edits return unchanged: true without creating a version. Pass ifMatch (buildId) to detect concurrent changes.",
    inputSchema: {
      type: "object",
      properties: {
        name: { type: "string", description: "Stache slug." },
        path: { type: "string", description: "Relative path of an existing CSV/TSV file." },
        addColumns: {
          type: "array",
          items: {
            type: "object",
            properties: {
              name: { type: "string" },
              defaultValue: {
                description: "Cell value for existing rows (string, number, boolean or null; default '').",
              },
            },
            required: ["name"],
          },
        },
        updates: {
          type: "array",
          items: {
            type: "object",
            properties: {
              row: { type: "integer", minimum: 1, description: "1-based data row number (header is not row 1)." },
              values: { type: "object", additionalProperties: true },
            },
            required: ["row", "values"],
          },
        },
        deleteRows: {
          type: "array",
          items: { type: "integer", minimum: 1 },
          description: "1-based data row numbers to remove.",
        },
        upsert: {
          type: "object",
          description: "Update matching rows by key column(s), or append a new row when none match.",
          properties: {
            key: {
              oneOf: [
                { type: "string" },
                { type: "array", items: { type: "string" }, minItems: 1 },
              ],
            },
            rows: { type: "array", items: { type: "object", additionalProperties: true } },
          },
          required: ["key", "rows"],
        },
        append: {
          type: "array",
          description: "Rows to append: objects keyed by column name, or arrays aligned with the header.",
          items: {
            oneOf: [{ type: "object", additionalProperties: true }, { type: "array", items: {} }],
          },
        },
        delimiter: {
          type: "string",
          description: "Optional single-character delimiter; defaults to ',' (or tab for .tsv).",
        },
        ifMatch: { type: "string", description: "Optional buildId for compare-and-swap conflict detection." },
      },
      required: ["name", "path"],
    },
    annotations: { readOnlyHint: false, destructiveHint: false, idempotentHint: false, openWorldHint: false },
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
  const manifest = await loadManifest(env, name, { fresh: true });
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

function fileUrl(origin: string, name: string, path: string): string {
  const encodedPath = path.split("/").map(encodeURIComponent).join("/");
  return `${origin}/s/${encodeURIComponent(name)}/${encodedPath}`;
}

function fileBase(space: string, name: string): string {
  return `spaces/${space}/stashes/${name}/files`;
}

function escapeRegExp(value: string): string {
  return value.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
}

function truncateGrepLine(line: string): string {
  return line.length > MAX_GREP_LINE_CHARS
    ? `${line.slice(0, MAX_GREP_LINE_CHARS - 1)}…`
    : line;
}

async function resolveFileTargets(
  env: Env,
  identity: Identity,
  admin: boolean,
  rawArgs: Record<string, unknown>,
): Promise<{ ok: true; entries: IndexEntry[] } | { ok: false; result: McpToolResult }> {
  if (rawArgs.space !== undefined && typeof rawArgs.space !== "string") {
    return { ok: false, result: err("bad_request", "space must be a string.") };
  }
  if (rawArgs.stash !== undefined && typeof rawArgs.stash !== "string") {
    return { ok: false, result: err("bad_request", "stash must be a string.") };
  }
  const spaceParam = asString(rawArgs.space)?.trim() || null;
  const stashParam = asString(rawArgs.stash)?.trim() || null;
  let folderParam: string | null = null;
  if (rawArgs.folder !== undefined) {
    const rawFolder = asString(rawArgs.folder);
    if (rawFolder === undefined) {
      return { ok: false, result: err("bad_request", "folder must be a string.") };
    }
    folderParam = normalizeFolderPath(rawFolder);
    if (folderParam === null) {
      return { ok: false, result: err("bad_request", "folder must be up to four safe path segments.") };
    }
  }

  let spaces: Space[];
  if (spaceParam) {
    const space = await resolveSpace(env, identity, spaceParam);
    if (!space || !canSeeSpace(space, identity, admin)) {
      return { ok: false, result: err("not_found", `No space “${spaceParam}”.`) };
    }
    spaces = [space];
  } else {
    spaces = await visibleSpaces(env, identity, admin);
  }
  const spaceById = new Map(spaces.map((space) => [space.id, space]));
  const index = await loadIndex(env);
  const entries = index.filter((entry) => {
    const space = spaceById.get(entry.space);
    if (!space) return false;
    if (!canRead(entry, space, identity, admin)) return false;
    if (stashParam && entry.name !== stashParam) return false;
    if (folderParam && !folderIsWithin(entry.folder ?? "", folderParam)) return false;
    return true;
  });
  if (stashParam && entries.length === 0) {
    return { ok: false, result: err("not_found", `No readable stache named “${stashParam}”.`) };
  }
  return { ok: true, entries };
}

async function filesForEntry(env: Env, entry: IndexEntry): Promise<IndexFile[]> {
  if (Array.isArray(entry.files)) return entry.files;
  const manifest = await loadManifest(env, entry.name);
  if (!manifest) return [];
  return manifest.files.map((file) => ({
    path: file.path,
    size: file.size,
    contentType: file.contentType,
  }));
}

function ifMatchConflict(manifest: StashManifest, rawIfMatch: unknown): McpToolResult | null {
  if (rawIfMatch === undefined) return null;
  if (typeof rawIfMatch !== "string") return err("bad_request", "ifMatch must be a string.");
  const expected = parseIfMatch(rawIfMatch);
  if (expected && expected !== manifest.buildId) {
    return err("conflict", "This stache changed since you read it.", {
      buildId: manifest.buildId,
      updatedAt: manifest.builtAt,
    });
  }
  return null;
}

function fileChangeError(applied: Extract<FileChangeOutcome, { ok: false }>): McpToolResult {
  return err(applied.error, applied.message, {
    ...(applied.buildId ? { buildId: applied.buildId } : {}),
    ...(applied.updatedAt ? { updatedAt: applied.updatedAt } : {}),
  });
}

function parseDelimiter(
  raw: unknown,
  path: string,
): { ok: true; delimiter: string } | { ok: false; message: string } {
  if (raw === undefined) return { ok: true, delimiter: /\.tsv$/i.test(path) ? "\t" : "," };
  if (typeof raw !== "string" || raw.length !== 1) {
    return { ok: false, message: "delimiter must be a single character." };
  }
  if (raw === '"' || raw === "\n" || raw === "\r") {
    return { ok: false, message: "delimiter cannot be a quote or newline." };
  }
  return { ok: true, delimiter: raw };
}

function parseCsvDocument(
  text: string,
  delimiter: string,
): { ok: true; doc: CsvDocument } | { ok: false; message: string } {
  try {
    return { ok: true, doc: parseCsv(text, delimiter) };
  } catch (error) {
    if (error instanceof CsvParseError) return { ok: false, message: error.message };
    throw error;
  }
}

function compileGlobOrError(pattern: string, label = "pattern"): { match: (path: string) => boolean } | { error: McpToolResult } {
  try {
    return { match: compileGlob(pattern) };
  } catch (error) {
    if (error instanceof GlobPatternError) {
      return { error: err("bad_request", `${label}: ${error.message}`) };
    }
    throw error;
  }
}

async function readStoredText(
  env: Env,
  manifest: StashManifest,
  meta: { path: string; contentType: string },
): Promise<{ ok: true; text: string } | { ok: false; result: McpToolResult }> {
  if (!isTextContentType(meta.contentType, meta.path)) {
    return {
      ok: false,
      result: err(
        "bad_request",
        `File “${meta.path}” is binary (${meta.contentType}); this tool only supports text files.`,
      ),
    };
  }
  const object = await env.STACHE_BUCKET.get(`${manifestBase(manifest)}/${meta.path}`);
  if (!object) {
    return { ok: false, result: err("not_found", `File “${meta.path}” is missing from storage.`) };
  }
  return { ok: true, text: await object.text() };
}

export async function readStashTextFile(
  env: Env,
  origin: string,
  manifest: StashManifest,
  requestedPath?: string,
  options: { offset?: number; limit?: number } = {},
): Promise<
  | {
      ok: true;
      path: string;
      contentType: string;
      size: number;
      binary: boolean;
      text?: string;
      url: string;
      totalLines?: number;
      startLine?: number;
      endLine?: number;
      hasMore?: boolean;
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

  const url = fileUrl(origin, manifest.name, chosen);
  if (!isTextContentType(meta.contentType, chosen)) {
    return { ok: true, path: chosen, contentType: meta.contentType, size: meta.size, binary: true, url };
  }
  const sliceMode = options.offset !== undefined || options.limit !== undefined;
  if (sliceMode) {
    if (meta.size > MAX_SLICE_SOURCE_BYTES) {
      return {
        ok: false,
        code: "too_large",
        message: `File “${chosen}” is ${meta.size} bytes (max ${MAX_SLICE_SOURCE_BYTES} for line slicing). Fetch ${url} instead.`,
      };
    }
  } else if (meta.size > MAX_READ_TEXT_BYTES) {
    return {
      ok: false,
      code: "too_large",
      message: `File “${chosen}” is ${meta.size} bytes (max ${MAX_READ_TEXT_BYTES} for inline read). Use offset/limit for a slice, or fetch ${url}.`,
    };
  }
  const obj = await env.STACHE_BUCKET.get(`${manifestBase(manifest)}/${chosen}`);
  if (!obj) return { ok: false, code: "not_found", message: `File “${chosen}” is missing from storage.` };
  const text = await obj.text();
  const lines = splitTextLines(text);
  if (!sliceMode) {
    return {
      ok: true,
      path: chosen,
      contentType: meta.contentType,
      size: meta.size,
      binary: false,
      text,
      url,
      totalLines: lines.length,
    };
  }
  const offset = options.offset ?? 1;
  const limit = Math.min(options.limit ?? DEFAULT_READ_LINES, MAX_READ_LINES);
  const slice = lines.slice(offset - 1, offset - 1 + limit);
  // Preserve the file's line endings so copied multi-line slices match
  // oldString exactly in edit_file (CRLF files included).
  const eol = text.includes("\r\n") ? "\r\n" : "\n";
  const sliceText = slice.join(eol);
  if (new TextEncoder().encode(sliceText).byteLength > MAX_READ_SLICE_BYTES) {
    return {
      ok: false,
      code: "too_large",
      message: `The requested slice exceeds ${MAX_READ_SLICE_BYTES} bytes; use a smaller limit.`,
    };
  }
  const endLine = slice.length > 0 ? offset + slice.length - 1 : offset - 1;
  return {
    ok: true,
    path: chosen,
    contentType: meta.contentType,
    size: meta.size,
    binary: false,
    text: sliceText,
    url,
    totalLines: lines.length,
    startLine: offset,
    endLine,
    hasMore: endLine < lines.length,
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
      if (rawArgs.path !== undefined && typeof rawArgs.path !== "string") {
        return err("bad_request", "path must be a string.");
      }
      let offset: number | undefined;
      if (rawArgs.offset !== undefined) {
        if (
          typeof rawArgs.offset !== "number" ||
          !Number.isInteger(rawArgs.offset) ||
          rawArgs.offset < 1
        ) {
          return err("bad_request", "offset must be a positive integer (1-based line number).");
        }
        offset = rawArgs.offset;
      }
      let limit: number | undefined;
      if (rawArgs.limit !== undefined) {
        if (typeof rawArgs.limit !== "number" || !Number.isInteger(rawArgs.limit) || rawArgs.limit < 1) {
          return err("bad_request", "limit must be a positive integer.");
        }
        limit = Math.min(rawArgs.limit, MAX_READ_LINES);
      }
      const loaded = await loadReadable(env, name, identity);
      if ("content" in loaded) return loaded;
      const read = await readStashTextFile(env, origin, loaded.manifest, asString(rawArgs.path), {
        offset,
        limit,
      });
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
        ...(read.totalLines !== undefined ? { totalLines: read.totalLines } : {}),
        ...(read.startLine !== undefined
          ? { startLine: read.startLine, endLine: read.endLine, hasMore: read.hasMore }
          : {}),
      });
    }

    case "glob_files": {
      const rawPattern = rawArgs.pattern;
      if (rawPattern !== undefined && typeof rawPattern !== "string") {
        return err("bad_request", "pattern must be a string.");
      }
      const pattern = (asString(rawPattern) ?? "**/*").trim();
      if (!pattern) return err("bad_request", "pattern must not be empty.");
      const compiled = compileGlobOrError(pattern);
      if ("error" in compiled) return compiled.error;
      const matchesGlob = compiled.match;
      const rawLimit = typeof rawArgs.limit === "number" ? rawArgs.limit : 200;
      const limit = Math.min(Math.max(Math.floor(rawLimit) || 200, 1), 1000);
      const resolved = await resolveFileTargets(env, identity, admin, rawArgs);
      if (!resolved.ok) return resolved.result;

      const matches: {
        space: string;
        stash: string;
        title: string;
        path: string;
        size: number;
        contentType: string;
        url: string;
      }[] = [];
      let total = 0;
      for (const entry of resolved.entries) {
        const files = [...(await filesForEntry(env, entry))].sort((a, b) =>
          a.path.localeCompare(b.path),
        );
        const generated = markdownOutputPaths(files);
        for (const file of files) {
          if (generated.has(file.path)) continue;
          if (!matchesGlob(file.path)) continue;
          total += 1;
          if (matches.length < limit) {
            matches.push({
              space: entry.space,
              stash: entry.name,
              title: entry.title,
              path: file.path,
              size: file.size,
              contentType: file.contentType,
              url: fileUrl(origin, entry.name, file.path),
            });
          }
        }
      }
      return ok({
        pattern,
        matches,
        count: matches.length,
        total,
        truncated: total > matches.length,
      });
    }

    case "grep_files": {
      const rawPattern = asString(rawArgs.pattern);
      if (!rawPattern) return err("bad_request", "pattern is required.");
      if (rawPattern.length > 500) {
        return err("bad_request", "pattern must be at most 500 characters.");
      }
      if (rawArgs.include !== undefined && typeof rawArgs.include !== "string") {
        return err("bad_request", "include must be a glob string.");
      }
      const include = asString(rawArgs.include)?.trim() || null;
      let matchesInclude: ((path: string) => boolean) | null = null;
      if (include) {
        const compiledInclude = compileGlobOrError(include, "include");
        if ("error" in compiledInclude) return compiledInclude.error;
        matchesInclude = compiledInclude.match;
      }
      let regex: RegExp;
      try {
        const source = rawArgs.literal === true ? escapeRegExp(rawPattern) : rawPattern;
        regex = new RegExp(source, rawArgs.ignoreCase === true ? "i" : "");
      } catch (error) {
        return err(
          "bad_request",
          `Invalid regular expression: ${error instanceof Error ? error.message : String(error)}`,
        );
      }
      const rawLimit = typeof rawArgs.limit === "number" ? rawArgs.limit : 100;
      const limit = Math.min(Math.max(Math.floor(rawLimit) || 100, 1), 500);
      const resolved = await resolveFileTargets(env, identity, admin, rawArgs);
      if (!resolved.ok) return resolved.result;

      const entries = [...resolved.entries].sort(
        (a, b) =>
          Date.parse(b.builtAt) - Date.parse(a.builtAt) || a.name.localeCompare(b.name),
      );
      const candidates: { entry: IndexEntry; file: IndexFile }[] = [];
      for (const entry of entries) {
        const files = [...(await filesForEntry(env, entry))].sort((a, b) =>
          a.path.localeCompare(b.path),
        );
        const generated = markdownOutputPaths(files);
        for (const file of files) {
          if (generated.has(file.path)) continue;
          if (!isTextContentType(file.contentType, file.path)) continue;
          if (matchesInclude && !matchesInclude(file.path)) continue;
          if (file.size > MAX_GREP_FILE_BYTES) continue;
          candidates.push({ entry, file });
        }
      }
      const filesTruncated = candidates.length > MAX_GREP_FILES;
      const scanList = candidates.slice(0, MAX_GREP_FILES);
      const matches: {
        space: string;
        stash: string;
        path: string;
        line: number;
        column: number;
        text: string;
        url: string;
      }[] = [];
      let filesScanned = 0;
      let matchLimitHit = false;

      outer: for (let start = 0; start < scanList.length; start += GREP_BATCH_SIZE) {
        const batch = scanList.slice(start, start + GREP_BATCH_SIZE);
        const loaded = await Promise.all(
          batch.map(async ({ entry, file }) => {
            try {
              const object = await env.STACHE_BUCKET.get(
                `${fileBase(entry.space, entry.name)}/${file.path}`,
              );
              if (!object) return null;
              return await object.text();
            } catch {
              return null;
            }
          }),
        );
        for (let index = 0; index < batch.length; index += 1) {
          const text = loaded[index];
          if (text === null || text === undefined) continue;
          const candidate = batch[index]!;
          filesScanned += 1;
          const lines = splitTextLines(text);
          for (let lineIndex = 0; lineIndex < lines.length; lineIndex += 1) {
            const line = lines[lineIndex]!;
            const at = line.search(regex);
            if (at === -1) continue;
            matches.push({
              space: candidate.entry.space,
              stash: candidate.entry.name,
              path: candidate.file.path,
              line: lineIndex + 1,
              column: at + 1,
              text: truncateGrepLine(line),
              url: fileUrl(origin, candidate.entry.name, candidate.file.path),
            });
            if (matches.length >= limit) {
              matchLimitHit = true;
              break outer;
            }
          }
        }
      }

      const truncated = filesTruncated || matchLimitHit;
      const hint = filesTruncated
        ? `Only the ${MAX_GREP_FILES} most recently updated candidate files were scanned; narrow with space, stash, folder or include, or use search_staches.`
        : matchLimitHit
          ? `Stopped after ${limit} matches; increase limit or narrow with space, stash, folder or include.`
          : undefined;
      return ok({
        pattern: rawPattern,
        matches,
        count: matches.length,
        filesScanned,
        candidates: candidates.length,
        truncated,
        filesTruncated,
        matchLimitHit,
        ...(hint ? { hint } : {}),
      });
    }

    case "edit_file": {
      const name = asString(rawArgs.name)?.trim();
      const rawPath = asString(rawArgs.path)?.trim();
      if (!name || !rawPath) return err("bad_request", "name and path are required.");
      const path = sanitizeUploadPath(rawPath.replace(/^\/+/, ""));
      if (!path) return err("bad_request", `Invalid file path “${rawPath}”.`);
      const loaded = await loadWritable(env, name, auth, identity);
      if ("content" in loaded) return loaded;
      const { manifest } = loaded;
      const conflict = ifMatchConflict(manifest, rawArgs.ifMatch);
      if (conflict) return conflict;
      const meta = manifest.files.find((file) => file.path === path);
      if (!meta) {
        return err("not_found", `No file “${path}” in this stache. Use write_file to create it.`);
      }
      if (!isTextContentType(meta.contentType, path)) {
        return err("bad_request", `File “${path}” is binary (${meta.contentType}); edit_file only supports text files.`);
      }
      if (isGeneratedMarkdownPath(manifest.files, path)) {
        const source = markdownSourceFor(manifest.files, path);
        return err(
          "bad_request",
          `“${path}” is generated from ${source ? `“${source}”` : "markdown"}; edit the markdown source instead.`,
        );
      }
      if (meta.size > MAX_EDIT_FILE_BYTES) {
        return err(
          "too_large",
          `File “${path}” is ${meta.size} bytes (max ${MAX_EDIT_FILE_BYTES} for edit_file).`,
        );
      }
      const stored = await readStoredText(env, manifest, meta);
      if (!stored.ok) return stored.result;
      const outcome = applyTextEdits(stored.text, rawArgs);
      if (!outcome.ok) return err(outcome.code, outcome.message);
      if (outcome.text.length === 0) {
        return err(
          "bad_request",
          "The edit would leave the file empty; leave at least one character (for example a newline).",
        );
      }
      if (outcome.text === stored.text) {
        return ok({
          name: manifest.name,
          path,
          buildId: manifest.buildId,
          versionId: null,
          unchanged: true,
          replacements: outcome.replacements,
          size: meta.size,
          contentType: meta.contentType,
          url: fileUrl(origin, manifest.name, path),
        });
      }
      const bytes = new TextEncoder().encode(outcome.text);
      if (bytes.byteLength > MAX_EDIT_FILE_BYTES) {
        return err(
          "too_large",
          `The edited file would be ${bytes.byteLength} bytes (max ${MAX_EDIT_FILE_BYTES} for edit_file).`,
        );
      }
      const applied = await applyFileChanges(env, manifest, identity.email, {
        uploads: [{ path, bytes, contentType: meta.contentType }],
        ifMatch: manifest.buildId,
      });
      if (!applied.ok) return fileChangeError(applied);
      return ok({
        name: applied.manifest.name,
        path,
        buildId: applied.manifest.buildId,
        versionId: applied.versionId,
        replacements: outcome.replacements,
        size: bytes.byteLength,
        contentType: applied.manifest.files.find((file) => file.path === path)?.contentType ?? meta.contentType,
        url: fileUrl(origin, applied.manifest.name, path),
      });
    }

    case "write_file": {
      const name = asString(rawArgs.name)?.trim();
      const rawPath = asString(rawArgs.path)?.trim();
      if (!name || !rawPath) return err("bad_request", "name and path are required.");
      if (typeof rawArgs.content !== "string") {
        return err("bad_request", "content must be a string.");
      }
      if (rawArgs.contentType !== undefined && typeof rawArgs.contentType !== "string") {
        return err("bad_request", "contentType must be a string.");
      }
      const path = sanitizeUploadPath(rawPath.replace(/^\/+/, ""));
      if (!path) return err("bad_request", `Invalid file path “${rawPath}”.`);
      const loaded = await loadWritable(env, name, auth, identity);
      if ("content" in loaded) return loaded;
      const { manifest } = loaded;
      const conflict = ifMatchConflict(manifest, rawArgs.ifMatch);
      if (conflict) return conflict;
      if (isGeneratedMarkdownPath(manifest.files, path)) {
        const source = markdownSourceFor(manifest.files, path);
        return err(
          "bad_request",
          `“${path}” is generated from ${source ? `“${source}”` : "markdown"}; edit the markdown source instead.`,
        );
      }
      const bytes = new TextEncoder().encode(rawArgs.content);
      if (bytes.byteLength === 0) {
        return err("bad_request", "File content must not be empty.");
      }
      if (bytes.byteLength > MAX_MCP_TOTAL_BYTES) {
        return err(
          "too_large",
          `File content is ${bytes.byteLength} bytes (max ${MAX_MCP_TOTAL_BYTES} per MCP call).`,
        );
      }
      const existing = manifest.files.find((file) => file.path === path);
      if (existing) {
        const desiredContentType = isMarkdownPath(path)
          ? "text/markdown; charset=utf-8"
          : normalizeContentType(asString(rawArgs.contentType) ?? null, path);
        if (existing.sha256 === (await sha256Hex(bytes)) && existing.contentType === desiredContentType) {
          return ok({
            name: manifest.name,
            path,
            created: false,
            unchanged: true,
            buildId: manifest.buildId,
            versionId: null,
            size: existing.size,
            contentType: existing.contentType,
            url: fileUrl(origin, manifest.name, path),
          });
        }
      }
      const created = !existing;
      const applied = await applyFileChanges(env, manifest, identity.email, {
        uploads: [{ path, bytes, contentType: asString(rawArgs.contentType) ?? null }],
        ifMatch: manifest.buildId,
      });
      if (!applied.ok) return fileChangeError(applied);
      const written = applied.manifest.files.find((file) => file.path === path);
      return ok({
        name: applied.manifest.name,
        path,
        created,
        buildId: applied.manifest.buildId,
        versionId: applied.versionId,
        size: bytes.byteLength,
        contentType: written?.contentType ?? null,
        url: fileUrl(origin, applied.manifest.name, path),
      });
    }

    case "query_csv": {
      const name = asString(rawArgs.name)?.trim();
      const rawPath = asString(rawArgs.path)?.trim();
      if (!name || !rawPath) return err("bad_request", "name and path are required.");
      const path = sanitizeUploadPath(rawPath.replace(/^\/+/, ""));
      if (!path) return err("bad_request", `Invalid file path “${rawPath}”.`);
      const loaded = await loadReadable(env, name, identity);
      if ("content" in loaded) return loaded;
      const { manifest } = loaded;
      const meta = manifest.files.find((file) => file.path === path);
      if (!meta) return err("not_found", `No file “${path}” in this stache.`);
      if (isGeneratedMarkdownPath(manifest.files, path)) {
        return err("bad_request", `“${path}” is generated from markdown, not a CSV file.`);
      }
      if (meta.size > MAX_CSV_BYTES) {
        return err("too_large", `File “${path}” is ${meta.size} bytes (max ${MAX_CSV_BYTES} for query_csv).`);
      }
      const delimiterResult = parseDelimiter(rawArgs.delimiter, path);
      if (!delimiterResult.ok) return err("bad_request", delimiterResult.message);
      const stored = await readStoredText(env, manifest, meta);
      if (!stored.ok) return stored.result;
      const parsed = parseCsvDocument(stored.text, delimiterResult.delimiter);
      if (!parsed.ok) return err("bad_request", parsed.message);
      const outcome = queryCsv(parsed.doc, {
        offset: rawArgs.offset,
        limit: rawArgs.limit,
        columns: rawArgs.columns,
        filters: rawArgs.filters,
      });
      if (!outcome.ok) return err("bad_request", outcome.message);
      return ok({
        name: manifest.name,
        buildId: manifest.buildId,
        path,
        delimiter: delimiterResult.delimiter,
        ...outcome.data,
      });
    }

    case "edit_csv": {
      const name = asString(rawArgs.name)?.trim();
      const rawPath = asString(rawArgs.path)?.trim();
      if (!name || !rawPath) return err("bad_request", "name and path are required.");
      const path = sanitizeUploadPath(rawPath.replace(/^\/+/, ""));
      if (!path) return err("bad_request", `Invalid file path “${rawPath}”.`);
      const loaded = await loadWritable(env, name, auth, identity);
      if ("content" in loaded) return loaded;
      const { manifest } = loaded;
      const conflict = ifMatchConflict(manifest, rawArgs.ifMatch);
      if (conflict) return conflict;
      const meta = manifest.files.find((file) => file.path === path);
      if (!meta) return err("not_found", `No file “${path}” in this stache.`);
      if (isGeneratedMarkdownPath(manifest.files, path)) {
        return err("bad_request", `“${path}” is generated from markdown, not a CSV file.`);
      }
      if (meta.size > MAX_CSV_BYTES) {
        return err("too_large", `File “${path}” is ${meta.size} bytes (max ${MAX_CSV_BYTES} for edit_csv).`);
      }
      const delimiterResult = parseDelimiter(rawArgs.delimiter, path);
      if (!delimiterResult.ok) return err("bad_request", delimiterResult.message);
      const stored = await readStoredText(env, manifest, meta);
      if (!stored.ok) return stored.result;
      const parsed = parseCsvDocument(stored.text, delimiterResult.delimiter);
      if (!parsed.ok) return err("bad_request", parsed.message);
      const outcome = editCsv(parsed.doc, {
        addColumns: rawArgs.addColumns,
        updates: rawArgs.updates,
        deleteRows: rawArgs.deleteRows,
        upsert: rawArgs.upsert,
        append: rawArgs.append,
      });
      if (!outcome.ok) return err("bad_request", outcome.message);
      const serialized = serializeCsv(outcome.doc);
      if (serialized === stored.text) {
        return ok({
          name: manifest.name,
          path,
          buildId: manifest.buildId,
          versionId: null,
          unchanged: true,
          delimiter: delimiterResult.delimiter,
          columns: outcome.header,
          rowCount: outcome.doc.rows.length - 1,
          changes: outcome.counts,
          size: meta.size,
          url: fileUrl(origin, manifest.name, path),
        });
      }
      const bytes = new TextEncoder().encode(serialized);
      if (bytes.byteLength === 0) return err("bad_request", "The edit would leave the CSV empty.");
      if (bytes.byteLength > MAX_CSV_BYTES) {
        return err(
          "too_large",
          `The edited CSV would be ${bytes.byteLength} bytes (max ${MAX_CSV_BYTES} for edit_csv).`,
        );
      }
      const applied = await applyFileChanges(env, manifest, identity.email, {
        uploads: [{ path, bytes, contentType: meta.contentType }],
        ifMatch: manifest.buildId,
      });
      if (!applied.ok) return fileChangeError(applied);
      return ok({
        name: applied.manifest.name,
        path,
        buildId: applied.manifest.buildId,
        versionId: applied.versionId,
        delimiter: delimiterResult.delimiter,
        columns: outcome.header,
        rowCount: outcome.doc.rows.length - 1,
        changes: outcome.counts,
        size: bytes.byteLength,
        url: fileUrl(origin, applied.manifest.name, path),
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
        const ifMatch = ifMatchConflict(loaded.manifest, rawArgs.ifMatch);
        if (ifMatch) return ifMatch;
        try {
          applyMetadataPatch(loaded.manifest, metadataPatch);
        } catch (error) {
          if (error instanceof StashError) return err("bad_request", error.message);
          throw error;
        }
        const written = await writeStashManifest(env, loaded.manifest, {
          expectedBuildId: loaded.manifest.buildId,
        });
        if (!written.ok) {
          return err("conflict", "This stache changed since you read it.", {
            ...(written.buildId ? { buildId: written.buildId } : {}),
            ...(written.updatedAt ? { updatedAt: written.updatedAt } : {}),
          });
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

      let expectedIfMatch: string = loaded.manifest.buildId;
      if (rawArgs.ifMatch !== undefined) {
        if (typeof rawArgs.ifMatch !== "string") {
          return err("bad_request", "ifMatch must be a string.");
        }
        expectedIfMatch = rawArgs.ifMatch;
      }
      const applied = await applyFileChanges(env, loaded.manifest, identity.email, {
        uploads,
        deletePaths,
        ifMatch: expectedIfMatch,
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
