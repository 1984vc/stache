import { describe, expect, it } from "vitest";
import {
  decodeUploadPath,
  deriveEntry,
  deriveKind,
  htmlPathForMarkdown,
  isMarkdownPath,
  looksLikeGeneratedDoc,
  sanitizeUploadPath,
  slugifyName,
  suffixedName,
  titleFromFilename,
  titleFromHtml,
} from "../shared/upload";
import {
  createMarkdown,
  firstHeading,
  renderMarkdownPage,
  renderMarkdownSource,
  splitSimpleFrontMatter,
} from "../shared/markdown";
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
  it("lands on the only file", () => {
    expect(deriveEntry([file("deck.pdf")], "")).toBe("deck.pdf");
    expect(deriveEntry([file("notes.md")], "")).toBe("notes.html");
  });

  it("prefers root index.html", () => {
    expect(deriveEntry([file("deck.pdf"), file("index.html")], "")).toBe("index.html");
  });

  it("lands on a single document and ignores assets", () => {
    expect(deriveEntry([file("deck.pdf"), file("logo.png")], "")).toBe("deck.pdf");
    expect(deriveEntry([file("notes.md"), file("logo.png")], "")).toBe("notes.html");
    // The generated page is not a second document.
    expect(deriveEntry([file("notes.md"), file("notes.html")], "")).toBe("notes.html");
  });

  it("shows the folder view for two documents", () => {
    expect(deriveEntry([file("report.pdf"), file("notes.md"), file("notes.html")], "")).toBe("");
    expect(deriveEntry([file("report.pdf"), file("notes.md")], "")).toBe("");
  });

  it("honours a pinned entry and a pinned folder view", () => {
    const files = [file("report.pdf"), file("notes.md"), file("notes.html")];
    expect(deriveEntry(files, "report.pdf", "pinned")).toBe("report.pdf");
    expect(deriveEntry(files, "", "pinned")).toBe("");
    // A deleted pin falls back to the derived landing page rather than a 404.
    expect(deriveEntry(files, "gone.pdf", "pinned")).toBe("");
  });

  it("publishes markdown next to its source", () => {
    expect(htmlPathForMarkdown("index.md")).toBe("index.html");
    expect(htmlPathForMarkdown("notes.md")).toBe("notes.html");
    expect(htmlPathForMarkdown("notes/index.md")).toBe("notes/index.html");
    expect(htmlPathForMarkdown("notes/plan.markdown")).toBe("notes/plan.html");
  });

  it("labels the landing page", () => {
    expect(isMarkdownPath("notes.markdown")).toBe(true);
    expect(deriveKind([file("notes.md"), file("notes.html")], "notes.html")).toBe("markdown");
    expect(deriveKind([file("deck.pdf"), file("notes.md"), file("notes.html")], "")).toBe("collection");
    expect(deriveKind([file("index.html")], "index.html")).toBe("static");
    expect(deriveKind([file("deck.pdf")], "deck.pdf")).toBe("file");
    expect(deriveKind([file("deck.pdf"), file("index.html")], "index.html", "app")).toBe("app");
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

  it("publishes a nested page next to its markdown source", () => {
    const rendered = renderMarkdownSource({
      stash: "notes",
      path: "notes/plan.md",
      source: "# Plan\n\nBody.\n",
      description: "",
      builtAt: "2026-12-10T00:00:00.000Z",
    });
    expect(rendered.files.map((file) => file.path)).toEqual(["notes/plan.md", "notes/plan.html"]);
    const html = new TextDecoder().decode(
      rendered.files.find((file) => file.path === "notes/plan.html")?.bytes,
    );
    expect(html).toContain("<h1");
    expect(looksLikeGeneratedDoc(html)).toBe(true);
  });

  it("only treats pages with the doc template markers as generated", () => {
    expect(looksLikeGeneratedDoc("<!doctype html><html><body>a report</body></html>")).toBe(false);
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
        space: "1984",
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
