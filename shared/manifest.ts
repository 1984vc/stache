import {
  MANIFEST_SCHEMA_VERSION,
  type IndexEntry,
  type StashKind,
  type StashManifest,
} from "./types";

const KINDS: StashKind[] = ["app", "markdown", "static", "file", "collection"];
const ENTRY_MODES = ["auto", "pinned"];

export function isStashManifest(value: unknown): value is StashManifest {
  if (!value || typeof value !== "object") return false;
  const manifest = value as Partial<StashManifest>;
  return (
    manifest.schemaVersion === MANIFEST_SCHEMA_VERSION &&
    typeof manifest.name === "string" &&
    (manifest.folder === undefined || typeof manifest.folder === "string") &&
    typeof manifest.buildId === "string" &&
    typeof manifest.entry === "string" &&
    (manifest.entryMode === undefined || ENTRY_MODES.includes(manifest.entryMode)) &&
    Array.isArray(manifest.files) &&
    KINDS.includes(manifest.kind as StashKind) &&
    Boolean(manifest.access) &&
    Boolean(manifest.state) &&
    Boolean(manifest.csp)
  );
}

export function indexEntryFor(manifest: StashManifest): IndexEntry {
  return {
    name: manifest.name,
    title: manifest.title,
    description: manifest.description,
    kind: manifest.kind,
    folder: manifest.folder ?? "",
    tags: manifest.tags,
    access: manifest.access,
    buildId: manifest.buildId,
    builtAt: manifest.builtAt,
  };
}

/** R2 prefix that holds this manifest's files. */
export function manifestBase(manifest: StashManifest): string {
  return `stashes/${manifest.name}/files`;
}
