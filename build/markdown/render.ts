import { copyFile, mkdir, readFile, writeFile } from "node:fs/promises";
import path from "node:path";
import { createHighlighter, type Highlighter } from "shiki";
import { parse as parseYaml } from "yaml";
import { walkFiles } from "../hash";
import type { StashYaml } from "../config";
import type { MarkdownItInstance } from "../../shared/markdown";
import {
  createMarkdown,
  firstHeading,
  renderMarkdownPage,
} from "../../shared/markdown";
import type { DocPageLink } from "../../shared/doc";

const LANGS = [
  "bash",
  "css",
  "diff",
  "go",
  "html",
  "javascript",
  "json",
  "jsx",
  "markdown",
  "python",
  "rust",
  "sql",
  "toml",
  "tsx",
  "typescript",
  "yaml",
];

let highlighterPromise: Promise<Highlighter> | null = null;

function highlighter(): Promise<Highlighter> {
  if (!highlighterPromise) {
    highlighterPromise = createHighlighter({
      themes: ["github-light", "github-dark"],
      langs: LANGS,
    });
  }
  return highlighterPromise;
}

async function markdownFor(stash: string, allowHtml: boolean): Promise<MarkdownItInstance> {
  const shiki = await highlighter();
  return createMarkdown({
    stash,
    allowHtml,
    highlight: (code, lang) =>
      shiki.codeToHtml(code, {
        lang,
        themes: { light: "github-light", dark: "github-dark" },
        defaultColor: false,
      }),
  });
}

interface FrontMatter {
  title?: string;
  description?: string;
  [key: string]: unknown;
}

function splitFrontMatter(source: string): { data: FrontMatter; content: string } {
  const normalized = source.replace(/\r\n/g, "\n");
  if (!normalized.startsWith("---\n")) return { data: {}, content: normalized };
  const end = normalized.indexOf("\n---", 4);
  if (end === -1) return { data: {}, content: normalized };
  const yamlText = normalized.slice(4, end);
  const content = normalized.slice(end + 4).replace(/^\n+/, "");
  try {
    const data = (parseYaml(yamlText) ?? {}) as FrontMatter;
    return { data: typeof data === "object" ? data : {}, content };
  } catch {
    return { data: {}, content: normalized };
  }
}

function pageTitleFor(rel: string, data: FrontMatter, content: string): string {
  if (typeof data.title === "string" && data.title.trim()) return data.title.trim();
  const heading = firstHeading(content);
  if (heading) return heading;
  const stem = rel.replace(/\.md$/, "").split("/").pop() ?? rel;
  return stem === "index" ? "Overview" : stem.replace(/[-_]/g, " ");
}

export interface MarkdownResult {
  entry: string;
  title: string;
  description: string;
}

/**
 * Render every `.md` file in the stash into a page, copy non-markdown files as
 * assets, and return the entry page. Runs at publish time, never in the Worker.
 */
export async function renderMarkdownStash(options: {
  dir: string;
  outDir: string;
  stash: string;
  config: StashYaml;
  builtAt: string;
  commit: string | null;
}): Promise<MarkdownResult> {
  const { dir, outDir, stash, config, builtAt, commit } = options;
  const files = await walkFiles(dir);
  const mdFiles = files
    .filter((file) => file.rel.endsWith(".md"))
    .sort((a, b) => {
      if (a.rel === "index.md") return -1;
      if (b.rel === "index.md") return 1;
      return a.rel < b.rel ? -1 : 1;
    });

  if (!mdFiles.length) throw new Error(`${stash}: no markdown files found`);

  const md = await markdownFor(stash, config.markdown?.allowHtml ?? false);

  const pages: DocPageLink[] = [];
  const meta = new Map<string, { data: FrontMatter; content: string; outPath: string; title: string }>();

  for (const file of mdFiles) {
    const source = await readFile(file.abs, "utf8");
    const { data, content } = splitFrontMatter(source);
    const outPath = file.rel.replace(/\.md$/, ".html");
    const title = pageTitleFor(file.rel, data, content);
    meta.set(file.rel, { data, content, outPath, title });
    pages.push({ path: outPath, title });
  }

  const indexEntry = meta.get("index.md");
  const siteTitle = config.title?.trim() || indexEntry?.title || stash;
  const description =
    config.description?.trim() ||
    (typeof indexEntry?.data.description === "string" ? indexEntry.data.description : "") ||
    "";

  await mkdir(outDir, { recursive: true });

  // Copy assets (images, PDFs, anything that is not markdown or config).
  for (const file of files) {
    if (file.rel.endsWith(".md") || file.rel === "stash.yaml") continue;
    const destination = path.join(outDir, ...file.rel.split("/"));
    await mkdir(path.dirname(destination), { recursive: true });
    await copyFile(file.abs, destination);
  }

  for (const [rel, entry] of meta) {
    const rendered = renderMarkdownPage({
      md,
      source: entry.content,
      stash,
      siteTitle,
      description,
      pageTitle: rel === "index.md" ? siteTitle : entry.title,
      pages,
      currentPath: entry.outPath,
      builtAt,
      commit,
    });

    const destination = path.join(outDir, ...entry.outPath.split("/"));
    await mkdir(path.dirname(destination), { recursive: true });
    await writeFile(destination, rendered.html, "utf8");
  }

  return { entry: "index.html", title: siteTitle, description };
}
