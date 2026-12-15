import { contentOrigin, isContentHost, type Env } from "./env";
import { isSameOrigin, json, redirect, requestOrigin, wantsHtml, wantsMarkdown } from "./http";
import { AGENT_GUIDE_PATHS, renderAgentGuide } from "./agent-guide";
import { renderCliScript } from "./cli-script";
import { APP_JS } from "./pages/app-js";
import { FRAME_JS, renderStashFrame } from "./pages/frame";
import { unauthorizedStashResponse } from "./pages/gate";
import { renderHome } from "./pages/home";
import { errorPage } from "./pages/error";
import { renderTokens } from "./pages/tokens";
import {
  getSession,
  handleCallback,
  handleDevLogin,
  handleLogin,
  handleLogout,
  sanitizeNext,
} from "./auth/session";
import {
  OPEN_GRANT_TTL_SECONDS,
  VIEW_COOKIE_TTL_SECONDS,
  getSigningSecret,
  readViewCookie,
  serializeViewCookie,
  signViewGrant,
  verifyViewGrant,
} from "./auth/view-grant";
import {
  authenticate,
  createToken,
  listOAuthGrants,
  listTokens,
  revokeOAuthGrant,
  revokeToken,
} from "./auth/identity";
import {
  handleAuthServerMetadata,
  handleOAuthAuthorize,
  handleOAuthRegister,
  handleOAuthRevoke,
  handleOAuthToken,
  handleProtectedResourceMetadata,
  mcpOptionsResponse,
} from "./auth/oauth";
import { handleMcp } from "./mcp/protocol";
import { loadIndex, loadManifest } from "./manifests";
import { ensurePersonalSpace, loadSpace, visibleSpaces } from "./spaces";
import { handleStashList, handleStashMeta } from "./api/stashes";
import { handleCreateSpace, handleDeleteSpace, handleSpaceList, handleUpdateSpace } from "./api/spaces";
import {
  handleSearch,
  handleSearchPage,
  handleSearchStatus,
  handleSearchSync,
} from "./api/search";
import { handleMoveFolder } from "./api/folders";
import { handleAudit, handleState, handleStateWebSocket } from "./api/state";
import {
  handleCreateStash,
  handleDeleteFile,
  handleDeleteStash,
  handleUpdateStash,
  handleUpload,
} from "./api/upload";
import { handleActivate, handleDevicePoll, handleDeviceStart } from "./api/device";
import {
  handleCommentCreate,
  handleCommentDelete,
  handleCommentList,
  handleCommentUpdate,
} from "./api/comments";
import {
  handleVersionCreate,
  handleVersionDelete,
  handleVersionFile,
  handleVersionList,
  handleVersionRestore,
} from "./api/versions";
import { LOCATION_JS, opensFolderView, serveStash } from "./serve";
import { SDK_SOURCE } from "./sdk";
import { isAdmin } from "./admin";
import { canRead, canWrite } from "../shared/permissions";
import type { TokenSummary } from "./durable/tokens";
import type { Identity, Space } from "../shared/types";
import { normalizeFolderPath } from "../shared/folders";
import { EDITOR_CSS, EDITOR_HASH, EDITOR_JS } from "./generated/editor-assets";
import { markdownSourceFile } from "./markdown-publish";
import { runStateBackup } from "./state-backup";
import { stateObjectName, stateStub } from "./clients";
import { signInLabel } from "./site";
import { renderSignInPage } from "./pages/home";

export { StashState } from "./durable/state";
export { TokenStore } from "./durable/tokens";
export { StashRegistry } from "./durable/registry";

const SCRIPT_HEADERS = {
  "content-type": "application/javascript; charset=utf-8",
  "cache-control": "public, max-age=300",
  "x-content-type-options": "nosniff",
};

/** The editor bundle is content-hashed, so it is immutable for a year. */
const MODULE_HEADERS = {
  "content-type": "application/javascript; charset=utf-8",
  "cache-control": "public, max-age=31536000, immutable",
  "x-content-type-options": "nosniff",
  "access-control-allow-origin": "*",
};

const STYLE_HEADERS = {
  "content-type": "text/css; charset=utf-8",
  "cache-control": "public, max-age=31536000, immutable",
  "x-content-type-options": "nosniff",
  "access-control-allow-origin": "*",
};

export default {
  async scheduled(_controller: ScheduledController, env: Env, _ctx: ExecutionContext): Promise<void> {
    const summary = await runStateBackup(env);
    console.log("state backup", JSON.stringify(summary));
  },

  async fetch(request: Request, env: Env, _ctx: ExecutionContext): Promise<Response> {
    const url = new URL(request.url);
    const method = request.method.toUpperCase();

    try {
      if (isContentHost(request, env)) {
        return await handleContentHost(request, env, url, method);
      }

      if (url.pathname === "/health") {
        return json({ ok: true, service: "stache", environment: env.ENVIRONMENT });
      }

      if (AGENT_GUIDE_PATHS.has(url.pathname)) {
        if (method !== "GET" && method !== "HEAD") return methodNotAllowed("GET, HEAD");
        return agentGuideResponse(request, env, method);
      }

      if (url.pathname === "/robots.txt") {
        if (method !== "GET" && method !== "HEAD") return methodNotAllowed("GET, HEAD");
        return robotsResponse(request, env, method);
      }

      if (url.pathname === "/cli") {
        if (method !== "GET" && method !== "HEAD") return methodNotAllowed("GET, HEAD");
        return cliResponse(request, env, method);
      }

      if (url.pathname === "/assets/app.js") return new Response(APP_JS, { headers: SCRIPT_HEADERS });
      if (url.pathname === "/assets/frame.js") return new Response(FRAME_JS, { headers: SCRIPT_HEADERS });
      if (url.pathname === "/assets/location.js") return new Response(LOCATION_JS, { headers: SCRIPT_HEADERS });
      if (url.pathname === "/sdk/v1.js") return new Response(SDK_SOURCE, { headers: SCRIPT_HEADERS });
      if (url.pathname === `/assets/editor.${EDITOR_HASH}.js`) {
        return new Response(EDITOR_JS, { headers: MODULE_HEADERS });
      }
      if (url.pathname === `/assets/editor.${EDITOR_HASH}.css`) {
        return new Response(EDITOR_CSS, { headers: STYLE_HEADERS });
      }

      if (
        url.pathname === "/.well-known/oauth-protected-resource" ||
        url.pathname === "/.well-known/oauth-protected-resource/mcp"
      ) {
        if (method === "OPTIONS") return mcpOptionsResponse("GET, HEAD, OPTIONS");
        if (method !== "GET" && method !== "HEAD") return methodNotAllowed("GET, HEAD, OPTIONS");
        return handleProtectedResourceMetadata(request, env);
      }
      if (url.pathname === "/.well-known/oauth-authorization-server") {
        if (method === "OPTIONS") return mcpOptionsResponse("GET, HEAD, OPTIONS");
        if (method !== "GET" && method !== "HEAD") return methodNotAllowed("GET, HEAD, OPTIONS");
        return handleAuthServerMetadata(request, env);
      }

      if (url.pathname === "/oauth/register") {
        if (method === "OPTIONS") return mcpOptionsResponse("POST, OPTIONS");
        if (method !== "POST") return methodNotAllowed("POST, OPTIONS");
        return handleOAuthRegister(request, env);
      }
      if (url.pathname === "/oauth/authorize") {
        if (method !== "GET" && method !== "POST") return methodNotAllowed("GET, POST");
        return handleOAuthAuthorize(request, env, method);
      }
      if (url.pathname === "/oauth/token") {
        if (method === "OPTIONS") return mcpOptionsResponse("POST, OPTIONS");
        if (method !== "POST") return methodNotAllowed("POST, OPTIONS");
        return handleOAuthToken(request, env);
      }
      if (url.pathname === "/oauth/revoke") {
        if (method === "OPTIONS") return mcpOptionsResponse("POST, OPTIONS");
        if (method !== "POST") return methodNotAllowed("POST, OPTIONS");
        return handleOAuthRevoke(request, env);
      }

      if (url.pathname === "/mcp") {
        return await handleMcp(request, env);
      }

      if (url.pathname === "/auth/login" && method === "GET") return handleLogin(request, env);
      if (url.pathname === "/auth/callback" && method === "GET") return handleCallback(request, env);
      if (url.pathname === "/auth/logout" && (method === "GET" || method === "POST")) {
        return handleLogout(request, env);
      }
      if (url.pathname === "/dev/login" && method === "GET") return handleDevLogin(request, env);

      if (url.pathname === "/activate") {
        if (method !== "GET" && method !== "POST") return methodNotAllowed("GET, POST");
        return handleActivate(request, env, method);
      }

      if (url.pathname === "/settings/tokens") {
        if (method !== "GET" && method !== "POST") return methodNotAllowed("GET, POST");
        return handleTokens(request, env, method);
      }
      const revoke = url.pathname.match(/^\/settings\/tokens\/([a-f0-9]{64})\/revoke$/);
      if (revoke && method === "POST") return handleRevoke(request, env, revoke[1] as string);
      const revokeOAuth = url.pathname.match(/^\/settings\/tokens\/oauth\/([A-Za-z0-9_-]{8,64})\/revoke$/);
      if (revokeOAuth && method === "POST") {
        return handleRevokeOAuth(request, env, revokeOAuth[1] as string);
      }

      if (url.pathname.startsWith("/api/")) return await handleApi(request, env);

      if (url.pathname === "/s" || url.pathname === "/s/") return redirect("/");
      if (url.pathname.startsWith("/s/")) {
        const rest = url.pathname.slice(3);
        const slash = rest.indexOf("/");
        const rawName = slash === -1 ? rest : rest.slice(0, slash);
        if (method !== "GET" && method !== "HEAD") return methodNotAllowed("GET, HEAD");
        if (slash === -1) {
          return redirect(`/s/${rawName}/${url.search}`, { status: 308 });
        }
        let name: string;
        try {
          name = decodeURIComponent(rawName);
        } catch {
          return errorPage(400, "Bad path", "That stache name is not valid.", null);
        }
        const auth = await authenticate(request, env);
        if (shouldServeFrame(request, url, method)) {
          return await handleStashFrame(request, env, url, name, auth.identity);
        }
        return serveStash(request, env, name, auth.identity, { frameAncestor: "'self'" });
      }

      if (url.pathname === "/search" && (method === "GET" || method === "HEAD")) {
        const session = await getSession(request, env);
        if (!session) {
          return redirect(`/auth/login?next=${encodeURIComponent(url.pathname + url.search)}`);
        }
        if (!isAdmin(env, session)) {
          return errorPage(403, "Not allowed", "Search is available to admins only.", session);
        }
        const response = await handleSearchPage(request, env, session);
        response.headers.set("vary", "Accept");
        return response;
      }

      if (url.pathname === "/" && (method === "GET" || method === "HEAD")) {
        // A bare curl/fetch should get the guide; a browser still gets the page.
        if (wantsMarkdown(request, url)) return agentGuideResponse(request, env, method, true);
        const session = await getSession(request, env);
        if (!session) {
          const response = renderSignInPage(signInLabel(env));
          response.headers.set("vary", "Accept");
          return response;
        }
        const folderParam = url.searchParams.get("folder");
        const folder = folderParam === null ? "" : normalizeFolderPath(folderParam);
        if (folder === null) {
          return errorPage(400, "Bad folder", "That folder path is not valid.", session);
        }
        const admin = isAdmin(env, session);
        if (admin) {
          try {
            await ensurePersonalSpace(env, session);
          } catch (error) {
            console.error("personal space provisioning failed", error instanceof Error ? error.message : error);
          }
        }
        const spaces = await visibleSpaces(env, session, admin);
        const spaceParam = url.searchParams.get("space");
        let current: Space | null = null;
        if (spaceParam) {
          current = spaces.find((space) => space.id === spaceParam) ?? null;
          if (!current) {
            return errorPage(404, "No such space", "That space does not exist or you cannot see it.", session);
          }
        }
        const index = await loadIndex(env);
        const response = renderHome(index, session, admin, folder, {
          spaces,
          space: current?.id ?? null,
        });
        response.headers.set("vary", "Accept");
        response.headers.set("link", `<${requestOrigin(request, env)}/llms.txt>; rel="llms"`);
        return response;
      }

      return errorPage(404, "Not found", "That page does not exist.", await getSession(request, env));
    } catch (error) {
      console.error("unhandled", error instanceof Error ? error.stack ?? error.message : error);
      if (
        url.pathname.startsWith("/api/") ||
        url.pathname === "/mcp" ||
        url.pathname.startsWith("/oauth/")
      ) {
        return json({ error: "server_error" }, { status: 500 });
      }
      return errorPage(500, "Something broke", "The server hit an unexpected error.", null);
    }
  },
} satisfies ExportedHandler<Env>;

function methodNotAllowed(allow: string): Response {
  return json({ error: "method_not_allowed" }, { status: 405, headers: { allow } });
}

function agentGuideResponse(
  request: Request,
  env: Env,
  method: string,
  vary = false,
): Response {
  const origin = requestOrigin(request, env);
  const headers = new Headers({
    "content-type": "text/markdown; charset=utf-8",
    "cache-control": "public, max-age=300",
    "access-control-allow-origin": "*",
    "x-content-type-options": "nosniff",
  });
  if (vary) headers.set("vary", "Accept");
  return new Response(method === "HEAD" ? null : renderAgentGuide(origin), { headers });
}

function cliResponse(request: Request, env: Env, method: string): Response {
  const origin = requestOrigin(request, env);
  return new Response(method === "HEAD" ? null : renderCliScript(origin), {
    headers: {
      "content-type": "text/plain; charset=utf-8",
      "cache-control": "public, max-age=300",
      "access-control-allow-origin": "*",
      "x-content-type-options": "nosniff",
    },
  });
}

function robotsResponse(request: Request, env: Env, method: string): Response {
  const origin = requestOrigin(request, env);
  const body = [
    "User-agent: *",
    "Allow: /",
    "",
    `# Agent guide (markdown): ${origin}/llms.txt`,
    "",
  ].join("\n");
  return new Response(method === "HEAD" ? null : body, {
    headers: {
      "content-type": "text/plain; charset=utf-8",
      "cache-control": "public, max-age=300",
    },
  });
}

async function handleTokens(request: Request, env: Env, method: string): Promise<Response> {
  const session = await getSession(request, env);
  if (!session) return redirect("/auth/login?next=%2Fsettings%2Ftokens");

  const loadAll = async () =>
    Promise.all([listTokens(env, session.email), listOAuthGrants(env, session.email)]);

  if (method === "GET") {
    const [tokens, grants] = await loadAll();
    return renderTokens(request, env, session, tokens, null, null, grants);
  }

  let form: FormData;
  try {
    form = await request.formData();
  } catch {
    const [tokens, grants] = await loadAll();
    return renderTokens(request, env, session, tokens, null, "Could not read the form.", grants);
  }

  const name = String(form.get("name") ?? "").trim();
  if (name.length > 80) {
    const [tokens, grants] = await loadAll();
    return renderTokens(
      request,
      env,
      session,
      tokens,
      null,
      "That name is too long (80 characters max).",
      grants,
    );
  }

  const requested = Number(form.get("ttl") ?? "2592000");
  const ttlSeconds =
    Number.isFinite(requested) && requested > 0 ? Math.min(requested, 90 * 24 * 60 * 60) : null;
  const created = await createToken(env, session, name || "token", ttlSeconds);
  const [tokens, grants] = await loadAll();
  return renderTokens(
    request,
    env,
    session,
    tokens,
    { name: created.summary.name, token: created.token },
    null,
    grants,
  );
}

async function handleRevoke(request: Request, env: Env, id: string): Promise<Response> {
  const session = await getSession(request, env);
  if (!session) return redirect("/auth/login?next=%2Fsettings%2Ftokens");
  if (!isSameOrigin(request, env)) {
    return errorPage(403, "Cross-origin request blocked", "Revoke tokens from stache directly.", session);
  }
  await revokeToken(env, session.email, id);
  return redirect("/settings/tokens");
}

async function handleRevokeOAuth(request: Request, env: Env, grantId: string): Promise<Response> {
  const session = await getSession(request, env);
  if (!session) return redirect("/auth/login?next=%2Fsettings%2Ftokens");
  if (!isSameOrigin(request, env)) {
    return errorPage(403, "Cross-origin request blocked", "Revoke MCP clients from stache directly.", session);
  }
  await revokeOAuthGrant(env, session.email, grantId);
  return redirect("/settings/tokens");
}

async function handleApi(request: Request, env: Env): Promise<Response> {
  const url = new URL(request.url);
  const parts = url.pathname.split("/").filter(Boolean);
  const method = request.method.toUpperCase();

  // Device authorization predates the bearer token it mints; no identity yet.
  if (parts[1] === "auth") {
    if (parts[2] === "device") {
      if (parts.length === 3 && method === "POST") return handleDeviceStart(request, env);
      if (parts.length === 4 && parts[3] === "token" && method === "POST") return handleDevicePoll(request, env);
    }
    return json({ error: "not_found" }, { status: 404 });
  }

  const auth = await authenticate(request, env);

  if (parts[1] === "me" && parts.length === 2) {
    if (method !== "GET") return methodNotAllowed("GET");
    const identity = auth.identity;
    return json({
      signedIn: Boolean(identity),
      viewer: identity
        ? {
            email: identity.email,
            name: identity.name ?? null,
            picture: identity.picture ?? null,
            roles: identity.roles ?? {},
          }
        : null,
    });
  }

  if (parts[1] === "search" && parts.length === 2) {
    if (method === "GET") return handleSearch(request, env, auth);
    return methodNotAllowed("GET");
  }

  if (parts[1] === "spaces") {
    if (parts.length === 2) {
      if (method === "GET") return handleSpaceList(env, auth);
      if (method === "POST") return handleCreateSpace(request, env, auth);
      return methodNotAllowed("GET, POST");
    }
    if (parts.length === 4 && parts[3] === "search") {
      if (method === "GET") return handleSearchStatus(request, env, parts[2] as string, auth);
      return methodNotAllowed("GET");
    }
    if (parts.length === 5 && parts[3] === "search" && parts[4] === "sync") {
      if (method === "POST") return handleSearchSync(request, env, parts[2] as string, auth);
      return methodNotAllowed("POST");
    }
    if (parts.length === 3) {
      if (method === "PATCH") return handleUpdateSpace(request, env, parts[2] as string, auth);
      if (method === "DELETE") return handleDeleteSpace(request, env, parts[2] as string, auth);
      return methodNotAllowed("PATCH, DELETE");
    }
    return json({ error: "not_found" }, { status: 404 });
  }

  if (parts[1] === "folders" && parts.length === 3 && parts[2] === "move" && method === "POST") {
    return handleMoveFolder(request, env, auth);
  }

  if (parts[1] !== "stashes" && parts[1] !== "staches") {
    return json({ error: "not_found" }, { status: 404 });
  }

  if (parts.length === 2) {
    if (method === "GET") {
      return handleStashList(env, auth.identity, url.searchParams.get("folder"), url.searchParams.get("space"));
    }
    if (method === "POST") return handleCreateStash(request, env, auth);
    return methodNotAllowed("GET, POST");
  }

  const rawName = parts[2] as string;
  let name: string;
  try {
    name = decodeURIComponent(rawName);
  } catch {
    return json({ error: "bad_request", message: "That stache name is not valid." }, { status: 400 });
  }

  if (parts[3] === "collab") {
    if (parts.length === 4 && method === "GET") return handleCollab(request, env, name, auth);
    if (parts.length === 5 && parts[4] === "flush" && method === "POST") {
      return handleCollabFlush(request, env, name, auth);
    }
    return methodNotAllowed("GET, POST");
  }

  if (parts[3] === "files") {
    const pathname = parts.slice(4).join("/");
    if (method === "PUT") return handleUpload(request, env, name, pathname, auth);
    if (method === "DELETE") return handleDeleteFile(request, env, name, pathname, auth);
    return methodNotAllowed("PUT, DELETE");
  }

  if (parts[3] === "comments") {
    if (parts.length === 4) {
      if (method === "GET") return handleCommentList(request, env, name, auth.identity);
      if (method === "POST") return handleCommentCreate(request, env, name, auth);
      return methodNotAllowed("GET, POST");
    }
    if (parts.length === 5) {
      if (method === "PATCH") return handleCommentUpdate(request, env, name, parts[4] as string, auth);
      if (method === "DELETE") return handleCommentDelete(request, env, name, parts[4] as string, auth);
      return methodNotAllowed("PATCH, DELETE");
    }
    return json({ error: "not_found" }, { status: 404 });
  }

  if (parts[3] === "versions") {
    if (parts.length === 4) {
      if (method === "GET") return handleVersionList(request, env, name, auth.identity);
      if (method === "POST") return handleVersionCreate(request, env, name, auth);
      return methodNotAllowed("GET, POST");
    }
    if (parts.length === 6 && parts[5] === "restore") {
      if (method !== "POST") return methodNotAllowed("POST");
      return handleVersionRestore(request, env, name, parts[4] as string, auth);
    }
    if (parts.length >= 7 && parts[5] === "files") {
      if (method !== "GET") return methodNotAllowed("GET");
      return handleVersionFile(
        request,
        env,
        name,
        parts[4] as string,
        parts.slice(6).join("/"),
        auth.identity,
      );
    }
    if (parts.length === 5) {
      if (method !== "DELETE") return methodNotAllowed("DELETE");
      return handleVersionDelete(request, env, name, parts[4] as string, auth);
    }
    return json({ error: "not_found" }, { status: 404 });
  }

  const manifest = await loadManifest(env, name);
  if (!manifest) return json({ error: "not_found" }, { status: 404 });
  const space = await loadSpace(env, manifest.space);
  if (!space) return json({ error: "not_found" }, { status: 404 });

  if (parts.length === 3) {
    if (method === "GET") {
      if (!canRead(manifest, space, auth.identity, isAdmin(env, auth.identity))) {
        return json({ error: "forbidden" }, { status: auth.identity ? 403 : 401 });
      }
      return handleStashMeta(manifest, space, auth.identity, isAdmin(env, auth.identity));
    }
    if (method === "PATCH") return handleUpdateStash(request, env, name, auth);
    if (method === "DELETE") return handleDeleteStash(request, env, name, auth);
    return methodNotAllowed("GET, PATCH, DELETE");
  }

  if (parts[3] !== "state") return json({ error: "not_found" }, { status: 404 });
  if (parts.length === 4) return handleState(request, env, name, auth.identity, auth.via);
  if (parts.length === 5 && parts[4] === "audit") {
    if (method !== "GET") return methodNotAllowed("GET");
    return handleAudit(request, env, name, auth.identity);
  }
  if (parts.length === 5 && parts[4] === "ws") {
    if (method !== "GET") return methodNotAllowed("GET");
    return handleStateWebSocket(request, env, name, auth.identity);
  }

  return json({ error: "not_found" }, { status: 404 });
}

function shouldServeFrame(request: Request, url: URL, method: string): boolean {
  if (method !== "GET") return false;
  if (url.searchParams.get("raw") === "1") return false;
  if (request.headers.has("authorization")) return false;
  if (request.headers.get("sec-fetch-dest") === "iframe") return false;
  return wantsHtml(request);
}

/**
 * GET /api/staches/<name>/collab — the collaborative editing socket.
 *
 * Admin-only in v1. The Worker authenticates, checks the origin (a cookie-backed
 * socket must not be openable cross-site), then hands the upgrade to the
 * stache's Durable Object with the markdown source it should seed from.
 */
async function handleCollab(
  request: Request,
  env: Env,
  name: string,
  auth: Awaited<ReturnType<typeof authenticate>>,
): Promise<Response> {
  if ((request.headers.get("upgrade") ?? "").toLowerCase() !== "websocket") {
    return json(
      { error: "upgrade_required", message: "This endpoint only speaks WebSocket." },
      { status: 426, headers: { upgrade: "websocket" } },
    );
  }
  if (!auth.identity) {
    return json({ error: "unauthorized", message: "Sign in to edit this stache." }, { status: 401 });
  }
  if (!isAdmin(env, auth.identity)) {
    return json(
      { error: "forbidden", message: "Only stache admins can edit markdown right now." },
      { status: 403 },
    );
  }
  if (auth.via !== "bearer" && !isSameOrigin(request, env)) {
    return json({ error: "forbidden", message: "Cross-origin edit socket." }, { status: 403 });
  }

  const manifest = await loadManifest(env, name);
  if (!manifest) return json({ error: "not_found" }, { status: 404 });
  const space = await loadSpace(env, manifest.space);
  if (!space) return json({ error: "not_found" }, { status: 404 });
  if (!canWrite(space, auth.identity, isAdmin(env, auth.identity))) {
    return json({ error: "forbidden", message: "You cannot edit staches in this space." }, { status: 403 });
  }
  const markdownFiles = manifest.files.filter((file) => /\.(md|markdown)$/i.test(file.path));
  if (manifest.kind !== "markdown" && manifest.kind !== "collection") {
    return json(
      { error: "unsupported", message: "Only markdown staches have an editor." },
      { status: 400 },
    );
  }
  // Collections may hold several docs. The shell can request a specific source
  // path; otherwise fall back to the single unambiguous source.
  const requestedPath = new URL(request.url).searchParams.get("path") ?? "";
  const requested =
    requestedPath && markdownFiles.some((file) => file.path === requestedPath)
      ? markdownFiles.find((file) => file.path === requestedPath)
      : undefined;
  const source = requested ?? markdownSourceFile(manifest);
  if (!source) {
    return json(
      { error: "unsupported", message: "This stache has no markdown source file." },
      { status: 400 },
    );
  }

  const forwarded = new Request(request);
  forwarded.headers.delete("cookie");
  forwarded.headers.delete("authorization");
  forwarded.headers.set("x-stache-name", name);
  forwarded.headers.set("x-stache-source-path", source.path);
  forwarded.headers.set("x-stache-source-sha", source.sha256);
  forwarded.headers.set("x-stache-actor-email", auth.identity.email);
  forwarded.headers.set("x-stache-actor-name", auth.identity.name ?? auth.identity.email);

  return env.STASH_STATE.get(env.STASH_STATE.idFromName(stateObjectName(name))).fetch(forwarded);
}

/**
 * POST /api/staches/<name>/collab/flush — write the pending draft to R2 now.
 *
 * The editor calls this when "Done" is clicked so the iframe reload shows the
 * saved document instead of racing the alarm.
 */
async function handleCollabFlush(
  request: Request,
  env: Env,
  name: string,
  auth: Awaited<ReturnType<typeof authenticate>>,
): Promise<Response> {
  if (!auth.identity) return json({ error: "unauthorized" }, { status: 401 });
  if (!isAdmin(env, auth.identity)) {
    return json({ error: "forbidden", message: "Only stache admins can edit." }, { status: 403 });
  }
  if (auth.via !== "bearer") {
    if (!isSameOrigin(request, env) || request.headers.get("x-stache-csrf") !== "1") {
      return json(
        { error: "forbidden", message: "Cross-origin or missing CSRF header." },
        { status: 403 },
      );
    }
  }
  try {
    const result = await stateStub(env, name).flushCollab();
    return json(result);
  } catch (error) {
    return json(
      {
        ok: false,
        message: error instanceof Error ? error.message : "flush failed",
      },
      { status: 502 },
    );
  }
}

async function handleStashFrame(
  request: Request,
  env: Env,
  url: URL,
  name: string,
  session: Identity | null,
): Promise<Response> {
  const manifest = await loadManifest(env, name);
  if (!manifest) {
    return errorPage(404, "No such stache", `There is no stache named “${name}”.`, session);
  }
  const space = await loadSpace(env, manifest.space);
  if (!space) {
    return errorPage(404, "No such stache", `There is no stache named “${name}”.`, session);
  }

  if (!canRead(manifest, space, session, isAdmin(env, session))) {
    if (!session) {
      return unauthorizedStashResponse({
        request,
        manifest,
        origin: requestOrigin(request, env),
        targetPath: url.pathname + url.search,
        loginLabel: signInLabel(env),
      });
    }
    return errorPage(
      403,
      "Not allowed",
      `You are signed in as ${session.email}, but this stache does not grant you access.`,
      session,
    );
  }

  const publicOrigin = requestOrigin(request, env);
  const canonicalUrl = `${publicOrigin}/s/${encodeURIComponent(name)}/`;
  const externalContent = contentOrigin(env);

  let iframeSrc: string;
  let frameOrigin: string;
  let directUrl: string;

  if (externalContent) {
    frameOrigin = externalContent;
    directUrl = `${externalContent}${url.pathname}${url.search}`;
    if (manifest.access.public || !session) {
      iframeSrc = directUrl;
    } else {
      const secret = await getSigningSecret(env);
      const token = await signViewGrant(
        {
          v: 1,
          kind: "open",
          stash: name,
          identity: session,
          exp: Math.floor(Date.now() / 1000) + OPEN_GRANT_TTL_SECONDS,
        },
        secret,
      );
      iframeSrc = `${externalContent}/_open?t=${encodeURIComponent(token)}&next=${encodeURIComponent(
        url.pathname + url.search,
      )}`;
    }
  } else {
    frameOrigin = publicOrigin;
    iframeSrc = `${url.pathname}${url.search}`;
    const rawUrl = new URL(url.toString());
    rawUrl.searchParams.set("raw", "1");
    directUrl = `${rawUrl.pathname}${rawUrl.search}`;
  }

  return renderStashFrame({
    manifest,
    space,
    session,
    admin: isAdmin(env, session),
    iframeSrc,
    frameOrigin,
    directUrl,
    canonicalUrl,
    listing: opensFolderView(manifest, url.pathname, url.search),
  });
}

async function handleContentHost(
  request: Request,
  env: Env,
  url: URL,
  method: string,
): Promise<Response> {
  const shellOrigin = env.PUBLIC_ORIGIN?.replace(/\/+$/, "") || "";

  if (url.pathname === "/health") {
    return json({ ok: true, service: "stache-content", environment: env.ENVIRONMENT });
  }

  if (url.pathname === "/sdk/v1.js") {
    return new Response(SDK_SOURCE, { headers: SCRIPT_HEADERS });
  }

  if (url.pathname === "/assets/location.js") {
    return new Response(LOCATION_JS, { headers: SCRIPT_HEADERS });
  }

  // Signed handoff from the shell: verifies the short-lived open grant, sets a
  // stash-scoped HttpOnly cookie on /s/<name>/, and redirects to the content.
  if (url.pathname === "/_open" && method === "GET") {
    const token = url.searchParams.get("t") ?? "";
    const next = sanitizeNext(url.searchParams.get("next"));
    const secret = await getSigningSecret(env);
    const grant = token ? await verifyViewGrant(token, secret, "open") : null;
    if (!grant) {
      return errorPage(403, "Expired link", "That preview link expired. Reload the page to open it again.", null);
    }
    const prefix = `/s/${encodeURIComponent(grant.stash)}/`;
    const rawPrefix = `/s/${grant.stash}/`;
    const target = next && (next.startsWith(prefix) || next.startsWith(rawPrefix)) ? next : prefix;
    const viewToken = await signViewGrant(
      {
        v: 1,
        kind: "view",
        stash: grant.stash,
        identity: grant.identity,
        exp: Math.floor(Date.now() / 1000) + VIEW_COOKIE_TTL_SECONDS,
      },
      secret,
    );
    return redirect(target, {
      status: 302,
      headers: {
        "set-cookie": serializeViewCookie(env, grant.stash, viewToken, VIEW_COOKIE_TTL_SECONDS),
      },
    });
  }

  if (url.pathname === "/" && shellOrigin) {
    return redirect(`${shellOrigin}/`, { status: 302 });
  }

  if (url.pathname.startsWith("/s/")) {
    const rest = url.pathname.slice(3);
    const slash = rest.indexOf("/");
    const rawName = slash === -1 ? rest : rest.slice(0, slash);
    if (method !== "GET" && method !== "HEAD") return methodNotAllowed("GET, HEAD");
    if (slash === -1) {
      return redirect(`/s/${rawName}/${url.search}`, { status: 308 });
    }
    let name: string;
    try {
      name = decodeURIComponent(rawName);
    } catch {
      return errorPage(400, "Bad path", "That stache name is not valid.", null);
    }
    const viewIdentity = await readViewCookie(request, env, name);
    const identity = viewIdentity ?? (request.headers.has("authorization") ? (await authenticate(request, env)).identity : null);
    return serveStash(request, env, name, identity, {
      frameAncestor: shellOrigin || "'self'",
      shellOrigin: shellOrigin || undefined,
    });
  }

  return errorPage(404, "Not found", "That page does not exist.", null);
}
