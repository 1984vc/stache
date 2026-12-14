import { describe, expect, it } from "vitest";
import {
  createPersonalSpace,
  createTeamSpace,
  defaultSpaceSearch,
  isSpace,
  isValidSpaceId,
  slugifySpaceId,
} from "../shared/spaces";
import { canRead, canWrite, canWriteState, canSeeSpace } from "../shared/permissions";
import { indexEntryFor, isStashManifest, manifestBase } from "../shared/manifest";
import { personalSpaceId } from "../src/spaces";
import {
  MANIFEST_SCHEMA_VERSION,
  type Identity,
  type Space,
  type StashManifest,
} from "../shared/types";

const owner: Identity = { sub: "u-owner", email: "owner@example.com", roles: {} };
const otherAdmin: Identity = { sub: "u-admin", email: "admin@example.com", roles: { isAdmin: true } };
const member: Identity = { sub: "u-member", email: "member@example.com", roles: {} };

function team(overrides: Partial<Space> = {}): Space {
  return {
    ...createTeamSpace({
      id: "1984",
      name: "1984",
      access: { public: false, members: false, emails: ["*@example.com"], roles: [] },
      allowPublic: true,
      search: defaultSpaceSearch(false),
      createdBy: "admin@example.com",
      now: "2026-12-11T00:00:00.000Z",
    }),
    ...overrides,
  };
}

function manifest(overrides: Partial<StashManifest> = {}): StashManifest {
  return {
    schemaVersion: MANIFEST_SCHEMA_VERSION,
    name: "notes-a3f9",
    space: "1984",
    title: "Notes",
    description: "",
    kind: "markdown",
    folder: "",
    entry: "notes.html",
    entryMode: "auto",
    buildId: "abc",
    builtAt: "2026-12-11T00:00:00.000Z",
    tags: [],
    files: [],
    access: { public: false, members: true, emails: [], roles: [] },
    state: { enabled: true, maxBytes: 262144, write: null },
    csp: { mode: "strict", scriptHashes: [], connect: [], images: [] },
    ...overrides,
  };
}

describe("space records", () => {
  it("validates ids and records", () => {
    expect(isValidSpaceId("1984")).toBe(true);
    expect(isValidSpaceId("personal-1f2e3d4c5b6a")).toBe(true);
    expect(isValidSpaceId("me")).toBe(false);
    expect(isValidSpaceId("all")).toBe(false);
    expect(isValidSpaceId("Bad Space")).toBe(false);
    expect(isSpace(team())).toBe(true);
    expect(isSpace({ ...team(), kind: "weird" })).toBe(false);
    expect(isSpace({ ...team(), schemaVersion: 2 })).toBe(false);
  });

  it("derives safe team ids without reserved names", () => {
    expect(slugifySpaceId("1984 VC")).toBe("1984-vc");
    expect(slugifySpaceId("Café Notes")).toBe("cafe-notes");
    expect(slugifySpaceId("me")).toBe("");
    expect(slugifySpaceId("personal-team")).toBe("");
  });

  it("makes deterministic, opaque personal ids", async () => {
    const a = await personalSpaceId("Owner@Example.com");
    const b = await personalSpaceId(" owner@example.com ");
    expect(a).toBe(b);
    expect(a).toMatch(/^personal-[a-f0-9]{12}$/);
    expect(a).not.toContain("owner");
  });
});

describe("space permission boundaries", () => {
  const space = team();

  it("lets admins read every team stache, even a narrowed one", () => {
    const narrowed = manifest({ access: { public: false, members: false, emails: [], roles: [] } });
    expect(canRead(narrowed, space, otherAdmin, true)).toBe(true);
    expect(canRead(narrowed, space, member, false)).toBe(false);
  });

  it("requires space membership as well as the stache rule", () => {
    const insider = manifest({ access: { public: false, members: true, emails: [], roles: [] } });
    expect(canRead(insider, space, member, false)).toBe(true);
    const outsiderSpace = team({ access: { public: false, members: false, emails: ["*@other.com"], roles: [] } });
    expect(canRead(insider, outsiderSpace, member, false)).toBe(false);
  });

  it("honours allowPublic on read and writes", () => {
    const publicStash = manifest({ access: { public: true, members: false, emails: [], roles: [] } });
    expect(canRead(publicStash, space, null, false)).toBe(true);
    expect(canRead(publicStash, team({ allowPublic: false }), null, false)).toBe(false);
  });

  it("keeps personal spaces owner-only, even for global admins", async () => {
    const id = await personalSpaceId(owner.email);
    const personal = createPersonalSpace({ id, email: owner.email, search: defaultSpaceSearch(false) });
    const stash = manifest({ space: id });

    expect(canRead(stash, personal, owner, true)).toBe(true);
    expect(canRead(stash, personal, otherAdmin, true)).toBe(false);
    expect(canWrite(personal, owner, true)).toBe(true);
    expect(canWrite(personal, otherAdmin, true)).toBe(false);
    expect(canSeeSpace(personal, otherAdmin, true)).toBe(false);
  });

  it("scopes state.write.members to space membership", () => {
    const state = {
      enabled: true,
      maxBytes: 262144,
      write: { public: false, members: true, emails: [], roles: [] },
    };
    expect(canWriteState(state, space, member)).toBe(true);
    const outsiderSpace = team({ access: { public: false, members: false, emails: [], roles: [] } });
    expect(canWriteState(state, outsiderSpace, member)).toBe(false);
    expect(canWriteState(state, space, null)).toBe(false);
  });
});

describe("manifest and index space fields", () => {
  it("rejects a manifest without a valid space", () => {
    expect(isStashManifest(manifest())).toBe(true);
    const missing: Record<string, unknown> = { ...manifest() };
    delete missing.space;
    expect(isStashManifest(missing)).toBe(false);
    expect(isStashManifest({ ...manifest(), space: "me" })).toBe(false);
  });

  it("puts payload under the space prefix and keeps the flat catalog", () => {
    expect(manifestBase(manifest())).toBe("spaces/1984/stashes/notes-a3f9/files");
    expect(indexEntryFor(manifest()).space).toBe("1984");
    const entry = indexEntryFor(
      manifest({
        files: [
          {
            path: "notes.md",
            size: 12,
            sha256: "abc",
            contentType: "text/markdown; charset=utf-8",
          },
        ],
      }),
    );
    expect(entry.files).toEqual([
      { path: "notes.md", size: 12, contentType: "text/markdown; charset=utf-8" },
    ]);
  });
});
