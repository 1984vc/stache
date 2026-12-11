/**
 * Spaces are the top-level containers for staches.
 *
 * A space is either a personal space (one owner, invisible to every other
 * account, including global admins) or a team space (created and managed by
 * global admins, read by its email/role access rules).
 *
 * Keep this file free of Node and Cloudflare-only dependencies: the Worker and
 * the tests both import it.
 */
import type { Space, SpaceSearch } from "./types";
import { SPACE_SCHEMA_VERSION } from "./types";
import { globMatch } from "./permissions";

/** Same safe slug shape as stache names. */
export const SPACE_ID_RE = /^[a-z0-9](?:[a-z0-9._-]{0,62}[a-z0-9])?$/;

/** Ids a caller may pass instead of a real space id. */
export const RESERVED_SPACE_IDS = new Set(["me", "all", "personal"]);

export const PERSONAL_SPACE_PREFIX = "personal-";
export const PERSONAL_SPACE_NAME = "Personal";

/** Cloudflare AI Search's minimum scheduled sync interval. */
export const SEARCH_SYNC_INTERVAL_SECONDS = 900;

export function isPersonalSpaceId(id: string): boolean {
  return id.startsWith(PERSONAL_SPACE_PREFIX);
}

export function isValidSpaceId(id: string): boolean {
  return SPACE_ID_RE.test(id) && !RESERVED_SPACE_IDS.has(id);
}

export function isSpace(value: unknown): value is Space {
  if (!value || typeof value !== "object") return false;
  const space = value as Partial<Space>;
  return (
    space.schemaVersion === SPACE_SCHEMA_VERSION &&
    typeof space.id === "string" &&
    isValidSpaceId(space.id) &&
    typeof space.name === "string" &&
    (space.kind === "personal" || space.kind === "team") &&
    Boolean(space.access) &&
    typeof space.allowPublic === "boolean" &&
    Boolean(space.search)
  );
}

export function defaultSpaceSearch(enabled: boolean): SpaceSearch {
  return {
    enabled,
    status: enabled ? "pending" : "disabled",
    syncInterval: SEARCH_SYNC_INTERVAL_SECONDS,
    ocr: false,
  };
}

export function createTeamSpace(input: {
  id: string;
  name: string;
  access: Space["access"];
  allowPublic: boolean;
  search: SpaceSearch;
  createdBy: string;
  now?: string;
}): Space {
  return {
    schemaVersion: SPACE_SCHEMA_VERSION,
    id: input.id,
    name: input.name,
    kind: "team",
    access: input.access,
    allowPublic: input.allowPublic,
    search: input.search,
    createdAt: input.now ?? new Date().toISOString(),
    createdBy: input.createdBy,
  };
}

export function createPersonalSpace(input: {
  id: string;
  email: string;
  search: SpaceSearch;
  now?: string;
}): Space {
  return {
    schemaVersion: SPACE_SCHEMA_VERSION,
    id: input.id,
    name: PERSONAL_SPACE_NAME,
    kind: "personal",
    access: { public: false, members: false, emails: [input.email], roles: [] },
    allowPublic: true,
    search: input.search,
    createdAt: input.now ?? new Date().toISOString(),
    createdBy: input.email,
  };
}

/** Make a stable, safe team space id from a display name. */
export function slugifySpaceId(name: string): string {
  const slug = name
    .normalize("NFKD")
    .replace(/[\u0300-\u036f]/g, "")
    .toLowerCase()
    .replace(/['’`]/g, "")
    .replace(/[^a-z0-9._-]+/g, "-")
    .replace(/[_-]+/g, "-")
    .replace(/^[-_]+|[-_]+$/g, "")
    .slice(0, 48);
  if (!slug || RESERVED_SPACE_IDS.has(slug) || isPersonalSpaceId(slug)) return "";
  return slug;
}

/** Does this email match the owner rule of a personal space? */
export function personalSpaceAllows(space: Space, email: string): boolean {
  return (
    space.kind === "personal" &&
    space.access.emails.some((pattern) => globMatch(pattern, email))
  );
}

/** Short human label for a space, used in the switcher and admin panel. */
export function spaceSummary(space: Space): string {
  if (space.kind === "personal") return "personal";
  if (space.access.members) return "members";
  const parts: string[] = [];
  if (space.access.emails.length) parts.push(space.access.emails.join(", "));
  if (space.access.roles.length) {
    parts.push(space.access.roles.map((role) => `role:${role}`).join(", "));
  }
  return parts.length ? parts.join(", ") : "admins only";
}
