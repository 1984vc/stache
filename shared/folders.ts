/**
 * Virtual folders for organizing staches.
 *
 * A folder is metadata on the manifest, not part of the stache's URL: every
 * stache keeps `/s/<slug>/` forever, so moving one never breaks a link or
 * touches its R2 objects, permissions or state document. Folders are created
 * implicitly by the staches in them (the same way R2 has no empty directories).
 *
 * Keep this file free of runtime dependencies: the Worker, the CLI and the
 * tests all use it.
 */

/** How deep the virtual tree may nest, e.g. `team/robots/vla/2026`. */
export const MAX_FOLDER_DEPTH = 4;
export const MAX_FOLDER_SEGMENT_LENGTH = 64;
export const MAX_FOLDER_LENGTH = 256;

/**
 * Normalize a human folder path into the stored form.
 *
 * `" Robots / VLA "` becomes `"robots/vla"`: lowercase, accents stripped, and
 * runs of spaces or punctuation collapsed to a dash. Empty input (or `/`) is
 * the root and returns `""`. Returns `null` when the path cannot be made safe:
 * too deep, an empty or hidden segment, or a segment that is too long.
 * Callers turn `null` into a `400`.
 */
export function normalizeFolderPath(input: unknown): string | null {
  if (input === undefined || input === null) return "";
  if (typeof input !== "string") return null;
  const trimmed = input.trim();
  if (trimmed === "" || trimmed === "/") return "";

  const rawSegments = trimmed.split("/").filter((segment) => segment.trim() !== "");
  if (rawSegments.length === 0) return "";
  if (rawSegments.length > MAX_FOLDER_DEPTH) return null;

  const segments: string[] = [];
  for (const raw of rawSegments) {
    const segment = raw
      .normalize("NFKD")
      .replace(/[\u0300-\u036f]/g, "")
      .toLowerCase()
      .replace(/['’`]/g, "")
      .replace(/[^a-z0-9._-]+/g, "-")
      .replace(/[_-]+/g, "-")
      .replace(/^[-_]+|[-_]+$/g, "");
    if (!segment) return null;
    if (segment.length > MAX_FOLDER_SEGMENT_LENGTH) return null;
    if (segment === "." || segment === "..") return null;
    if (segment.startsWith(".") || segment.endsWith(".")) return null;
    segments.push(segment);
  }

  const path = segments.join("/");
  if (path.length > MAX_FOLDER_LENGTH) return null;
  return path;
}

export function folderDepth(path: string): number {
  return path ? path.split("/").filter(Boolean).length : 0;
}

/** Is `path` the folder `prefix` or somewhere below it? The root holds all. */
export function folderIsWithin(path: string, prefix: string): boolean {
  if (!prefix) return true;
  return path === prefix || path.startsWith(`${prefix}/`);
}

/** Every folder from the root down to `path`, inclusive. */
export function folderAncestors(path: string): string[] {
  if (!path) return [];
  const segments = path.split("/").filter(Boolean);
  return segments.map((_, index) => segments.slice(0, index + 1).join("/"));
}

export function folderParent(path: string): string {
  const slash = path.lastIndexOf("/");
  return slash === -1 ? "" : path.slice(0, slash);
}

/** The display name of a folder: `team/robots` -> `robots`. */
export function folderName(path: string): string {
  if (!path) return "";
  return path.slice(path.lastIndexOf("/") + 1);
}

/**
 * Where a stache in `path` lands when the folder `from` is renamed to `to`.
 * Returns `null` when `path` is outside `from`. `to: ""` moves to the root.
 */
export function moveFolderPath(path: string, from: string, to: string): string | null {
  if (!folderIsWithin(path, from)) return null;
  const rest = path === from ? "" : path.slice(from.length + 1);
  if (!to) return rest;
  return rest ? `${to}/${rest}` : to;
}

/**
 * Every folder that holds at least one of `entries`, with a recursive count.
 *
 * Ancestors are included, so a stache in `team/robots/vla` makes `team` and
 * `team/robots` browsable too. Entries with an invalid stored folder are
 * ignored rather than crashing the page.
 */
export function summarizeFolders(entries: { folder?: string }[]): { path: string; count: number }[] {
  const counts = new Map<string, number>();
  for (const entry of entries) {
    const folder = normalizeFolderPath(entry.folder ?? "");
    if (!folder) continue;
    for (const ancestor of folderAncestors(folder)) {
      counts.set(ancestor, (counts.get(ancestor) ?? 0) + 1);
    }
  }
  return [...counts.entries()]
    .map(([path, count]) => ({ path, count }))
    .sort((a, b) => a.path.localeCompare(b.path));
}

/** Direct subfolders of `parent`, with the recursive counts from `summarizeFolders`. */
export function childFolders(
  summary: { path: string; count: number }[],
  parent: string,
): { name: string; path: string; count: number }[] {
  return summary
    .filter((folder) => folder.path !== parent && folderParent(folder.path) === parent)
    .map((folder) => ({ name: folderName(folder.path), path: folder.path, count: folder.count }))
    .sort((a, b) => a.name.localeCompare(b.name));
}

/** Links to a folder on the home page; the root is `/`. */
export function folderHref(path: string): string {
  return path ? `/?folder=${encodeURIComponent(path)}` : "/";
}
