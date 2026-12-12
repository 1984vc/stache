import { describe, expect, it } from "vitest";
import { renderHome } from "../src/pages/home";
import type { Identity, IndexEntry } from "../shared/types";

const SESSION: Identity = { sub: "u1", email: "me@example.com", roles: {} };

function entry(
  name: string,
  folder: string,
  options: { public?: boolean; title?: string } = {},
): IndexEntry {
  return {
    name,
    space: "1984",
    title: options.title ?? name,
    description: "",
    kind: "markdown",
    folder,
    tags: [],
    access: {
      public: options.public ?? false,
      members: options.public ? false : true,
      emails: [],
      roles: [],
    },
    buildId: "abc123",
    builtAt: "2026-12-10T00:00:00.000Z",
  };
}

const INDEX: IndexEntry[] = [
  entry("root-doc", ""),
  entry("robot-a3f9", "robots"),
  entry("vla-a3f9", "team/robots/vla"),
  entry("secret-a3f9", "secret", { public: false }),
];

function privateEntry(name: string, folder: string): IndexEntry {
  return {
    ...entry(name, folder),
    access: { public: false, members: false, emails: [], roles: [] },
  };
}

describe("home folder browsing", () => {
  it("shows subfolders with visible counts and hides private-only folders", async () => {
    const index = [...INDEX.filter((item) => item.name !== "secret-a3f9"), privateEntry("secret-a3f9", "secret")];
    const html = await renderHome(index, SESSION).text();

    expect(html).toContain("<h1>Staches</h1>");
    expect(html).toContain('href="/?folder=robots"');
    expect(html).toContain("1 stache</td>");
    expect(html).toContain('href="/?folder=team"');
    // A folder that only holds private staches is invisible to an outsider.
    expect(html).not.toContain("secret/");
    expect(html).not.toContain("/s/secret-a3f9/");
  });

  it("opens one folder with breadcrumbs and only its cards nearby", async () => {
    const html = await renderHome(INDEX, SESSION, false, "team/robots/vla").text();

    expect(html).toContain("<h1>vla</h1>");
    expect(html).toContain('class="crumbs"');
    expect(html).toContain('href="/?folder=team"');
    expect(html).toContain('href="/?folder=team%2Frobots"');
    expect(html).toContain('href="/?folder=team%2Frobots%2Fvla"');

    // The stache in this folder is visible; the root stache is still rendered
    // for global search but starts hidden.
    expect(html).toMatch(/data-folder="team\/robots\/vla" data-search="[^"]*" data-near="1"/);
    expect(html).toMatch(/data-folder="" data-search="[^"]*" data-near="0" hidden/);
  });

  it("explains an empty folder without hiding its subfolders", async () => {
    const html = await renderHome(INDEX, SESSION, false, "team").text();

    expect(html).toContain("No staches directly in this folder yet.");
    expect(html).toContain('href="/?folder=team%2Frobots"');
  });

  it("filters all folders from the search box", async () => {
    const html = await renderHome(INDEX, SESSION).text();

    expect(html).toContain('placeholder="Filter all staches, any folder…"');
    expect(html).toContain('data-search-results');
    expect(html).toContain('data-folder="robots"');
  });

  it("never nests a link inside a card link", async () => {
    // The card carries a space link in its badge row. Wrapping the whole card
    // in an <a> nests anchors, and the HTML parser then splits the card into
    // loose boxes — the mobile bug where the title, badges and description
    // each became their own panel.
    const html = await renderHome(INDEX, SESSION, true, "", {
      spaces: [
        {
          schemaVersion: 1,
          id: "1984",
          name: "1984",
          kind: "team",
          access: { public: false, members: true, emails: ["*@example.com"], roles: [] },
          allowPublic: true,
          search: { enabled: false, status: "disabled", syncInterval: 15, ocr: false },
          createdAt: "2026-12-01T00:00:00.000Z",
          createdBy: "me@example.com",
        },
      ],
      space: null,
    }).text();

    let depth = 0;
    for (const tag of html.matchAll(/<\/?a\b[^>]*>/g)) {
      depth += tag[0].startsWith("</") ? -1 : 1;
      expect(depth).toBeLessThanOrEqual(1);
    }
    expect(html).toContain('<div class="card"');
    expect(html).toContain('class="card-link"');
  });
});
