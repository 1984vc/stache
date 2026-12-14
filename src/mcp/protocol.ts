import type { Env } from "../env";
import { json, requestOrigin } from "../http";
import { authenticate } from "../auth/identity";
import { mcpCorsHeaders, mcpOptionsResponse } from "../auth/oauth";
import { mcpResourceUrl } from "../auth/oauth-core";
import {
  MCP_RESOURCES,
  MCP_RESOURCE_TEMPLATES,
  MCP_TOOLS,
  callMcpTool,
  readMcpResource,
} from "./tools";

const SUPPORTED_PROTOCOL_VERSIONS = [
  "2025-11-25",
  "2025-06-18",
  "2025-03-26",
  "2024-11-05",
] as const;

const SERVER_INFO = {
  name: "stache",
  version: "0.1.0",
};

const SERVER_INSTRUCTIONS = [
  "stache publishes markdown docs, single-file HTML artifacts, PDFs and small stateful apps at permanent /s/<slug>/ URLs.",
  "Every stache belongs to one space ('me' is your Personal space; team spaces are shared). Call list_spaces or list_staches first to check existing spaces and folders before publishing.",
  "For existing staches use coding-agent-style file tools: glob_files and grep_files to find files, read_file (with offset/limit) to read, edit_file (exact oldString/newString) and write_file to change text files, and query_csv/edit_csv for CSV tables. Pass ifMatch: buildId when you need conflict detection.",
  "Use publish_stache for one-shot creation + upload, update_stache for bulk file/metadata changes, and get_state/patch_state for interactive app state.",
].join(" ");

interface JsonRpcRequest {
  jsonrpc?: unknown;
  id?: string | number | null;
  method?: unknown;
  params?: unknown;
}

function rpcHeaders(extra: Record<string, string> = {}): Record<string, string> {
  return {
    ...mcpCorsHeaders("POST, GET, DELETE, OPTIONS"),
    ...extra,
  };
}

function unauthorizedMcp(origin: string): Response {
  const resourceMetadata = `${origin}/.well-known/oauth-protected-resource/mcp`;
  return json(
    {
      error: "unauthorized",
      message: "Bearer token required. Authenticate via OAuth 2.1 or pass a stache API token.",
    },
    {
      status: 401,
      headers: rpcHeaders({
        "www-authenticate": `Bearer realm="stache", resource_metadata="${resourceMetadata}"`,
      }),
    },
  );
}

function rpcResult(id: string | number | null, result: unknown): Response {
  return json({ jsonrpc: "2.0", id, result }, { status: 200, headers: rpcHeaders() });
}

function rpcError(
  id: string | number | null,
  code: number,
  message: string,
  status = 200,
): Response {
  return json(
    { jsonrpc: "2.0", id, error: { code, message } },
    { status, headers: rpcHeaders() },
  );
}

function negotiateProtocolVersion(requested: unknown): string {
  if (typeof requested === "string") {
    const match = SUPPORTED_PROTOCOL_VERSIONS.find((v) => v === requested);
    if (match) return match;
  }
  return SUPPORTED_PROTOCOL_VERSIONS[0];
}

/**
 * Remote stateless Streamable HTTP MCP endpoint (`/mcp`).
 *
 * - Only authenticates via `Authorization: Bearer …` (OAuth 2.1 `stache_mcp_…`
 *   tokens bound to `<origin>/mcp`, personal `stache_…` tokens, or broker JWTs).
 *   Browser session cookies are deliberately never accepted here.
 * - Unauthenticated `POST`/`GET` returns `401` with RFC 9728 `WWW-Authenticate`
 *   so MCP clients automatically discover OAuth 2.1.
 * - Authenticated `GET`/`DELETE` returns `405` (no server-side session or
 *   unsolicited SSE stream).
 */
export async function handleMcp(request: Request, env: Env): Promise<Response> {
  const method = request.method.toUpperCase();
  if (method === "OPTIONS") {
    return mcpOptionsResponse("POST, GET, DELETE, OPTIONS");
  }

  const origin = requestOrigin(request, env);
  const auth = await authenticate(request, env, {
    allowCookie: false,
    expectedAudience: mcpResourceUrl(origin),
  });

  if (!auth.identity) {
    return unauthorizedMcp(origin);
  }

  if (method === "GET" || method === "DELETE") {
    return json(
      { error: "method_not_allowed", message: "This MCP server uses stateless POST requests." },
      { status: 405, headers: rpcHeaders({ allow: "POST, OPTIONS" }) },
    );
  }

  if (method !== "POST") {
    return json(
      { error: "method_not_allowed" },
      { status: 405, headers: rpcHeaders({ allow: "POST, OPTIONS" }) },
    );
  }

  let body: unknown;
  try {
    const text = await request.text();
    body = JSON.parse(text);
  } catch {
    return rpcError(null, -32700, "Parse error: invalid JSON.", 400);
  }

  if (!body || typeof body !== "object" || Array.isArray(body)) {
    return rpcError(null, -32600, "Invalid Request: expected a JSON-RPC 2.0 object.", 400);
  }

  const msg = body as JsonRpcRequest;
  if (msg.jsonrpc !== "2.0" || typeof msg.method !== "string" || !msg.method) {
    return rpcError(
      typeof msg.id === "string" || typeof msg.id === "number" ? msg.id : null,
      -32600,
      "Invalid Request: jsonrpc '2.0' and method are required.",
      400,
    );
  }

  // Notifications have no `id` and expect HTTP 202 with an empty body.
  const hasId = msg.id !== undefined;
  if (!hasId) {
    return new Response(null, { status: 202, headers: rpcHeaders() });
  }

  const id = typeof msg.id === "string" || typeof msg.id === "number" ? msg.id : null;
  const params =
    msg.params && typeof msg.params === "object" && !Array.isArray(msg.params)
      ? (msg.params as Record<string, unknown>)
      : {};

  switch (msg.method) {
    case "initialize": {
      const protocolVersion = negotiateProtocolVersion(params.protocolVersion);
      return rpcResult(id, {
        protocolVersion,
        capabilities: {
          tools: { listChanged: false },
          resources: { subscribe: false, listChanged: false },
        },
        serverInfo: SERVER_INFO,
        instructions: SERVER_INSTRUCTIONS,
      });
    }

    case "ping":
      return rpcResult(id, {});

    case "tools/list":
      return rpcResult(id, { tools: MCP_TOOLS });

    case "tools/call": {
      const toolName = typeof params.name === "string" ? params.name : "";
      if (!toolName) return rpcError(id, -32602, "Invalid params: tool `name` is required.");
      const rawArgs =
        params.arguments && typeof params.arguments === "object" && !Array.isArray(params.arguments)
          ? (params.arguments as Record<string, unknown>)
          : {};
      try {
        const result = await callMcpTool(env, origin, auth, toolName, rawArgs);
        return rpcResult(id, result);
      } catch (error) {
        console.error("mcp tool error", toolName, error instanceof Error ? error.stack ?? error.message : error);
        return rpcError(id, -32603, "Internal error running tool.");
      }
    }

    case "resources/list":
      return rpcResult(id, { resources: MCP_RESOURCES });

    case "resources/templates/list":
      return rpcResult(id, { resourceTemplates: MCP_RESOURCE_TEMPLATES });

    case "resources/read": {
      const uri = typeof params.uri === "string" ? params.uri : "";
      if (!uri) return rpcError(id, -32602, "Invalid params: resource `uri` is required.");
      const read = await readMcpResource(env, origin, auth, uri);
      if (!read.ok) return rpcError(id, read.code, read.message);
      return rpcResult(id, { contents: read.contents });
    }

    default:
      return rpcError(id, -32601, `Method not found: ${msg.method}`);
  }
}
