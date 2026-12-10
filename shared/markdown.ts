import MarkdownIt from "markdown-it";
import anchor from "markdown-it-anchor";
import footnote from "markdown-it-footnote";
import taskLists from "markdown-it-task-lists";
import { renderDocHtml, type DocPageLink, type TocEntry } from "./doc";
import { htmlPathForMarkdown, titleFromFilename } from "./upload";

export type Highlight = (code: string, lang: string) => string;
/** The instance type of the `markdown-it` factory. */
export type MarkdownItInstance = ReturnType<typeof MarkdownIt>;

export interface MarkdownOptions {
  /** The stash name, used to rewrite root-relative image and link URLs. */
  stash: string;
  allowHtml?: boolean;
  highlight?: Highlight;
}

export function slugify(value: string): string {
  return value
    .toLowerCase()
    .trim()
    .replace(/[^\p{L}\p{N}\s-]/gu, "")
    .replace(/\s+/g, "-")
    .replace(/-+/g, "-")
    .replace(/^-|-$/g, "");
}

/**
 * The single markdown pipeline used by the publisher and by the Worker's
 * upload endpoint. The only difference is the optional syntax highlighter:
 * the build uses shiki, the Worker leaves fenced code escaped.
 */
export function createMarkdown(options: MarkdownOptions): MarkdownItInstance {
  const md = new MarkdownIt({
    html: options.allowHtml ?? false,
    linkify: true,
    typographer: true,
    highlight: (code, lang) => {
      const language = (lang || "text").toLowerCase();
      if (!options.highlight || language === "text" || language === "plain") return "";
      try {
        return options.highlight(code, language);
      } catch {
        return "";
      }
    },
  });

  md.use(anchor, {
    slugify,
    level: [1, 2, 3],
    permalink: anchor.permalink.linkInsideHeader({ symbol: "#", placement: "after", ariaHidden: true }),
  });
  md.use(footnote);
  md.use(taskLists, { enabled: false, label: true });
  md.renderer.rules.table_open = () => '<div class="table-wrap"><table>\n';
  md.renderer.rules.table_close = () => "</table></div>\n";

  md.core.ruler.push("stache-links", (state) => {
    for (const token of state.tokens) {
      if (token.type !== "inline" || !token.children) continue;
      for (const child of token.children) {
        if (child.type === "link_open") {
          const href = child.attrGet("href");
          if (typeof href !== "string") continue;
          if (/^https?:\/\//i.test(href)) {
            child.attrSet("target", "_blank");
            child.attrSet("rel", "noopener noreferrer");
          } else if (!href.startsWith("/") && !href.startsWith("#") && !/^[a-z]+:/i.test(href)) {
            child.attrSet("href", href.replace(/\.(md|markdown)(?=[#?]|$)/i, ".html"));
          }
        }
        if (child.type === "image") {
          const src = child.attrGet("src");
          if (typeof src === "string" && src.startsWith("/") && !src.startsWith("//")) {
            child.attrSet("src", `/s/${options.stash}${src}`);
          }
        }
      }
    }
  });

  return md;
}

export interface MarkdownPageInput {
  md: MarkdownItInstance;
  source: string;
  stash: string;
  siteTitle: string;
  description: string;
  pageTitle: string;
  pages: DocPageLink[];
  currentPath: string;
  builtAt: string;
}

export function renderMarkdownPage(input: MarkdownPageInput): { html: string; toc: TocEntry[] } {
  const { md, source } = input;
  const env: Record<string, unknown> = {};
  const tokens = md.parse(source, env);

  const toc: TocEntry[] = [];
  for (let index = 0; index < tokens.length; index += 1) {
    const token = tokens[index];
    if (!token || token.type !== "heading_open") continue;
    if (token.tag !== "h2" && token.tag !== "h3") continue;
    const id = token.attrGet("id");
    const inline = tokens[index + 1];
    if (typeof id !== "string" || !id || !inline || inline.type !== "inline") continue;
    toc.push({ level: token.tag === "h2" ? 2 : 3, id, text: inline.content });
  }

  return {
    toc,
    html: renderDocHtml({
      stash: input.stash,
      siteTitle: input.siteTitle,
      description: input.description,
      pageTitle: input.pageTitle,
      content: md.renderer.render(tokens, md.options, env),
      toc,
      pages: input.pages,
      currentPath: input.currentPath,
      builtAt: input.builtAt,
    }),
  };
}

/**
 * Front matter without a YAML parser: `key: value` pairs between `---` lines.
 * Values may be quoted. The build still uses full YAML; this is the subset the
 * Worker needs for an uploaded `.md` file.
 */
export function splitSimpleFrontMatter(source: string): {
  data: Record<string, string>;
  content: string;
} {
  const normalized = source.replace(/\r\n/g, "\n");
  if (!normalized.startsWith("---\n")) return { data: {}, content: normalized };
  const end = normalized.indexOf("\n---", 4);
  if (end === -1) return { data: {}, content: normalized };
  const block = normalized.slice(4, end);
  const content = normalized.slice(end + 4).replace(/^\n+/, "");
  const data: Record<string, string> = {};
  for (const line of block.split("\n")) {
    const match = line.match(/^([A-Za-z0-9_-]+):\s*(.*)$/);
    if (!match) continue;
    const key = match[1] as string;
    let value = (match[2] ?? "").trim();
    if (
      (value.startsWith('"') && value.endsWith('"')) ||
      (value.startsWith("'") && value.endsWith("'"))
    ) {
      value = value.slice(1, -1);
    }
    if (value) data[key] = value;
  }
  return { data, content };
}

/** First ATX heading, without markup, or null. */
export function firstHeading(content: string): string | null {
  const match = content.match(/^#\s+(.+)$/m);
  return match ? (match[1] as string).replace(/[*_`]/g, "").trim() : null;
}

/** Extract the literal front matter block so it survives a round trip. */
export function frontMatterBlock(source: string): string {
  const normalized = source.replace(/\r\n/g, "\n");
  if (!normalized.startsWith("---\n")) return "";
  const end = normalized.indexOf("\n---", 4);
  if (end === -1) return "";
  return normalized.slice(0, end + 4) + "\n";
}

export interface RenderedMarkdown {
  /** Raw `---` block including the trailing newline, or "" when absent. */
  frontmatter: string;
  /** Markdown body with the front matter stripped. */
  body: string;
  title: string;
  description: string;
  files: { path: string; bytes: Uint8Array; contentType: string }[];
}

/**
 * Render a markdown source into the two R2 objects a stache is made of: the
 * source `.md` itself and the generated `index.html` doc page.
 *
 * Pure (no R2, no DOM), so uploads, the collaborative editor's flusher and unit
 * tests all share exactly one rendering path.
 */
export function renderMarkdownSource(input: {
  stash: string;
  path: string;
  source: string;
  description: string;
  builtAt: string;
}): RenderedMarkdown {
  const htmlPath = htmlPathForMarkdown(input.path);
  const { data, content } = splitSimpleFrontMatter(input.source);
  // Front matter, then the first heading, then a useful filename. A generic
  // `index.md` leaves the title empty so the UI shows the stache slug instead
  // of "Index".
  const title =
    (data.title ?? "").trim() ||
    firstHeading(content) ||
    titleFromFilename(input.path);
  const description = (data.description ?? "").trim() || input.description;

  const rendered = renderMarkdownPage({
    md: createMarkdown({ stash: input.stash }),
    source: content,
    stash: input.stash,
    siteTitle: title || input.stash,
    description,
    pageTitle: title || input.stash,
    pages: [],
    currentPath: htmlPath,
    builtAt: input.builtAt,
  });

  return {
    frontmatter: frontMatterBlock(input.source),
    body: content,
    title,
    description,
    files: [
      {
        path: input.path,
        bytes: new TextEncoder().encode(input.source),
        contentType: "text/markdown; charset=utf-8",
      },
      {
        path: htmlPath,
        bytes: new TextEncoder().encode(rendered.html),
        contentType: "text/html; charset=utf-8",
      },
    ],
  };
}
