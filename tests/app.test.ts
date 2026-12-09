import { mkdir, mkdtemp, readFile, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import path from "node:path";
import { describe, expect, it } from "vitest";
import { loadStash } from "../build/discover";
import { collectFiles, produceStash } from "../build/kinds";

describe("app kind", () => {
  it("runs the package build and copies the output directory", async () => {
    const root = await mkdtemp(path.join(tmpdir(), "stache-app-"));
    const dir = path.join(root, "demo-app");
    await mkdir(dir);
    await writeFile(
      path.join(dir, "package.json"),
      JSON.stringify({ name: "demo-app", private: true, scripts: { build: "node build.mjs" } }),
      "utf8",
    );
    await writeFile(
      path.join(dir, "build.mjs"),
      [
        'import { mkdir, writeFile } from "node:fs/promises";',
        'await mkdir("dist/assets", { recursive: true });',
        'await writeFile("dist/index.html", "<h1>built</h1>");',
        'await writeFile("dist/assets/app.js", "console.log(1);");',
      ].join("\n"),
      "utf8",
    );

    const source = await loadStash(dir, "demo-app");
    expect(source.kind).toBe("app");
    expect(source.entry).toBe("index.html");

    const outDir = path.join(root, "out");
    const result = await produceStash(source, outDir, {
      builtAt: "2026-01-01T00:00:00.000Z",
      commit: null,
      install: false,
    });

    expect(result.entry).toBe("index.html");
    const files = await collectFiles(outDir);
    expect(files.map((file) => file.path).sort()).toEqual(["assets/app.js", "index.html"]);
    expect(await readFile(path.join(outDir, "index.html"), "utf8")).toContain("built");
  });
});
