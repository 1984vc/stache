import type {
  CompiledAccess,
  CompiledState,
  MaybeIdentity,
  Space,
  StashManifest,
} from "./types";

/**
 * Email glob matching. `*` matches any run of characters, everything else is
 * literal and the whole address must match. Matching is case-insensitive.
 *
 *   *@example.com        -> anyone at the apex domain
 *   *@*.example.com      -> anyone on any subdomain
 *   mdp@example.com      -> exactly one person
 *   *                -> anyone with an identity
 */
export function globMatch(pattern: string, value: string): boolean {
  const source = pattern
    .trim()
    .toLowerCase()
    .split("*")
    .map((part) => part.replace(/[.*+?^${}()|[\]\\]/g, "\\$&"))
    .join(".*");
  return new RegExp(`^${source}$`, "i").test(value.trim().toLowerCase());
}

export function hasRole(identity: MaybeIdentity, role: string): boolean {
  if (!identity) return false;
  if (role === "*") return true;
  return identity.roles?.[role] === true;
}

/** Can this caller view the stash (and therefore read its state)? */
export function accessAllows(access: CompiledAccess, identity: MaybeIdentity): boolean {
  if (access.public) return true;
  if (!identity) return false;
  if (access.members) return true;
  if (access.emails.some((pattern) => globMatch(pattern, identity.email))) return true;
  if (access.roles.some((role) => hasRole(identity, role))) return true;
  return false;
}

export interface AdminRules {
  /** Email globs; same syntax as access rules. */
  emails: string[];
  /** Role claims that grant admin. */
  roles: string[];
}

/** Split a comma-separated config value. */
export function splitList(value: string | undefined | null): string[] {
  return (value ?? "")
    .split(",")
    .map((entry) => entry.trim())
    .filter(Boolean);
}

/**
 * Stash admins may create, update and delete stashes. This is deliberately a
 * different axis from viewing a stash or writing its state: it is configured
 * in `wrangler.jsonc` (`ADMIN_EMAILS` / `ADMIN_ROLES`), not in each stash.
 */
export function adminAllows(identity: MaybeIdentity, rules: AdminRules): boolean {
  if (!identity) return false;
  if (rules.emails.some((pattern) => globMatch(pattern, identity.email))) return true;
  if (rules.roles.some((role) => hasRole(identity, role))) return true;
  return false;
}

/**
 * Can this caller write state? Anonymous callers can never write, even on a
 * public stash: every write needs an identity so there is an audit trail.
 */
export function writeAllows(write: CompiledAccess | null, identity: MaybeIdentity): boolean {
  if (!identity) return false;
  if (!write) return false;
  if (write.members) return true;
  if (write.emails.some((pattern) => globMatch(pattern, identity.email))) return true;
  if (write.roles.some((role) => hasRole(identity, role))) return true;
  return false;
}

/** Short human label for a rule, used in the UI and logs. */
export function describeAccess(access: CompiledAccess): string {
  if (access.public) return "public";
  const parts: string[] = [];
  if (access.members) parts.push("members");
  if (access.emails.length) parts.push(access.emails.join(", "));
  if (access.roles.length) parts.push(access.roles.map((role) => `role:${role}`).join(", "));
  return parts.length ? parts.join(", ") : "nobody";
}

// ---------------------------------------------------------------------------
// Spaces
//
// Every read and write goes through these helpers. A future full-access bot
// identity belongs here, in one place, rather than widening `isAdmin`.
// ---------------------------------------------------------------------------

/** Is the caller a member of this space at all? */
export function spaceAllows(space: Space, identity: MaybeIdentity): boolean {
  return accessAllows(space.access, identity);
}

/** Admins manage all team spaces, but never another account's personal space. */
export function canAdministerSpace(
  space: Space,
  identity: MaybeIdentity,
  isAdmin: boolean,
): boolean {
  if (!isAdmin) return false;
  if (space.kind === "team") return true;
  return Boolean(identity) && spaceAllows(space, identity);
}

/** Should the space appear in `/api/spaces` and the UI switcher? */
export function canSeeSpace(space: Space, identity: MaybeIdentity, isAdmin: boolean): boolean {
  if (!identity) return false;
  return canAdministerSpace(space, identity, isAdmin) || spaceAllows(space, identity);
}

/**
 * Can the caller read this stache?
 *
 * - An explicit public link works only when the space also allows public links.
 * - Global admins read any stache in a team space.
 * - Otherwise the caller must be a space member *and* satisfy the stache rules.
 *   For a personal space this is the owner-only boundary, even for admins.
 */
export function canRead(
  manifest: Pick<StashManifest, "access">,
  space: Space,
  identity: MaybeIdentity,
  isAdmin: boolean,
): boolean {
  if (!space) return false;
  if (space.allowPublic && manifest.access.public) return true;
  if (space.kind === "team" && isAdmin) return true;
  return spaceAllows(space, identity) && accessAllows(manifest.access, identity);
}

/**
 * Can the caller create, upload, move or delete staches in this space?
 * Admin-only by design; the space check is what keeps personal spaces private.
 */
export function canWrite(space: Space, identity: MaybeIdentity, isAdmin: boolean): boolean {
  if (!isAdmin) return false;
  if (space.kind === "team") return true;
  return spaceAllows(space, identity);
}

/**
 * Can the caller write a stache's state document?
 *
 * `state.write.members` means "members of this space", not any signed-in user.
 * Explicit email and role grants still apply on their own.
 */
export function canWriteState(
  state: CompiledState,
  space: Space,
  identity: MaybeIdentity,
): boolean {
  if (!identity) return false;
  if (!state.enabled || !state.write) return false;
  if (state.write.members && spaceAllows(space, identity)) return true;
  if (state.write.emails.some((pattern) => globMatch(pattern, identity.email))) return true;
  if (state.write.roles.some((role) => hasRole(identity, role))) return true;
  return false;
}
