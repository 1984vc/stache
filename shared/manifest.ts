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

/** R2 prefix for everything this stache owns, scoped to its space. */
export function manifestRoot(manifest: StashManifest): string {
  if (!isValidSpaceId(manifest.space) || !STASH_NAME_RE.test(manifest.name)) {
    throw new Error("manifest has an invalid space or name");
  }
  return `spaces/${manifest.space}/stashes/${manifest.name}`;
}

/** R2 prefix that holds this manifest's files, scoped to its space. */
export function manifestBase(manifest: StashManifest): string {
  return `${manifestRoot(manifest)}/files`;
}

/** The manifest catalog key is flat and name-addressed, so `/s/<name>/` stays O(1). */
export function manifestKey(name: string): string {
  return `stashes/${name}/latest.json`;
}
