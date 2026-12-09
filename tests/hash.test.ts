import { mkdir, mkdtemp, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import path from "node:path";
import { describe, expect, it } from "vitest";
import { hashSource } from "../build/hash";

async function fixture(): Promise<string> {
  const dir = await mkdtemp(path.join(tmpdir(), "stache-hash-"));
  await writeFile(path.join(dir, "index.md"), "# hello\n", "utf8");
  await mkdir(path.join(dir, "docs"));
  await writeFile(path.join(dir, "docs", "a.txt"), "a\n", "utf8");
  return dir;
}

describe("hashSource", () => {
  it("is stable for the same bytes", async () => {
    const dir = await fixture();
    const first = await hashSource(dir);
    const second = await hashSource(dir);
    expect(first.hash).toBe(second.hash);
    expect(first.hash).toMatch(/^[a-f0-9]{64}$/);
  });

  it("changes when source changes", async () => {
    const dir = await fixture();
    const before = await hashSource(dir);
    await writeFile(path.join(dir, "index.md"), "# hello again\n", "utf8");
    const after = await hashSource(dir);
    expect(after.hash).not.toBe(before.hash);
  });

  it("ignores dist and node_modules", async () => {
    const dir = await fixture();
    const before = await hashSource(dir);
    await mkdir(path.join(dir, "dist"));
    await writeFile(path.join(dir, "dist", "index.html"), "<h1>built</h1>", "utf8");
    await mkdir(path.join(dir, "node_modules", "dep"), { recursive: true });
    await writeFile(path.join(dir, "node_modules", "dep", "index.js"), "// no\n", "utf8");
    const after = await hashSource(dir);
    expect(after.hash).toBe(before.hash);
  });
});
