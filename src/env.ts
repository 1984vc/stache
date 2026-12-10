import type { StashState } from "./durable/state";
import type { TokenStore } from "./durable/tokens";
import type { StashRegistry } from "./durable/registry";

export interface Env {
  STACHE_BUCKET: R2Bucket;
  STASH_STATE: DurableObjectNamespace<StashState>;
  TOKENS: DurableObjectNamespace<TokenStore>;
  REGISTRY: DurableObjectNamespace<StashRegistry>;

  /** Broker origin, e.g. https://auth.1984.vc */
  AUTH_URL: string;
  /** Expected `iss` claim. */
  AUTH_ISSUER: string;
  /** Production origin, used for `redirect_uri` and CSP reporting. */
  PUBLIC_ORIGIN?: string;
  /**
   * Optional separate origin for serving stash content inside the shell's
   * iframe (e.g. `https://staches.1984.vc`). When unset, content is framed
   * from the main origin.
   */
  CONTENT_ORIGIN?: string;
  /** Optional HMAC secret for stash view grants; auto-generated in TokenStore if unset. */
  EMBED_SECRET?: string;

  ENVIRONMENT: string;
  /** When "1" and ENVIRONMENT=development, /dev/login is available. */
  DEV_AUTH?: string;
  STACHE_BUCKET_NAME: string;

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
