/**
 * The stache markdown editor: TipTap on top of a Yjs document, synced by the
 * `StashState` Durable Object.
 *
 * Bundled by `scripts/build-editor.mjs` into `/assets/editor.<hash>.js`, and
 * loaded lazily by the frame shell when an admin clicks "Edit".
 */
import { Editor, getSchema } from "@tiptap/core";
import StarterKit from "@tiptap/starter-kit";
import TaskList from "@tiptap/extension-task-list";
import TaskItem from "@tiptap/extension-task-item";
import { TableKit } from "@tiptap/extension-table";
import Image from "@tiptap/extension-image";
import { Markdown, type MarkdownManager } from "@tiptap/markdown";
import { createMarkdownManager } from "./markdown";
import Collaboration from "@tiptap/extension-collaboration";
import { CollaborationCaret } from "@tiptap/extension-collaboration-caret";
import * as Y from "yjs";
import { Awareness } from "y-protocols/awareness";
import { prosemirrorJSONToYXmlFragment } from "@tiptap/y-tiptap";
import { StacheCollabProvider, type ProviderStatus } from "./provider";
import { createAIPanel } from "./ai-panel";
import "./editor.css";

const FIELD = "default";

interface AIAttachment {
  destroy(): void;
}

/**
 * Ask the server whether editor AI is enabled for this admin, then mount the
 * toolbar toggle and lazy chat panel inside the editor's `.ed-body` row.
 */
async function attachAI(
  editor: Editor,
  manager: MarkdownManager,
  toolbar: HTMLElement,
  filePath?: string,
): Promise<AIAttachment> {
  const noop: AIAttachment = { destroy() {} };
  let status: { enabled?: boolean; model?: string } | null = null;
  try {
    const res = await fetch("/api/ai/status", { headers: { Accept: "application/json" } });
    if (!res.ok) return noop;
    status = await res.json();
  } catch {
    return noop;
  }
  if (!status?.enabled) return noop;
  const stage = toolbar.parentElement;
  const host = (stage?.querySelector(".ed-body") as HTMLElement | null) || stage;
  if (!host) return noop;

  const button = document.createElement("button");
  button.type = "button";
  button.className = "ed-btn ed-ai-toggle";
  button.textContent = "AI";
  button.title = "Toggle AI assistant (Ctrl/Cmd+K)";
  toolbar.appendChild(button);

  const panel = createAIPanel({
    editor,
    manager,
    filePath,
    host,
    model: status.model || "AI",
    onOpenChange: (open) => button.classList.toggle("on", open),
  });

  button.addEventListener("click", (event) => {
    event.preventDefault();
    panel.toggle();
  });

  const dom = editor.view.dom;
  const onKeyDown = (event: KeyboardEvent) => {
    if ((event.metaKey || event.ctrlKey) && event.key.toLowerCase() === "k") {
      event.preventDefault();
      panel.toggle();
    }
  };
  dom.addEventListener("keydown", onKeyDown);

  return {
    destroy() {
      dom.removeEventListener("keydown", onKeyDown);
      panel.destroy();
      button.remove();
    },
  };
}

export interface StartEditorOptions {
  /** Element the ProseMirror view mounts into. */
  mount: HTMLElement;
  /** Element the formatting toolbar renders into. */
  toolbar: HTMLElement;
  stash: string;
  path: string;
  /** Full bucket-relative path, shown to the AI assistant. */
  filePath?: string;
  user: { email: string; name: string };
  onStatus?: (status: ProviderStatus, detail?: string) => void;
}

export interface StacheEditorHandle {
  destroy(): void;
  flush(): Promise<void>;
  /** Serialized markdown of the current document. */
  markdown(): string;
}

const TOOLBAR: { label: string; title: string; run: (editor: Editor) => void; active?: string }[] = [
  { label: "H1", title: "Heading 1", run: (e) => e.chain().focus().toggleHeading({ level: 1 }).run(), active: "heading1" },
  { label: "H2", title: "Heading 2", run: (e) => e.chain().focus().toggleHeading({ level: 2 }).run(), active: "heading2" },
  { label: "H3", title: "Heading 3", run: (e) => e.chain().focus().toggleHeading({ level: 3 }).run(), active: "heading3" },
  { label: "B", title: "Bold", run: (e) => e.chain().focus().toggleBold().run(), active: "bold" },
  { label: "I", title: "Italic", run: (e) => e.chain().focus().toggleItalic().run(), active: "italic" },
  { label: "S", title: "Strikethrough", run: (e) => e.chain().focus().toggleStrike().run(), active: "strike" },
  { label: "code", title: "Inline code", run: (e) => e.chain().focus().toggleCode().run(), active: "code" },
  { label: "• list", title: "Bullet list", run: (e) => e.chain().focus().toggleBulletList().run(), active: "bulletList" },
  { label: "1. list", title: "Numbered list", run: (e) => e.chain().focus().toggleOrderedList().run(), active: "orderedList" },
  { label: "☑", title: "Task list", run: (e) => e.chain().focus().toggleTaskList().run(), active: "taskList" },
  { label: "”", title: "Quote", run: (e) => e.chain().focus().toggleBlockquote().run(), active: "blockquote" },
  { label: "{ }", title: "Code block", run: (e) => e.chain().focus().toggleCodeBlock().run(), active: "codeBlock" },
  { label: "—", title: "Divider", run: (e) => e.chain().focus().setHorizontalRule().run() },
];

function buildExtensions(withHistory = false) {
  return [
    StarterKit.configure({
      // The collaboration extension owns history; StarterKit's would fork it.
      ...(withHistory ? {} : { undoRedo: false }),
      link: {
        openOnClick: false,
        autolink: true,
        defaultProtocol: "https",
      },
      heading: { levels: [1, 2, 3, 4] },
      codeBlock: { HTMLAttributes: { class: "md-code" } },
    }),
    TaskList,
    TaskItem.configure({ nested: true }),
    TableKit.configure({ table: { resizable: false } }),
    Image.configure({ inline: false, allowBase64: true }),
    Markdown.configure({ indentation: { style: "space", size: 2 } }),
  ];
}

/** Parse markdown into the Yjs fragment the collaboration plugin reads. */
function seedFragment(doc: Y.Doc, extensions: ReturnType<typeof buildExtensions>, markdown: string): void {
  const manager = createMarkdownManager(extensions);
  const json = manager.parse(markdown);
  const schema = getSchema(extensions);
  prosemirrorJSONToYXmlFragment(schema, json, doc.getXmlFragment(FIELD));
}

const USER_COLORS = [
  "#7c7bf7",
  "#f59e0b",
  "#22d3ee",
  "#f472b6",
  "#4ade80",
  "#a78bfa",
  "#fb7185",
  "#38bdf8",
];

export function colorFor(email: string): string {
  let hash = 0;
  for (let index = 0; index < email.length; index += 1) {
    hash = (hash * 31 + email.charCodeAt(index)) >>> 0;
  }
  return USER_COLORS[hash % USER_COLORS.length] as string;
}

export async function startEditor(options: StartEditorOptions): Promise<StacheEditorHandle> {
  const { mount, toolbar, stash, path, user } = options;
  const userColor = colorFor(user.email);
  const extensions = buildExtensions();
  const manager = createMarkdownManager(extensions);

  const doc = new Y.Doc();
  const awareness = new Awareness(doc);
  awareness.setLocalStateField("user", { name: user.name, color: userColor, email: user.email });

  let editor: Editor | null = null;
  let seeded = false;
  let lastMarkdown = "";

  const provider = new StacheCollabProvider({
    url: `/api/stashes/${encodeURIComponent(stash)}/collab?path=${encodeURIComponent(path)}`,
    doc,
    awareness,
    onStatus: (status, detail) => options.onStatus?.(status, detail),
    onSeed: (hello) => {
      if (seeded || !hello.markdown) return;
      seeded = true;
      seedFragment(doc, extensions, hello.markdown);
      provider.sendSeed(Y.encodeStateAsUpdate(doc), hello.sourceSha);
    },
    onExternalUpdate: () => {
      window.dispatchEvent(new CustomEvent("stache:external-update"));
    },
  });

  editor = new Editor({
    element: mount,
    extensions: [
      ...extensions,
      Collaboration.configure({ document: doc, field: FIELD }),
      CollaborationCaret.configure({
        provider: { awareness },
        user: { name: user.name, color: userColor },
      }),
    ],
    content: "",
    autofocus: "end",
    editorProps: {
      attributes: { class: "stache-editor", spellcheck: "true" },
    },
    onUpdate: ({ editor: instance }) => {
      const markdown = manager.serialize(instance.getJSON());
      if (markdown === lastMarkdown) return;
      lastMarkdown = markdown;
      provider.queueSnapshot(markdown);
    },
  });

  // Fill the toolbar. Re-render active states on selection changes.
  const buttons: { el: HTMLButtonElement; spec: (typeof TOOLBAR)[number] }[] = [];
  for (const spec of TOOLBAR) {
    const el = document.createElement("button");
    el.type = "button";
    el.className = "ed-btn";
    el.textContent = spec.label;
    el.title = spec.title;
    el.addEventListener("click", (event) => {
      event.preventDefault();
      spec.run(editor as Editor);
      syncToolbar();
    });
    toolbar.appendChild(el);
    buttons.push({ el, spec });
  }

  const linkButton = document.createElement("button");
  linkButton.type = "button";
  linkButton.className = "ed-btn";
  linkButton.textContent = "link";
  linkButton.title = "Toggle link";
  linkButton.addEventListener("click", (event) => {
    event.preventDefault();
    const instance = editor as Editor;
    if (instance.isActive("link")) {
      instance.chain().focus().unsetLink().run();
      return;
    }
    const href = window.prompt("Link URL", "https://");
    if (!href) return;
    instance.chain().focus().extendMarkRange("link").setLink({ href }).run();
  });
  toolbar.appendChild(linkButton);

  const sep = document.createElement("span");
  sep.className = "ed-sep";
  toolbar.appendChild(sep);

  const undo = document.createElement("button");
  undo.type = "button";
  undo.className = "ed-btn";
  undo.textContent = "undo";
  undo.title = "Undo";
  undo.addEventListener("click", (event) => {
    event.preventDefault();
    (editor as Editor).chain().focus().undo().run();
  });
  toolbar.appendChild(undo);

  const redo = document.createElement("button");
  redo.type = "button";
  redo.className = "ed-btn";
  redo.textContent = "redo";
  redo.title = "Redo";
  redo.addEventListener("click", (event) => {
    event.preventDefault();
    (editor as Editor).chain().focus().redo().run();
  });
  toolbar.appendChild(redo);

  const raw = document.createElement("button");
  raw.type = "button";
  raw.className = "ed-btn ed-raw-toggle";
  raw.textContent = "raw md";
  raw.title = "Show the markdown this document saves to";
  raw.addEventListener("click", (event) => {
    event.preventDefault();
    const panel = document.getElementById("ed-raw");
    if (!panel) return;
    if (panel.hidden) {
      panel.querySelector("textarea")!.value = manager.serialize((editor as Editor).getJSON());
      panel.hidden = false;
      const scroll = document.querySelector(".ed-scroll");
      if (scroll instanceof HTMLElement) scroll.hidden = true;
      raw.classList.add("on");
    } else {
      panel.hidden = true;
      const scroll = document.querySelector(".ed-scroll");
      if (scroll instanceof HTMLElement) scroll.hidden = false;
      raw.classList.remove("on");
    }
  });
  toolbar.appendChild(raw);

  function syncToolbar(): void {
    const instance = editor;
    if (!instance) return;
    for (const { el, spec } of buttons) {
      el.classList.toggle("on", spec.active ? instance.isActive(spec.active) : false);
    }
  }

  editor.on("selectionUpdate", syncToolbar);
  editor.on("transaction", syncToolbar);
  syncToolbar();

  let destroyed = false;
  let ai: AIAttachment | null = null;
  void attachAI(editor, manager, toolbar, options.filePath || path).then((handle) => {
    if (destroyed) {
      handle.destroy();
      return;
    }
    ai = handle;
  });

  return {
    destroy() {
      destroyed = true;
      ai?.destroy();
      ai = null;
      editor?.destroy();
      editor = null;
      provider.destroy();
      awareness.destroy();
      doc.destroy();
      void path;
    },
    async flush() {
      if (editor) {
        const markdown = manager.serialize(editor.getJSON());
        provider.queueSnapshot(markdown);
      }
      await provider.flush();
    },
    markdown() {
      return editor ? manager.serialize(editor.getJSON()) : "";
    },
  };
}

export interface StartLocalEditorOptions {
  mount: HTMLElement;
  toolbar: HTMLElement;
  initialMarkdown: string;
  /** Display path, shown to the AI assistant. */
  filePath?: string;
  onSave: (markdown: string) => Promise<void>;
  onStatus?: (status: ProviderStatus, detail?: string) => void;
}

function splitFrontmatter(md: string): { frontmatter: string; body: string } {
  const m = md.match(/^---\r?\n[\s\S]*?\r?\n---\r?\n?/);
  if (!m) return { frontmatter: "", body: md };
  return { frontmatter: m[0], body: md.slice(m[0].length) };
}

export async function startLocalMarkdownEditor(options: StartLocalEditorOptions): Promise<StacheEditorHandle> {
  const { mount, toolbar, initialMarkdown, onSave } = options;
  const extensions = buildExtensions(true);
  const manager = createMarkdownManager(extensions);

  let { frontmatter, body: initialBody } = splitFrontmatter(initialMarkdown);
  const fullMarkdown = (body: string) => (frontmatter ? frontmatter + "\n" + body.replace(/^\r?\n+/, "") : body);

  let lastSaved = initialMarkdown;
  let pending: string | null = null;
  let timer: number | null = null;
  let saving = false;

  const doSave = async (md: string) => {
    if (md === lastSaved) {
      options.onStatus?.("saved");
      return;
    }
    saving = true;
    options.onStatus?.("dirty", "Saving...");
    try {
      await onSave(md);
      lastSaved = md;
      options.onStatus?.("saved");
    } catch (err: any) {
      options.onStatus?.("error", err?.message || "Save failed");
      throw err;
    } finally {
      saving = false;
    }
  };

  const scheduleSave = (md: string) => {
    pending = md;
    options.onStatus?.("dirty");
    if (timer !== null) window.clearTimeout(timer);
    timer = window.setTimeout(() => {
      timer = null;
      const toSave = pending;
      pending = null;
      if (toSave !== null && !saving) {
        void doSave(toSave).catch(() => {});
      }
    }, 1200);
  };

  const editor = new Editor({
    element: mount,
    extensions,
    content: manager.parse(initialBody),
    autofocus: false,
    editorProps: {
      attributes: { class: "stache-editor", spellcheck: "true" },
    },
    onUpdate: ({ editor: instance }) => {
      const md = fullMarkdown(manager.serialize(instance.getJSON()));
      if (md !== lastSaved) scheduleSave(md);
    },
  });

  const buttons: { el: HTMLButtonElement; spec: (typeof TOOLBAR)[number] }[] = [];
  for (const spec of TOOLBAR) {
    const btn = document.createElement("button");
    btn.type = "button";
    btn.className = "ed-btn";
    btn.textContent = spec.label;
    btn.title = spec.title;
    btn.addEventListener("click", (event) => {
      event.preventDefault();
      spec.run(editor);
      syncToolbar();
    });
    toolbar.appendChild(btn);
    buttons.push({ el: btn, spec });
  }

  const sep = document.createElement("span");
  sep.className = "ed-sep";
  toolbar.appendChild(sep);

  const undo = document.createElement("button");
  undo.type = "button";
  undo.className = "ed-btn";
  undo.textContent = "undo";
  undo.addEventListener("click", (e) => {
    e.preventDefault();
    editor.chain().focus().undo().run();
  });
  toolbar.appendChild(undo);

  const redo = document.createElement("button");
  redo.type = "button";
  redo.className = "ed-btn";
  redo.textContent = "redo";
  redo.addEventListener("click", (e) => {
    e.preventDefault();
    editor.chain().focus().redo().run();
  });
  toolbar.appendChild(redo);

  const raw = document.createElement("button");
  raw.type = "button";
  raw.className = "ed-btn ed-raw-toggle";
  raw.textContent = "raw md";
  raw.addEventListener("click", (event) => {
    event.preventDefault();
    const panel = document.getElementById("ed-raw");
    if (!panel) return;
    const ta = panel.querySelector("textarea")!;
    if (panel.hidden) {
      ta.value = fullMarkdown(manager.serialize(editor.getJSON()));
      panel.hidden = false;
      const scroll = document.querySelector(".ed-scroll");
      if (scroll instanceof HTMLElement) scroll.hidden = true;
      raw.classList.add("on");
    } else {
      const edited = ta.value;
      const split = splitFrontmatter(edited);
      frontmatter = split.frontmatter;
      if (edited !== fullMarkdown(manager.serialize(editor.getJSON()))) {
        editor.commands.setContent(manager.parse(split.body));
        scheduleSave(edited);
      }
      panel.hidden = true;
      const scroll = document.querySelector(".ed-scroll");
      if (scroll instanceof HTMLElement) scroll.hidden = false;
      raw.classList.remove("on");
    }
  });
  toolbar.appendChild(raw);

  function syncToolbar(): void {
    for (const { el: btn, spec } of buttons) {
      btn.classList.toggle("on", spec.active ? editor.isActive(spec.active) : false);
    }
  }
  editor.on("selectionUpdate", syncToolbar);
  editor.on("transaction", syncToolbar);
  syncToolbar();
  options.onStatus?.("saved");

  let destroyed = false;
  let ai: AIAttachment | null = null;
  void attachAI(editor, manager, toolbar, options.filePath).then((handle) => {
    if (destroyed) {
      handle.destroy();
      return;
    }
    ai = handle;
  });

  return {
    destroy() {
      destroyed = true;
      ai?.destroy();
      ai = null;
      if (timer !== null) window.clearTimeout(timer);
      editor.destroy();
    },
    async flush() {
      if (timer !== null) {
        window.clearTimeout(timer);
        timer = null;
      }
      const panel = document.getElementById("ed-raw");
      if (panel && !panel.hidden) {
        const ta = panel.querySelector("textarea");
        if (ta) {
          await doSave(ta.value);
          return;
        }
      }
      const md = fullMarkdown(manager.serialize(editor.getJSON()));
      pending = null;
      await doSave(md);
    },
    markdown() {
      return fullMarkdown(manager.serialize(editor.getJSON()));
    },
  };
}
