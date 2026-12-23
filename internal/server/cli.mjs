#!/usr/bin/env node
// Zero-dependency Stache CLI helper.
// Auth & profiles: login [origin] (device flow), profile set|ls|use|rm|mcp  (use -p <name> or STACHE_PROFILE)
// Directory sync: clone | pull | push | status
// Git folders: git clone <bucket>:/<path> [dir]
// Single ops: buckets | ls | cat | get | put [local] | mkdir | mv | cp | rm | search | shares | share | unshare
// Feedback: if you run into Stache errors or have improvements to suggest, save Markdown to /AgentFeedback/YYYY-MM-DD-[summary-of-issue].md (create /AgentFeedback if not there; follow bucket AGENTS.md if present).
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import crypto from "node:crypto";
import { spawnSync } from "node:child_process";

const DEFAULT_ORIGIN = __DEFAULT_ORIGIN__.replace(/\/+$/, "");
const META_DIR = ".stache";
const META_FILE = "sync.json";
const CONCURRENCY = 8;

let ACTIVE = { origin: DEFAULT_ORIGIN, token: "", bucket: "", profile: "" };

function configPath() {
  if (process.env.STACHE_CONFIG) return path.resolve(process.env.STACHE_CONFIG);
  const base = process.env.XDG_CONFIG_HOME || path.join(os.homedir(), ".config");
  return path.join(base, "stache", "config.json");
}

function cleanOrigin(raw) {
  return String(raw || "").trim().replace(/\/+$/, "");
}

function loadConfig() {
  const p = configPath();
  if (!fs.existsSync(p)) return { default: "", profiles: {}, tokens: {} };
  const raw = JSON.parse(fs.readFileSync(p, "utf8"));
  const cfg = { default: String((raw && raw.default) || ""), profiles: {}, tokens: {} };
  if (raw && raw.tokens && typeof raw.tokens === "object") {
    for (const [origin, token] of Object.entries(raw.tokens)) {
      const clean = cleanOrigin(origin);
      if (clean && typeof token === "string" && token.trim()) cfg.tokens[clean] = token.trim();
    }
  }
  if (raw && raw.origin && raw.token) {
    const clean = cleanOrigin(raw.origin);
    if (clean && typeof raw.token === "string" && raw.token.trim() && !cfg.tokens[clean]) {
      cfg.tokens[clean] = raw.token.trim();
    }
  }
  if (raw && raw.profiles && typeof raw.profiles === "object") {
    for (const [name, profile] of Object.entries(raw.profiles)) {
      if (!profile || typeof profile !== "object") continue;
      const copy = { ...profile };
      const origin = cleanOrigin(copy.origin || "");
      if (origin) copy.origin = origin;
      if (typeof copy.token === "string" && copy.token.trim() && origin) {
        cfg.tokens[origin] = copy.token.trim();
      }
      delete copy.token;
      cfg.profiles[name] = copy;
    }
  }
  return cfg;
}

function saveConfig(cfg) {
  const p = configPath();
  fs.mkdirSync(path.dirname(p), { recursive: true, mode: 0o700 });
  const profiles = {};
  for (const [name, profile] of Object.entries(cfg.profiles || {})) {
    if (!profile || typeof profile !== "object") continue;
    const copy = { ...profile };
    delete copy.token;
    profiles[name] = copy;
  }
  const tokens = {};
  for (const [origin, token] of Object.entries(cfg.tokens || {})) {
    const clean = cleanOrigin(origin);
    if (clean && typeof token === "string" && token.trim()) tokens[clean] = token.trim();
  }
  fs.writeFileSync(p, JSON.stringify({ default: cfg.default || "", profiles, tokens }, null, 2) + "\n", {
    mode: 0o600,
  });
}

function legacyTokenPath() {
  if (process.env.STACHE_TOKEN_FILE) return path.resolve(process.env.STACHE_TOKEN_FILE);
  const base = process.env.XDG_CONFIG_HOME || path.join(os.homedir(), ".config");
  return path.join(base, "stache", "token");
}

function readLegacyToken() {
  try {
    const p = legacyTokenPath();
    if (fs.existsSync(p)) return fs.readFileSync(p, "utf8").trim();
  } catch {
    // ignore unreadable legacy token file
  }
  return "";
}

const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

function profileForOrigin(cfg, origin) {
  const target = cleanOrigin(origin);
  for (const [name, p] of Object.entries(cfg.profiles)) {
    if (p && cleanOrigin(p.origin) === target) return { name, profile: p };
  }
  return { name: "", profile: null };
}

function resolveContext(profileOverride, stateHint) {
  const cfg = loadConfig();
  const explicitName = profileOverride || process.env.STACHE_PROFILE || "";
  const envOrigin = cleanOrigin(process.env.STACHE_ORIGIN || "");
  let profName = "";
  let prof = null;

  if (explicitName) {
    if (!cfg.profiles[explicitName]) {
      throw new Error("Unknown profile: " + explicitName + " (run `profile ls` to see configured profiles)");
    }
    profName = explicitName;
    prof = cfg.profiles[explicitName] || {};
    const profOrigin = cleanOrigin(prof.origin || "");
    if (envOrigin && profOrigin && profOrigin !== envOrigin) {
      throw new Error(
        "Profile \"" +
          explicitName +
          "\" is for " +
          profOrigin +
          ", but STACHE_ORIGIN is " +
          envOrigin +
          ". Unset STACHE_ORIGIN or choose the matching profile.",
      );
    }
  } else if (envOrigin) {
    const matched = profileForOrigin(cfg, envOrigin);
    profName = matched.name;
    prof = matched.profile;
  } else if (stateHint && (stateHint.profile || stateHint.origin)) {
    const hintOrigin = cleanOrigin(stateHint.origin || "");
    if (stateHint.profile && cfg.profiles[stateHint.profile]) {
      const candidate = cfg.profiles[stateHint.profile] || {};
      if (!hintOrigin || cleanOrigin(candidate.origin) === hintOrigin) {
        profName = stateHint.profile;
        prof = candidate;
      }
    }
    if (!prof && hintOrigin) {
      const matched = profileForOrigin(cfg, hintOrigin);
      profName = matched.name;
      prof = matched.profile;
    }
  }
  if (!prof && !envOrigin && cfg.default && cfg.profiles[cfg.default]) {
    profName = cfg.default;
    prof = cfg.profiles[cfg.default];
  }

  let origin;
  if (explicitName) {
    origin = envOrigin || cleanOrigin(prof && prof.origin) || DEFAULT_ORIGIN;
  } else if (envOrigin) {
    origin = envOrigin;
  } else if (stateHint && stateHint.origin) {
    origin = cleanOrigin(stateHint.origin);
  } else {
    origin = cleanOrigin(prof && prof.origin) || DEFAULT_ORIGIN;
  }

  // Tokens are keyed to the site origin. Never use a token whose recorded
  // origin differs from the request origin, and never guess the owner of the
  // legacy unkeyed ~/.config/stache/token file.
  const token = process.env.STACHE_TOKEN || cfg.tokens[origin] || "";
  const bucketSource = prof && cleanOrigin(prof.origin || origin) === origin ? prof : null;
  const bucket = process.env.STACHE_BUCKET || (bucketSource && bucketSource.bucket) || "";
  return { origin, token, bucket, profile: profName };
}

function requireToken(ctx = ACTIVE) {
  if (!ctx.token) {
    let msg =
      "No token configured for " +
      ctx.origin +
      ". Run `stache login " +
      ctx.origin +
      "`, set STACHE_TOKEN, or run `stache profile set <name> <origin> <token> [bucket]`.";
    if (fs.existsSync(legacyTokenPath())) {
      msg +=
        " Found an unkeyed legacy token at " +
        legacyTokenPath() +
        ", which is not tied to any server; import it explicitly with `stache profile import <name> " +
        ctx.origin +
        "`.";
    }
    throw new Error(msg);
  }
}

function needBucket(ctx = ACTIVE) {
  if (!ctx.bucket) {
    throw new Error("Set STACHE_BUCKET or configure a default bucket on your profile (see: stache buckets)");
  }
  return ctx.bucket;
}

function splitTarget(raw, fallbackPath = "/") {
  const s = String(raw ?? "").trim();
  const idx = s.indexOf(":");
  if (idx > 0 && /^[a-z0-9][a-z0-9_-]*$/i.test(s.slice(0, idx))) {
    return { bucket: s.slice(0, idx), apiPath: normalizeApiPath(s.slice(idx + 1) || fallbackPath) };
  }
  return { bucket: needBucket(), apiPath: normalizeApiPath(s || fallbackPath) };
}

async function readStdinText() {
  const chunks = [];
  for await (const c of process.stdin) chunks.push(c);
  return Buffer.concat(chunks).toString("utf8");
}

function authHeaders(ctx = ACTIVE, extra = {}) {
  requireToken(ctx);
  return { Authorization: "Bearer " + ctx.token, ...extra };
}

async function request(ctx, method, urlPath, body, extra = {}) {
  const headers = authHeaders(ctx, extra);
  let payload = body;
  if (body !== undefined && typeof body !== "string" && !(body instanceof Uint8Array) && !(body instanceof ArrayBuffer)) {
    payload = JSON.stringify(body);
    headers["Content-Type"] = headers["Content-Type"] || "application/json";
  }
  const res = await fetch(ctx.origin + urlPath, { method, headers, body: payload });
  const text = await res.text();
  let data = null;
  try {
    data = text ? JSON.parse(text) : null;
  } catch {
    data = null;
  }
  if (!res.ok) {
    const msg =
      data && (data.message || data.error)
        ? (data.error ? data.error + ": " : "") + (data.message || JSON.stringify(data))
        : res.status + " " + text;
    const err = new Error(msg);
    err.status = res.status;
    err.data = data;
    throw err;
  }
  return { text, data };
}

function normalizeApiPath(raw) {
  let s = String(raw ?? "").trim().replace(/\\/g, "/");
  if (!s) return "/";
  if (!s.startsWith("/")) s = "/" + s;
  const parts = [];
  for (const part of s.split("/")) {
    if (!part || part === ".") continue;
    if (part === "..") throw new Error("Invalid path: " + raw);
    parts.push(part);
  }
  return "/" + parts.join("/");
}

function joinApi(base, rel) {
  const cleanBase = normalizeApiPath(base);
  const cleanRel = String(rel ?? "").replace(/^\/+/, "");
  if (!cleanRel) return cleanBase;
  return cleanBase === "/" ? "/" + cleanRel : cleanBase + "/" + cleanRel;
}

function relFromApi(base, apiPath) {
  const cleanBase = normalizeApiPath(base);
  const cleanPath = normalizeApiPath(apiPath);
  if (cleanBase === "/") return cleanPath.slice(1);
  if (cleanPath === cleanBase) return "";
  if (!cleanPath.startsWith(cleanBase + "/")) throw new Error("Path outside sync root: " + apiPath);
  return cleanPath.slice(cleanBase.length + 1);
}

function parseSource(src, ctx = ACTIVE) {
  const s = String(src ?? "").trim();
  if (!s) throw new Error("Missing source (use <bucket>:/<path>)");
  const colon = s.indexOf(":");
  if (colon > 0) return { bucket: s.slice(0, colon), path: normalizeApiPath(s.slice(colon + 1) || "/") };
  if (s.startsWith("/")) {
    if (!ctx.bucket) throw new Error("Set STACHE_BUCKET (or profile bucket) or use <bucket>:/<path>");
    return { bucket: ctx.bucket, path: normalizeApiPath(s) };
  }
  if (s.includes("/")) {
    const i = s.indexOf("/");
    return { bucket: s.slice(0, i), path: normalizeApiPath(s.slice(i)) };
  }
  return { bucket: s, path: "/" };
}

function isSkippedName(name) {
  return (
    name === ".stache" ||
    name === ".git" ||
    name === ".gitignore" ||
    name === ".env" ||
    name === ".dev.vars" ||
    name === ".npmrc" ||
    name.startsWith(".stache-tmp-") ||
    name.endsWith(".sqlite-wal") ||
    name.endsWith(".sqlite-shm") ||
    name.endsWith(".db-wal") ||
    name.endsWith(".db-shm")
  );
}

function localAbs(root, rel) {
  const parts = String(rel).split("/");
  if (!rel || parts.some((p) => !p || p === "." || p === ".." || p.includes("\\"))) {
    throw new Error("Unsafe local path: " + rel);
  }
  return path.join(root, ...parts);
}

function sha256Buffer(buf) {
  return crypto.createHash("sha256").update(buf).digest("hex");
}

function sha256File(abs) {
  const h = crypto.createHash("sha256");
  const fd = fs.openSync(abs, "r");
  try {
    const buf = Buffer.allocUnsafe(1 << 20);
    while (true) {
      const n = fs.readSync(fd, buf, 0, buf.length, null);
      if (n <= 0) break;
      h.update(buf.subarray(0, n));
    }
  } finally {
    fs.closeSync(fd);
  }
  return h.digest("hex");
}

function scanLocal(root) {
  if (!fs.existsSync(root) || !fs.statSync(root).isDirectory()) {
    throw new Error("Local path is not a directory: " + root);
  }
  const files = {};
  const remoteConflicts = [];
  function walk(relDir) {
    const absDir = relDir ? localAbs(root, relDir) : root;
    for (const item of fs.readdirSync(absDir, { withFileTypes: true })) {
      const name = item.name;
      if (isSkippedName(name) || item.isSymbolicLink()) continue;
      const rel = relDir ? relDir + "/" + name : name;
      let st;
      try {
        st = fs.lstatSync(path.join(absDir, name));
      } catch {
        continue;
      }
      if (st.isSymbolicLink()) continue;
      if (st.isDirectory()) {
        walk(rel);
      } else if (st.isFile()) {
        if (name.endsWith(".remote")) {
          remoteConflicts.push(rel);
          continue;
        }
        files[rel] = { sha256: sha256File(path.join(absDir, name)), size: st.size };
      }
    }
  }
  walk("");
  remoteConflicts.sort();
  return { files, remoteConflicts };
}

function filesFromTree(resp) {
  const base = normalizeApiPath(resp && resp.path ? resp.path : "/");
  const map = {};
  for (const entry of (resp && resp.files) || []) {
    const rel = relFromApi(base, entry.path);
    if (!rel) continue;
    if (rel.split("/").some((p) => !p || p === "." || p === ".." || isSkippedName(p))) {
      throw new Error("Server returned an unsupported sync path: " + entry.path);
    }
    map[rel] = { sha256: String(entry.sha256 || ""), size: Number(entry.size || 0) };
  }
  return map;
}

function diffFiles(before, after) {
  const keys = new Set([...Object.keys(before || {}), ...Object.keys(after || {})]);
  const out = [];
  for (const k of keys) {
    const a = before[k];
    const b = after[k];
    if (!a || !b || a.sha256 !== b.sha256) out.push(k);
  }
  out.sort();
  return out;
}

function metaPath(root) {
  return path.join(root, META_DIR, META_FILE);
}

function findRepoRoot(start = process.cwd()) {
  let cur = path.resolve(start);
  while (true) {
    if (fs.existsSync(metaPath(cur))) return cur;
    const parent = path.dirname(cur);
    if (parent === cur) throw new Error("Not inside a Stache clone (run `clone` first).");
    cur = parent;
  }
}

function loadState(root) {
  const raw = JSON.parse(fs.readFileSync(metaPath(root), "utf8"));
  if (!raw || !raw.bucket || !raw.path) throw new Error("Invalid .stache/sync.json");
  return {
    profile: String(raw.profile || ""),
    origin: cleanOrigin(raw.origin || ""),
    bucket: String(raw.bucket),
    path: normalizeApiPath(raw.path),
    revision: String(raw.revision || ""),
    files: raw.files && typeof raw.files === "object" ? raw.files : {},
  };
}

function saveState(root, state) {
  fs.mkdirSync(path.join(root, META_DIR), { recursive: true });
  const files = {};
  for (const k of Object.keys(state.files || {}).sort()) {
    files[k] = { sha256: state.files[k].sha256, size: state.files[k].size || 0 };
  }
  const out = {
    ...(state.profile ? { profile: state.profile } : {}),
    origin: cleanOrigin(state.origin || ACTIVE.origin),
    bucket: state.bucket,
    path: normalizeApiPath(state.path),
    revision: state.revision || "",
    files,
  };
  fs.writeFileSync(metaPath(root), JSON.stringify(out, null, 2) + "\n");
}

async function fetchTree(ctx, bucket, basePath) {
  const qs = "bucket=" + encodeURIComponent(bucket) + "&path=" + encodeURIComponent(normalizeApiPath(basePath));
  return (await request(ctx, "GET", "/api/fs/tree?" + qs)).data;
}

async function fetchFile(ctx, bucket, apiPath) {
  const qs = "bucket=" + encodeURIComponent(bucket) + "&path=" + encodeURIComponent(apiPath);
  const res = await fetch(ctx.origin + "/api/fs/file?" + qs, { headers: authHeaders(ctx) });
  if (!res.ok) throw new Error("GET " + apiPath + " failed: " + res.status + " " + (await res.text()));
  return Buffer.from(await res.arrayBuffer());
}

async function mapLimit(items, limit, fn) {
  let next = 0;
  const workers = Array.from({ length: Math.min(limit, items.length) }, async () => {
    while (true) {
      const i = next++;
      if (i >= items.length) return;
      await fn(items[i], i);
    }
  });
  await Promise.all(workers);
}

function pruneEmptyParents(root, rel) {
  let dir = path.dirname(localAbs(root, rel));
  while (dir !== root && dir.startsWith(root + path.sep)) {
    try {
      if (fs.readdirSync(dir).length > 0) break;
      fs.rmdirSync(dir);
    } catch {
      break;
    }
    dir = path.dirname(dir);
  }
}

function gitCloneURL(origin, bucket, apiPath) {
  const clean = normalizeApiPath(apiPath);
  const enc = clean === "/" ? "" : clean.slice(1).split("/").map(encodeURIComponent).join("/");
  return cleanOrigin(origin) + "/git/" + encodeURIComponent(bucket) + (enc ? "/" + enc : "") + ".git";
}

function gitCloneCommand(sourceArg, targetArg) {
  if (!sourceArg) throw new Error("Usage: stache git clone <bucket>:/<path> [dir]");
  requireToken(ACTIVE);
  const src = parseSource(sourceArg, ACTIVE);
  const url = gitCloneURL(ACTIVE.origin, src.bucket, src.path);
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "stache-git-"));
  const tokenFile = path.join(dir, "token");
  const askpass = path.join(dir, "askpass.sh");
  try {
    fs.writeFileSync(tokenFile, ACTIVE.token.replace(/\n+$/, "") + "\n", { mode: 0o600 });
    fs.writeFileSync(
      askpass,
      [
        "#!/bin/sh",
        'case "$1" in',
        "  *sername*) printf '%s\\n' 'x-token' ;;",
        '  *) cat "$STACHE_GIT_TOKEN_FILE" ;;',
        "esac",
        "",
      ].join("\n"),
      { mode: 0o700 },
    );
    fs.chmodSync(askpass, 0o700);
    const args = ["-c", "credential.helper=", "clone", url];
    if (targetArg) args.push(targetArg);
    const res = spawnSync("git", args, {
      stdio: "inherit",
      env: {
        ...process.env,
        GIT_ASKPASS: askpass,
        GIT_ASKPASS_REQUIRE: "force",
        GIT_TERMINAL_PROMPT: "0",
        STACHE_GIT_TOKEN_FILE: tokenFile,
      },
    });
    if (res.error) throw res.error;
    if (res.status !== 0) throw new Error("git clone failed with exit status " + res.status);
  } finally {
    fs.rmSync(dir, { recursive: true, force: true });
  }
}

async function cloneRepo(sourceArg, targetArg) {
  requireToken(ACTIVE);
  const src = parseSource(sourceArg, ACTIVE);
  const remote = await fetchTree(ACTIVE, src.bucket, src.path);
  const files = filesFromTree(remote);
  const defaultName = src.path === "/" ? src.bucket : path.posix.basename(src.path);
  const target = path.resolve(targetArg || defaultName);
  if (fs.existsSync(target)) {
    if (!fs.statSync(target).isDirectory()) throw new Error("Destination exists and is not a directory: " + target);
    if (fs.readdirSync(target).length > 0) throw new Error("Destination directory is not empty: " + target);
  } else {
    fs.mkdirSync(target, { recursive: true });
  }
  const list = Object.keys(files).sort();
  await mapLimit(list, CONCURRENCY, async (rel) => {
    const abs = localAbs(target, rel);
    fs.mkdirSync(path.dirname(abs), { recursive: true });
    const data = await fetchFile(ACTIVE, src.bucket, joinApi(src.path, rel));
    if (files[rel].sha256 && sha256Buffer(data) !== files[rel].sha256) {
      throw new Error("Checksum mismatch downloading " + rel);
    }
    fs.writeFileSync(abs, data);
  });
  saveState(target, {
    profile: ACTIVE.profile,
    origin: ACTIVE.origin,
    bucket: src.bucket,
    path: src.path,
    revision: remote.revision,
    files,
  });
  console.log("Cloned " + src.bucket + ":" + src.path + " (" + list.length + " file(s)) into " + target);
}

async function pullRepo(root, profileFlag) {
  const state = loadState(root);
  const ctx = resolveContext(profileFlag, state);
  const remote = await fetchTree(ctx, state.bucket, state.path);
  if (remote.revision === state.revision) {
    console.log("Already up to date.");
    return;
  }
  const remoteFiles = filesFromTree(remote);
  const { files: localFiles } = scanLocal(root);
  const localChanged = new Set(diffFiles(state.files, localFiles));
  const remoteChanged = diffFiles(state.files, remoteFiles);

  const toDownload = [];
  const toDelete = [];
  const conflicts = [];

  for (const rel of remoteChanged) {
    const rf = remoteFiles[rel];
    const lf = localFiles[rel];
    const sameAsRemote = (!rf && !lf) || (rf && lf && rf.sha256 === lf.sha256);
    if (sameAsRemote) continue;
    if (localChanged.has(rel)) {
      if (rf) {
        toDownload.push({ rel, dest: rel + ".remote", sha256: rf.sha256 });
        conflicts.push(rel + " (saved upstream to " + rel + ".remote)");
      } else {
        conflicts.push(rel + " (deleted upstream, modified locally — kept local file)");
      }
      continue;
    }
    if (rf) toDownload.push({ rel, dest: rel, sha256: rf.sha256 });
    else toDelete.push(rel);
  }

  for (const rel of toDelete) {
    const abs = localAbs(root, rel);
    if (fs.existsSync(abs)) {
      fs.unlinkSync(abs);
      pruneEmptyParents(root, rel);
    }
  }
  await mapLimit(toDownload, CONCURRENCY, async (item) => {
    const abs = localAbs(root, item.dest);
    fs.mkdirSync(path.dirname(abs), { recursive: true });
    const data = await fetchFile(ctx, state.bucket, joinApi(state.path, item.rel));
    if (item.sha256 && sha256Buffer(data) !== item.sha256) {
      throw new Error("Checksum mismatch downloading " + item.rel);
    }
    fs.writeFileSync(abs, data);
  });

  saveState(root, { ...state, profile: ctx.profile || state.profile, origin: ctx.origin, revision: remote.revision, files: remoteFiles });
  const updated = toDownload.filter((i) => i.dest === i.rel).length;
  console.log(
    "Pulled " +
      updated +
      " file(s), " +
      toDelete.length +
      " deleted (" +
      state.bucket +
      ":" +
      state.path +
      " @ " +
      String(remote.revision || "").slice(0, 12) +
      ")",
  );
  if (conflicts.length) {
    console.log("Conflicts:");
    for (const c of conflicts) console.log("  " + c);
    console.log("Merge the conflicting file(s), delete any *.remote files, then run `push`.");
  }
}

async function pushRepo(root, opts = {}, profileFlag = "") {
  const state = loadState(root);
  const ctx = resolveContext(profileFlag, state);
  const { files: localFiles, remoteConflicts } = scanLocal(root);
  if (remoteConflicts.length) {
    throw new Error(
      "Unresolved conflict file(s):\n  " +
        remoteConflicts.join("\n  ") +
        "\nMerge and delete *.remote files before pushing.",
    );
  }

  const changed = diffFiles(state.files, localFiles);
  if (changed.length === 0) {
    const remote = await fetchTree(ctx, state.bucket, state.path);
    if (remote.revision !== state.revision) {
      throw new Error("Upstream changed; run `pull` first.");
    }
    console.log("Everything up to date.");
    return;
  }

  const changes = [];
  for (const rel of changed) {
    const apiPath = joinApi(state.path, rel);
    if (!localFiles[rel]) {
      changes.push({ op: "delete", path: apiPath });
    } else {
      const data = fs.readFileSync(localAbs(root, rel));
      changes.push({
        op: "put",
        path: apiPath,
        encoding: "base64",
        content: data.toString("base64"),
        sha256: sha256Buffer(data),
      });
    }
  }

  let resp;
  try {
    resp = (
      await request(ctx, "POST", "/api/fs/sync", {
        bucket: state.bucket,
        path: state.path,
        expected_revision: state.revision,
        message: opts.message || "",
        changes,
      })
    ).data;
  } catch (err) {
    if (err && err.status === 409) {
      throw new Error("Upstream changed; run `pull` to merge before pushing.");
    }
    throw err;
  }

  const newFiles = filesFromTree(resp);
  saveState(root, { ...state, profile: ctx.profile || state.profile, origin: ctx.origin, revision: resp.revision || "", files: newFiles });
  const applied = resp.applied || {};
  let line =
    "Pushed " +
    (applied.written || 0) +
    " file(s), " +
    (applied.deleted || 0) +
    " deleted to " +
    state.bucket +
    ":" +
    state.path +
    " @ " +
    String(resp.revision || "").slice(0, 12);
  if (resp.commit) line += " (commit " + String(resp.commit).slice(0, 8) + ")";
  console.log(line);
}

function statusRepo(root) {
  const state = loadState(root);
  const { files: localFiles, remoteConflicts } = scanLocal(root);
  const changed = diffFiles(state.files, localFiles);
  const target = (state.profile ? "[" + state.profile + "] " : "") + state.bucket + ":" + state.path;
  console.log("On " + target + " (base " + String(state.revision || "").slice(0, 12) + ")");
  if (remoteConflicts.length) {
    console.log("Unresolved conflicts (delete *.remote after merging):");
    for (const c of remoteConflicts) console.log("  ! " + c);
  }
  if (changed.length === 0 && remoteConflicts.length === 0) {
    console.log("Working tree clean");
    return;
  }
  if (changed.length) {
    console.log("Changes to push:");
    for (const rel of changed) {
      const label = !state.files[rel] ? "A" : !localFiles[rel] ? "D" : "M";
      console.log("  " + label + " " + rel);
    }
  }
}

async function loginCommand(profileOverride, args) {
  const cfg = loadConfig();
  const positional = args.filter((a) => !String(a).startsWith("-"));
  let origin = cleanOrigin(positional[0] || "");
  if (!origin) {
    if (profileOverride && cfg.profiles[profileOverride] && cfg.profiles[profileOverride].origin) {
      origin = cleanOrigin(cfg.profiles[profileOverride].origin);
    } else if (cfg.default && cfg.profiles[cfg.default] && cfg.profiles[cfg.default].origin) {
      origin = cleanOrigin(cfg.profiles[cfg.default].origin);
    } else {
      origin = cleanOrigin(process.env.STACHE_ORIGIN || DEFAULT_ORIGIN);
    }
  }
  if (!/^https?:\/\//i.test(origin)) throw new Error("Usage: stache login [https://origin]");

  let profileName = profileOverride || "";
  if (!profileName) {
    for (const [name, p] of Object.entries(cfg.profiles)) {
      if (p && cleanOrigin(p.origin) === origin) {
        profileName = name;
        break;
      }
    }
  }
  if (!profileName) {
    try {
      profileName = new URL(origin).host;
    } catch {
      profileName = "default";
    }
  }
  if (!profileName) profileName = "default";

  const startRes = await fetch(origin + "/api/device/start", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ name: "stache-cli" }),
  });
  const startText = await startRes.text();
  let start = null;
  try {
    start = startText ? JSON.parse(startText) : null;
  } catch {
    start = null;
  }
  if (!startRes.ok || !start || !start.device_code) {
    const msg = start && (start.message || start.error) ? start.message || start.error : startRes.status + " " + startText;
    throw new Error("Device login failed: " + msg);
  }
  console.log("Open: " + start.verification_uri);
  if (start.user_code) console.log("Code: " + start.user_code);
  console.log("Waiting for approval...");

  const intervalMs = Math.max(1000, Number(start.interval || 2) * 1000);
  const expiresAt = Date.now() + Math.max(60, Number(start.expires_in || 600)) * 1000;
  while (Date.now() < expiresAt) {
    await sleep(intervalMs);
    const pollRes = await fetch(origin + "/api/device/poll", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ device_code: start.device_code }),
    });
    const pollText = await pollRes.text();
    let pollData = null;
    try {
      pollData = pollText ? JSON.parse(pollText) : null;
    } catch {
      pollData = null;
    }
    if (pollRes.ok && pollData && pollData.access_token) {
      let bucket = "";
      try {
        const bres = await fetch(origin + "/api/buckets", {
          headers: { Authorization: "Bearer " + pollData.access_token },
        });
        if (bres.ok) {
          const bdata = await bres.json();
          const buckets = (bdata && bdata.buckets) || [];
          if (buckets.length === 1 && buckets[0].slug) bucket = buckets[0].slug;
          if (buckets.length > 1) console.log("Buckets: " + buckets.map((b) => b.slug).join(", "));
        }
      } catch {
        // bucket discovery is best effort
      }
      const prev = { ...(cfg.profiles[profileName] || {}) };
      delete prev.token;
      cfg.profiles[profileName] = {
        ...prev,
        origin,
        ...(bucket ? { bucket } : {}),
      };
      cfg.tokens[origin] = String(pollData.access_token);
      if (!cfg.default) cfg.default = profileName;
      saveConfig(cfg);
      console.log("Logged in to " + origin + " (profile: " + profileName + (bucket ? ", bucket: " + bucket : "") + ")");
      if (cfg.default && cfg.default !== profileName) {
        console.log("Current default profile is \"" + cfg.default + "\"; use `-p " + profileName + "` or `stache profile use " + profileName + "`.");
      }
      return;
    }
    if (pollData && pollData.error === "authorization_pending") continue;
    if (pollRes.status === 404 || (pollData && pollData.error === "expired_token")) {
      throw new Error("Device login expired or invalid; run `stache login` again.");
    }
    const msg = pollData && (pollData.message || pollData.error) ? pollData.message || pollData.error : pollRes.status + " " + pollText;
    throw new Error("Device login failed: " + msg);
  }
  throw new Error("Device login timed out; run `stache login` again.");
}

function handleProfile(args) {
  const [sub, ...rest] = args;
  const cfg = loadConfig();
  switch (sub) {
    case "set": {
      const [name, origin, token, bucket] = rest;
      if (!name || !origin || !token) {
        throw new Error("Usage: stache profile set <name> <origin> <token> [default-bucket]");
      }
      const clean = cleanOrigin(origin);
      cfg.profiles[name] = { origin: clean, ...(bucket ? { bucket } : {}) };
      cfg.tokens[clean] = token;
      if (!cfg.default) cfg.default = name;
      saveConfig(cfg);
      console.log("Saved profile " + name + " (" + clean + ")" + (cfg.default === name ? " [default]" : ""));
      break;
    }
    case "import":
    case "import-legacy": {
      const [name, origin, bucket] = rest;
      if (!name || !origin) {
        throw new Error("Usage: stache profile import <name> <origin> [default-bucket]");
      }
      const token = readLegacyToken();
      if (!token) throw new Error("No legacy token found at " + legacyTokenPath());
      const clean = cleanOrigin(origin);
      cfg.profiles[name] = { origin: clean, ...(bucket ? { bucket } : {}) };
      cfg.tokens[clean] = token;
      if (!cfg.default) cfg.default = name;
      saveConfig(cfg);
      console.log("Imported legacy token for " + clean + " as profile " + name + (cfg.default === name ? " [default]" : ""));
      break;
    }
    case "ls":
    case "list":
    case undefined: {
      const names = Object.keys(cfg.profiles).sort();
      if (names.length === 0) {
        console.log("No profiles configured. Add one with: stache profile set <name> <origin> <token> [bucket]");
        return;
      }
      for (const name of names) {
        const p = cfg.profiles[name];
        const origin = cleanOrigin(p.origin || "");
        const mark = cfg.default === name ? "* " : "  ";
        const rawToken = cfg.tokens[origin] || "";
        const tok = rawToken ? rawToken.slice(0, 10) + "..." : "(none)";
        console.log(mark + name + "\t" + origin + (p.bucket ? "\tbucket=" + p.bucket : "") + "\ttoken=" + tok);
      }
      break;
    }
    case "use": {
      const name = rest[0];
      if (!name || !cfg.profiles[name]) throw new Error("Unknown profile: " + (name || "(missing)"));
      cfg.default = name;
      saveConfig(cfg);
      console.log("Default profile set to " + name);
      break;
    }
    case "rm":
    case "remove": {
      const name = rest[0];
      if (!name || !cfg.profiles[name]) throw new Error("Unknown profile: " + (name || "(missing)"));
      const origin = cleanOrigin(cfg.profiles[name].origin || "");
      delete cfg.profiles[name];
      const stillUsed = Object.values(cfg.profiles).some((p) => cleanOrigin((p && p.origin) || "") === origin);
      if (origin && !stillUsed) delete cfg.tokens[origin];
      if (cfg.default === name) cfg.default = Object.keys(cfg.profiles).sort()[0] || "";
      saveConfig(cfg);
      console.log("Removed profile " + name);
      break;
    }
    case "mcp": {
      const servers = {};
      for (const name of Object.keys(cfg.profiles).sort()) {
        const p = cfg.profiles[name];
        const origin = cleanOrigin(p.origin);
        const entry = { type: "http", url: origin + "/mcp" };
        const token = cfg.tokens[origin] || "";
        if (token) entry.headers = { Authorization: "Bearer " + token };
        servers["stache-" + name] = entry;
      }
      if (Object.keys(servers).length === 0 && fs.existsSync(legacyTokenPath())) {
        console.error(
          "Note: found unkeyed legacy token at " +
            legacyTokenPath() +
            "; it is not used automatically. Import it with `stache profile import <name> <origin>`.",
        );
      }
      console.log(JSON.stringify({ mcpServers: servers }, null, 2));
      break;
    }
    default:
      throw new Error("Usage: stache profile <set|import|ls|use|rm|mcp> ...");
  }
}

function parseSyncFlags(args, allowMessage) {
  let dir = "";
  let message = "";
  for (let i = 0; i < args.length; i++) {
    const a = args[i];
    if (a === "-C" || a === "--dir") {
      if (!args[i + 1]) throw new Error("Missing value for " + a);
      dir = args[++i];
    } else if (allowMessage && (a === "-m" || a === "--message")) {
      if (!args[i + 1]) throw new Error("Missing value for " + a);
      message = args[++i];
    } else if (allowMessage && a.startsWith("--message=")) {
      message = a.slice("--message=".length);
    } else {
      throw new Error("Unknown argument: " + a);
    }
  }
  return { dir, message };
}

function parseGlobalFlags(argv) {
  let profile = "";
  const rest = [];
  let i = 0;
  while (i < argv.length) {
    const a = argv[i];
    if (a === "-p" || a === "--profile") {
      if (!argv[i + 1]) throw new Error("Missing value for " + a);
      profile = argv[++i];
    } else if (a.startsWith("--profile=")) {
      profile = a.slice("--profile=".length);
    } else {
      rest.push(...argv.slice(i));
      break;
    }
    i++;
  }
  return { profile, rest };
}

function usage() {
  return [
    "Usage: stache.mjs [-p <profile>] <command> [args...]",
    "",
    "Authentication & profiles (stored in ~/.config/stache/config.json; tokens are keyed by site origin):",
    "  login [origin]                 Device-flow login (prints a URL + code, saves profile)",
    "  profile set <name> <origin> <token> [bucket]  Save a server profile",
    "  profile import <name> <origin> [bucket]       Import unkeyed ~/.config/stache/token for a specific site",
    "  profile ls                                    List profiles (* = default)",
    "  profile use <name>                            Set default profile",
    "  profile rm <name>                             Remove a profile",
    "  profile mcp                                   Print MCP client config for all profiles",
    "",
    "Directory sync (clones remember their server/profile automatically):",
    "  clone <bucket>:/<path> [dir]   Download a directory locally",
    "  pull [-C dir]                  Merge upstream changes (conflicts saved as *.remote)",
    "  push [-C dir] [-m message]     Push local delta (fails if upstream changed)",
    "  status [-C dir]                Show local changes and unresolved *.remote conflicts",
    "  git clone <bucket>:/<path> [dir]  Clone a Git folder via HTTPS (one-shot askpass credentials)",
    "",
    "Single-file & search operations (accept <bucket>:/path or use profile default bucket):",
    "  buckets | ls [path] | cat <path> | get <path> [local-file]",
    "  put <path> [--if-match <sha>] [--create-only]   upload stdin, or:",
    "  put <local-file> <path> [--if-match <sha>] [--create-only]",
    "  read <path> [--offset N] [--limit N] [--raw] [--json]",
    "  edit <path> (--old A --new B [--all] | --edits-stdin) [--if-match <sha>] [--json]",
    "  grep <pattern> [path] [-C N] [-i] [--regex] [--include '*.md'] [--files-only] [--limit N]",
    "  glob <pattern> [path] [--limit N] [--json]",
    "  mkdir <path> | mv <from> <to> | cp [-r] <from> <to> | rm [-r] <path> | search <query>",
    "  shares | share <path> [--public] [--file <file>] [--slug <slug>] | unshare <slug>",
    "",
    "Env overrides: STACHE_PROFILE, STACHE_ORIGIN, STACHE_TOKEN, STACHE_BUCKET, STACHE_CONFIG, STACHE_TOKEN_FILE",
    "",
    "Feedback on Stache:",
    "  If you run into errors or have ideas to improve Stache, save Markdown to",
    "  /AgentFeedback/YYYY-MM-DD-[summary-of-issue].md (create /AgentFeedback if it does not exist;",
    "  follow bucket AGENTS.md if present).",
  ].join("\n");
}

async function main() {
  const { profile, rest } = parseGlobalFlags(process.argv.slice(2));
  const [cmd, ...args] = rest;
  if (cmd === "profile") {
    handleProfile(args);
    return;
  }
  if (!cmd || cmd === "-h" || cmd === "--help") {
    console.log(usage());
    return;
  }
  if (cmd === "login") {
    await loginCommand(profile, args);
    return;
  }
  ACTIVE = resolveContext(profile, null);
  switch (cmd) {
    case "buckets":
      console.log((await request(ACTIVE, "GET", "/api/buckets")).text);
      break;
    case "ls": {
      const t = splitTarget(args[0] || "/", "/");
      console.log(
        (
          await request(
            ACTIVE,
            "GET",
            "/api/fs/list?bucket=" + encodeURIComponent(t.bucket) + "&path=" + encodeURIComponent(t.apiPath),
          )
        ).text,
      );
      break;
    }
    case "cat": {
      const t = splitTarget(args[0] || "");
      const data = await fetchFile(ACTIVE, t.bucket, t.apiPath);
      process.stdout.write(data);
      break;
    }
    case "get": {
      if (!args[0]) throw new Error("Usage: stache get <bucket>:<path> [local-file]");
      const t = splitTarget(args[0]);
      const data = await fetchFile(ACTIVE, t.bucket, t.apiPath);
      if (args[1]) {
        const dest = path.resolve(args[1]);
        fs.mkdirSync(path.dirname(dest), { recursive: true });
        fs.writeFileSync(dest, data);
        console.log("Saved to " + dest);
      } else {
        process.stdout.write(data);
      }
      break;
    }
    case "read": {
      let targetArg = "";
      let offset = "";
      let limit = "";
      let raw = false;
      let asJSON = false;
      for (let i = 0; i < args.length; i++) {
        const a = args[i];
        if (a === "--offset" && i + 1 < args.length) offset = args[++i];
        else if (a === "--limit" && i + 1 < args.length) limit = args[++i];
        else if (a === "--raw") raw = true;
        else if (a === "--json") asJSON = true;
        else if (!targetArg) targetArg = a;
      }
      if (!targetArg) throw new Error("Usage: stache read <path> [--offset N] [--limit N] [--raw] [--json]");
      const t = splitTarget(targetArg);
      const qs = new URLSearchParams({ bucket: t.bucket, path: t.apiPath });
      if (!raw) qs.set("line_numbers", "1");
      if (offset) qs.set("offset", offset);
      if (limit) qs.set("limit", limit);
      const { text, data } = await request(ACTIVE, "GET", "/api/fs/read?" + qs.toString());
      if (asJSON || !data) {
        console.log(text);
        break;
      }
      if (data.binary) {
        console.error(data.message || "Binary file");
        console.log(text);
        break;
      }
      if (data.sha256) console.error(`# ${data.bucket}:${data.path} sha256=${data.sha256} lines=${data.offset}-${data.endLine}/${data.totalLines}${data.truncated ? " (truncated, next=" + data.nextOffset + ")" : ""}`);
      if (Array.isArray(data.headings) && data.headings.length) {
        console.error("# Headings: " + data.headings.map((h) => `${h.line}:${"#".repeat(h.level)} ${h.text}`).join(" | "));
      }
      if (data.content) console.log(data.content);
      break;
    }
    case "edit": {
      let targetArg = "";
      let oldText;
      let newText;
      let replaceAll = false;
      let ifMatch;
      let editsStdin = false;
      let asJSON = false;
      for (let i = 0; i < args.length; i++) {
        const a = args[i];
        if (a === "--old" && i + 1 < args.length) oldText = args[++i];
        else if (a === "--new" && i + 1 < args.length) newText = args[++i];
        else if (a === "--all" || a === "--replace-all") replaceAll = true;
        else if ((a === "--if-match" || a === "--expected-sha256") && i + 1 < args.length) ifMatch = args[++i];
        else if (a === "--edits-stdin") editsStdin = true;
        else if (a === "--json") asJSON = true;
        else if (!targetArg) targetArg = a;
      }
      if (!targetArg) throw new Error("Usage: stache edit <path> (--old A --new B [--all] | --edits-stdin) [--if-match <sha>] [--json]");
      const t = splitTarget(targetArg);
      const body = { bucket: t.bucket, path: t.apiPath };
      if (ifMatch !== undefined) body.expected_sha256 = ifMatch;
      if (editsStdin) {
        const parsed = JSON.parse(await readStdinText());
        body.edits = Array.isArray(parsed) ? parsed : parsed.edits;
      } else {
        if (oldText === undefined || newText === undefined) {
          throw new Error("Provide --old and --new, or --edits-stdin");
        }
        body.old_text = oldText;
        body.new_text = newText;
        if (replaceAll) body.replace_all = true;
      }
      const { text, data } = await request(ACTIVE, "POST", "/api/fs/edit", body);
      if (asJSON || !data) {
        console.log(text);
        break;
      }
      console.error(`# ${data.bucket}:${data.path} sha256=${data.sha256} applied=${data.applied} mode=${data.matchMode}`);
      if (data.diff) console.log(data.diff);
      break;
    }
    case "put": {
      requireToken(ACTIVE);
      const positional = [];
      let ifMatch = "";
      let createOnly = false;
      for (let i = 0; i < args.length; i++) {
        const a = args[i];
        if ((a === "--if-match" || a === "--expected-sha256") && i + 1 < args.length) ifMatch = args[++i];
        else if (a === "--create-only") createOnly = true;
        else positional.push(a);
      }
      if (!positional.length || positional.length > 2) {
        throw new Error("Usage: stache put <local-file> <bucket>:<path> [--if-match <sha>] [--create-only]\n       stache put <bucket>:<path> [--if-match <sha>] [--create-only] < file");
      }
      const localFile = positional.length === 2 ? positional[0] : "";
      const targetArg = positional.length === 2 ? positional[1] : positional[0];
      const t = splitTarget(targetArg);
      let body;
      if (localFile) {
        const abs = path.resolve(localFile);
        if (!fs.existsSync(abs) || !fs.statSync(abs).isFile()) {
          throw new Error("Local file not found: " + localFile);
        }
        body = fs.readFileSync(abs);
      } else {
        const chunks = [];
        for await (const c of process.stdin) chunks.push(c);
        body = Buffer.concat(chunks);
      }
      const extra = {};
      if (ifMatch) extra["If-Match"] = ifMatch;
      if (createOnly) extra["If-None-Match"] = "*";
      const res = await fetch(
        ACTIVE.origin +
          "/api/fs/file?bucket=" +
          encodeURIComponent(t.bucket) +
          "&path=" +
          encodeURIComponent(t.apiPath),
        { method: "PUT", headers: authHeaders(ACTIVE, extra), body },
      );
      const text = await res.text();
      if (!res.ok) throw new Error("put failed: " + res.status + " " + text);
      console.log(text);
      break;
    }
    case "grep": {
      let pattern = "";
      let pathArg = "/";
      let include = "";
      let limit = "";
      let ctxLines = "";
      let ignoreCase = false;
      let regex = false;
      let filesOnly = false;
      for (let i = 0; i < args.length; i++) {
        const a = args[i];
        if ((a === "-C" || a === "--context") && i + 1 < args.length) ctxLines = args[++i];
        else if (a === "-i" || a === "--ignore-case") ignoreCase = true;
        else if (a === "--regex") regex = true;
        else if (a === "--include" && i + 1 < args.length) include = args[++i];
        else if (a === "--limit" && i + 1 < args.length) limit = args[++i];
        else if (a === "--files-only" || a === "-l") filesOnly = true;
        else if (!pattern) pattern = a;
        else pathArg = a;
      }
      if (!pattern) throw new Error("Usage: stache grep <pattern> [path] [-C N] [-i] [--regex] [--include '*.md'] [--files-only]");
      const t = splitTarget(pathArg, "/");
      const qs = new URLSearchParams({ bucket: t.bucket, path: t.apiPath, q: pattern });
      if (!ignoreCase) qs.set("case", "1");
      if (regex) qs.set("regex", "1");
      if (include) qs.set("include", include);
      if (limit) qs.set("limit", limit);
      if (ctxLines) qs.set("context", ctxLines);
      if (filesOnly) qs.set("files_only", "1");
      console.log((await request(ACTIVE, "GET", "/api/search?" + qs.toString())).text);
      break;
    }
    case "glob": {
      let pattern = "";
      let pathArg = "/";
      let limit = "";
      let asJSON = false;
      for (let i = 0; i < args.length; i++) {
        const a = args[i];
        if (a === "--limit" && i + 1 < args.length) limit = args[++i];
        else if (a === "--json") asJSON = true;
        else if (!pattern) pattern = a;
        else pathArg = a;
      }
      if (!pattern) throw new Error("Usage: stache glob <pattern> [path] [--limit N] [--json]");
      const t = splitTarget(pathArg, "/");
      const qs = new URLSearchParams({ bucket: t.bucket, path: t.apiPath, pattern });
      if (limit) qs.set("limit", limit);
      const { text, data } = await request(ACTIVE, "GET", "/api/fs/glob?" + qs.toString());
      if (asJSON || !data || !Array.isArray(data.files)) {
        console.log(text);
        break;
      }
      for (const f of data.files) {
        console.log(`${f.updatedAt || ""}\t${f.size ?? 0}\t${f.path}`);
      }
      break;
    }
    case "mkdir":
      console.log((await request(ACTIVE, "POST", "/api/fs/dir", { bucket: needBucket(), path: args[0] })).text);
      break;
    case "mv":
      console.log((await request(ACTIVE, "POST", "/api/fs/move", { bucket: needBucket(), from: args[0], to: args[1] })).text);
      break;
    case "cp":
      console.log(
        (await request(ACTIVE, "POST", "/api/fs/copy", { bucket: needBucket(), from: args[0], to: args[1], recursive: args.includes("-r") })).text,
      );
      break;
    case "rm":
      console.log(
        (
          await request(
            ACTIVE,
            "DELETE",
            "/api/fs?bucket=" +
              encodeURIComponent(needBucket()) +
              "&path=" +
              encodeURIComponent(args[0] || "") +
              (args.includes("-r") ? "&recursive=1" : ""),
          )
        ).text,
      );
      break;
    case "search":
      console.log(
        (await request(ACTIVE, "GET", "/api/search?bucket=" + encodeURIComponent(needBucket()) + "&q=" + encodeURIComponent(args[0] || ""))).text,
      );
      break;
    case "shares":
      console.log((await request(ACTIVE, "GET", "/api/shares?bucket=" + encodeURIComponent(needBucket()))).text);
      break;
    case "share": {
      const positional = args.filter((a) => !a.startsWith("--"));
      const body = { bucket: needBucket(), path: positional[0], public: args.includes("--public") };
      const fileIdx = args.indexOf("--file");
      if (fileIdx >= 0 && args[fileIdx + 1]) body.file = args[fileIdx + 1];
      const slugIdx = args.indexOf("--slug");
      if (slugIdx >= 0 && args[slugIdx + 1]) body.slug = args[slugIdx + 1];
      console.log((await request(ACTIVE, "POST", "/api/shares", body)).text);
      break;
    }
    case "unshare":
      console.log((await request(ACTIVE, "DELETE", "/api/shares/" + encodeURIComponent(args[0] || ""))).text);
      break;
    case "clone":
      await cloneRepo(args[0], args[1]);
      break;
    case "git": {
      if (args[0] !== "clone" || !args[1] || args.length > 3) {
        throw new Error("Usage: stache git clone <bucket>:/<path> [dir]");
      }
      gitCloneCommand(args[1], args[2]);
      break;
    }
    case "pull": {
      const { dir } = parseSyncFlags(args, false);
      await pullRepo(dir ? path.resolve(dir) : findRepoRoot(), profile);
      break;
    }
    case "push": {
      const opts = parseSyncFlags(args, true);
      await pushRepo(opts.dir ? path.resolve(opts.dir) : findRepoRoot(), opts, profile);
      break;
    }
    case "status": {
      const { dir } = parseSyncFlags(args, false);
      statusRepo(dir ? path.resolve(dir) : findRepoRoot());
      break;
    }
    default:
      console.log(usage());
      process.exit(1);
  }
}

main().catch((err) => {
  console.error(err && err.message ? err.message : String(err));
  process.exit(1);
});
