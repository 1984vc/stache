import type { Env } from "./env";
import type { MaybeIdentity } from "../shared/types";
import { adminAllows, splitList } from "../shared/permissions";

/**
 * Admin is the high-level ability to create, update and delete stashes. It is
 * configured with `ADMIN_EMAILS` (email globs) and optionally `ADMIN_ROLES`
 * (role claims) in `wrangler.jsonc` / `wrangler.dev.jsonc`.
 *
 * Viewing a stash and writing its state are separate grants on the stash
 * itself; being an admin does not implicitly change those, except that an
 * admin may manage any upload stash.
 */
export function isAdmin(env: Env, identity: MaybeIdentity): boolean {
  if (!identity) return false;
  return adminAllows(identity, {
    emails: splitList(env.ADMIN_EMAILS),
    roles: splitList(env.ADMIN_ROLES),
  });
}
