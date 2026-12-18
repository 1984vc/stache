import { parseMarkdownForTTS, type TTSSegment } from "./tts-markdown";

export interface TTSPlayerOptions {
  bucket: string;
  path: string;
  markdown: string;
  title: string;
  /** Optional pre-unlocked audio element created synchronously in a user gesture (iOS Safari). */
  audio?: HTMLAudioElement;
  onClose?: () => void;
}

export interface TTSPlayerHandle {
  close(): void;
}

type PlaybackState = "idle" | "loading" | "playing" | "paused" | "stopped" | "error";

const SPEEDS = [1, 1.25, 1.5, 2, 0.75];

function buildSilentWavDataUri(): string {
  const sampleRate = 8000;
  const samples = 80; // 10ms of silence
  const dataSize = samples * 2;
  const buf = new ArrayBuffer(44 + dataSize);
  const view = new DataView(buf);
  const writeStr = (offset: number, s: string) => {
    for (let i = 0; i < s.length; i++) view.setUint8(offset + i, s.charCodeAt(i));
  };
  writeStr(0, "RIFF");
  view.setUint32(4, 36 + dataSize, true);
  writeStr(8, "WAVE");
  writeStr(12, "fmt ");
  view.setUint32(16, 16, true);
  view.setUint16(20, 1, true); // PCM
  view.setUint16(22, 1, true); // mono
  view.setUint32(24, sampleRate, true);
  view.setUint32(28, sampleRate * 2, true); // byte rate
  view.setUint16(32, 2, true); // block align
  view.setUint16(34, 16, true); // bits per sample
  writeStr(36, "data");
  view.setUint32(40, dataSize, true);
  const bytes = new Uint8Array(buf);
  let binary = "";
  for (let i = 0; i < bytes.length; i++) binary += String.fromCharCode(bytes[i]!);
  return "data:audio/wav;base64," + btoa(binary);
}

/**
 * Create and synchronously unlock a single reusable <audio> element during a
 * user gesture. iOS Safari requires play() to be invoked inside the gesture
 * before later programmatic playback can switch sources cleanly.
 */
export function createUnlockedAudio(): HTMLAudioElement {
  const audio = document.createElement("audio");
  audio.setAttribute("playsinline", "");
  audio.preload = "auto";
  audio.style.cssText = "position:absolute;width:1px;height:1px;opacity:0;pointer-events:none;";
  try {
    const silentUri = buildSilentWavDataUri();
    audio.src = silentUri;
    const p = audio.play();
    if (p && typeof p.then === "function") {
      p.then(() => {
        // Only pause if the silent clip is still the active source (never clobber real audio).
        if (audio.getAttribute("src") === silentUri) {
          audio.pause();
        }
      }).catch(() => {
        // Some browsers ignore play() until a real source arrives; the overlay's Play button remains available.
      });
    }
  } catch {
    // Best effort; actual playback will still work when triggered by the overlay controls.
  }
  return audio;
}

function readInitialSpeed(): number {
  try {
    const raw = localStorage.getItem("stache.tts.speed");
    const n = raw ? Number(raw) : NaN;
    if (SPEEDS.includes(n)) return n;
  } catch {
    // ignore storage errors
  }
  return 1;
}

export function openTTSPlayer(options: TTSPlayerOptions): TTSPlayerHandle {
  const { bucket, path, markdown, title, onClose } = options;
  const segments: TTSSegment[] = parseMarkdownForTTS(markdown);
  const audio = options.audio || document.createElement("audio");
  audio.setAttribute("playsinline", "");
  audio.preload = "auto";

  const prevBodyOverflow = document.body.style.overflow;
  document.body.style.overflow = "hidden";

  let activeIndex = 0;
  let playbackState: PlaybackState = "idle";
  let errorMessage = "";
  let speed = readInitialSpeed();
  let playToken = 0;
  let closed = false;
  let loadedIndex: number | null = null;
  let finished = false;
  let userScrolledAway = false;
  let programmaticScroll = false;
  let programmaticScrollTimer = 0;
  let lastSessionKey = "";

  const cache = new Map<number, string>();
  const inflight = new Map<number, { controller: AbortController; promise: Promise<string> }>();

  // ── DOM ────────────────────────────────────────────────────────────────
  const root = document.createElement("div");
  root.className = "tts-overlay";
  root.setAttribute("role", "dialog");
  root.setAttribute("aria-modal", "true");
  root.setAttribute("aria-label", `Listen to ${title}`);

  const panel = document.createElement("div");
  panel.className = "tts-panel";

  const header = document.createElement("header");
  header.className = "tts-header";

  const headMain = document.createElement("div");
  headMain.className = "tts-head-main";
  const titleEl = document.createElement("div");
  titleEl.className = "tts-title";
  titleEl.textContent = title;
  const sectionEl = document.createElement("div");
  sectionEl.className = "tts-section";
  headMain.append(titleEl, sectionEl);

  const headActions = document.createElement("div");
  headActions.className = "tts-head-actions";
  const speedBtn = document.createElement("button");
  speedBtn.type = "button";
  speedBtn.className = "tts-speed";
  speedBtn.title = "Playback speed";
  speedBtn.setAttribute("aria-label", "Change playback speed");
  const closeBtn = document.createElement("button");
  closeBtn.type = "button";
  closeBtn.className = "tts-close";
  closeBtn.textContent = "×";
  closeBtn.title = "Close reader";
  closeBtn.setAttribute("aria-label", "Close reader");
  headActions.append(speedBtn, closeBtn);
  header.append(headMain, headActions);

  const scrollEl = document.createElement("div");
  scrollEl.className = "tts-scroll";
  const docEl = document.createElement("div");
  docEl.className = "tts-doc";
  scrollEl.append(docEl);

  if (segments.length === 0) {
    const empty = document.createElement("div");
    empty.className = "tts-empty";
    empty.textContent = "Nothing to read yet.";
    docEl.append(empty);
  } else {
    const hint = document.createElement("div");
    hint.className = "tts-hint";
    hint.textContent = "Tap any paragraph to start there.";
    docEl.append(hint);
  }

  const segEls: HTMLElement[] = [];
  for (const seg of segments) {
    const node = document.createElement(seg.kind === "code" ? "pre" : "div");
    node.className = `tts-seg tts-seg-${seg.kind}`;
    if (seg.kind === "heading") node.classList.add(`tts-h${seg.level || 1}`);
    node.dataset.index = String(seg.index);
    node.tabIndex = 0;
    node.setAttribute("role", "button");
    node.setAttribute("aria-label", `Listen from: ${seg.displayText.slice(0, 90)}`);
    node.textContent = seg.kind === "list-item" ? `• ${seg.displayText}` : seg.displayText;
    node.addEventListener("click", () => jumpTo(seg.index));
    node.addEventListener("keydown", (e: Event) => {
      const ke = e as KeyboardEvent;
      if (ke.key === "Enter" || ke.key === " ") {
        ke.preventDefault();
        jumpTo(seg.index);
      }
    });
    segEls.push(node);
    docEl.append(node);
  }

  const returnBtn = document.createElement("button");
  returnBtn.type = "button";
  returnBtn.className = "tts-return";
  returnBtn.textContent = "Return to playing";
  returnBtn.hidden = true;

  const dock = document.createElement("footer");
  dock.className = "tts-dock";

  const progressWrap = document.createElement("div");
  progressWrap.className = "tts-progress";
  const progressFill = document.createElement("div");
  progressFill.className = "tts-progress-fill";
  progressWrap.append(progressFill);

  const meta = document.createElement("div");
  meta.className = "tts-meta";
  const posEl = document.createElement("span");
  posEl.className = "tts-pos";
  const statusEl = document.createElement("span");
  statusEl.className = "tts-status";
  meta.append(posEl, statusEl);

  const controls = document.createElement("div");
  controls.className = "tts-controls";
  const prevBtn = document.createElement("button");
  prevBtn.type = "button";
  prevBtn.className = "tts-ctl";
  prevBtn.textContent = "⏮";
  prevBtn.title = "Previous paragraph";
  prevBtn.setAttribute("aria-label", "Previous paragraph");
  const playBtn = document.createElement("button");
  playBtn.type = "button";
  playBtn.className = "tts-ctl tts-play";
  playBtn.title = "Play / Pause";
  playBtn.setAttribute("aria-label", "Play");
  const stopBtn = document.createElement("button");
  stopBtn.type = "button";
  stopBtn.className = "tts-ctl";
  stopBtn.textContent = "⏹";
  stopBtn.title = "Stop";
  stopBtn.setAttribute("aria-label", "Stop");
  const nextBtn = document.createElement("button");
  nextBtn.type = "button";
  nextBtn.className = "tts-ctl";
  nextBtn.textContent = "⏭";
  nextBtn.title = "Next paragraph";
  nextBtn.setAttribute("aria-label", "Next paragraph");
  controls.append(prevBtn, playBtn, stopBtn, nextBtn);

  dock.append(progressWrap, meta, controls);
  panel.append(header, scrollEl, returnBtn, dock);
  root.append(panel, audio);
  document.body.append(root);

  // ── Audio fetch / cache / prefetch ─────────────────────────────────────
  async function fetchSegmentUrl(index: number, signal: AbortSignal): Promise<string> {
    const seg = segments[index];
    if (!seg) throw new Error("No paragraph selected.");
    const res = await fetch("/api/ai/tts", {
      method: "POST",
      headers: { "Content-Type": "application/json", "X-Stache-CSRF": "1" },
      body: JSON.stringify({ input: seg.spokenText }),
      signal,
    });
    if (!res.ok) {
      let msg = `TTS failed (${res.status})`;
      try {
        const data = await res.json();
        msg = data?.message || data?.error || msg;
      } catch {
        // ignore non-JSON error body
      }
      throw new Error(msg);
    }
    const blob = await res.blob();
    if (closed || signal.aborted) throw new DOMException("Aborted", "AbortError");
    const url = URL.createObjectURL(blob);
    cache.set(index, url);
    return url;
  }

  function getSegmentUrl(index: number): Promise<string> {
    const cached = cache.get(index);
    if (cached) return Promise.resolve(cached);
    const existing = inflight.get(index);
    if (existing) return existing.promise;
    const controller = new AbortController();
    const promise = fetchSegmentUrl(index, controller.signal).finally(() => {
      const cur = inflight.get(index);
      if (cur && cur.controller === controller) inflight.delete(index);
    });
    inflight.set(index, { controller, promise });
    return promise;
  }

  function abortFetches(): void {
    for (const { controller } of inflight.values()) controller.abort();
    inflight.clear();
  }

  function prefetchIndex(index: number): void {
    if (closed || index < 0 || index >= segments.length) return;
    if (cache.has(index) || inflight.has(index)) return;
    void getSegmentUrl(index).catch(() => {
      // Prefetch failures are non-fatal; foreground playback will retry.
    });
  }

  // ── UI state ───────────────────────────────────────────────────────────
  function speedLabel(s: number): string {
    return `${Number.isInteger(s) ? s : s.toFixed(2).replace(/0+$/, "").replace(/\.$/, "")}×`;
  }

  function statusText(): string {
    switch (playbackState) {
      case "loading":
        return "Loading audio…";
      case "playing":
        return "Playing";
      case "paused":
        return "Paused";
      case "stopped":
        return finished ? "Finished" : "Stopped";
      case "error":
        return errorMessage || "Playback failed";
      default:
        return "Ready";
    }
  }

  function syncMediaSession(): void {
    if (!("mediaSession" in navigator)) return;
    const key = `${activeIndex}|${playbackState}|${title}`;
    if (key === lastSessionKey) return;
    lastSessionKey = key;
    try {
      if (typeof MediaMetadata !== "undefined") {
        navigator.mediaSession.metadata = new MediaMetadata({
          title,
          artist: segments[activeIndex]?.sectionTitle || title,
          album: "Stache",
        });
      }
      navigator.mediaSession.playbackState =
        playbackState === "playing" ? "playing" : playbackState === "paused" ? "paused" : "none";
    } catch {
      // mediaSession optional
    }
  }

  function updateProgress(): void {
    const total = segments.length;
    const dur = audio.duration;
    const within = Number.isFinite(dur) && dur > 0 ? Math.min(1, Math.max(0, audio.currentTime / dur)) : 0;
    const frac = total > 0 ? Math.min(1, Math.max(0, (activeIndex + within) / total)) : 0;
    progressFill.style.width = `${(frac * 100).toFixed(2)}%`;
  }

  function updateUI(): void {
    const total = segments.length;
    for (let i = 0; i < segEls.length; i++) {
      const node = segEls[i];
      if (!node) continue;
      node.classList.toggle("active", i === activeIndex);
      node.classList.toggle("playing", i === activeIndex && playbackState === "playing");
      node.classList.toggle("loading", i === activeIndex && playbackState === "loading");
    }
    sectionEl.textContent = segments[activeIndex]?.sectionTitle || title;
    posEl.textContent = total ? `Paragraph ${activeIndex + 1} of ${total}` : "No paragraphs";
    statusEl.textContent = statusText();
    statusEl.title = statusText();
    statusEl.classList.toggle("error", playbackState === "error");
    const pauseLike = playbackState === "playing" || playbackState === "loading";
    playBtn.textContent = pauseLike ? "⏸" : "▶";
    playBtn.setAttribute("aria-label", pauseLike ? "Pause" : "Play");
    speedBtn.textContent = speedLabel(speed);
    root.dataset.state = playbackState;
    syncMediaSession();
    updateProgress();
  }

  function setState(next: PlaybackState, err?: string): void {
    playbackState = next;
    errorMessage = next === "error" ? err || "Playback failed" : "";
    updateUI();
  }

  function scrollActiveIntoView(smooth: boolean): void {
    const node = segEls[activeIndex];
    if (!node) return;
    programmaticScroll = true;
    node.scrollIntoView({ behavior: smooth ? "smooth" : "auto", block: "center" });
    window.clearTimeout(programmaticScrollTimer);
    programmaticScrollTimer = window.setTimeout(() => {
      programmaticScroll = false;
    }, 700);
  }

  function showReturnButton(show: boolean): void {
    returnBtn.hidden = !show;
  }

  // ── Playback controls ──────────────────────────────────────────────────
  function handlePlayError(err: any): void {
    if (closed) return;
    if (err?.name === "AbortError") return;
    setState("error", err?.name === "NotAllowedError" ? "Tap Play to start audio." : err?.message || "Playback failed.");
  }

  async function startPlayback(index: number): Promise<void> {
    if (segments.length === 0) return;
    const idx = Math.max(0, Math.min(index, segments.length - 1));
    const token = ++playToken;
    abortFetches();
    finished = false;
    activeIndex = idx;
    loadedIndex = null;
    setState("loading");
    try {
      audio.pause();
    } catch {
      // ignore
    }
    if (!userScrolledAway) scrollActiveIntoView(true);

    let url: string;
    try {
      url = await getSegmentUrl(idx);
    } catch (err: any) {
      if (token !== playToken || closed) return;
      if (err?.name === "AbortError") return;
      setState("error", err?.message || "Could not load audio.");
      return;
    }
    if (token !== playToken || closed) return;

    audio.src = url;
    loadedIndex = idx;
    audio.playbackRate = speed;
    prefetchIndex(idx + 1);
    try {
      await audio.play();
    } catch (err: any) {
      if (token !== playToken || closed) return;
      handlePlayError(err);
    }
  }

  function togglePlay(): void {
    if (segments.length === 0) return;
    if (playbackState === "playing") {
      audio.pause();
      return;
    }
    if (playbackState === "loading") {
      playToken++;
      abortFetches();
      setState("paused");
      return;
    }
    if (playbackState === "paused") {
      if (loadedIndex === activeIndex && audio.src && !audio.ended) {
        audio.playbackRate = speed;
        void audio.play().catch(handlePlayError);
      } else {
        void startPlayback(activeIndex);
      }
      return;
    }
    if (finished) {
      void startPlayback(0);
    } else {
      void startPlayback(activeIndex);
    }
  }

  function stopPlayback(): void {
    playToken++;
    abortFetches();
    finished = false;
    loadedIndex = null;
    setState("stopped");
    try {
      audio.pause();
      audio.removeAttribute("src");
      audio.load();
    } catch {
      // ignore media cleanup errors
    }
  }

  function jumpTo(index: number): void {
    if (closed || segments.length === 0) return;
    userScrolledAway = false;
    showReturnButton(false);
    void startPlayback(index);
  }

  function prevParagraph(): void {
    if (segments.length === 0) return;
    if ((playbackState === "playing" || playbackState === "paused") && audio.currentTime > 1.5 && loadedIndex === activeIndex) {
      try {
        audio.currentTime = 0;
      } catch {
        // ignore
      }
      updateProgress();
      return;
    }
    jumpTo(Math.max(0, activeIndex - 1));
  }

  function nextParagraph(): void {
    if (segments.length === 0) return;
    jumpTo(Math.min(segments.length - 1, activeIndex + 1));
  }

  function cycleSpeed(): void {
    const idx = SPEEDS.indexOf(speed);
    speed = SPEEDS[(idx + 1) % SPEEDS.length] ?? 1;
    audio.playbackRate = speed;
    try {
      localStorage.setItem("stache.tts.speed", String(speed));
    } catch {
      // ignore storage errors
    }
    updateUI();
  }

  // ── Audio events ───────────────────────────────────────────────────────
  audio.onplay = () => {
    if (closed) return;
    if (loadedIndex !== null && loadedIndex === activeIndex) {
      setState("playing");
      prefetchIndex(activeIndex + 1);
    }
  };
  audio.onpause = () => {
    if (closed) return;
    if (playbackState === "playing") setState("paused");
  };
  audio.onended = () => {
    if (closed) return;
    if (loadedIndex !== activeIndex) return;
    loadedIndex = null;
    if (activeIndex < segments.length - 1) {
      void startPlayback(activeIndex + 1);
    } else {
      finished = true;
      setState("stopped");
    }
  };
  audio.onerror = () => {
    if (closed || loadedIndex === null) return;
    setState("error", "Audio playback failed. Tap Play to retry.");
  };
  audio.ontimeupdate = () => updateProgress();
  audio.onloadedmetadata = () => updateProgress();
  audio.ondurationchange = () => updateProgress();

  // ── UI event listeners ─────────────────────────────────────────────────
  playBtn.addEventListener("click", () => togglePlay());
  stopBtn.addEventListener("click", () => stopPlayback());
  prevBtn.addEventListener("click", () => prevParagraph());
  nextBtn.addEventListener("click", () => nextParagraph());
  speedBtn.addEventListener("click", () => cycleSpeed());
  closeBtn.addEventListener("click", () => close());
  returnBtn.addEventListener("click", () => {
    userScrolledAway = false;
    showReturnButton(false);
    scrollActiveIntoView(true);
  });
  root.addEventListener("click", (e) => {
    if (e.target === root) close();
  });

  const onScroll = () => {
    if (programmaticScroll || closed) return;
    const node = segEls[activeIndex];
    if (!node) return;
    const rect = node.getBoundingClientRect();
    const box = scrollEl.getBoundingClientRect();
    const visible = rect.bottom > box.top + 32 && rect.top < box.bottom - 32;
    if (!visible) {
      userScrolledAway = true;
      showReturnButton(true);
    } else {
      userScrolledAway = false;
      showReturnButton(false);
    }
  };
  scrollEl.addEventListener("scroll", onScroll, { passive: true });

  const onKeyDown = (e: KeyboardEvent) => {
    if (closed) return;
    const target = e.target as HTMLElement | null;
    const tag = target?.tagName?.toLowerCase() || "";
    if (tag === "input" || tag === "textarea" || target?.isContentEditable) return;
    if (e.key === "Escape") {
      e.preventDefault();
      close();
      return;
    }
    if (e.key === " " || e.key === "Spacebar") {
      if (tag === "button") return;
      e.preventDefault();
      togglePlay();
      return;
    }
    if (e.key === "ArrowLeft" || e.key === "ArrowUp") {
      e.preventDefault();
      prevParagraph();
      return;
    }
    if (e.key === "ArrowRight" || e.key === "ArrowDown") {
      e.preventDefault();
      nextParagraph();
    }
  };
  window.addEventListener("keydown", onKeyDown);

  if ("mediaSession" in navigator) {
    try {
      navigator.mediaSession.setActionHandler("play", () => {
        if (playbackState !== "playing" && playbackState !== "loading") togglePlay();
      });
      navigator.mediaSession.setActionHandler("pause", () => {
        if (playbackState === "playing") audio.pause();
        else if (playbackState === "loading") togglePlay();
      });
      navigator.mediaSession.setActionHandler("stop", () => stopPlayback());
      navigator.mediaSession.setActionHandler("previoustrack", () => prevParagraph());
      navigator.mediaSession.setActionHandler("nexttrack", () => nextParagraph());
    } catch {
      // mediaSession handlers optional
    }
  }

  // ── Cleanup ────────────────────────────────────────────────────────────
  function close(): void {
    if (closed) return;
    closed = true;
    playToken++;
    abortFetches();
    try {
      audio.onplay = null;
      audio.onpause = null;
      audio.onended = null;
      audio.onerror = null;
      audio.ontimeupdate = null;
      audio.onloadedmetadata = null;
      audio.ondurationchange = null;
      audio.pause();
      audio.removeAttribute("src");
      audio.load();
    } catch {
      // ignore
    }
    window.clearTimeout(programmaticScrollTimer);
    window.removeEventListener("keydown", onKeyDown);
    scrollEl.removeEventListener("scroll", onScroll);
    document.body.style.overflow = prevBodyOverflow;
    if ("mediaSession" in navigator) {
      try {
        navigator.mediaSession.playbackState = "none";
        navigator.mediaSession.metadata = null;
        navigator.mediaSession.setActionHandler("play", null);
        navigator.mediaSession.setActionHandler("pause", null);
        navigator.mediaSession.setActionHandler("stop", null);
        navigator.mediaSession.setActionHandler("previoustrack", null);
        navigator.mediaSession.setActionHandler("nexttrack", null);
      } catch {
        // ignore
      }
    }
    for (const url of cache.values()) URL.revokeObjectURL(url);
    cache.clear();
    root.remove();
    audio.remove();
    onClose?.();
  }

  updateUI();
  // Begin reading the first paragraph right away; the audio element was unlocked in the Listen tap.
  void startPlayback(0);
  void bucket;
  void path;

  return { close };
}
