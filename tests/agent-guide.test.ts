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
    expect(guide).toContain("https://stache.example/api/stashes");
    expect(guide).toContain("https://stache.example/llms.txt");
    expect(guide).not.toContain("{{ORIGIN}}");
  });

  it("covers the device flow, create, upload and state", () => {
    expect(guide).toContain("POST /api/stashes");
    expect(guide).toContain("PUT /api/stashes/<slug>/files/<path>");
    expect(guide).toContain("/api/auth/device");
    expect(guide).toContain("/api/auth/device/token");
    expect(guide).toContain("Authorization: Bearer");
    expect(guide).toContain("If-Match");
    expect(guide).toContain("ADMIN_EMAILS");
    expect(guide).toContain("https://stache.example/mcp");
    expect(guide).toContain("publish_stache");
    expect(guide).toContain("edit_file");
    expect(guide).toContain("query_csv");
    expect(guide).toContain("globs support");
    expect(guide).toContain("no-op edits skip versions");
  });

  it("tells agents to name a stache and how to rename it", () => {
    expect(guide).toContain("**Name it.**");
    expect(guide).toContain('"title":"Robot sim report"');
    expect(guide).toContain("stache title");
    expect(guide).toContain("the URL does not change");
  });

  it("stays short enough for an agent to read first", () => {
    expect(guide.length).toBeLessThan(15_000);
    expect(guide.split("\n").length).toBeLessThan(320);
  });
});
