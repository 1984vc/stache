/**
 * Bounded version history for stache files.
 *
 * Versions are snapshots of the *previous* bytes of a file, taken when an
 * existing file is overwritten or deleted through the API/CLI, or when someone
 * explicitly asks for a checkpoint in the browser editor. They are never taken
 * per keystroke. Only the last `MAX_STASH_VERSIONS` snapshots are kept.
 *
 * Keep this module free of runtime dependencies: the Worker and tests both
 * import it.
 */

export const MAX_STASH_VERSIONS = 10;
export const MAX_VERSION_LABEL = 80;

export type StashVersionReason = "overwrite" | "delete" | "manual" | "restore";

export interface StashVersionFile {
  path: string;
  size: number;
  sha256: string;
  contentType: string;
}

export interface StashVersion {
  /** Sortable, URL-safe id: `20261211T221500123Z-a1b2c3`. */
  id: string;
  createdAt: string;
  createdBy: string;
  reason: StashVersionReason;
  label?: string;
  /** The stache build the snapshot was taken from. */
  buildId: string;
  files: StashVersionFile[];
}

const VERSION_ID_RE = /^\d{8}T\d{9}Z-[a-z0-9]{4,12}$/;

/** Ids sort lexicographically by time, so listing them is already "newest last". */
export function newVersionId(
  now: Date = new Date(),
  random: () => number = Math.random,
): string {
  const iso = now.toISOString().replace(/[-:.]/g, "");
  // 20261211T221500123Z
  const stamp = iso.slice(0, 18) + "Z";
  let suffix = "";
  for (let index = 0; index < 6; index += 1) {
    suffix += Math.floor(random() * 36).toString(36);
  }
  return `${stamp}-${suffix}`;
}

export function isVersionId(value: string): boolean {
  return VERSION_ID_RE.test(value);
}

/** Newest first. */
export function sortVersions<T extends { id: string }>(versions: T[]): T[] {
  return [...versions].sort((a, b) => (a.id < b.id ? 1 : a.id > b.id ? -1 : 0));
}

/** Which version ids fall outside the retention bound (caller deletes them). */
export function versionsToPrune(
  ids: string[],
  max: number = MAX_STASH_VERSIONS,
): string[] {
  const keep = Math.max(0, max);
  return sortVersions(ids.map((id) => ({ id })))
    .slice(keep)
    .map((entry) => entry.id);
}

export function cleanVersionLabel(value: unknown): string | undefined {
  if (typeof value !== "string") return undefined;
  const label = value.replace(/[\u0000-\u001f\u007f]/g, " ").replace(/\s+/g, " ").trim();
  if (!label) return undefined;
  return label.slice(0, MAX_VERSION_LABEL);
}

/**
 * `If-Match` accepts `"<buildId>"`, `"<buildId>"` with a weak prefix, or the
 * bare build id. Returns null when the caller did not send one.
 */
export function parseIfMatch(header: string | null): string | null {
  if (!header) return null;
  const value = header.trim();
  if (!value || value === "*") return null;
  return value.replace(/^W\//i, "").replace(/^"|"$/g, "").trim() || null;
}
