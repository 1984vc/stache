import { createHash } from "node:crypto";
import { mkdir, mkdtemp, readFile, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import path from "node:path";
import { describe, expect, it } from "vitest";
import { collectFiles, extractScriptHashes, produceStash } from "../build/kinds";
import { loadStash } from "../build/discover";
import { renderMarkdownStash } from "../build/markdown/render";
import { parseStashYaml } from "../build/config";

describe("markdown", () => {
  it("renders pages, rewrites links and builds a TOC", async () => {
    const dir = await mkdtemp(path.join(tmpdir(), "stache-md-"));
    const outDir = path.join(dir, "..", `${path.basename(dir)}-out`);
    await mkdir(path.join(dir, "docs"), { recursive: true });
    await writeFile(
      path.join(dir, "index.md"),
      [
        "---",
        "title: Handbook",
        "description: How we do things",
        "---",
        "",
        "# Welcome",
        "",
        "Read the [guide](docs/guide.md) first.",
        "",
        "## How it works",
        "",
        "```ts",
        "const x: number = 1;",
        "```",
        "",
        "### Details",
        "",
        "Text.",
      ].join("\n"),
      "utf8",
    );
    await writeFile(path.join(dir, "docs", "guide.md"), "# Guide\n\nHello.\n", "utf8");

    const result = await renderMarkdownStash({
      dir,
      outDir,
      stash: "handbook",
      config: parseStashYaml("", "handbook"),
      builtAt: "2026-01-01T00:00:00.000Z",
      commit: "abc1234",
    });

    expect(result.entry).toBe("index.html");
    expect(result.title).toBe("Handbook");

    const html = await readFile(path.join(outDir, "index.html"), "utf8");
    expect(html).toContain("<title>Handbook</title>");
    expect(html).toContain('href="docs/guide.html"');
    expect(html).toContain('href="#how-it-works"');
    expect(html).toContain('href="#details"');
    expect(html).toContain('class="shiki');

    const guide = await readFile(path.join(outDir, "docs", "guide.html"), "utf8");
    expect(guide).toContain(">Guide<");
    expect(guide).toContain('href="/s/handbook/"');
  });
});

describe("inline script hashes", () => {
  it("hashes inline scripts but not external ones", async () => {
    const outDir = await mkdtemp(path.join(tmpdir(), "stache-csp-"));
    const inline = "console.log('hi')";
    await writeFile(
      path.join(outDir, "index.html"),
      `<script>${inline}</script><script src="/sdk/v1.js"></script>`,
      "utf8",
    );
    const files = await collectFiles(outDir);
    const hashes = await extractScriptHashes(outDir, files);
    const expected = `sha256-${createHash("sha256").update(inline).digest("base64")}`;
    expect(hashes).toEqual([expected]);
  });
});

describe("static kind", () => {
  it("copies the site but never credentials", async () => {
    const root = await mkdtemp(path.join(tmpdir(), "stache-static-"));
    const dir = path.join(root, "site");
    await mkdir(dir);
    await writeFile(path.join(dir, "index.html"), "<h1>site</h1>", "utf8");
    await writeFile(path.join(dir, ".env"), "SECRET=1\n", "utf8");
    await writeFile(path.join(dir, ".DS_Store"), "junk", "utf8");

    const source = await loadStash(dir, "site");
    expect(source.kind).toBe("static");

    const outDir = path.join(root, "out");
    await produceStash(source, outDir, {
      builtAt: "2026-01-01T00:00:00.000Z",
      commit: null,
      install: false,
    });
    const files = await collectFiles(outDir);
    expect(files.map((file) => file.path)).toEqual(["index.html"]);
  });
});
