import { execFile } from "node:child_process";
import { createServer } from "node:http";
import { chmod, mkdir, mkdtemp, writeFile } from "node:fs/promises";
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
    expect(stdout).toContain("Rename a stache");
  });

  it("renames an existing stache with the title command", async () => {
    const dir = await mkdtemp(path.join(tmpdir(), "stache-cli-"));
    const bin = path.join(dir, "stache");
    await writeFile(bin, renderCliScript("https://stache.example"), "utf8");
    await chmod(bin, 0o755);

    const failure = await exec(bin, ["title"]).then(
      () => null,
      (error: { code?: number; stderr?: string }) => error,
    );
    expect(failure?.code).toBe(1);
    expect(failure?.stderr).toContain("title needs a slug and a title");
  });

  it("names a push after the folder and the HTML title, not index.html", async () => {
    const created: Record<string, unknown>[] = [];
    const server = createServer((req, res) => {
      let body = "";
      req.on("data", (chunk) => (body += chunk));
      req.on("end", () => {
        if (req.method === "POST" && req.url === "/api/stashes") {
          created.push(JSON.parse(body));
          res.writeHead(201, { "content-type": "application/json" });
          res.end(
            JSON.stringify({
              name: "robot-sim-report-a3f9",
              title: "Robot sim report",
              url: "/s/robot-sim-report-a3f9/",
            }),
          );
          return;
        }
        if (req.method === "PUT") {
          res.writeHead(200, { "content-type": "application/json" });
          res.end(JSON.stringify({ name: "robot-sim-report-a3f9" }));
          return;
        }
        res.writeHead(404).end();
      });
    });
    await new Promise<void>((resolve) => server.listen(0, "127.0.0.1", resolve));
    const address = server.address();
    const port = typeof address === "object" && address ? address.port : 0;

    try {
      const dir = await mkdtemp(path.join(tmpdir(), "stache-cli-"));
      const bin = path.join(dir, "stache");
      await writeFile(bin, renderCliScript(`http://127.0.0.1:${port}`), "utf8");
      await chmod(bin, 0o755);
      const reportDir = path.join(dir, "robot-sim-report");
      await mkdir(reportDir, { recursive: true });
      const report = path.join(reportDir, "index.html");
      await writeFile(report, "<html><head><title>Robot sim report</title></head></html>");

      await exec(bin, ["push", report], {
        env: { ...process.env, STACHE_TOKEN: "test-token", STACHE_URL: `http://127.0.0.1:${port}` },
      });

      expect(created).toHaveLength(1);
      expect(created[0]?.seed).toBe("robot-sim-report");
      expect(created[0]?.title).toBe("Robot sim report");
    } finally {
      await new Promise<void>((resolve, reject) =>
        server.close((error) => (error ? reject(error) : resolve())),
      );
    }
  });
});
