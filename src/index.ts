import type { Env } from "./env";
import { json, redirect, requestOrigin, wantsMarkdown } from "./http";
import { AGENT_GUIDE_PATHS, renderAgentGuide } from "./agent-guide";
import { APP_JS } from "./pages/app-js";
import { renderHome } from "./pages/home";
import { errorPage } from "./pages/error";
import { renderTokens } from "./pages/tokens";
import {
  getSession,
  handleCallback,
  handleDevLogin,
  handleLogin,
  handleLogout,
} from "./auth/session";
import { authenticate, createToken, listTokens, revokeToken } from "./auth/identity";
import { loadIndex, loadManifest } from "./manifests";
import { handleStashList, handleStashMeta } from "./api/stashes";
import { handleAudit, handleState } from "./api/state";
import {
  handleCreateStash,
  handleDeleteFile,
  handleDeleteStash,
  handleUpdateStash,
  handleUpload,
} from "./api/upload";
import { handleActivate, handleDevicePoll, handleDeviceStart } from "./api/device";
import { serveStash } from "./serve";
import { SDK_SOURCE } from "./sdk";
import { isAdmin } from "./admin";
import { accessAllows } from "../shared/permissions";
import type { TokenSummary } from "./durable/tokens";

export { StashState } from "./durable/state";
export { TokenStore } from "./durable/tokens";
export { StashRegistry } from "./durable/registry";

const SCRIPT_HEADERS = {
  "content-type": "application/javascript; charset=utf-8",
  "cache-control": "public, max-age=300",
  "x-content-type-options": "nosniff",
};

export default {
  async fetch(request: Request, env: Env, _ctx: ExecutionContext): Promise<Response> {
    const url = new URL(request.url);
    const method = request.method.toUpperCase();

    try {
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

      if (url.pathname === "/assets/app.js") return new Response(APP_JS, { headers: SCRIPT_HEADERS });
      if (url.pathname === "/sdk/v1.js") return new Response(SDK_SOURCE, { headers: SCRIPT_HEADERS });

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
          return errorPage(400, "Bad path", "That stash name is not valid.", null);
        }
        const auth = await authenticate(request, env);
        return serveStash(request, env, name, auth.identity);
      }

      if (url.pathname === "/" && (method === "GET" || method === "HEAD")) {
        // A bare curl/fetch should get the guide; a browser still gets the page.
        if (wantsMarkdown(request, url)) return agentGuideResponse(request, env, method, true);
        const session = await getSession(request, env);
        const index = await loadIndex(env);
        const response = renderHome(index, session);
        response.headers.set("vary", "Accept");
        response.headers.set("link", `<${requestOrigin(request, env)}/llms.txt>; rel="llms"`);
        return response;
      }

      return errorPage(404, "Not found", "That page does not exist.", await getSession(request, env));
    } catch (error) {
      console.error("unhandled", error instanceof Error ? error.stack ?? error.message : error);
      if (url.pathname.startsWith("/api/")) return json({ error: "server_error" }, { status: 500 });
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

  if (method === "GET") {
    return renderTokens(request, env, session, await listTokens(env, session.email));
  }

  let form: FormData;
  try {
    form = await request.formData();
  } catch {
    return renderTokens(request, env, session, await listTokens(env, session.email), null, "Could not read the form.");
  }

  const name = String(form.get("name") ?? "").trim();
  if (name.length > 80) {
    return renderTokens(
      request,
      env,
      session,
      await listTokens(env, session.email),
      null,
      "That name is too long (80 characters max).",
    );
  }

  const requested = Number(form.get("ttl") ?? "604800");
  const ttlSeconds =
    Number.isFinite(requested) && requested > 0 ? Math.min(requested, 90 * 24 * 60 * 60) : null;
  const created = await createToken(env, session, name || "token", ttlSeconds);
  const tokens: TokenSummary[] = await listTokens(env, session.email);
  return renderTokens(request, env, session, tokens, { name: created.summary.name, token: created.token });
}

async function handleRevoke(request: Request, env: Env, id: string): Promise<Response> {
  const session = await getSession(request, env);
  if (!session) return redirect("/auth/login?next=%2Fsettings%2Ftokens");
  await revokeToken(env, session.email, id);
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

  if (parts[1] !== "stashes") return json({ error: "not_found" }, { status: 404 });

  const auth = await authenticate(request, env);

  if (parts.length === 2) {
    if (method === "GET") return handleStashList(env, auth.identity);
    if (method === "POST") return handleCreateStash(request, env, auth);
    return methodNotAllowed("GET, POST");
  }

  const rawName = parts[2] as string;
  let name: string;
  try {
    name = decodeURIComponent(rawName);
  } catch {
    return json({ error: "bad_request", message: "That stash name is not valid." }, { status: 400 });
  }

  if (parts[3] === "files") {
    const pathname = parts.slice(4).join("/");
    if (method === "PUT") return handleUpload(request, env, name, pathname, auth);
    if (method === "DELETE") return handleDeleteFile(request, env, name, pathname, auth);
    return methodNotAllowed("PUT, DELETE");
  }

  const manifest = await loadManifest(env, name);
  if (!manifest) return json({ error: "not_found" }, { status: 404 });

  if (parts.length === 3) {
    if (method === "GET") {
      if (!accessAllows(manifest.access, auth.identity)) {
        return json({ error: "forbidden" }, { status: auth.identity ? 403 : 401 });
      }
      return handleStashMeta(manifest, auth.identity, isAdmin(env, auth.identity));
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

  return json({ error: "not_found" }, { status: 404 });
}
