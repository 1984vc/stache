import { describe, expect, it } from "vitest";
import {
  decodeUploadPath,
  deriveEntry,
  deriveKind,
  isMarkdownPath,
  sanitizeUploadPath,
  slugifyName,
  suffixedName,
  titleFromFilename,
  titleFromHtml,
} from "../shared/upload";
import { createMarkdown, firstHeading, renderMarkdownPage, splitSimpleFrontMatter } from "../shared/markdown";
import { inlineScriptBodies } from "../shared/inline-scripts";
import { isStashManifest } from "../shared/manifest";
import type { StashFile } from "../shared/types";

const file = (path: string): StashFile => ({
  path,
  size: 1,
  sha256: "0".repeat(64),
  contentType: "application/octet-stream",
});

describe("stash slugs", () => {
  it("slugs a human name and appends a suffix", () => {
    expect(slugifyName("LP docs (Sept)")).toBe("lp-docs-sept");
    expect(slugifyName("Café notes")).toBe("cafe-notes");
    expect(suffixedName(slugifyName("LP docs"), "a3f9")).toBe("lp-docs-a3f9");
  });

  it("always produces something usable", () => {
    expect(slugifyName("")).toBe("stash");
    expect(slugifyName("!!!")).toBe("stash");
  });
});

describe("upload paths", () => {
  it("accepts nested asset paths", () => {
    expect(sanitizeUploadPath("assets/logo.svg")).toBe("assets/logo.svg");
    expect(decodeUploadPath("assets/logo%20one.svg")).toBe("assets/logo one.svg");
  });

  it("refuses traversal, hidden files and separators", () => {
    expect(sanitizeUploadPath("../secret")).toBeNull();
    expect(sanitizeUploadPath("a/../../b")).toBeNull();
    expect(sanitizeUploadPath(".env")).toBeNull();
    expect(sanitizeUploadPath("a//b")).toBeNull();
    expect(sanitizeUploadPath("/a")).toBeNull();
    expect(decodeUploadPath("a%2Fb")).toBeNull();
    expect(decodeUploadPath("a%5Cb")).toBeNull();
  });
});

describe("entry and kind", () => {
  it("serves the first file, then keeps it", () => {
    const first = deriveEntry([file("deck.pdf")], "");
    expect(first).toBe("deck.pdf");
    expect(deriveEntry([file("deck.pdf"), file("logo.png")], first)).toBe("deck.pdf");
  });

  it("prefers index.html", () => {
    expect(deriveEntry([file("deck.pdf"), file("index.html")], "")).toBe("index.html");
  });

  it("follows the primary content", () => {
    expect(deriveKind("notes.md", "file")).toBe("markdown");
    expect(isMarkdownPath("notes.markdown")).toBe(true);
    expect(deriveKind("index.html", "markdown")).toBe("static");
    expect(deriveKind("deck.pdf", "markdown")).toBe("markdown");
    expect(deriveKind("deck.pdf", "file")).toBe("file");
  });

  it("titles from a filename", () => {
    expect(titleFromFilename("q3-notes.md")).toBe("Q3 notes");
    expect(titleFromFilename("reports/robot-sim.html")).toBe("Robot sim");
  });

  it("never titles a stache after a generic filename", () => {
    expect(titleFromFilename("index.html")).toBe("");
    expect(titleFromFilename("index.md")).toBe("");
    expect(titleFromFilename("main.js")).toBe("");
    expect(titleFromFilename("untitled.md")).toBe("");
  });

  it("reads the title from single-file HTML", () => {
    expect(titleFromHtml("<title>Robot sim report</title>")).toBe("Robot sim report");
    expect(
      titleFromHtml('<html><head><TITLE class="x">\n  Robot &amp; sim\n</TITLE></head></html>'),
    ).toBe("Robot & sim");
    expect(titleFromHtml("<html><body>no title</body></html>")).toBe("");
    expect(titleFromHtml("<title>   </title>")).toBe("");
  });
});

describe("worker markdown rendering", () => {
  it("parses simple front matter and the heading", () => {
    const { data, content } = splitSimpleFrontMatter('---\ntitle: "Q3 plan"\ndescription: Numbers\n---\n# Hello\n');
    expect(data).toEqual({ title: "Q3 plan", description: "Numbers" });
    expect(firstHeading(content)).toBe("Hello");
  });

  it("renders with the doc template and rewrites root images", () => {
    const md = createMarkdown({ stash: "notes" });
    const { html, toc } = renderMarkdownPage({
      md,
      source: "## Numbers\n\n![x](/chart.png)\n\n```js\nconsole.log(1)\n```\n",
      stash: "notes",
      siteTitle: "Notes",
      description: "",
      pageTitle: "Notes",
      pages: [],
      currentPath: "index.html",
      builtAt: "2026-01-01T00:00:00.000Z",
    });
    expect(html).toContain("<!doctype html>");
    expect(html).toContain('src="/s/notes/chart.png"');
    expect(html).toContain('id="numbers"');
    expect(toc.map((entry) => entry.text)).toEqual(["Numbers"]);
  });

  it("gives the TOC its own grid track so it is not stranded under the prose", () => {
    const md = createMarkdown({ stash: "notes" });
    const { html } = renderMarkdownPage({
      md,
      source: "## One\n\n## Two\n",
      stash: "notes",
      siteTitle: "Notes",
      description: "",
      pageTitle: "Notes",
      pages: [],
      currentPath: "index.html",
      builtAt: "2026-01-01T00:00:00.000Z",
    });
    expect(html).toContain('<div class="shell with-toc">');
    // Three explicit tracks: side, prose, toc.
    expect(html).toContain(".shell.with-toc{grid-template-columns:220px minmax(0,1fr) 200px");

    const plain = renderMarkdownPage({
      md,
      source: "just a paragraph\n",
      stash: "notes",
      siteTitle: "Notes",
      description: "",
      pageTitle: "Notes",
      pages: [],
      currentPath: "index.html",
      builtAt: "2026-01-01T00:00:00.000Z",
    });
    expect(plain.html).toContain('<div class="shell">');
    expect(plain.html).not.toContain('<div class="shell with-toc">');
  });

  it("escapes HTML unless it is enabled", () => {
    const off = createMarkdown({ stash: "x" });
    expect(renderMarkdownPage({ md: off, source: "<b>hi</b>", stash: "x", siteTitle: "x", description: "", pageTitle: "x", pages: [], currentPath: "index.html", builtAt: "2026-01-01T00:00:00.000Z" }).html).not.toContain("<b>hi</b>");

    const on = createMarkdown({ stash: "x", allowHtml: true });
    expect(renderMarkdownPage({ md: on, source: "<b>hi</b>", stash: "x", siteTitle: "x", description: "", pageTitle: "x", pages: [], currentPath: "index.html", builtAt: "2026-01-01T00:00:00.000Z" }).html).toContain("<b>hi</b>");
  });
});

describe("inline scripts and manifests", () => {
  it("finds inline scripts but not external ones", () => {
    expect(inlineScriptBodies('<script>a()</script><script src="x.js"></script>')).toEqual(["a()"]);
  });

  it("accepts an upload manifest", () => {
    expect(
      isStashManifest({
        schemaVersion: 1,
        name: "deck",
        buildId: "abc",
        entry: "deck.pdf",
        kind: "file",
        files: [],
        source: "upload",
        access: { public: false, members: true, emails: [], roles: [] },
        state: { enabled: true, maxBytes: 1, write: null },
        csp: { mode: "strict", scriptHashes: [], connect: [], images: [] },
      }),
    ).toBe(true);
  });
});
