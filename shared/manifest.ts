import {
  MANIFEST_SCHEMA_VERSION,
  STASH_NAME_RE,
  type IndexEntry,
  type StashKind,
  type StashManifest,
} from "./types";
import { isValidSpaceId } from "./spaces";

const KINDS: StashKind[] = ["app", "markdown", "static", "file", "collection"];
const ENTRY_MODES = ["auto", "pinned"];

export function isStashManifest(value: unknown): value is StashManifest {
  if (!value || typeof value !== "object") return false;
  const manifest = value as Partial<StashManifest>;
  return (
    manifest.schemaVersion === MANIFEST_SCHEMA_VERSION &&
    typeof manifest.name === "string" &&
    typeof manifest.space === "string" &&
    isValidSpaceId(manifest.space) &&
    (manifest.folder === undefined || typeof manifest.folder === "string") &&
    typeof manifest.buildId === "string" &&
    typeof manifest.entry === "string" &&
    (manifest.entryMode === undefined || ENTRY_MODES.includes(manifest.entryMode)) &&
    Array.isArray(manifest.files) &&
    KINDS.includes(manifest.kind as StashKind) &&
    Boolean(manifest.access) &&
    Boolean(manifest.state) &&
    Boolean(manifest.csp) &&
    (manifest.provenance === undefined ||
      (Boolean(manifest.provenance) &&
        typeof manifest.provenance === "object" &&
        !Array.isArray(manifest.provenance) &&
        (manifest.provenance.agent === undefined || typeof manifest.provenance.agent === "string") &&
        (manifest.provenance.sourceUrl === undefined ||
          typeof manifest.provenance.sourceUrl === "string")))
  );
}

export function indexEntryFor(manifest: StashManifest): IndexEntry {
  return {
    name: manifest.name,
    space: manifest.space,
    title: manifest.title,
    description: manifest.description,
    kind: manifest.kind,
    folder: manifest.folder ?? "",
    tags: manifest.tags,
    access: manifest.access,
    buildId: manifest.buildId,
    builtAt: manifest.builtAt,
    files: manifest.files.map((file) => ({
      path: file.path,
      size: file.size,
      contentType: file.contentType,
    })),
  };
}

/** Stable content hash input for a manifest (buildId is derived from it). */
export function manifestIdentity(manifest: StashManifest): string {
  return JSON.stringify({
    name: manifest.name,
    space: manifest.space,
    title: manifest.title,
    description: manifest.description,
    kind: manifest.kind,
    folder: manifest.folder ?? "",
    entry: manifest.entry,
    entryMode: manifest.entryMode ?? "auto",
    access: manifest.access,
    state: manifest.state,
    files: manifest.files
      .map((file) => `${file.path}\u0000${file.sha256}\u0000${file.contentType}`)
      .sort(),
  });
}

/** R2 key for a share binding record (slug-addressed). */
export function shareKey(slug: string): string {
  return `fs/shares/${slug}.json`;
}

/** R2 prefix for everything this stache owns, scoped to its space/share. */
export function manifestRoot(manifest: StashManifest): string {
  if (manifest.rootPath !== undefined) {
    if (!STASH_NAME_RE.test(manifest.name)) {
      throw new Error("manifest has an invalid name");
    }
    return `fs/shares/${manifest.name}`;
  }
  if (!isValidSpaceId(manifest.space) || !STASH_NAME_RE.test(manifest.name)) {
    throw new Error("manifest has an invalid space or name");
  }
  return `spaces/${manifest.space}/stashes/${manifest.name}`;
}

/** R2 prefix that holds this manifest's files. */
export function manifestBase(manifest: StashManifest): string {
  if (manifest.rootPath !== undefined) {
    return manifest.rootPath ? `fs/files/${manifest.rootPath}` : "fs/files";
  }
  return `${manifestRoot(manifest)}/files`;
}

/** The manifest catalog key is flat and name-addressed, so `/s/<name>/` stays O(1). */
export function manifestKey(name: string): string {
  return `stashes/${name}/latest.json`;
}
