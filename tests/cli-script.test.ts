import { execFile } from "node:child_process";
import { chmod, mkdtemp, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import path from "node:path";
import { promisify } from "node:util";
import { describe, expect, it } from "vitest";
import { renderCliScript } from "../src/cli-script";

const exec = promisify(execFile);

describe("standalone /cli script", () => {
  it("renders valid executable Node JS with the origin baked in", async () => {
    const script = renderCliScript("https://stache.example");
    expect(script.startsWith("#!/usr/bin/env node\n")).toBe(true);
    expect(script).toContain("const DEFAULT_URL = 'https://stache.example'");
    expect(script).not.toContain("{{ORIGIN}}");

    const dir = await mkdtemp(path.join(tmpdir(), "stache-cli-"));
    const bin = path.join(dir, "stache");
    await writeFile(bin, script, "utf8");
    await chmod(bin, 0o755);

    const { stdout } = await exec(bin, ["--help"]);
    expect(stdout).toContain("https://stache.example");
    expect(stdout).toContain("Approve a 30-day token");
    expect(stdout).toContain("~/.config/stache/token");
  });
});
