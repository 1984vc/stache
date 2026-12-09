/**
 * Types shared by the Worker and the build CLI. Keep this file free of
 * runtime dependencies so both tsconfigs can compile it.
 */

export type StashKind = "app" | "markdown" | "static" | "file";
export type CspMode = "strict" | "relaxed" | "off";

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
  /** Path inside the build that a bare `/s/<name>/` serves. Empty means a listing. */
  entry: string;
  buildId: string;
  sourceHash: string;
  builderVersion: string;
  builtAt: string;
  commit: string | null;
  tags: string[];
  files: StashFile[];
  access: CompiledAccess;
  state: CompiledState;
  csp: StashCsp;
  /**
   * Where the stash came from. Git stashes are rebuilt from `stashes/<name>/`
   * by the publisher; "upload" stashes live only in R2 and are edited through
   * the API. Absent means git (older manifests predate the field).
   */
  source?: "git" | "upload";
  /**
   * R2 key prefix that `files` are stored under. Absent means the versioned
   * build directory `stashes/<name>/<buildId>`. Upload stashes use a stable,
   * mutable prefix so a re-upload only rewrites the changed object.
   */
  base?: string;
}

export interface IndexEntry {
  name: string;
  title: string;
  description: string;
  kind: StashKind;
  tags: string[];
  access: CompiledAccess;
  buildId: string;
  builtAt: string;
  source: "git" | "upload";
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
