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
