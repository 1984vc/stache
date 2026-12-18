import { parseMarkdownForTTS, type TTSSegment } from "./tts-markdown";

export interface TTSPlayerOptions {
  bucket: string;
  path: string;
  markdown: string;
  title: string;
  /** Optional pre-unlocked audio element created synchronously in a user gesture (iOS Safari). */
  audio?: HTMLAudioElement;
  /** Optional pre-unlocked AudioContext for progressive PCM playback created in a user gesture. */
  audioContext?: AudioContext | null;
  onClose?: () => void;
}

export interface TTSPlayerHandle {
  close(): void;
}

type PlaybackState = "idle" | "loading" | "playing" | "paused" | "stopped" | "error";
type PlayMode = "none" | "pcm" | "blob";

interface CachedPcm {
  sampleRate: number;
  channels: number;
  bytes: Uint8Array;
}

const SPEEDS = [1, 1.25, 1.5, 2, 0.75];
const MAX_CACHE_ENTRIES = 30;
const EMPTY_BYTES = new Uint8Array(0);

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

/**
 * Create and unlock an AudioContext during a user gesture so progressive PCM
 * streaming can start without waiting for the full paragraph download.
 */
export function createUnlockedAudioContext(): AudioContext | null {
  try {
    const Ctor = (window as any).AudioContext || (window as any).webkitAudioContext;
    if (!Ctor) return null;
    const ctx: AudioContext = new Ctor();
    try {
      const buf = ctx.createBuffer(1, 1, ctx.sampleRate);
      const src = ctx.createBufferSource();
      src.buffer = buf;
      src.connect(ctx.destination);
      src.start(0);
    } catch {
      // Unlock ping is best effort.
    }
    if (ctx.state === "suspended") void ctx.resume().catch(() => {});
    return ctx;
  } catch {
    return null;
  }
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

function isPcmContentType(contentType: string): boolean {
  const ct = contentType.toLowerCase();
  return ct.includes("pcm") || ct.includes("l16") || ct.startsWith("audio/raw");
}

function parsePcmInfo(contentType: string): { sampleRate: number; channels: number } {
  const rateMatch = /rate=(\d+)/i.exec(contentType);
  const channelsMatch = /channels=(\d+)/i.exec(contentType);
  const sampleRate = rateMatch ? Number(rateMatch[1]) : 24000;
  const channels = channelsMatch ? Number(channelsMatch[1]) : 1;
  return {
    sampleRate: Number.isFinite(sampleRate) && sampleRate >= 8000 ? sampleRate : 24000,
    channels: Number.isFinite(channels) && channels >= 1 && channels <= 2 ? channels : 1,
  };
}

function decodePcm16(bytes: Uint8Array, channels: number): Float32Array<ArrayBuffer> {
  const frameBytes = 2 * Math.max(1, channels);
  const frames = Math.floor(bytes.length / frameBytes);
  const out = new Float32Array(frames);
  if (frames === 0) return out;
  const view = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength);
  if (channels <= 1) {
    for (let i = 0; i < frames; i++) {
      out[i] = view.getInt16(i * 2, true) / 32768;
    }
    return out;
  }
  for (let i = 0; i < frames; i++) {
    let sum = 0;
    for (let c = 0; c < channels; c++) {
      sum += view.getInt16((i * channels + c) * 2, true) / 32768;
    }
    out[i] = sum / channels;
  }
  return out;
}

function mergeBytes(a: Uint8Array, b: Uint8Array): Uint8Array {
  if (a.length === 0) return b;
  const out = new Uint8Array(a.length + b.length);
  out.set(a, 0);
  out.set(b, a.length);
  return out;
}

export function openTTSPlayer(options: TTSPlayerOptions): TTSPlayerHandle {
  const { markdown, title, onClose } = options;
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

  let audioCtx: AudioContext | null = options.audioContext || null;
  let playMode: PlayMode = "none";
  let activePcmSources: AudioBufferSourceNode[] = [];
  let pcmChainEnd = 0;
  let pcmSegmentStart = 0;
  let pcmScheduledDuration = 0;
  let pcmPendingSources = 0;
  let pcmStreamDone = false;
  let pcmTimer = 0;

  let currentController: AbortController | null = null;
  const pcmCache = new Map<number, CachedPcm>();
  const blobCache = new Map<number, string>();
  const inflight = new Map<number, { controller: AbortController; promise: Promise<void> }>();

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

  // ── Audio context / PCM helpers ────────────────────────────────────────
  function getAudioContext(): AudioContext | null {
    if (audioCtx) return audioCtx;
    try {
      const Ctor = (window as any).AudioContext || (window as any).webkitAudioContext;
      if (!Ctor) return null;
      audioCtx = new Ctor();
    } catch {
      return null;
    }
    return audioCtx;
  }

  function resumeAudioContext(): void {
    const ctx = getAudioContext();
    if (ctx && ctx.state === "suspended") void ctx.resume().catch(() => {});
  }

  function stopPcmSources(): void {
    for (const src of activePcmSources) {
      try {
        src.onended = null;
        src.stop();
        src.disconnect();
      } catch {
        // already ended or never started
      }
    }
    activePcmSources = [];
    pcmPendingSources = 0;
    pcmStreamDone = false;
    pcmChainEnd = 0;
    pcmSegmentStart = 0;
    pcmScheduledDuration = 0;
  }

  function syncPcmTimer(): void {
    const shouldRun = playMode === "pcm" && !closed && playbackState === "playing";
    if (shouldRun && !pcmTimer) {
      pcmTimer = window.setInterval(updateProgress, 200);
    } else if (!shouldRun && pcmTimer) {
      window.clearInterval(pcmTimer);
      pcmTimer = 0;
    }
  }

  function setPcmCache(index: number, value: CachedPcm): void {
    pcmCache.set(index, value);
    while (pcmCache.size > MAX_CACHE_ENTRIES) {
      const first = pcmCache.keys().next().value as number | undefined;
      if (first === undefined || first === index) break;
      pcmCache.delete(first);
    }
  }

  function setBlobCache(index: number, url: string): void {
    blobCache.set(index, url);
    while (blobCache.size > MAX_CACHE_ENTRIES) {
      const first = blobCache.keys().next().value as number | undefined;
      if (first === undefined || first === index) break;
      const old = blobCache.get(first);
      blobCache.delete(first);
      if (old) URL.revokeObjectURL(old);
    }
  }

  function schedulePcmChunk(samples: Float32Array<ArrayBuffer>, sampleRate: number, token: number): void {
    const ctx = audioCtx;
    if (!ctx || samples.length === 0) return;
    const buffer = ctx.createBuffer(1, samples.length, sampleRate);
    try {
      buffer.copyToChannel(samples, 0);
    } catch {
      return;
    }
    const src = ctx.createBufferSource();
    src.buffer = buffer;
    src.playbackRate.value = speed;
    src.connect(ctx.destination);
    const lead = 0.06;
    const startAt = Math.max(ctx.currentTime + lead, pcmChainEnd);
    if (pcmPendingSources === 0) pcmSegmentStart = startAt;
    const duration = buffer.duration / speed;
    pcmChainEnd = startAt + duration;
    pcmScheduledDuration = Math.max(0, pcmChainEnd - pcmSegmentStart);
    pcmPendingSources++;
    activePcmSources.push(src);
    src.onended = () => {
      pcmPendingSources = Math.max(0, pcmPendingSources - 1);
      const idx = activePcmSources.indexOf(src);
      if (idx >= 0) activePcmSources.splice(idx, 1);
      try {
        src.disconnect();
      } catch {
        // ignore
      }
      if (closed || token !== playToken || playMode !== "pcm") return;
      if (playbackState === "playing") {
        updateProgress();
        if (pcmStreamDone && pcmPendingSources === 0) {
          loadedIndex = null;
          if (activeIndex < segments.length - 1) {
            void startPlayback(activeIndex + 1);
          } else {
            finished = true;
            setState("stopped");
          }
        }
      }
    };
    src.start(startAt);
  }

  async function playPcmBytes(cached: CachedPcm, index: number, token: number): Promise<void> {
    const ctx = getAudioContext();
    if (!ctx) {
      setState("error", "Streaming audio is not supported in this browser.");
      return;
    }
    if (ctx.state === "suspended") {
      try {
        await ctx.resume();
      } catch {
        // ignore resume rejection; scheduling below still works on most browsers
      }
    }
    if (token !== playToken || closed) return;
    const samples = decodePcm16(cached.bytes, cached.channels);
    if (samples.length === 0) {
      setState("error", "Audio stream returned no audio.");
      return;
    }
    playMode = "pcm";
    loadedIndex = index;
    pcmStreamDone = false;
    pcmPendingSources = 0;
    pcmChainEnd = 0;
    pcmSegmentStart = 0;
    pcmScheduledDuration = 0;
    schedulePcmChunk(samples, cached.sampleRate, token);
    pcmStreamDone = true;
    setState("playing");
    prefetchIndex(index + 1);
  }

  async function streamPcmResponse(
    res: Response,
    index: number,
    token: number,
    controller: AbortController,
  ): Promise<void> {
    const { sampleRate, channels } = parsePcmInfo(res.headers.get("content-type") || "");
    const ctx = getAudioContext();
    if (!ctx) {
      setState("error", "Streaming audio is not supported in this browser.");
      return;
    }
    if (ctx.state === "suspended") {
      try {
        await ctx.resume();
      } catch {
        // ignore; playback scheduling below may still continue
      }
    }
    if (token !== playToken || closed) return;
    const reader = res.body?.getReader();
    if (!reader) {
      try {
        const bytes = new Uint8Array(await res.arrayBuffer());
        if (token !== playToken || closed) return;
        const cached: CachedPcm = { sampleRate, channels, bytes };
        setPcmCache(index, cached);
        await playPcmBytes(cached, index, token);
      } catch (err: any) {
        if (token !== playToken || closed) return;
        if (err?.name === "AbortError") return;
        setState("error", err?.message || "Could not load audio.");
      }
      return;
    }

    const frameBytes = 2 * channels;
    let leftover = EMPTY_BYTES;
    const allChunks: Uint8Array[] = [];
    let totalLen = 0;
    let started = false;

    const startSegment = () => {
      if (started) return;
      started = true;
      playMode = "pcm";
      loadedIndex = index;
      pcmStreamDone = false;
      pcmPendingSources = 0;
      pcmChainEnd = 0;
      pcmSegmentStart = 0;
      pcmScheduledDuration = 0;
      setState("playing");
      prefetchIndex(index + 1);
    };

    try {
      while (true) {
        const { value, done } = await reader.read();
        if (token !== playToken || closed) {
          try {
            await reader.cancel();
          } catch {
            // ignore
          }
          controller.abort();
          return;
        }
        if (value && value.length > 0) {
          const combined = leftover.length > 0 ? mergeBytes(leftover, value) : value;
          const usable = combined.length - (combined.length % frameBytes);
          if (usable > 0) {
            const pcmBytes = combined.slice(0, usable);
            allChunks.push(pcmBytes);
            totalLen += usable;
            const samples = decodePcm16(pcmBytes, channels);
            if (!started) startSegment();
            schedulePcmChunk(samples, sampleRate, token);
          }
          leftover = usable < combined.length ? combined.slice(usable) : EMPTY_BYTES;
        }
        if (done) break;
      }
    } catch (err: any) {
      if (token !== playToken || closed) return;
      if (err?.name === "AbortError") return;
      setState("error", err?.message || "Audio stream failed.");
      return;
    }

    if (token !== playToken || closed) return;
    pcmStreamDone = true;
    if (!started) {
      setState("error", "Audio stream returned no audio.");
      return;
    }
    if (totalLen > 0) {
      const bytes = new Uint8Array(totalLen);
      let offset = 0;
      for (const chunk of allChunks) {
        bytes.set(chunk, offset);
        offset += chunk.length;
      }
      setPcmCache(index, { sampleRate, channels, bytes });
    }
    if (pcmPendingSources === 0 && playMode === "pcm" && token === playToken) {
      loadedIndex = null;
      if (activeIndex < segments.length - 1) {
        void startPlayback(activeIndex + 1);
      } else {
        finished = true;
        setState("stopped");
      }
    }
  }

  // ── Fetch / cache / prefetch ───────────────────────────────────────────
  async function fetchTTS(spokenText: string, signal: AbortSignal): Promise<Response> {
    const res = await fetch("/api/ai/tts", {
      method: "POST",
      headers: { "Content-Type": "application/json", "X-Stache-CSRF": "1" },
      body: JSON.stringify({ input: spokenText }),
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
    return res;
  }

  function abortAllFetches(): void {
    if (currentController) {
      try {
        currentController.abort();
      } catch {
        // ignore
      }
      currentController = null;
    }
    for (const { controller } of inflight.values()) {
      try {
        controller.abort();
      } catch {
        // ignore
      }
    }
    inflight.clear();
  }

  async function prefetchSegment(index: number, signal: AbortSignal): Promise<void> {
    const seg = segments[index];
    if (!seg) return;
    const res = await fetchTTS(seg.spokenText, signal);
    const ct = res.headers.get("content-type") || "";
    if (isPcmContentType(ct)) {
      const { sampleRate, channels } = parsePcmInfo(ct);
      const bytes = new Uint8Array(await res.arrayBuffer());
      if (closed || signal.aborted) return;
      setPcmCache(index, { sampleRate, channels, bytes });
    } else {
      const blob = await res.blob();
      if (closed || signal.aborted) return;
      setBlobCache(index, URL.createObjectURL(blob));
    }
  }

  function prefetchIndex(index: number): void {
    if (closed || index < 0 || index >= segments.length) return;
    if (pcmCache.has(index) || blobCache.has(index) || inflight.has(index)) return;
    const controller = new AbortController();
    const promise = prefetchSegment(index, controller.signal).finally(() => {
      const cur = inflight.get(index);
      if (cur && cur.controller === controller) inflight.delete(index);
    });
    inflight.set(index, { controller, promise });
    void promise.catch(() => {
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
        return "Buffering…";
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
    let within = 0;
    if (playMode === "pcm" && audioCtx && pcmScheduledDuration > 0) {
      within = Math.min(1, Math.max(0, (audioCtx.currentTime - pcmSegmentStart) / pcmScheduledDuration));
    } else if (playMode === "blob") {
      const dur = audio.duration;
      within = Number.isFinite(dur) && dur > 0 ? Math.min(1, Math.max(0, audio.currentTime / dur)) : 0;
    }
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
    syncPcmTimer();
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

  async function playBlobUrl(url: string, index: number, token: number): Promise<void> {
    playMode = "blob";
    loadedIndex = index;
    audio.src = url;
    audio.playbackRate = speed;
    prefetchIndex(index + 1);
    try {
      await audio.play();
    } catch (err: any) {
      if (token !== playToken || closed) return;
      handlePlayError(err);
    }
  }

  async function startPlayback(index: number): Promise<void> {
    if (segments.length === 0) return;
    const idx = Math.max(0, Math.min(index, segments.length - 1));
    const token = ++playToken;
    abortAllFetches();
    stopPcmSources();
    playMode = "none";
    try {
      audio.pause();
    } catch {
      // ignore
    }
    finished = false;
    activeIndex = idx;
    loadedIndex = null;
    setState("loading");
    resumeAudioContext();
    if (!userScrolledAway) scrollActiveIntoView(true);

    const cachedPcm = pcmCache.get(idx);
    if (cachedPcm) {
      await playPcmBytes(cachedPcm, idx, token);
      return;
    }
    const cachedBlob = blobCache.get(idx);
    if (cachedBlob) {
      await playBlobUrl(cachedBlob, idx, token);
      return;
    }

    const controller = new AbortController();
    currentController = controller;
    try {
      const seg = segments[idx];
      if (!seg) return;
      const res = await fetchTTS(seg.spokenText, controller.signal);
      if (token !== playToken || closed) {
        controller.abort();
        return;
      }
      const ct = res.headers.get("content-type") || "";
      if (isPcmContentType(ct)) {
        await streamPcmResponse(res, idx, token, controller);
      } else {
        const blob = await res.blob();
        if (token !== playToken || closed) return;
        const url = URL.createObjectURL(blob);
        setBlobCache(idx, url);
        await playBlobUrl(url, idx, token);
      }
    } catch (err: any) {
      if (token !== playToken || closed) return;
      if (err?.name === "AbortError") return;
      setState("error", err?.message || "Could not load audio.");
    } finally {
      if (currentController === controller) currentController = null;
    }
  }

  function togglePlay(): void {
    if (segments.length === 0) return;
    resumeAudioContext();
    if (playbackState === "playing") {
      if (playMode === "pcm") {
        if (audioCtx) void audioCtx.suspend().catch(() => {});
        setState("paused");
      } else {
        audio.pause();
      }
      return;
    }
    if (playbackState === "loading") {
      playToken++;
      abortAllFetches();
      stopPcmSources();
      playMode = "none";
      setState("paused");
      return;
    }
    if (playbackState === "paused") {
      if (playMode === "pcm" && loadedIndex === activeIndex && activePcmSources.length > 0 && audioCtx) {
        void audioCtx.resume().catch(() => {});
        setState("playing");
        return;
      }
      if (playMode === "blob" && loadedIndex === activeIndex && audio.src && !audio.ended) {
        audio.playbackRate = speed;
        void audio.play().catch(handlePlayError);
        return;
      }
      void startPlayback(activeIndex);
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
    abortAllFetches();
    stopPcmSources();
    if (playMode === "pcm" && audioCtx) {
      try {
        void audioCtx.suspend().catch(() => {});
      } catch {
        // ignore
      }
    }
    finished = false;
    loadedIndex = null;
    playMode = "none";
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
    resumeAudioContext();
    userScrolledAway = false;
    showReturnButton(false);
    void startPlayback(index);
  }

  function elapsedInSegment(): number {
    if (playMode === "pcm" && audioCtx) {
      return Math.max(0, audioCtx.currentTime - pcmSegmentStart);
    }
    if (playMode === "blob") return audio.currentTime || 0;
    return 0;
  }

  function prevParagraph(): void {
    if (segments.length === 0) return;
    if ((playbackState === "playing" || playbackState === "paused") && elapsedInSegment() > 1.5) {
      if (playMode === "blob") {
        try {
          audio.currentTime = 0;
        } catch {
          // ignore
        }
        updateProgress();
      } else if (playMode === "pcm") {
        jumpTo(activeIndex);
      }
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

  // ── Audio events (non-PCM fallback path) ───────────────────────────────
  audio.onplay = () => {
    if (closed || playMode !== "blob") return;
    if (loadedIndex !== null && loadedIndex === activeIndex) {
      setState("playing");
      prefetchIndex(activeIndex + 1);
    }
  };
  audio.onpause = () => {
    if (closed || playMode !== "blob") return;
    if (playbackState === "playing") setState("paused");
  };
  audio.onended = () => {
    if (closed || playMode !== "blob") return;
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
    if (closed || playMode !== "blob" || loadedIndex === null) return;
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
        if (playbackState === "playing") {
          if (playMode === "pcm") {
            if (audioCtx) void audioCtx.suspend().catch(() => {});
            setState("paused");
          } else {
            audio.pause();
          }
        } else if (playbackState === "loading") {
          togglePlay();
        }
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
    abortAllFetches();
    stopPcmSources();
    window.clearInterval(pcmTimer);
    pcmTimer = 0;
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
    if (audioCtx) {
      try {
        void audioCtx.close().catch(() => {});
      } catch {
        // ignore
      }
      audioCtx = null;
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
    for (const url of blobCache.values()) URL.revokeObjectURL(url);
    blobCache.clear();
    pcmCache.clear();
    root.remove();
    audio.remove();
    onClose?.();
  }

  updateUI();
  // Begin reading the first paragraph right away; audio was unlocked in the Listen tap.
  void startPlayback(0);
  void options;
  return { close };
}
