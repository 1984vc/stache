/**
 * Types shared by the Worker and the build CLI. Keep this file free of
 * runtime dependencies so both tsconfigs can compile it.
 */

export type StashKind = "app" | "markdown" | "static" | "file" | "collection";
export type CspMode = "strict" | "artifact" | "relaxed" | "off";

/**
 * How a stache picks the page at `/s/<name>/`. `auto` derives it from the file
 * set (see `deriveEntry`); `pinned` keeps the path an admin chose, and an empty
 * pinned path means the folder view.
 */
export type EntryMode = "auto" | "pinned";

export const MANIFEST_SCHEMA_VERSION = 1 as const;
export const SPACE_SCHEMA_VERSION = 1 as const;
export const DEFAULT_MAX_STATE_BYTES = 256 * 1024;
export const MAX_MAX_STATE_BYTES = 4 * 1024 * 1024;

/**
 * A space is the top-level container for staches. Every stache belongs to
 * exactly one space; folders still organize staches inside a space.
 *
 * Personal spaces are owner-only. Team spaces are managed by global admins and
 * read by their access rules (email globs and broker roles).
 */
export type SpaceKind = "personal" | "team";

/** AI Search provisioning state for a space (all disabled until Phase 2). */
export type SpaceSearchStatus = "disabled" | "pending" | "ready" | "error";

export interface SpaceSearch {
  enabled: boolean;
  status: SpaceSearchStatus;
  /** Cloudflare's minimum scheduled sync is 15 minutes. */
  syncInterval: number;
  ocr: boolean;
  /** Cloudflare AI Search instance name, once provisioned. */
  instanceId?: string;
  lastSyncAt?: string;
  lastError?: string;
}

export interface Space {
  schemaVersion: typeof SPACE_SCHEMA_VERSION;
  /** URL-safe opaque id, e.g. `1984` or `personal-1f2e3d4c5b6a`. */
  id: string;
  name: string;
  kind: SpaceKind;
  access: CompiledAccess;
  /** May a stache in this space opt into an anonymous public link? */
  allowPublic: boolean;
  search: SpaceSearch;
  createdAt: string;
  createdBy: string;
}

export interface CompiledAccess {
  public: boolean;
  members: boolean;
  emails: string[];
  roles: string[];
}

export interface CompiledState {
  enabled: boolean;
  maxBytes: number;
  /** null means nobody may write. */
  write: CompiledAccess | null;
}

export interface StashFile {
  path: string;
  size: number;
  sha256: string;
  contentType: string;
}

export interface StashCsp {
  mode: CspMode;
  /** CSP source hashes for inline <script> blocks found in the build output. */
  scriptHashes: string[];
  /** Extra `connect-src` origins a trusted stash may talk to. */
  connect: string[];
  /** Extra `img-src` origins, for docs that embed remote images. */
  images: string[];
}

export interface StashProvenance {
  /** Name/identifier of the agent or workflow that published this stache. */
  agent?: string;
  /** Optional http(s) URL to the source thread, PR, job or prompt. */
  sourceUrl?: string;
}

export interface StashManifest {
  schemaVersion: typeof MANIFEST_SCHEMA_VERSION;
  name: string;
  /** The one space this stache belongs to. Required. */
  space: string;
  /**
   * Directory path (no leading slash) when this stache is a shared directory
   * in the filesystem model. `""` is the bucket root; undefined means a legacy
   * space-scoped stash.
   */
  rootPath?: string;
  title: string;
  description: string;
  kind: StashKind;
  /**
   * Virtual folder for the listing, e.g. `team/robots`. Empty (or missing, for
   * manifests written before folders existed) means the root. It never appears
   * in the stache's URL.
   */
  folder?: string;
  /** Path inside the build that a bare `/s/<name>/` serves. Empty means a listing. */
  entry: string;
  /** Defaults to `auto` for manifests written before this field existed. */
  entryMode?: EntryMode;
  /** Content hash of the manifest and its files; changes on every edit. */
  buildId: string;
  builtAt: string;
  tags: string[];
  files: StashFile[];
  access: CompiledAccess;
  state: CompiledState;
  csp: StashCsp;
  /** Optional publishing provenance (agent name, source URL). */
  provenance?: StashProvenance;
}

/** Compact file metadata cached on the listing entry for fast glob/grep. */
export interface IndexFile {
  path: string;
  size: number;
  contentType: string;
}

export interface IndexEntry {
  name: string;
  /** The space this stache belongs to; listings are filtered by it. */
  space: string;
  title: string;
  description: string;
  kind: StashKind;
  /** Virtual folder; `""` is the root. */
  folder: string;
  tags: string[];
  access: CompiledAccess;
  buildId: string;
  builtAt: string;
  /**
   * File paths and sizes derived from the manifest. Optional so listings
   * cached before this field existed still load; readers fall back to the
   * manifest when it is absent.
   */
  files?: IndexFile[];
}

export interface StateDocument {
  value: unknown;
  version: number;
  updatedAt: string | null;
  updatedBy: string | null;
}

/**
 * A share binding on a filesystem directory. The directory (and its whole
 * subtree) becomes a stache at `/s/<slug>/`.
 */
export interface StashShare {
  schemaVersion: 1;
  slug: string;
  /** Directory path without a leading slash; `""` is the bucket root. */
  path: string;
  title: string;
  description: string;
  kind: StashKind | "auto";
  entry: string;
  entryMode: EntryMode;
  tags: string[];
  access: CompiledAccess;
  state: CompiledState;
  csp: StashCsp;
  provenance?: StashProvenance;
  createdAt: string;
  updatedAt: string;
  builtAt?: string;
}

export interface Identity {
  sub: string;
  email: string;
  name?: string;
  picture?: string;
  roles: Record<string, boolean>;
}

/** Anonymous callers have no identity object at all. */
export type MaybeIdentity = Identity | null;

export const STASH_NAME_RE = /^[a-z0-9](?:[a-z0-9._-]{0,62}[a-z0-9])?$/;
