import type { Env } from "../env";
import { isSameOrigin, json, redirect, requestOrigin } from "../http";
import { getSession } from "./session";
import { isAdmin } from "../admin";
import { tokenStub } from "../clients";
import { errorPage } from "../pages/error";
import { renderOAuthConsent } from "../pages/oauth-consent";
import {
  OAUTH_SCOPES,
  defaultClientName,
  isValidCodeChallenge,
  isValidCodeVerifier,
  mcpResourceUrl,
  normalizeRequestedScope,
  parseBasicAuth,
  validateRedirectUri,
  validateResourceIndicator,
} from "./oauth-core";

export function mcpCorsHeaders(methods = "GET, POST, OPTIONS"): Record<string, string> {
  return {
    "access-control-allow-origin": "*",
    "access-control-allow-methods": methods,
    "access-control-allow-headers":
      "Authorization, Content-Type, Accept, MCP-Protocol-Version, Mcp-Session-Id",
    "access-control-expose-headers": "WWW-Authenticate, Mcp-Session-Id",
    "access-control-max-age": "86400",
  };
}

export function mcpOptionsResponse(methods = "GET, POST, OPTIONS"): Response {
  return new Response(null, { status: 204, headers: mcpCorsHeaders(methods) });
}

function oauthJson(value: unknown, status = 200, methods = "GET, POST, OPTIONS"): Response {
  return json(value, { status, headers: mcpCorsHeaders(methods) });
}

function oauthError(error: string, description: string, status = 400): Response {
  return oauthJson({ error, error_description: description }, status, "POST, OPTIONS");
}

function redirectWithParams(base: string, params: Record<string, string | null | undefined>): Response {
  const target = new URL(base);
  for (const [key, value] of Object.entries(params)) {
    if (value !== null && value !== undefined && value !== "") {
      target.searchParams.set(key, value);
    }
  }
  return redirect(target.toString());
}

/**
 * RFC 9728 OAuth Protected Resource Metadata for `/mcp`.
 * Served at both `/.well-known/oauth-protected-resource/mcp` and
 * `/.well-known/oauth-protected-resource`.
 */
export function handleProtectedResourceMetadata(request: Request, env: Env): Response {
  const origin = requestOrigin(request, env);
  return oauthJson(
    {
      resource: mcpResourceUrl(origin),
      authorization_servers: [origin],
      bearer_methods_supported: ["header"],
      scopes_supported: [...OAUTH_SCOPES],
    },
    200,
    "GET, HEAD, OPTIONS",
  );
}

/** RFC 8414 OAuth 2.0 Authorization Server Metadata. */
export function handleAuthServerMetadata(request: Request, env: Env): Response {
  const origin = requestOrigin(request, env);
  return oauthJson(
    {
      issuer: origin,
      authorization_endpoint: `${origin}/oauth/authorize`,
      token_endpoint: `${origin}/oauth/token`,
      registration_endpoint: `${origin}/oauth/register`,
      revocation_endpoint: `${origin}/oauth/revoke`,
      response_types_supported: ["code"],
      grant_types_supported: ["authorization_code", "refresh_token"],
      token_endpoint_auth_methods_supported: ["none", "client_secret_post", "client_secret_basic"],
      code_challenge_methods_supported: ["S256"],
      scopes_supported: [...OAUTH_SCOPES],
    },
    200,
    "GET, HEAD, OPTIONS",
  );
}

/** POST /oauth/register — RFC 7591 Dynamic Client Registration. */
export async function handleOAuthRegister(request: Request, env: Env): Promise<Response> {
  const text = await request.text();
  if (new TextEncoder().encode(text).byteLength > 16 * 1024) {
    return oauthError("invalid_client_metadata", "Registration body is too large.");
  }
  let parsed: unknown;
  try {
    parsed = JSON.parse(text);
  } catch {
    return oauthError("invalid_client_metadata", "Registration body must be valid JSON.");
  }
  if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) {
    return oauthError("invalid_client_metadata", "Registration body must be a JSON object.");
  }
  const body = parsed as Record<string, unknown>;

  if (!Array.isArray(body.redirect_uris) || body.redirect_uris.length === 0 || body.redirect_uris.length > 10) {
    return oauthError(
      "invalid_redirect_uri",
      "redirect_uris must be a non-empty array of at most 10 URIs.",
    );
  }
  const redirectUris: string[] = [];
  for (const raw of body.redirect_uris) {
    const valid = validateRedirectUri(raw);
    if (!valid) {
      return oauthError(
        "invalid_redirect_uri",
        "Each redirect_uri must use https, loopback http, or a safe native app scheme without fragments.",
      );
    }
    if (!redirectUris.includes(valid)) redirectUris.push(valid);
  }

  const rawMethod =
    typeof body.token_endpoint_auth_method === "string" ? body.token_endpoint_auth_method.trim() : "none";
  if (
    rawMethod !== "none" &&
    rawMethod !== "client_secret_post" &&
    rawMethod !== "client_secret_basic"
  ) {
    return oauthError(
      "invalid_client_metadata",
      "token_endpoint_auth_method must be none, client_secret_post, or client_secret_basic.",
    );
  }

  const rawName = typeof body.client_name === "string" ? body.client_name.trim() : "";
  const clientName = (rawName || defaultClientName(redirectUris)).slice(0, 120);

  const registered = await tokenStub(env).registerOAuthClient({
    clientName,
    redirectUris,
    tokenEndpointAuthMethod: rawMethod,
  });

  const issuedAt = Math.floor(Date.parse(registered.client.createdAt) / 1000);
  const responseBody: Record<string, unknown> = {
    client_id: registered.client.clientId,
    client_id_issued_at: issuedAt,
    client_name: registered.client.clientName,
    redirect_uris: registered.client.redirectUris,
    grant_types: ["authorization_code", "refresh_token"],
    response_types: ["code"],
    token_endpoint_auth_method: registered.client.tokenEndpointAuthMethod,
  };
  if (registered.clientSecret) {
    responseBody.client_secret = registered.clientSecret;
    responseBody.client_secret_expires_at = 0;
  }

  return oauthJson(responseBody, 201, "POST, OPTIONS");
}

/** GET/POST /oauth/authorize — OAuth 2.1 Authorization Code + PKCE consent flow. */
export async function handleOAuthAuthorize(
  request: Request,
  env: Env,
  method: string,
): Promise<Response> {
  const origin = requestOrigin(request, env);
  const url = new URL(request.url);
  const store = tokenStub(env);

  if (method === "POST") {
    const session = await getSession(request, env);
    if (!session) {
      return errorPage(401, "Sign in required", "Your browser session expired. Start again from your MCP client.", null);
    }
    if (!isSameOrigin(request, env)) {
      return errorPage(
        403,
        "Cross-origin approval blocked",
        "Approve MCP clients directly from stache.",
        session,
      );
    }

    let form: FormData;
    try {
      form = await request.formData();
    } catch {
      return errorPage(400, "Bad request", "Could not read the approval form.", session);
    }

    const reqId = String(form.get("req") ?? "").trim();
    const decision = String(form.get("decision") ?? "").trim();
    const pending = await store.consumeOAuthRequest(reqId);
    if (!pending) {
      return errorPage(
        400,
        "Authorization expired",
        "That sign-in request expired or was already used. Start again from your MCP client.",
        session,
      );
    }

    if (decision !== "approve") {
      return redirectWithParams(pending.redirectUri, {
        error: "access_denied",
        error_description: "The user denied access.",
        state: pending.state,
      });
    }

    const code = await store.createOAuthCode({
      clientId: pending.clientId,
      redirectUri: pending.redirectUri,
      codeChallenge: pending.codeChallenge,
      resource: pending.resource,
      scope: pending.scope,
      email: session.email,
      sub: session.sub,
      roles: session.roles ?? {},
    });

    return redirectWithParams(pending.redirectUri, {
      code,
      state: pending.state,
    });
  }

  // GET /oauth/authorize
  const existingReqId = url.searchParams.get("req")?.trim() ?? "";
  let pending = existingReqId ? await store.getOAuthRequest(existingReqId) : null;
  let client = pending ? await store.getOAuthClient(pending.clientId) : null;

  if (existingReqId && (!pending || !client)) {
    return errorPage(
      400,
      "Authorization expired",
      "That sign-in request expired. Start again from your MCP client.",
      await getSession(request, env),
    );
  }

  if (!pending) {
    const clientId = url.searchParams.get("client_id")?.trim() ?? "";
    const redirectUri = url.searchParams.get("redirect_uri")?.trim() ?? "";
    const responseType = url.searchParams.get("response_type")?.trim() ?? "";
    const codeChallenge = url.searchParams.get("code_challenge")?.trim() ?? "";
    const codeChallengeMethod = url.searchParams.get("code_challenge_method")?.trim() ?? "";
    const state = url.searchParams.get("state");
    const rawScope = url.searchParams.get("scope");
    const rawResource = url.searchParams.get("resource");

    // Never redirect to an unvalidated client_id or redirect_uri.
    client = await store.getOAuthClient(clientId);
    if (!client) {
      return errorPage(
        400,
        "Unknown MCP client",
        "That OAuth client is not registered with this server.",
        await getSession(request, env),
      );
    }
    if (!redirectUri || !client.redirectUris.includes(redirectUri)) {
      return errorPage(
        400,
        "Invalid redirect URI",
        "The redirect_uri does not match this client's registration.",
        await getSession(request, env),
      );
    }

    if (responseType !== "code") {
      return redirectWithParams(redirectUri, {
        error: "unsupported_response_type",
        error_description: "Only response_type=code is supported.",
        state,
      });
    }
    if (codeChallengeMethod !== "S256" || !isValidCodeChallenge(codeChallenge)) {
      return redirectWithParams(redirectUri, {
        error: "invalid_request",
        error_description: "PKCE with code_challenge_method=S256 is required.",
        state,
      });
    }

    const scope = normalizeRequestedScope(rawScope);
    if (!scope) {
      return redirectWithParams(redirectUri, {
        error: "invalid_scope",
        error_description: "Requested scope is malformed.",
        state,
      });
    }

    const resource = validateResourceIndicator(rawResource, origin);
    if (!resource) {
      return redirectWithParams(redirectUri, {
        error: "invalid_target",
        error_description: `resource must be ${mcpResourceUrl(origin)}.`,
        state,
      });
    }

    pending = await store.createOAuthRequest({
      clientId: client.clientId,
      redirectUri,
      codeChallenge,
      state: state && state.length <= 512 ? state : state ? state.slice(0, 512) : null,
      scope,
      resource,
    });
  }

  const session = await getSession(request, env);
  if (!session) {
    const next = `/oauth/authorize?req=${encodeURIComponent(pending.id)}`;
    return redirect(`/auth/login?next=${encodeURIComponent(next)}`);
  }

  return renderOAuthConsent(session, {
    requestId: pending.id,
    clientName: client?.clientName ?? "MCP client",
    redirectUri: pending.redirectUri,
    scope: pending.scope,
    admin: isAdmin(env, session),
  });
}

async function readOAuthFormParams(request: Request): Promise<URLSearchParams | null> {
  const text = await request.text();
  if (new TextEncoder().encode(text).byteLength > 16 * 1024) return null;
  const contentType = (request.headers.get("content-type") ?? "").toLowerCase();
  if (contentType.includes("application/json")) {
    try {
      const parsed = JSON.parse(text) as unknown;
      if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) return null;
      const params = new URLSearchParams();
      for (const [k, v] of Object.entries(parsed as Record<string, unknown>)) {
        if (typeof v === "string") params.set(k, v);
      }
      return params;
    } catch {
      return null;
    }
  }
  return new URLSearchParams(text);
}

/** POST /oauth/token — exchange authorization_code or rotate refresh_token. */
export async function handleOAuthToken(request: Request, env: Env): Promise<Response> {
  const params = await readOAuthFormParams(request);
  if (!params) {
    return oauthError("invalid_request", "Could not parse token request body.");
  }

  const basic = parseBasicAuth(request.headers.get("authorization"));
  const clientId = (basic?.clientId ?? params.get("client_id") ?? "").trim();
  const clientSecret = basic?.clientSecret ?? params.get("client_secret");
  const grantType = (params.get("grant_type") ?? "").trim();

  if (!clientId) {
    return oauthError("invalid_client", "client_id is required.", 401);
  }

  const origin = requestOrigin(request, env);
  const rawResource = params.get("resource");
  const resource = rawResource ? validateResourceIndicator(rawResource, origin) : null;
  if (rawResource && !resource) {
    return oauthError("invalid_target", `resource must be ${mcpResourceUrl(origin)}.`, 400);
  }

  const store = tokenStub(env);

  if (grantType === "authorization_code") {
    const code = (params.get("code") ?? "").trim();
    const redirectUri = (params.get("redirect_uri") ?? "").trim();
    const codeVerifier = (params.get("code_verifier") ?? "").trim();
    if (!code || !redirectUri || !isValidCodeVerifier(codeVerifier)) {
      return oauthError(
        "invalid_request",
        "code, redirect_uri and a valid PKCE code_verifier are required.",
      );
    }

    const result = await store.exchangeOAuthCode({
      code,
      clientId,
      clientSecret,
      redirectUri,
      codeVerifier,
      resource,
    });
    if (!result.ok) {
      return oauthError(result.error, result.description, result.error === "invalid_client" ? 401 : 400);
    }

    return oauthJson(
      {
        access_token: result.accessToken,
        token_type: "Bearer",
        expires_in: result.expiresIn,
        refresh_token: result.refreshToken,
        scope: result.scope,
      },
      200,
      "POST, OPTIONS",
    );
  }

  if (grantType === "refresh_token") {
    const refreshToken = (params.get("refresh_token") ?? "").trim();
    if (!refreshToken) {
      return oauthError("invalid_request", "refresh_token is required.");
    }

    const result = await store.refreshOAuthToken({
      refreshToken,
      clientId,
      clientSecret,
      resource,
    });
    if (!result.ok) {
      return oauthError(result.error, result.description, result.error === "invalid_client" ? 401 : 400);
    }

    return oauthJson(
      {
        access_token: result.accessToken,
        token_type: "Bearer",
        expires_in: result.expiresIn,
        refresh_token: result.refreshToken,
        scope: result.scope,
      },
      200,
      "POST, OPTIONS",
    );
  }

  return oauthError("unsupported_grant_type", "Supported grants: authorization_code, refresh_token.");
}

/** POST /oauth/revoke — RFC 7009 token revocation. */
export async function handleOAuthRevoke(request: Request, env: Env): Promise<Response> {
  const params = await readOAuthFormParams(request);
  if (!params) {
    return oauthError("invalid_request", "Could not parse revocation request body.");
  }

  const basic = parseBasicAuth(request.headers.get("authorization"));
  const clientId = (basic?.clientId ?? params.get("client_id") ?? "").trim() || null;
  const token = (params.get("token") ?? "").trim();
  if (token) {
    await tokenStub(env).revokeOAuthToken({ token, clientId });
  }
  // RFC 7009 §2.2: always return 200 even if the token is unknown.
  return oauthJson({ revoked: true }, 200, "POST, OPTIONS");
}
