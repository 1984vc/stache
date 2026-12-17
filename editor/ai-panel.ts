import type { Editor } from "@tiptap/core";
import type { MarkdownManager } from "@tiptap/markdown";
import {
  AI_TOOL_DEFINITIONS,
  executeEditorTool,
  type ActiveSelection,
  type AIToolCall,
} from "./ai-tools";

export interface AIPanelOptions {
  editor: Editor;
  manager: MarkdownManager;
  filePath?: string;
  host: HTMLElement;
  model: string;
  onOpenChange?: (open: boolean) => void;
}

export interface AIPanelHandle {
  show(): void;
  hide(): void;
  toggle(): void;
  isOpen(): boolean;
  destroy(): void;
}

interface ChatMessage {
  role: "system" | "user" | "assistant" | "tool";
  content?: string | null;
  tool_calls?: AIToolCall[];
  tool_call_id?: string;
}

interface StreamResult {
  content: string;
  toolCalls: AIToolCall[];
}

const MAX_TOOL_ROUNDS = 6;

const TOOL_LABELS: Record<string, string> = {
  read_document: "Read document",
  read_selection: "Read selection",
  replace_selection: "Replaced selection",
  edit_document: "Edited document",
  insert_content: "Inserted content",
};

const QUICK_PROMPTS: { label: string; prompt: string }[] = [
  {
    label: "Proofread",
    prompt: "Proofread the document and fix any spelling, grammar, and clarity issues without changing the meaning.",
  },
  {
    label: "Tighten",
    prompt: "Tighten the writing while keeping the meaning and facts intact.",
  },
  {
    label: "Summarize",
    prompt: "Add a brief summary at the top of the document.",
  },
  {
    label: "Checklist",
    prompt: "Turn this document into a concise, actionable checklist.",
  },
];

function h<K extends keyof HTMLElementTagNameMap>(
  tag: K,
  className?: string,
  text?: string,
): HTMLElementTagNameMap[K] {
  const node = document.createElement(tag);
  if (className) node.className = className;
  if (text !== undefined) node.textContent = text;
  return node;
}

function systemPrompt(filePath?: string): string {
  const where = filePath ? ` at ${filePath}` : "";
  return [
    `You are an editing assistant inside the Stache markdown editor${where}.`,
    "You edit the document by calling the provided tools. Prefer minimal, targeted edits and keep the author's voice and existing formatting.",
    "If the user has a highlighted selection and asks about or to change 'this'/'the selection', call read_selection first and use replace_selection.",
    "Otherwise call read_document before making edits so your old_text matches the current markdown exactly.",
    "After editing, briefly explain what you changed. Do not output the entire document unless asked.",
  ].join("\n");
}

function parseErrorMessage(text: string, status: number): string {
  try {
    const data = JSON.parse(text);
    if (data && typeof data.message === "string" && data.message.trim()) return data.message;
    if (data && typeof data.error === "string" && data.error.trim()) return data.error;
  } catch {
    // ignore
  }
  return text.trim() || `Request failed (HTTP ${status})`;
}

async function streamCompletion(
  messages: ChatMessage[],
  signal: AbortSignal,
  onContent: (text: string) => void,
): Promise<StreamResult> {
  const res = await fetch("/api/ai/chat", {
    method: "POST",
    headers: {
      "Content-Type": "application/json",
      "X-Stache-CSRF": "1",
    },
    body: JSON.stringify({ messages, tools: AI_TOOL_DEFINITIONS }),
    signal,
  });
  if (!res.ok) {
    const text = await res.text().catch(() => "");
    throw new Error(parseErrorMessage(text, res.status));
  }
  if (!res.body) {
    throw new Error("Response streaming is not supported by this browser.");
  }

  const reader = res.body.getReader();
  const decoder = new TextDecoder();
  let buffer = "";
  let content = "";
  const pendingTools = new Map<number, { id: string; name: string; args: string }>();

  const handleLine = (line: string) => {
    const trimmed = line.trim();
    if (!trimmed.startsWith("data:")) return;
    const data = trimmed.slice(5).trim();
    if (!data || data === "[DONE]") return;
    let chunk: any;
    try {
      chunk = JSON.parse(data);
    } catch {
      return;
    }
    const choice = chunk?.choices?.[0];
    if (!choice) return;
    const delta = choice.delta || {};
    if (typeof delta.content === "string" && delta.content) {
      content += delta.content;
      onContent(content);
    }
    if (Array.isArray(delta.tool_calls)) {
      for (const tc of delta.tool_calls) {
        const index = typeof tc.index === "number" ? tc.index : 0;
        let entry = pendingTools.get(index);
        if (!entry) {
          entry = { id: "", name: "", args: "" };
          pendingTools.set(index, entry);
        }
        if (typeof tc.id === "string" && tc.id) entry.id = tc.id;
        const fn = tc.function || {};
        if (typeof fn.name === "string" && fn.name) entry.name = fn.name;
        if (typeof fn.arguments === "string") entry.args += fn.arguments;
      }
    }
  };

  while (true) {
    const { done, value } = await reader.read();
    if (done) break;
    buffer += decoder.decode(value, { stream: true });
    let nl = buffer.indexOf("\n");
    while (nl !== -1) {
      const line = buffer.slice(0, nl).replace(/\r$/, "");
      buffer = buffer.slice(nl + 1);
      handleLine(line);
      nl = buffer.indexOf("\n");
    }
  }
  if (buffer.trim()) handleLine(buffer);

  const toolCalls: AIToolCall[] = [...pendingTools.entries()]
    .sort((a, b) => a[0] - b[0])
    .filter(([, v]) => v.name)
    .map(([index, v]) => ({
      id: v.id || `call_${index}`,
      type: "function" as const,
      function: { name: v.name, arguments: v.args },
    }));

  return { content, toolCalls };
}

export function createAIPanel(options: AIPanelOptions): AIPanelHandle {
  const { editor, manager, filePath, host, model, onOpenChange } = options;

  const root = h("aside", "ed-ai-panel");
  root.hidden = true;

  const head = h("div", "ed-ai-head");
  const title = h("span", "ed-ai-title", "AI");
  const badge = h("span", "ed-ai-model", model);
  badge.title = model;
  const clearBtn = h("button", "ed-ai-icon-btn", "Clear");
  clearBtn.type = "button";
  const closeBtn = h("button", "ed-ai-icon-btn", "×");
  closeBtn.type = "button";
  closeBtn.title = "Close AI assistant";
  closeBtn.setAttribute("aria-label", "Close AI assistant");
  head.append(title, badge, h("span", "ed-ai-spacer"), clearBtn, closeBtn);

  const selBar = h("div", "ed-ai-selection");
  selBar.hidden = true;
  const selLabel = h("span", "ed-ai-selection-label");
  const selClear = h("button", "ed-ai-selection-clear", "×");
  selClear.type = "button";
  selClear.title = "Clear selection (AI will use the whole document)";
  selBar.append(selLabel, selClear);

  const messagesEl = h("div", "ed-ai-messages");
  const emptyEl = h("div", "ed-ai-empty");
  const emptyTitle = h("div", "ed-ai-empty-title", "Ask the AI to edit this document.");
  const chips = h("div", "ed-ai-chips");
  const quickButtons: HTMLButtonElement[] = [];
  for (const item of QUICK_PROMPTS) {
    const chip = h("button", "ed-ai-chip", item.label);
    chip.type = "button";
    chip.title = item.prompt;
    chip.addEventListener("click", () => {
      void sendMessage(item.prompt);
    });
    chips.append(chip);
    quickButtons.push(chip);
  }
  emptyEl.append(emptyTitle, chips);
  messagesEl.append(emptyEl);

  const composer = h("div", "ed-ai-composer");
  const textarea = h("textarea", "ed-ai-input");
  textarea.rows = 2;
  textarea.placeholder = "Ask AI to edit…";
  const sendBtn = h("button", "ed-ai-send", "Send");
  sendBtn.type = "button";
  composer.append(textarea, sendBtn);

  root.append(head, selBar, messagesEl, composer);
  host.append(root);

  let history: ChatMessage[] = [];
  let trackedSelection: ActiveSelection | null = null;
  let trackedWords = 0;
  let busy = false;
  let abortController: AbortController | null = null;
  let destroyed = false;

  const scrollToBottom = () => {
    messagesEl.scrollTop = messagesEl.scrollHeight;
  };

  const updateSelectionPill = () => {
    if (trackedSelection && trackedWords > 0) {
      selLabel.textContent = `Selection · ${trackedWords} ${trackedWords === 1 ? "word" : "words"}`;
      selBar.hidden = false;
    } else {
      selBar.hidden = true;
    }
  };

  const clearTrackedSelection = () => {
    trackedSelection = null;
    trackedWords = 0;
    updateSelectionPill();
  };

  const captureSelection = () => {
    const sel = editor.state.selection;
    if (sel && sel.to > sel.from) {
      const text = editor.state.doc.textBetween(sel.from, sel.to, " ").trim();
      if (text) {
        trackedSelection = { from: sel.from, to: sel.to };
        trackedWords = text.split(/\s+/).length;
        updateSelectionPill();
        return;
      }
    }
    clearTrackedSelection();
  };

  const onSelectionUpdate = () => captureSelection();
  const onTransaction = ({ transaction }: { transaction: any }) => {
    if (!trackedSelection) return;
    const from = transaction.mapping.map(trackedSelection.from);
    const to = transaction.mapping.map(trackedSelection.to);
    if (to > from) {
      trackedSelection = { from, to };
    } else {
      trackedSelection = null;
      trackedWords = 0;
      updateSelectionPill();
    }
  };

  editor.on("selectionUpdate", onSelectionUpdate);
  editor.on("transaction", onTransaction);

  const setBusy = (value: boolean) => {
    busy = value;
    sendBtn.textContent = value ? "Stop" : "Send";
    sendBtn.classList.toggle("stop", value);
    for (const chip of quickButtons) {
      chip.disabled = value;
    }
  };

  const addBubble = (role: "user" | "assistant"): HTMLElement => {
    if (emptyEl.parentElement) emptyEl.remove();
    const bubble = h("div", `ed-ai-msg ${role}`);
    messagesEl.append(bubble);
    scrollToBottom();
    return bubble;
  };

  const addError = (message: string) => {
    if (emptyEl.parentElement) emptyEl.remove();
    const err = h("div", "ed-ai-error", message);
    messagesEl.append(err);
    scrollToBottom();
  };

  const resetConversation = () => {
    if (abortController) {
      abortController.abort();
      abortController = null;
    }
    history = [];
    messagesEl.replaceChildren(emptyEl);
    setBusy(false);
  };

  const runToolCalls = async (bubble: HTMLElement, toolCalls: AIToolCall[]): Promise<boolean> => {
    let anyChanged = false;
    for (const call of toolCalls) {
      const name = call.function.name;
      const chip = h("div", "ed-ai-tool");
      const icon = h("span", "ed-ai-tool-icon", "⚙");
      const label = h("span", "ed-ai-tool-label", `${TOOL_LABELS[name] || name}…`);
      chip.append(icon, label);
      bubble.append(chip);
      scrollToBottom();

      const result = executeEditorTool(
        {
          editor,
          manager,
          filePath,
          getActiveSelection: () => trackedSelection,
        },
        name,
        call.function.arguments,
      );

      const output = result.output as any;
      if (result.docChanged) {
        anyChanged = true;
        label.textContent = TOOL_LABELS[name] || name;
        chip.classList.add("changed");
        const undoBtn = h("button", "ed-ai-undo", "Undo");
        undoBtn.type = "button";
        undoBtn.title = "Undo this AI edit";
        undoBtn.addEventListener("click", () => {
          editor.chain().focus().undo().run();
          undoBtn.textContent = "Undone";
          undoBtn.disabled = true;
          chip.classList.remove("changed");
        });
        chip.append(undoBtn);
        if (result.newSelection !== undefined) {
          if (result.newSelection) {
            trackedSelection = result.newSelection;
            const text = editor.state.doc
              .textBetween(result.newSelection.from, result.newSelection.to, " ")
              .trim();
            trackedWords = text ? text.split(/\s+/).length : 0;
          } else {
            trackedSelection = null;
            trackedWords = 0;
          }
          updateSelectionPill();
        }
      } else if (!result.ok) {
        const errText = typeof output?.error === "string" ? output.error : "Tool failed";
        label.textContent = `${TOOL_LABELS[name] || name} failed`;
        chip.classList.add("failed");
        chip.title = errText;
        const detail = h("span", "ed-ai-tool-error", errText);
        chip.append(detail);
      } else {
        label.textContent = TOOL_LABELS[name] || name;
      }

      history.push({
        role: "tool",
        tool_call_id: call.id,
        content: JSON.stringify(result.output ?? (result.ok ? { ok: true } : { error: "failed" })),
      });
      scrollToBottom();
    }
    return anyChanged;
  };

  const sendMessage = async (text: string) => {
    const prompt = text.trim();
    if (!prompt || busy) return;
    setBusy(true);
    textarea.value = "";

    const userBubble = addBubble("user");
    userBubble.textContent = prompt;
    history.push({ role: "user", content: prompt });

    const controller = new AbortController();
    abortController = controller;
    const signal = controller.signal;

    try {
      for (let round = 0; round < MAX_TOOL_ROUNDS; round += 1) {
        if (signal.aborted) break;
        const assistantBubble = addBubble("assistant");
        const textEl = h("div", "ed-ai-msg-text");
        assistantBubble.append(textEl);

        const messages: ChatMessage[] = [
          { role: "system", content: systemPrompt(filePath) },
          ...history,
        ];
        const result = await streamCompletion(messages, signal, (partial) => {
          textEl.textContent = partial;
          scrollToBottom();
        });

        if (result.content) {
          textEl.textContent = result.content;
        }

        if (result.toolCalls.length === 0) {
          history.push({ role: "assistant", content: result.content });
          break;
        }

        history.push({
          role: "assistant",
          content: result.content || null,
          tool_calls: result.toolCalls,
        });
        await runToolCalls(assistantBubble, result.toolCalls);
        if (round === MAX_TOOL_ROUNDS - 1) {
          addError("Stopped after too many tool steps in one turn.");
        }
      }
    } catch (err: any) {
      if (abortController !== controller) return;
      if (err?.name === "AbortError") {
        const last = messagesEl.querySelector(".ed-ai-msg.assistant:last-child .ed-ai-msg-text");
        if (last && last.textContent) {
          addError("Stopped.");
        } else {
          const lastBubble = messagesEl.querySelector(".ed-ai-msg.assistant:last-child");
          if (lastBubble && !lastBubble.querySelector(".ed-ai-tool")) lastBubble.remove();
        }
      } else {
        addError(err?.message || "AI request failed.");
      }
    } finally {
      if (abortController === controller) {
        abortController = null;
        setBusy(false);
        scrollToBottom();
      }
    }
  };

  clearBtn.addEventListener("click", () => resetConversation());
  closeBtn.addEventListener("click", () => hide());
  selClear.addEventListener("click", () => clearTrackedSelection());
  sendBtn.addEventListener("click", () => {
    if (busy) {
      abortController?.abort();
      return;
    }
    void sendMessage(textarea.value);
  });
  textarea.addEventListener("keydown", (event) => {
    if (event.key === "Enter" && !event.shiftKey) {
      event.preventDefault();
      if (!busy) void sendMessage(textarea.value);
    }
  });

  function show() {
    if (destroyed) return;
    root.hidden = false;
    captureSelection();
    scrollToBottom();
    textarea.focus();
    onOpenChange?.(true);
  }

  function hide() {
    const wasOpen = !root.hidden;
    root.hidden = true;
    if (abortController) {
      abortController.abort();
      abortController = null;
    }
    if (wasOpen) onOpenChange?.(false);
  }

  function toggle() {
    if (root.hidden) show();
    else hide();
  }

  return {
    show,
    hide,
    toggle,
    isOpen: () => !root.hidden,
    destroy() {
      destroyed = true;
      if (abortController) abortController.abort();
      abortController = null;
      editor.off("selectionUpdate", onSelectionUpdate);
      editor.off("transaction", onTransaction);
      root.remove();
    },
  };
}
