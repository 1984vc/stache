export type TTSSegmentKind = "heading" | "paragraph" | "list-item" | "blockquote" | "code";

export interface TTSSegment {
  index: number;
  kind: TTSSegmentKind;
  level?: number;
  sectionTitle: string;
  displayText: string;
  spokenText: string;
}

export const MAX_SEGMENT_CHARS = 1200;

function stripFrontmatter(md: string): string {
  if (!md.startsWith("---\n")) return md;
  const end = md.indexOf("\n---", 4);
  if (end < 0) return md;
  let after = end + "\n---".length;
  if (md[after] === "\r") after += 1;
  if (md[after] === "\n") after += 1;
  return md.slice(after);
}

export function stripInlineMarkup(input: string): string {
  let out = input;
  // Images and links: keep human-readable label/alt text.
  out = out.replace(/!\[([^\]]*)\]\([^)]*\)/g, "$1");
  out = out.replace(/\[([^\]]+)\]\((?:[^()]|\([^)]*\))*\)/g, "$1");
  out = out.replace(/\[([^\]]+)\]\[[^\]]*\]/g, "$1");
  // Footnotes and inline code.
  out = out.replace(/\[\^[^\]]+\]/g, "");
  out = out.replace(/`+([^`]+)`+/g, "$1");
  // Emphasis / strikethrough markers.
  out = out.replace(/\*\*\*([^*]+)\*\*\*/g, "$1");
  out = out.replace(/\*\*([^*]+)\*\*/g, "$1");
  out = out.replace(/__([^_]+)__/g, "$1");
  out = out.replace(/~~([^~]+)~~/g, "$1");
  out = out.replace(/(^|[^\w*])\*([^*\n]+)\*(?!\w)/g, "$1$2");
  out = out.replace(/(^|[^\w_])_([^_\n]+)_(?!\w)/g, "$1$2");
  // Inline HTML tags & common entities.
  out = out.replace(/<[^>]+>/g, "");
  out = out
    .replace(/&nbsp;/g, " ")
    .replace(/&amp;/g, "&")
    .replace(/&lt;/g, "<")
    .replace(/&gt;/g, ">")
    .replace(/&quot;/g, '"')
    .replace(/&#39;/g, "'");
  return out.replace(/\s+/g, " ").trim();
}

export function toSpokenText(display: string): string {
  let out = display;
  // Replace bare URLs with just the hostname so TTS does not read punctuation-heavy paths.
  out = out.replace(/\bhttps?:\/\/(?:www\.)?([^/\s?#)]+)[^\s)]*/gi, "$1");
  out = out.replace(/->|=>|→/g, " to ");
  out = out.replace(/&/g, " and ");
  return out.replace(/\s+/g, " ").trim();
}

export function splitLongText(text: string, maxChars = MAX_SEGMENT_CHARS): string[] {
  if (text.length <= maxChars) return [text];
  const sentences = text.match(/[^.!?]+[.!?]+(?:\s+|$)|[^.!?]+$/g) ?? [text];
  const chunks: string[] = [];
  let cur = "";
  const push = () => {
    if (cur.trim()) chunks.push(cur.trim());
    cur = "";
  };
  for (const raw of sentences) {
    let sentence = raw.trim();
    if (!sentence) continue;
    if (sentence.length > maxChars) {
      push();
      let rest = sentence;
      while (rest.length > maxChars) {
        let cut = rest.lastIndexOf(" ", maxChars);
        if (cut < Math.floor(maxChars * 0.5)) cut = maxChars;
        chunks.push(rest.slice(0, cut).trim());
        rest = rest.slice(cut).trim();
      }
      if (rest) cur = rest;
      continue;
    }
    if (cur && cur.length + 1 + sentence.length > maxChars) {
      push();
    }
    cur = cur ? cur + " " + sentence : sentence;
  }
  push();
  return chunks.length ? chunks : [text];
}

function isTableSeparator(line: string): boolean {
  return /^\s*\|?\s*:?-{3,}:?\s*(\|\s*:?-{3,}:?\s*)+\|?\s*$/.test(line);
}

function tableRowText(line: string): string {
  return line
    .trim()
    .replace(/^\|/, "")
    .replace(/\|$/, "")
    .split("|")
    .map((c) => stripInlineMarkup(c))
    .filter(Boolean)
    .join(", ");
}

export function parseMarkdownForTTS(markdown: string): TTSSegment[] {
  const normalized = stripFrontmatter(markdown.replace(/^\uFEFF/, "").replace(/\r\n?/g, "\n"));
  const lines = normalized.split("\n");
  const segments: TTSSegment[] = [];
  let sectionTitle = "";

  const pushText = (kind: TTSSegmentKind, raw: string, level?: number) => {
    const display = kind === "code" ? raw.trim() : stripInlineMarkup(raw);
    if (!display) return;
    let effectiveSection = sectionTitle;
    if (kind === "heading") {
      sectionTitle = display;
      effectiveSection = display;
    }
    for (const chunk of splitLongText(display)) {
      const spoken = kind === "code" ? "Code block." : toSpokenText(chunk);
      if (!spoken) continue;
      if (spoken.length > 3800) {
        // Pathological symbol-heavy text can expand past the backend limit; split with display text kept in sync.
        for (const part of splitLongText(spoken, 3800)) {
          const segment: TTSSegment = {
            index: segments.length,
            kind,
            sectionTitle: effectiveSection,
            displayText: part,
            spokenText: part,
          };
          if (level != null) segment.level = level;
          segments.push(segment);
        }
        continue;
      }
      const segment: TTSSegment = {
        index: segments.length,
        kind,
        sectionTitle: effectiveSection,
        displayText: chunk,
        spokenText: spoken,
      };
      if (level != null) segment.level = level;
      segments.push(segment);
    }
  };

  let paraKind: TTSSegmentKind = "paragraph";
  let paraLines: string[] = [];
  let inFence = false;
  let fenceChar = "";
  let fenceLen = 0;
  let fenceInfo = "";
  let fenceLines: string[] = [];

  const flushPara = () => {
    if (paraLines.length === 0) {
      paraKind = "paragraph";
      return;
    }
    pushText(paraKind, paraLines.join(" "));
    paraLines = [];
    paraKind = "paragraph";
  };

  for (let i = 0; i < lines.length; i++) {
    const line = lines[i] ?? "";
    const trimmed = line.trim();

    if (inFence) {
      const close = line.match(/^\s*(`{3,}|~{3,})\s*$/);
      if (close && close[1]![0] === fenceChar && close[1]!.length >= fenceLen) {
        const code = fenceLines.join("\n").trim();
        const displayCode = code ? (fenceInfo ? `${fenceInfo}\n${code}` : code) : fenceInfo;
        pushText("code", displayCode || "code");
        inFence = false;
        fenceChar = "";
        fenceLen = 0;
        fenceInfo = "";
        fenceLines = [];
      } else {
        fenceLines.push(line);
      }
      continue;
    }

    if (trimmed === "") {
      flushPara();
      continue;
    }

    const fenceOpen = line.match(/^\s*(`{3,}|~{3,})(.*)$/);
    if (fenceOpen) {
      flushPara();
      inFence = true;
      fenceChar = fenceOpen[1]![0]!;
      fenceLen = fenceOpen[1]!.length;
      fenceInfo = (fenceOpen[2] || "").trim();
      fenceLines = [];
      continue;
    }

    // Horizontal rule (checked before list markers so `---` is not treated as a bullet).
    if (/^\s{0,3}([-*_])(?:\s*\1){2,}\s*$/.test(line)) {
      flushPara();
      continue;
    }

    const headingMatch = line.match(/^\s{0,3}(#{1,6})\s+(.*?)\s*#*\s*$/);
    if (headingMatch) {
      flushPara();
      const level = headingMatch[1]!.length;
      const title = headingMatch[2] || "";
      if (title.trim()) pushText("heading", title, level);
      continue;
    }

    // Simple pipe table: header row + separator + body rows.
    if (line.includes("|") && i + 1 < lines.length && isTableSeparator(lines[i + 1] ?? "")) {
      flushPara();
      const header = tableRowText(line);
      if (header) pushText("paragraph", header);
      i += 1; // skip separator
      while (i + 1 < lines.length) {
        const next = lines[i + 1] ?? "";
        if (!next.trim() || !next.includes("|")) break;
        i += 1;
        const row = tableRowText(next);
        if (row) pushText("paragraph", row);
      }
      continue;
    }

    if (/^\s{0,3}>\s?/.test(line)) {
      if (paraKind !== "blockquote") {
        flushPara();
        paraKind = "blockquote";
      }
      paraLines.push(line.replace(/^\s{0,3}>\s?/, ""));
      continue;
    }

    const listMatch = line.match(/^\s*([-*+]|\d+[.)])\s+(.*)$/);
    if (listMatch) {
      flushPara();
      paraKind = "list-item";
      let content = listMatch[2] || "";
      content = content.replace(/^\[[ xX]\]\s+/, "");
      paraLines.push(content);
      continue;
    }

    paraLines.push(trimmed);
  }

  if (inFence) {
    const code = fenceLines.join("\n").trim();
    pushText("code", code ? (fenceInfo ? `${fenceInfo}\n${code}` : code) : fenceInfo || "code");
  }
  flushPara();

  return segments.map((segment, index) => ({ ...segment, index }));
}
