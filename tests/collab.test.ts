import { describe, expect, it } from "vitest";
import * as Y from "yjs";
import * as encoding from "lib0/encoding";
import * as decoding from "lib0/decoding";
import * as awarenessProtocol from "y-protocols/awareness";
import * as syncProtocol from "y-protocols/sync";
import { getSchema } from "@tiptap/core";
import StarterKit from "@tiptap/starter-kit";
import TaskList from "@tiptap/extension-task-list";
import TaskItem from "@tiptap/extension-task-item";
import { TableKit } from "@tiptap/extension-table";
import { Markdown, MarkdownManager } from "@tiptap/markdown";
import {
  prosemirrorJSONToYXmlFragment,
  yDocToProsemirrorJSON,
} from "@tiptap/y-tiptap";
import {
  MESSAGE_AWARENESS,
  MESSAGE_SYNC,
  decodeAwareness,
  encodeSyncStep1,
  encodeUpdate,
} from "../editor/protocol";
import { frontMatterBlock, renderMarkdownSource } from "../shared/markdown";

const extensions = [
  StarterKit.configure({ undoRedo: false }),
  TaskList,
  TaskItem.configure({ nested: true }),
  TableKit,
  Markdown.configure({ indentation: { style: "space", size: 2 } }),
];

function manager(): MarkdownManager {
  return new MarkdownManager({ extensions });
}

/** The exact conversion the editor performs when it seeds a document. */
function seedDoc(markdown: string): Y.Doc {
  const doc = new Y.Doc();
  const json = manager().parse(markdown);
  prosemirrorJSONToYXmlFragment(getSchema(extensions), json, doc.getXmlFragment("default"));
  return doc;
}

const SAMPLE = `# Quarterly update

Some **bold** text and a [link](https://example.com).

## Numbers

- one
- two

- [ ] pending task
- [x] done task

| Quarter | ARR |
| --- | --- |
| Q4 | $1M |

\`\`\`ts
const x = 1;
\`\`\`
`;

describe("collab protocol framing", () => {
  it("frames a sync step 1 with the expected message type", () => {
    const doc = new Y.Doc();
    const bytes = encodeSyncStep1(doc);
    const decoder = decoding.createDecoder(bytes);
    expect(decoding.readVarUint(decoder)).toBe(MESSAGE_SYNC);
  });

  it("wraps raw updates so the server can relay them verbatim", () => {
    const doc = new Y.Doc();
    doc.getText("t").insert(0, "hello");
    const update = Y.encodeStateAsUpdate(doc);
    const framed = encodeUpdate(update);
    const decoder = decoding.createDecoder(framed);
    expect(decoding.readVarUint(decoder)).toBe(MESSAGE_SYNC);
    // `writeUpdate` nests the raw update behind its own message type.
    expect(decoding.readVarUint(decoder)).toBe(syncProtocol.messageYjsUpdate);
    expect(decoding.readVarUint8Array(decoder)).toEqual(update);
  });

  it("round-trips awareness payloads including removals", () => {
    const doc = new Y.Doc();
    const awareness = new awarenessProtocol.Awareness(doc);
    awareness.setLocalStateField("user", { name: "Mark", color: "#7c7bf7" });

    const payload = awarenessProtocol.encodeAwarenessUpdate(awareness, [doc.clientID]);
    const decoded = decodeAwareness(payload);
    expect(decoded).toHaveLength(1);
    expect(decoded[0]?.clientId).toBe(doc.clientID);
    expect(JSON.parse(decoded[0]?.state ?? "{}").user.name).toBe("Mark");

    // Removal is a null state at a higher clock, which is what the DO emits
    // when a socket disconnects.
    const removal = new awarenessProtocol.Awareness(new Y.Doc());
    removal.meta.set(doc.clientID, { clock: 5, lastUpdated: Date.now() });
    const removalPayload = awarenessProtocol.encodeAwarenessUpdate(removal, [doc.clientID]);
    const removalDecoded = decodeAwareness(removalPayload);
    expect(removalDecoded[0]?.state).toBeNull();
    expect(removalDecoded[0]?.clock).toBe(5);
    removal.destroy();
    awareness.destroy();
  });

  it("puts the awareness payload behind the awareness message type", () => {
    const doc = new Y.Doc();
    const awareness = new awarenessProtocol.Awareness(doc);
    awareness.setLocalStateField("user", { name: "Mark" });
    const encoder = encoding.createEncoder();
    encoding.writeVarUint(encoder, MESSAGE_AWARENESS);
    encoding.writeVarUint8Array(
      encoder,
      awarenessProtocol.encodeAwarenessUpdate(awareness, [doc.clientID]),
    );
    const decoder = decoding.createDecoder(encoding.toUint8Array(encoder));
    expect(decoding.readVarUint(decoder)).toBe(MESSAGE_AWARENESS);
    expect(decodeAwareness(decoding.readVarUint8Array(decoder))[0]?.clientId).toBe(doc.clientID);
    awareness.destroy();
  });
});

describe("markdown <-> Yjs round trip", () => {
  it("seeds a Yjs document from markdown and reads the same markdown back", () => {
    const doc = seedDoc(SAMPLE);
    const json = yDocToProsemirrorJSON(doc, "default");
    const markdown = manager().serialize(json as never);
    expect(markdown).toContain("# Quarterly update");
    expect(markdown).toContain("**bold**");
    expect(markdown).toContain("[link](https://example.com)");
    expect(markdown).toContain("- one");
    expect(markdown).toContain("[ ] pending task");
    expect(markdown).toContain("| Quarter | ARR |");
    expect(markdown).toContain("```ts");
    doc.destroy();
  });

  it("produces an empty document for empty markdown", () => {
    const doc = seedDoc("");
    const json = yDocToProsemirrorJSON(doc, "default");
    expect(json.type).toBe("doc");
    expect(manager().parse("")).toBeTruthy();
    doc.destroy();
  });

  it("merges concurrent edits from two clients without losing either", () => {
    const base = seedDoc("# Title\n\nshared line\n");
    const update = Y.encodeStateAsUpdate(base);

    const a = new Y.Doc();
    const b = new Y.Doc();
    Y.applyUpdate(a, update);
    Y.applyUpdate(b, update);

    a.getXmlFragment("default").insert(0, [new Y.XmlElement("paragraph")]);
    b.getXmlFragment("default").insert(0, [new Y.XmlElement("paragraph")]);

    const updateA = Y.encodeStateAsUpdate(a, Y.encodeStateVector(b));
    const updateB = Y.encodeStateAsUpdate(b, Y.encodeStateVector(a));
    Y.applyUpdate(b, updateA);
    Y.applyUpdate(a, updateB);

    expect(Y.encodeStateVector(a)).toEqual(Y.encodeStateVector(b));
    expect(Y.encodeStateAsUpdate(a)).toEqual(Y.encodeStateAsUpdate(b));
    base.destroy();
    a.destroy();
    b.destroy();
  });

  it("re-applying the same seed update is idempotent (the DO re-sends state on reconnect)", () => {
    const doc = seedDoc(SAMPLE);
    const update = Y.encodeStateAsUpdate(doc);
    const other = new Y.Doc();
    Y.applyUpdate(other, update);
    const once = Y.encodeStateAsUpdate(other);
    Y.applyUpdate(other, update);
    expect(Y.encodeStateAsUpdate(other)).toEqual(once);
    doc.destroy();
    other.destroy();
  });
});

describe("front matter", () => {
  it("keeps the literal front matter block out of the editor body", () => {
    const source = "---\ntitle: Launch plan\ndescription: Q4\n---\n\n# Launch\n\nBody.\n";
    expect(frontMatterBlock(source)).toBe("---\ntitle: Launch plan\ndescription: Q4\n---\n");

    const rendered = renderMarkdownSource({
      stash: "launch",
      path: "doc.md",
      source,
      description: "",
      builtAt: "2026-12-10T00:00:00.000Z",
    });
    expect(rendered.frontmatter).toBe("---\ntitle: Launch plan\ndescription: Q4\n---\n");
    expect(rendered.body).toBe("# Launch\n\nBody.\n");
    expect(rendered.title).toBe("Launch plan");
    expect(rendered.files.map((file) => file.path).sort()).toEqual(["doc.md", "index.html"]);
  });

  it("returns an empty block when there is no front matter", () => {
    expect(frontMatterBlock("# Just a doc\n")).toBe("");
    expect(frontMatterBlock("---\nnot closed\n")).toBe("");
  });

  it("does not name a doc after a generic index file", () => {
    const index = renderMarkdownSource({
      stash: "robot-sim-a3f9",
      path: "index.md",
      source: "Just a paragraph.\n",
      description: "",
      builtAt: "2026-12-10T00:00:00.000Z",
    });
    expect(index.title).toBe("");
    // The rendered page still gets a title, using the slug.
    const html = new TextDecoder().decode(
      index.files.find((file) => file.path === "index.html")?.bytes,
    );
    expect(html).toContain("<title>robot-sim-a3f9</title>");

    const named = renderMarkdownSource({
      stash: "notes",
      path: "q3-notes.md",
      source: "Just a paragraph.\n",
      description: "",
      builtAt: "2026-12-10T00:00:00.000Z",
    });
    expect(named.title).toBe("Q3 notes");
  });

  it("renders the doc page from the markdown body", () => {
    const rendered = renderMarkdownSource({
      stash: "launch",
      path: "notes.md",
      source: "# Launch\n\nBody **here**.\n",
      description: "A plan",
      builtAt: "2026-12-10T00:00:00.000Z",
    });
    const html = new TextDecoder().decode(
      rendered.files.find((file) => file.path === "index.html")?.bytes,
    );
    expect(html).toContain("<h1");
    expect(html).toContain("Launch");
    expect(html).toContain("A plan");
    expect(rendered.title).toBe("Launch");
  });
});
