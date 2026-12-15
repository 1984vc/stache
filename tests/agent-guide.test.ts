import { describe, expect, it } from "vitest";
import { AGENT_GUIDE_PATHS, renderAgentGuide } from "../src/agent-guide";

describe("agent guide", () => {
  const guide = renderAgentGuide("https://stache.example");

  it("is served at the conventional discovery paths", () => {
    for (const path of ["/llms.txt", "/AGENTS.md", "/agent.md", "/agent.txt"]) {
      expect(AGENT_GUIDE_PATHS.has(path)).toBe(true);
    }
  });

  it("substitutes the deployment origin everywhere", () => {
    expect(guide).toContain("https://stache.example/api/fs/list");
    expect(guide).toContain("https://stache.example/llms.txt");
    expect(guide).not.toContain("{{ORIGIN}}");
  });

  it("covers the filesystem, sharing, apps, device flow and state", () => {
    expect(guide).toContain("POST /api/fs/dir");
    expect(guide).toContain("PUT 'https://stache.example/api/fs/file");
    expect(guide).toContain("POST /api/shares");
    expect(guide).toContain("/api/auth/device");
    expect(guide).toContain("/api/auth/device/token");
    expect(guide).toContain("Authorization: Bearer");
    expect(guide).toContain("If-Match");
    expect(guide).toContain("ADMIN_EMAILS");
    expect(guide).toContain("https://stache.example/mcp");
    expect(guide).toContain("share_directory");
    expect(guide).toContain("edit_file");
    expect(guide).toContain("query_csv");
    expect(guide).toContain("globs support");
    expect(guide).toContain("no-op edits return `unchanged: true`");
  });

  it("explains whole-subtree sharing without nested staches", () => {
    expect(guide).toContain("entire subtree");
    expect(guide).toContain("No nested staches");
    expect(guide).toContain("Admins have full access");
    expect(guide).toContain("unshare");
  });

  it("stays short enough for an agent to read first", () => {
    expect(guide.length).toBeLessThan(16_000);
    expect(guide.split("\n").length).toBeLessThan(340);
  });
});
