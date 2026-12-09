import {
  MANIFEST_SCHEMA_VERSION,
  type IndexEntry,
  type StashKind,
  type StashManifest,
} from "./types";

const KINDS: StashKind[] = ["app", "markdown", "static", "file"];

export function isStashManifest(value: unknown): value is StashManifest {
  if (!value || typeof value !== "object") return false;
  const manifest = value as Partial<StashManifest>;
  return (
    manifest.schemaVersion === MANIFEST_SCHEMA_VERSION &&
    typeof manifest.name === "string" &&
    typeof manifest.buildId === "string" &&
    typeof manifest.entry === "string" &&
    Array.isArray(manifest.files) &&
    KINDS.includes(manifest.kind as StashKind) &&
    Boolean(manifest.access) &&
    Boolean(manifest.state) &&
    Boolean(manifest.csp)
  );
}

export function stashSource(manifest: StashManifest): "git" | "upload" {
  return manifest.source === "upload" ? "upload" : "git";
}

export function indexEntryFor(manifest: StashManifest): IndexEntry {
  return {
    name: manifest.name,
    title: manifest.title,
    description: manifest.description,
    kind: manifest.kind,
    tags: manifest.tags,
    access: manifest.access,
    buildId: manifest.buildId,
    builtAt: manifest.builtAt,
    source: stashSource(manifest),
  };
}

/** R2 prefix that holds this manifest's files. */
export function manifestBase(manifest: StashManifest): string {
  return manifest.base ?? `stashes/${manifest.name}/${manifest.buildId}`;
}
