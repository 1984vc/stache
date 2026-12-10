import { describe, expect, it } from "vitest";
import {
  MAX_FOLDER_DEPTH,
  childFolders,
  folderAncestors,
  folderDepth,
  folderHref,
  folderIsWithin,
  folderName,
  folderParent,
  moveFolderPath,
  normalizeFolderPath,
  summarizeFolders,
} from "../shared/folders";

describe("folder path normalization", () => {
  it("lowercases, strips accents and collapses separators", () => {
    expect(normalizeFolderPath(" Robots / VLA ")).toBe("robots/vla");
    expect(normalizeFolderPath("Café Notes")).toBe("cafe-notes");
    expect(normalizeFolderPath("team//robots/")).toBe("team/robots");
    expect(normalizeFolderPath("Team_Robots")).toBe("team-robots");
  });

  it("treats empty input and / as the root", () => {
    expect(normalizeFolderPath("")).toBe("");
    expect(normalizeFolderPath("  ")).toBe("");
    expect(normalizeFolderPath("/")).toBe("");
    expect(normalizeFolderPath(undefined)).toBe("");
    expect(normalizeFolderPath(null)).toBe("");
  });

  it("caps nesting at four levels", () => {
    expect(normalizeFolderPath("a/b/c/d")).toBe("a/b/c/d");
    expect(normalizeFolderPath("a/b/c/d/e")).toBeNull();
    expect(MAX_FOLDER_DEPTH).toBe(4);
  });

  it("refuses unsafe or empty segments", () => {
    expect(normalizeFolderPath("..")).toBeNull();
    expect(normalizeFolderPath("team/../secret")).toBeNull();
    expect(normalizeFolderPath(".hidden")).toBeNull();
    expect(normalizeFolderPath("team/.git")).toBeNull();
    expect(normalizeFolderPath("🚀")).toBeNull();
    expect(normalizeFolderPath(42)).toBeNull();
    expect(normalizeFolderPath("a".repeat(65))).toBeNull();
  });
});

describe("folder containment and moves", () => {
  it("treats a folder as within itself and its ancestors, not siblings", () => {
    expect(folderIsWithin("robots/vla", "")).toBe(true);
    expect(folderIsWithin("robots/vla", "robots")).toBe(true);
    expect(folderIsWithin("robots/vla", "robots/vla")).toBe(true);
    expect(folderIsWithin("robots/vla", "robotics")).toBe(false);
    expect(folderIsWithin("robots", "robots/vla")).toBe(false);
  });

  it("rewrites only the prefix a stache is under", () => {
    expect(moveFolderPath("robots/vla", "robots", "robotics")).toBe("robotics/vla");
    expect(moveFolderPath("robots", "robots", "team/robots")).toBe("team/robots");
    expect(moveFolderPath("robots/vla", "robots", "")).toBe("vla");
    expect(moveFolderPath("robots", "robots", "")).toBe("");
    expect(moveFolderPath("robots/vla", "robots/vla", "team")).toBe("team");
    expect(moveFolderPath("other", "robots", "robotics")).toBeNull();
  });

  it("exposes segments, ancestors and display names", () => {
    expect(folderDepth("team/robots/vla")).toBe(3);
    expect(folderDepth("")).toBe(0);
    expect(folderAncestors("team/robots/vla")).toEqual(["team", "team/robots", "team/robots/vla"]);
    expect(folderParent("team/robots/vla")).toBe("team/robots");
    expect(folderParent("team")).toBe("");
    expect(folderName("team/robots")).toBe("robots");
    expect(folderHref("team/robots")).toBe("/?folder=team%2Frobots");
    expect(folderHref("")).toBe("/");
  });
});

describe("folder summaries", () => {
  const entries = [
    { folder: "robots" },
    { folder: "robots/vla" },
    { folder: "robots/vla" },
    { folder: "team/robots" },
    { folder: "" },
    { folder: ".hidden" },
  ];

  it("counts every stache in a subtree, ancestors included", () => {
    expect(summarizeFolders(entries)).toEqual([
      { path: "robots", count: 3 },
      { path: "robots/vla", count: 2 },
      { path: "team", count: 1 },
      { path: "team/robots", count: 1 },
    ]);
  });

  it("lists only direct children for the current folder", () => {
    const summary = summarizeFolders(entries);
    expect(childFolders(summary, "")).toEqual([
      { name: "robots", path: "robots", count: 3 },
      { name: "team", path: "team", count: 1 },
    ]);
    expect(childFolders(summary, "robots")).toEqual([
      { name: "vla", path: "robots/vla", count: 2 },
    ]);
    expect(childFolders(summary, "robots/vla")).toEqual([]);
  });
});
