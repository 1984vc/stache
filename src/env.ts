import type { StashState } from "./durable/state";
import type { TokenStore } from "./durable/tokens";
import type { StashRegistry } from "./durable/registry";

export interface Env {
  STACHE_BUCKET: R2Bucket;
  STASH_STATE: DurableObjectNamespace<StashState>;
  TOKENS: DurableObjectNamespace<TokenStore>;
  REGISTRY: DurableObjectNamespace<StashRegistry>;

  /**
   * How browser sign-in works. `google` talks to Google directly with an
   * OAuth client; `broker` relies on an existing OIDC-style auth service.
   * Defaults to `google` when Google credentials are present, else `broker`.
   */
  AUTH_MODE?: "google" | "broker";
  /** Google OAuth web client. Set the redirect URI to <origin>/auth/callback. */
  GOOGLE_CLIENT_ID?: string;
  GOOGLE_CLIENT_SECRET?: string;
  /** Optional Workspace domain, e.g. `example.com`, enforced on sign-in. */
  GOOGLE_HD?: string;
  /** Optional email globs permitted to sign in, e.g. `*@example.com`. */
  SIGNIN_EMAILS?: string;

  /** Broker origin, e.g. https://auth.example.com (broker mode only). */
  AUTH_URL?: string;
  /** Expected `iss` claim (broker mode only). */
  AUTH_ISSUER?: string;
  /** Public origin, used for `redirect_uri` and absolute links. */
  PUBLIC_ORIGIN?: string;
  /**
   * Optional separate origin for serving stash content inside the shell's
   * iframe (e.g. `https://staches.example.com`). When unset, content is framed
   * from the main origin.
   */
  CONTENT_ORIGIN?: string;
  /** Optional HMAC secret for stash view grants; auto-generated in TokenStore if unset. */
  EMBED_SECRET?: string;

  ENVIRONMENT: string;
  /** When "1" and ENVIRONMENT=development, /dev/login is available. */
  DEV_AUTH?: string;
  STACHE_BUCKET_NAME: string;
  /** When "1", spaces provision Cloudflare AI Search instances (Phase 2). */
  SEARCH_ENABLED?: string;
  /** AI Search namespace binding (`ai_search_namespaces` in wrangler config). */
  SEARCH?: import("./search").AiSearchNamespace;
  /** Optional Workers Rate Limiting binding for search queries. */
  SEARCH_RATE?: {
    limit(input: { key: string }): Promise<{ success: boolean }>;
  };

  /**
   * Comma-separated email globs that may create, rename and delete stashes.
   * Configured in wrangler.jsonc, not per stash. Empty means nobody.
   */
  ADMIN_EMAILS?: string;
  /** Comma-separated role claims that also grant admin (e.g. `isAdmin`). */
  ADMIN_ROLES?: string;
}

export function isDevelopment(env: Env): boolean {
  return env.ENVIRONMENT === "development";
}

export function contentOrigin(env: { CONTENT_ORIGIN?: string }): string | null {
  const raw = env.CONTENT_ORIGIN?.trim().replace(/\/+$/, "");
  return raw || null;
}

export function isContentHost(request: Request, env: { CONTENT_ORIGIN?: string }): boolean {
  const origin = contentOrigin(env);
  if (!origin) return false;
  try {
    return new URL(request.url).host === new URL(origin).host;
  } catch {
    return false;
  }
}
