/**
 * Permission and state rules shared by the publisher and the Worker.
 *
 * This file must stay free of Node and YAML dependencies: the Worker imports
 * it to validate API requests, and the build CLI imports it to compile
 * `stash.yaml`.
 */
import {
  DEFAULT_MAX_STATE_BYTES,
  MAX_MAX_STATE_BYTES,
  type CompiledAccess,
  type CompiledState,
  type CspMode,
  type StashKind,
} from "./types";

export interface AccessYaml {
  public?: boolean;
  members?: boolean;
  emails?: string[];
  roles?: string[];
}

export interface StateYaml {
  enabled?: boolean;
  maxBytes?: number;
  write?: boolean | AccessYaml;
}

export interface StashYaml {
  title?: string;
  description?: string;
  kind?: StashKind;
  entry?: string;
  tags?: string[];
  access?: AccessYaml;
  state?: StateYaml;
  markdown?: { allowHtml?: boolean };
  security?: { csp?: CspMode; connect?: string[]; images?: string[] };
  build?: { install?: string; command?: string; output?: string };
}

export class StashError extends Error {
  constructor(
    message: string,
    readonly stash?: string,
  ) {
    super(stash ? `${stash}: ${message}` : message);
    this.name = "StashError";
  }
}

export const STASH_KINDS: StashKind[] = ["app", "markdown", "static", "file", "collection"];
export const CSP_MODES: CspMode[] = ["strict", "relaxed", "off"];

export const MEMBERS_ONLY: CompiledAccess = { public: false, members: true, emails: [], roles: [] };

export function asBoolean(value: unknown, field: string): boolean | undefined {
  if (value === undefined) return undefined;
  if (typeof value !== "boolean") throw new StashError(`${field} must be true or false`);
  return value;
}

export function asStringArray(value: unknown, field: string): string[] | undefined {
  if (value === undefined) return undefined;
  if (!Array.isArray(value) || value.some((entry) => typeof entry !== "string")) {
    throw new StashError(`${field} must be a list of strings`);
  }
  return (value as string[]).map((entry) => entry.trim()).filter(Boolean);
}

export function compileAccess(
  raw: AccessYaml | undefined,
  field: string,
  fallbackMembers: boolean,
): CompiledAccess {
  if (!raw) {
    return { public: false, members: fallbackMembers, emails: [], roles: [] };
  }
  const emails = asStringArray(raw.emails, `${field}.emails`) ?? [];
  for (const pattern of emails) {
    if (pattern !== "*" && !pattern.includes("@")) {
      throw new StashError(`${field}.emails entry “${pattern}” is not an email or domain glob`);
    }
  }
  return {
    public: asBoolean(raw.public, `${field}.public`) ?? false,
    members: asBoolean(raw.members, `${field}.members`) ?? false,
    emails,
    roles: asStringArray(raw.roles, `${field}.roles`) ?? [],
  };
}

/**
 * Parse an access block from an API request body. Same rules as `stash.yaml`
 * so every stash compiles its rules the same way.
 */
export function compileAccessInput(raw: unknown, field = "access"): CompiledAccess | undefined {
  if (raw === undefined || raw === null) return undefined;
  if (typeof raw !== "object" || Array.isArray(raw)) {
    throw new StashError(`${field} must be a mapping`);
  }
  return compileAccess(raw as AccessYaml, field, false);
}

export function compileState(raw: StateYaml | undefined): CompiledState {
  const enabled = asBoolean(raw?.enabled, "state.enabled") ?? true;
  const requested = raw?.maxBytes;
  let maxBytes = DEFAULT_MAX_STATE_BYTES;
  if (requested !== undefined) {
    if (!Number.isFinite(requested) || requested < 1024) {
      throw new StashError("state.maxBytes must be a number of at least 1024");
    }
    maxBytes = Math.min(Math.floor(requested), MAX_MAX_STATE_BYTES);
  }

  let write: CompiledAccess | null = null;
  if (raw?.write === true) {
    write = { public: false, members: true, emails: [], roles: [] };
  } else if (raw?.write && typeof raw.write === "object") {
    write = compileAccess(raw.write, "state.write", false);
    // Anonymous writes are never allowed, even on a public stash.
    if (write.public) {
      write.public = false;
      write.members = true;
    }
  }

  return { enabled, maxBytes, write: enabled ? write : null };
}

export function compileViewAccess(config: StashYaml): CompiledAccess {
  // With no access block, any signed-in member can view. That is the
  // expected default for an internal tool.
  return compileAccess(config.access, "access", true);
}

export function compileCsp(config: StashYaml): { mode: CspMode; connect: string[]; images: string[] } {
  const mode = config.security?.csp ?? "strict";
  const validate = (values: string[] | undefined, field: string): string[] =>
    (values ?? []).filter((origin) => {
      try {
        new URL(origin);
        return true;
      } catch {
        throw new StashError(`security.${field} entry “${origin}” is not a URL`);
      }
    });
  return {
    mode,
    connect: validate(config.security?.connect, "connect"),
    images: validate(config.security?.images, "images"),
  };
}
