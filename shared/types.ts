/**
 * Types shared by the Worker and the build CLI. Keep this file free of
 * runtime dependencies so both tsconfigs can compile it.
 */

export type StashKind = "app" | "markdown" | "static" | "file" | "collection";
export type CspMode = "strict" | "relaxed" | "off";

/**
 * How a stache picks the page at `/s/<name>/`. `auto` derives it from the file
 * set (see `deriveEntry`); `pinned` keeps the path an admin chose, and an empty
 * pinned path means the folder view.
 */
export type EntryMode = "auto" | "pinned";

export const MANIFEST_SCHEMA_VERSION = 1 as const;
export const DEFAULT_MAX_STATE_BYTES = 256 * 1024;
export const MAX_MAX_STATE_BYTES = 4 * 1024 * 1024;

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

export interface StashManifest {
  schemaVersion: typeof MANIFEST_SCHEMA_VERSION;
  name: string;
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
}

export interface IndexEntry {
  name: string;
  title: string;
  description: string;
  kind: StashKind;
  /** Virtual folder; `""` is the root. */
  folder: string;
  tags: string[];
  access: CompiledAccess;
  buildId: string;
  builtAt: string;
}

export interface StateDocument {
  value: unknown;
  version: number;
  updatedAt: string | null;
  updatedBy: string | null;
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
