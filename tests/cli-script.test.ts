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
    expect(stdout).toContain("remote MCP endpoint");

    const { stdout: mcpOut } = await exec(bin, [
      "mcp",
      "--url",
      "https://stache.example",
      "--json",
    ]);
    expect(JSON.parse(mcpOut)).toEqual({
      url: "https://stache.example/mcp",
      transport: "streamable-http",
      auth: ["oauth2.1", "bearer"],
    });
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

  it("uploads a folder tree in sorted order, skips dotfiles and titles the packet", async () => {
    const created: Record<string, unknown>[] = [];
    const uploads: string[] = [];
    const server = createServer((req, res) => {
      let body = "";
      req.on("data", (chunk) => (body += chunk));
      req.on("end", () => {
        if (req.method === "POST" && req.url === "/api/stashes") {
          created.push(JSON.parse(body));
          res.writeHead(201, { "content-type": "application/json" });
          res.end(JSON.stringify({ name: "packet-a3f9", title: "Packet", url: "/s/packet-a3f9/" }));
          return;
        }
        if (req.method === "PUT" && req.url) {
          uploads.push(req.url);
          res.writeHead(200, { "content-type": "application/json" });
          res.end(JSON.stringify({ name: "packet-a3f9", kind: "collection", entry: "" }));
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
      const packet = path.join(dir, "packet");
      await mkdir(path.join(packet, "notes"), { recursive: true });
      await mkdir(path.join(packet, "assets"), { recursive: true });
      await writeFile(path.join(packet, "report.pdf"), "%PDF-1.4");
      await writeFile(path.join(packet, "notes", "a.md"), "# Notes\n");
      await writeFile(path.join(packet, "assets", "logo.svg"), "<svg/>");
      await writeFile(path.join(packet, ".DS_Store"), "junk");

      const { stdout } = await exec(bin, ["push", packet], {
        env: { ...process.env, STACHE_TOKEN: "test-token", STACHE_URL: `http://127.0.0.1:${port}` },
      });

      expect(created).toHaveLength(1);
      expect(created[0]?.seed).toBe("packet");
      expect(created[0]?.title).toBe("Packet");
      expect(uploads.map((url) => decodeURIComponent(url.split("/files/")[1] ?? ""))).toEqual([
        "assets/logo.svg",
        "notes/a.md",
        "report.pdf",
      ]);
      expect(uploads.join("\n")).not.toContain(".DS_Store");
      expect(stdout).toContain("?view=files");
    } finally {
      await new Promise<void>((resolve, reject) =>
        server.close((error) => (error ? reject(error) : resolve())),
      );
    }
  });

  it("pins and unpins the landing page, and lists files", async () => {
    const patches: Record<string, unknown>[] = [];
    const server = createServer((req, res) => {
      let body = "";
      req.on("data", (chunk) => (body += chunk));
      req.on("end", () => {
        if (req.method === "GET" && req.url === "/api/stashes/packet-a3f9") {
          res.writeHead(200, { "content-type": "application/json" });
          res.end(
            JSON.stringify({
              name: "packet-a3f9",
              kind: "collection",
              entry: "",
              entryMode: "auto",
              files: [
                { path: "notes.md", size: 10, contentType: "text/markdown" },
                { path: "report.pdf", size: 2048, contentType: "application/pdf" },
              ],
            }),
          );
          return;
        }
        if (req.method === "PATCH" && req.url === "/api/stashes/packet-a3f9") {
          const value = JSON.parse(body);
          patches.push(value);
          res.writeHead(200, { "content-type": "application/json" });
          res.end(JSON.stringify({ name: "packet-a3f9", entry: value.entry || "", entryMode: value.entryMode }));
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
      const env = { ...process.env, STACHE_TOKEN: "test-token", STACHE_URL: `http://127.0.0.1:${port}` };

      const listed = await exec(bin, ["files", "packet-a3f9"], { env });
      expect(listed.stdout).toContain("kind     files");
      expect(listed.stdout).toContain("?view=files");
      expect(listed.stdout).toContain("report.pdf");

      const pinned = await exec(bin, ["entry", "packet-a3f9", "--entry", "report.pdf"], { env });
      expect(pinned.stdout).toContain("/s/packet-a3f9/report.pdf");
      const folder = await exec(bin, ["entry", "packet-a3f9", "--files"], { env });
      expect(folder.stdout).toContain("?view=files");
      await exec(bin, ["entry", "packet-a3f9", "--auto"], { env });

      expect(patches).toEqual([
        { entryMode: "pinned", entry: "report.pdf" },
        { entryMode: "pinned", entry: "" },
        { entryMode: "auto" },
      ]);
    } finally {
      await new Promise<void>((resolve, reject) =>
        server.close((error) => (error ? reject(error) : resolve())),
      );
    }
  });

  it("moves one stache and a whole folder without changing URLs", async () => {
    const patches: Record<string, unknown>[] = [];
    const folderMoves: Record<string, unknown>[] = [];
    const server = createServer((req, res) => {
      let body = "";
      req.on("data", (chunk) => (body += chunk));
      req.on("end", () => {
        if (req.method === "PATCH" && req.url === "/api/stashes/packet-a3f9") {
          const value = JSON.parse(body);
          patches.push(value);
          res.writeHead(200, { "content-type": "application/json" });
          res.end(JSON.stringify({ name: "packet-a3f9", folder: value.folder }));
          return;
        }
        if (req.method === "POST" && req.url === "/api/folders/move") {
          const value = JSON.parse(body);
          folderMoves.push(value);
          res.writeHead(200, { "content-type": "application/json" });
          res.end(JSON.stringify({ from: value.from, to: value.to, moved: 2, stashes: [] }));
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
      const env = { ...process.env, STACHE_TOKEN: "test-token", STACHE_URL: `http://127.0.0.1:${port}` };

      const moved = await exec(bin, ["mv", "packet-a3f9", "robots/vla"], { env });
      expect(moved.stdout).toContain("moved    packet-a3f9 -> robots/vla");
      expect(moved.stdout).toContain("/s/packet-a3f9/");

      await exec(bin, ["mv", "packet-a3f9", "/"], { env });
      const renamed = await exec(bin, ["mv-folder", "--space", "1984", "robots", "robotics"], { env });
      expect(renamed.stdout).toContain("moved    2 staches robots/ -> robotics/");

      expect(patches).toEqual([{ folder: "robots/vla" }, { folder: "" }]);
      expect(folderMoves).toEqual([{ space: "1984", from: "robots", to: "robotics" }]);
    } finally {
      await new Promise<void>((resolve, reject) =>
        server.close((error) => (error ? reject(error) : resolve())),
      );
    }
  });

  it("files a new stache under a folder at create time", async () => {
    const created: Record<string, unknown>[] = [];
    const server = createServer((req, res) => {
      let body = "";
      req.on("data", (chunk) => (body += chunk));
      req.on("end", () => {
        if (req.method === "POST" && req.url === "/api/stashes") {
          created.push(JSON.parse(body));
          res.writeHead(201, { "content-type": "application/json" });
          res.end(JSON.stringify({ name: "report-a3f9", folder: "robots/vla", url: "/s/report-a3f9/" }));
          return;
        }
        if (req.method === "PUT") {
          res.writeHead(200, { "content-type": "application/json" });
          res.end(JSON.stringify({ name: "report-a3f9", entry: "report.pdf" }));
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
      const report = path.join(dir, "report.pdf");
      await writeFile(report, "%PDF-1.4");

      const { stdout } = await exec(bin, ["push", report, "--folder", "robots/vla"], {
        env: { ...process.env, STACHE_TOKEN: "test-token", STACHE_URL: `http://127.0.0.1:${port}` },
      });

      expect(created[0]?.folder).toBe("robots/vla");
      expect(stdout).toContain("folder   robots/vla");
    } finally {
      await new Promise<void>((resolve, reject) =>
        server.close((error) => (error ? reject(error) : resolve())),
      );
    }
  });
});
