/**
 * Standalone, zero-dependency Node CLI served directly from the Worker at `/cli`.
 * Written with single/double quotes and string concatenation (no inner template
 * literals) so it sits cleanly inside `String.raw`.
 *
 * Install anywhere on Linux (Node 18+):
 *   mkdir -p ~/.local/bin && curl -fsSL https://stache.example.com/cli -o ~/.local/bin/stache && chmod +x ~/.local/bin/stache
 */
const CLI_TEMPLATE = String.raw`#!/usr/bin/env node
'use strict';
const { chmod, mkdir, readFile, readdir, rm, stat, writeFile } = require('node:fs/promises');
const { homedir } = require('node:os');
const path = require('node:path');

const DEFAULT_URL = '{{ORIGIN}}';
const DEFAULT_TTL = 30 * 24 * 60 * 60;
const MAX_UPLOAD_BYTES = 50 * 1024 * 1024;

const MIME = {
  '.html': 'text/html; charset=utf-8',
  '.htm': 'text/html; charset=utf-8',
  '.md': 'text/markdown; charset=utf-8',
  '.markdown': 'text/markdown; charset=utf-8',
  '.txt': 'text/plain; charset=utf-8',
  '.css': 'text/css; charset=utf-8',
  '.js': 'application/javascript; charset=utf-8',
  '.mjs': 'application/javascript; charset=utf-8',
  '.json': 'application/json; charset=utf-8',
  '.svg': 'image/svg+xml',
  '.png': 'image/png',
  '.jpg': 'image/jpeg',
  '.jpeg': 'image/jpeg',
  '.webp': 'image/webp',
  '.gif': 'image/gif',
  '.ico': 'image/x-icon',
  '.pdf': 'application/pdf',
  '.zip': 'application/zip',
  '.csv': 'text/csv; charset=utf-8',
  '.xml': 'application/xml; charset=utf-8',
  '.mp4': 'video/mp4',
  '.webm': 'video/webm',
  '.mp3': 'audio/mpeg',
  '.wav': 'audio/wav',
  '.woff2': 'font/woff2',
};

const USAGE = [
  'stache — read, publish and manage staches on ' + DEFAULT_URL,
  '',
  'Usage:',
  '  stache <command> [args...] [flags]',
  '',
  'Commands:',
  '  login                    Approve a 30-day token in the browser (~/.config/stache/token).',
  '  logout                   Remove the stored token.',
  '  whoami                   Show the signed-in account and admin status.',
  '  mcp                      Print the remote MCP endpoint and auth options.',
  '  ls [path]                List filesystem directories/files (default /); --json.',
  '  stat <path>              Show filesystem metadata/share status; --json.',
  '  mkdir <path>             Create a directory and parents.',
  '  cp <from> <to> [--recursive]',
  '                           Copy a file or directory subtree.',
  '  mv <from> <to>           Move/rename a file or directory subtree.',
  '  rm <path> [--recursive]  Delete a file or directory.',
  '  put <local> <path>       Upload a local file or folder into the filesystem.',
  '  cat <path>               Fetch a filesystem file to stdout.',
  '  share <dir> [flags]      Share a directory as a stache (entire subtree).',
  '  shares                   List shared directories/staches; --json.',
  '  unshare <dir|slug>       Remove a stache share (files remain).',
  '  search <query>           Admin-only AI Search across passages (--json).',
  '  spaces                   Legacy: list spaces you can see.',
  '  get <slug|url> [file]    Fetch a stache (or filesystem path starting /) to stdout.',
  '  push <path...>           Legacy: create a stache (or --to one) and upload.',
  '  files <slug>             List a stache\'s files, folder, space and landing page.',
  '  entry <slug> [flag]      Pin the landing page: --entry <path> | --files | --auto.',
  '  title <slug> <title...>  Rename a stache; the URL stays the same.',
  '  versions <slug>          List saved versions (newest first); --json for machines.',
  '  restore <slug> [version] Restore a version (default: the newest snapshot).',
  '  comments <slug>          List review notes; --all includes resolved ones.',
  '  comment <slug> <text...> Add a review note (--file <path> to scope it).',
  '  resolve <slug> <id>      Mark a review note resolved.',
  '  state <slug|dir> [op] [json] Read or update state: get | patch <json> | put <json> | reset.',
  '  token                    Print the stored bearer token.',
  '',
  'Flags:',
  '  --space <id>             Legacy space filter.',
  '  --json                   Machine-readable output.',
  '  --to <slug>              Legacy: push into an existing stache.',
  '  --name <seed>            Legacy slug seed; --slug for share.',
  '  --slug <slug>            URL slug for share.',
  '  --exact                  Keep --slug/--name verbatim when valid and free.',
  '  --title <text>           Title shown in the UI for a new stache/share.',
  '  --description <text>     Description for a share.',
  '  --public                 Make the stache/share public.',
  '  --entry <path>           Landing file for a share (or entry command).',
  '  --entry-mode <mode>      auto or pinned for a share.',
  '  --kind <kind>            auto | app | markdown | static | file | collection.',
  '  --access <json>          Share access rule JSON, e.g. \'{"emails":["*@example.com"]}\'.',
  '  --as <path>              Store a single upload under this relative path.',
  '  --files                  Pin the folder view as the landing page (entry command).',
  '  --auto                   Derive the landing page from the files (entry command).',
  '  --folder <path>          Legacy folder filter.',
  '  --folders                Legacy folder tree.',
  '  --recursive              Recursive copy/remove.',
  '  --if-match <buildId>     Only overwrite if the stache is still this build (push).',
  '  --file <path>            File a review note points at (comment).',
  '  --all                    Include resolved notes (comments).',
  '  --url <origin>           Server origin (default ' + DEFAULT_URL + ').',
  '  --ttl <duration>         Token lifetime for login: 24h, 7d, 30d (default 30d).',
  '  --label <name>           Token label for login (default "cli").',
  '',
  'Environment:',
  '  STACHE_URL               Override server origin.',
  '  STACHE_TOKEN             Use this bearer token instead of ~/.config/stache/token.',
  '  STACHE_TOKEN_FILE        Override token file path.',
].join('\n');

function baseUrl(flag) {
  return (flag || process.env.STACHE_URL || DEFAULT_URL).replace(/\/+$/, '');
}

function tokenFile() {
  const dir = process.env.STACHE_CONFIG_DIR || path.join(homedir(), '.config', 'stache');
  return process.env.STACHE_TOKEN_FILE || path.join(dir, 'token');
}

async function readToken() {
  if (process.env.STACHE_TOKEN) return process.env.STACHE_TOKEN.trim() || null;
  try {
    const value = (await readFile(tokenFile(), 'utf8')).trim();
    return value || null;
  } catch {
    return null;
  }
}

async function writeToken(token) {
  const file = tokenFile();
  await mkdir(path.dirname(file), { recursive: true });
  await writeFile(file, token + '\n', { mode: 0o600 });
  try { await chmod(file, 0o600); } catch {}
  return file;
}

function contentTypeFor(filePath) {
  const ext = path.extname(filePath).toLowerCase();
  return MIME[ext] || 'application/octet-stream';
}

const GENERIC_STEMS = new Set([
  'index', 'main', 'app', 'home', 'default', 'page', 'untitled',
  'stache', 'stash', 'readme', 'doc', 'docs',
]);

function titleFromFilename(filePath) {
  const base = path.basename(filePath).replace(/\.[^.]+$/, '');
  const words = base.replace(/[-_]+/g, ' ').trim();
  if (!words || GENERIC_STEMS.has(words.toLowerCase())) return '';
  return words;
}

function htmlTitle(source) {
  const match = /<title\b[^>]*>([\s\S]*?)<\/title>/i.exec(source);
  if (!match) return '';
  return match[1]
    .replace(/<[^>]*>/g, ' ')
    .replace(/&amp;/gi, '&')
    .replace(/&lt;/gi, '<')
    .replace(/&gt;/gi, '>')
    .replace(/&quot;/gi, '"')
    .replace(/&#39;|&apos;/gi, "'")
    .replace(/\s+/g, ' ')
    .trim()
    .slice(0, 300);
}

// "index.html" says nothing about the stache, so use the folder it lives in
// (for example "robot-sim-report/index.html") as the slug seed instead. The
// folder comes from the real file path, not the basename used in the URL.
function seedFromFile(filePath, uploadPath) {
  const fromFile = titleFromFilename(uploadPath || filePath);
  if (fromFile) return fromFile;
  const dir = path.basename(path.dirname(path.resolve(filePath)));
  if (dir && !GENERIC_STEMS.has(dir.toLowerCase())) return dir;
  return '';
}

function prettyName(value) {
  const words = String(value || '').replace(/[-_]+/g, ' ').trim();
  if (!words) return '';
  return words.charAt(0).toUpperCase() + words.slice(1);
}

// Depth-first, sorted and dotfile-free, so two pushes of the same folder send
// the same paths in the same order. Hidden files are refused by the API anyway.
async function collectUploads(input, base, out) {
  const info = await stat(input);
  if (info.isDirectory()) {
    const entries = await readdir(input, { withFileTypes: true });
    entries.sort((a, b) => a.name.localeCompare(b.name));
    for (const entry of entries) {
      if (entry.name.startsWith('.')) {
        console.error('skipped hidden ' + path.join(input, entry.name));
        continue;
      }
      await collectUploads(path.join(input, entry.name), base, out);
    }
    return;
  }
  if (!info.isFile()) {
    console.error('skipped ' + input);
    return;
  }
  const uploadPath = path.relative(base, input).split(path.sep).join('/');
  out.push({ file: input, uploadPath: uploadPath });
}

function formatBytes(n) {
  if (n < 1024) return n + ' B';
  if (n < 1024 * 1024) return (n / 1024).toFixed(1) + ' KiB';
  return (n / 1024 / 1024).toFixed(1) + ' MiB';
}

function parseTtl(value) {
  const m = String(value).trim().match(/^(\d+)\s*(s|m|h|d|w)?$/i);
  if (!m) throw new Error('--ttl must look like 24h, 7d or 30d');
  const mult = { s: 1, m: 60, h: 3600, d: 86400, w: 604800 }[(m[2] || 'd').toLowerCase()];
  return Math.min(Math.max(Number(m[1]) * mult, 3600), 90 * 86400);
}

function parseArgs(argv) {
  const flags = { public: false, exact: false, files: false, folders: false, auto: false, json: false, all: false, recursive: false, ttl: DEFAULT_TTL, label: 'cli' };
  const pos = [];
  for (let i = 0; i < argv.length; i += 1) {
    const a = argv[i];
    if (a === '--public') flags.public = true;
    else if (a === '--exact') flags.exact = true;
    else if (a === '--files') flags.files = true;
    else if (a === '--folders') flags.folders = true;
    else if (a === '--json') flags.json = true;
    else if (a === '--all') flags.all = true;
    else if (a === '--auto') flags.auto = true;
    else if (a === '--recursive' || a === '-r') flags.recursive = true;
    else if (a === '-h' || a === '--help') pos.unshift('help');
    else if (['--url', '--to', '--name', '--slug', '--title', '--description', '--as', '--label', '--entry', '--entry-mode', '--kind', '--access', '--folder', '--space', '--if-match', '--file'].includes(a)) {
      const v = argv[++i];
      if (!v) throw new Error(a + ' needs a value');
      flags[a.slice(2)] = v;
    } else if (a === '--ttl') {
      const v = argv[++i];
      if (!v) throw new Error('--ttl needs a duration');
      flags.ttl = parseTtl(v);
    } else if (a.startsWith('-')) {
      throw new Error('unknown flag ' + a);
    } else {
      pos.push(a);
    }
  }
  const command = pos.shift() || 'help';
  return { command, args: pos, flags };
}

async function apiJson(url, opts) {
  opts = opts || {};
  const headers = { accept: 'application/json' };
  if (opts.token) headers.authorization = 'Bearer ' + opts.token;
  let payload;
  if (opts.body !== undefined) {
    headers['content-type'] = 'application/json';
    payload = JSON.stringify(opts.body);
  }
  const res = await fetch(url, {
    method: opts.method || (opts.body !== undefined ? 'POST' : 'GET'),
    headers,
    body: payload,
  });
  const text = await res.text();
  let data = null;
  if (text) {
    try { data = JSON.parse(text); } catch { data = null; }
  }
  if (!res.ok) {
    const msg = (data && (data.message || data.error)) || text || ('HTTP ' + res.status);
    const err = new Error(msg);
    err.status = res.status;
    throw err;
  }
  return data;
}

async function requireToken() {
  const token = await readToken();
  if (!token) throw new Error('Not signed in. Run "stache login", or set STACHE_TOKEN.');
  return token;
}

async function cmdLogin(flags) {
  const base = baseUrl(flags.url);
  const started = await apiJson(base + '/api/auth/device', {
    body: { name: flags.label, ttl_seconds: flags.ttl },
  });
  console.error('Signing in to ' + base + '\n');
  console.error('  Open:  ' + started.verification_uri_complete);
  console.error('  Code:  ' + started.user_code + '\n');
  console.error('Waiting for approval (expires in ' + Math.round(started.expires_in / 60) + ' min)...');

  const intervalMs = Math.max(1000, (started.interval || 2) * 1000);
  const deadline = Date.now() + started.expires_in * 1000;
  while (Date.now() < deadline) {
    await new Promise((r) => setTimeout(r, intervalMs));
    const res = await fetch(base + '/api/auth/device/token', {
      method: 'POST',
      headers: { 'content-type': 'application/json', accept: 'application/json' },
      body: JSON.stringify({ device_code: started.device_code }),
    });
    const data = await res.json().catch(() => ({}));
    if (res.status === 202 || data.status === 'pending') continue;
    if (!res.ok) throw new Error(data.message || data.error || ('HTTP ' + res.status));
    const file = await writeToken(data.access_token);
    console.error('\nSigned in. Token "' + data.name + '" expires ' + String(data.expires_at).slice(0, 10) + '.');
    console.error('Saved to ' + file);
    return 0;
  }
  throw new Error('Timed out waiting for approval.');
}

async function cmdLogout() {
  try {
    await rm(tokenFile());
    console.log('Signed out.');
  } catch {
    console.log('No stored token.');
  }
  return 0;
}

async function cmdWhoami(flags) {
  const base = baseUrl(flags.url);
  const token = await readToken();
  let data;
  try {
    data = await apiJson(base + '/api/stashes', { token });
  } catch (err) {
    if (err && err.status === 401) {
      console.error('Not signed in. Run "stache login", or set STACHE_TOKEN.');
      return 1;
    }
    throw err;
  }
  if (!data.signedIn) {
    console.error('Not signed in. Run "stache login", or set STACHE_TOKEN.');
    return 1;
  }
  console.log('Signed in as ' + (data.viewer && data.viewer.email || 'unknown') + (data.admin ? ' (admin)' : ''));
  console.log(data.stashes.length + ' stache' + (data.stashes.length === 1 ? '' : 's') + ' visible in ' +
    ((data.spaces || []).length) + ' space' + ((data.spaces || []).length === 1 ? '' : 's'));
  return 0;
}

async function cmdSpaces(flags) {
  const base = baseUrl(flags.url);
  const token = await requireToken();
  const data = await apiJson(base + '/api/spaces', { token });
  const spaces = data.spaces || [];
  if (spaces.length === 0) {
    console.log('(no spaces yet)');
    return 0;
  }
  for (const space of spaces) {
    console.log(
      space.id.padEnd(28) + ' ' + space.kind.padEnd(9) + ' ' + String(space.count).padStart(4) + '  ' +
        space.name + (space.kind === 'personal' ? '  (personal)' : '  [' + space.accessSummary + ']') +
        '  search ' + (space.search && space.search.enabled ? space.search.status : 'off'),
    );
  }
  return 0;
}

async function cmdSearch(args, flags) {
  const query = args.join(' ').trim();
  if (!query) throw new Error('search needs a query');
  const base = baseUrl(flags.url);
  const token = await requireToken();
  const params = new URLSearchParams({ q: query });
  if (flags.space) params.set('space', flags.space);
  const data = await apiJson(base + '/api/search?' + params.toString(), { token });
  if (flags.json) {
    console.log(JSON.stringify(data, null, 2));
    return 0;
  }
  if (!data.hits || data.hits.length === 0) {
    console.log('(no matches)');
    return 0;
  }
  for (const hit of data.hits) {
    const where = [hit.spaceName, hit.folder ? hit.folder + '/' : '/', hit.path].join(' ');
    console.log((Math.round(hit.score * 100) + '%').padStart(4) + '  ' + hit.title + '  ' + base + hit.url);
    console.log('      ' + where);
    if (hit.snippet) console.log('      ' + hit.snippet);
  }
  if (data.errors && data.errors.length) {
    for (const error of data.errors) console.error('warning: ' + error.instanceId + ': ' + error.message);
  }
  return 0;
}

async function cmdMcp(flags) {
  const base = baseUrl(flags.url);
  const url = base + '/mcp';
  if (flags.json) {
    console.log(JSON.stringify({ url: url, transport: 'streamable-http', auth: ['oauth2.1', 'bearer'] }, null, 2));
    return 0;
  }
  console.log(url);
  console.log('Remote Streamable HTTP MCP server. Add it in Claude, Claude Code, OpenCode, Codex or Cursor; OAuth 2.1 starts automatically, or use a stache Bearer token.');
  console.log('See ' + base + '/llms.txt for tools and guides.');
  return 0;
}

async function fsPath(value) {
  if (!value) return '/';
  return String(value).startsWith('/') ? String(value) : '/' + String(value).replace(/^\/+/, '');
}

async function cmdFsLs(pathArg, flags) {
  const base = baseUrl(flags.url);
  const token = await readToken();
  const path = fsPath(pathArg || '/');
  const data = await apiJson(base + '/api/fs/list?path=' + encodeURIComponent(path), { token });
  if (flags.json) {
    console.log(JSON.stringify(data, null, 2));
    return 0;
  }
  if (!data.entries || data.entries.length === 0) {
    console.log('(empty)');
    return 0;
  }
  for (const entry of data.entries) {
    const marker = entry.type === 'dir' ? 'd' : '-';
    const share = entry.shared ? '  -> /s/' + (entry.slug || '') + '/' : '';
    const size = entry.type === 'file' ? String(entry.size || 0).padStart(10) : '          ';
    const name = entry.name + (entry.type === 'dir' ? '/' : '');
    console.log(marker + ' ' + size + ' ' + name + share);
  }
  return 0;
}

async function cmdLs(args, flags) {
  if (args.length > 0 || (!flags.space && flags.folder === undefined && !flags.folders)) {
    return cmdFsLs(args[0], flags);
  }
  const base = baseUrl(flags.url);
  const token = await readToken();
  const params = new URLSearchParams();
  if (flags.space) params.set('space', flags.space);
  if (flags.folder !== undefined) params.set('folder', flags.folder);
  const query = params.toString() ? '?' + params.toString() : '';
  const data = await apiJson(base + '/api/stashes' + query, { token });

  if (flags.folders) {
    const folders = data.folders || [];
    if (folders.length === 0) {
      console.log('(no folders yet)');
      return 0;
    }
    for (const folder of folders) {
      console.log(String(folder.count).padStart(4) + '  ' + folder.path + '/');
    }
    return 0;
  }

  for (const s of data.stashes) {
    const kind = s.kind === 'collection' ? 'files' : s.kind;
    const where = s.folder ? s.folder + '/' : '/';
    console.log(s.name.padEnd(28) + ' ' + kind.padEnd(9) + ' ' + s.visibility.padEnd(8) + ' ' +
      (s.space || '').padEnd(18) + ' ' + where.padEnd(22) + ' ' + base + s.url);
  }
  return 0;
}

async function cmdStat(args, flags) {
  const target = args[0];
  if (!target) throw new Error('stat needs a path');
  const base = baseUrl(flags.url);
  const token = await readToken();
  const data = await apiJson(base + '/api/fs/stat?path=' + encodeURIComponent(fsPath(target)), { token });
  if (flags.json) {
    console.log(JSON.stringify(data, null, 2));
    return 0;
  }
  console.log('path     ' + data.path);
  console.log('type     ' + data.type);
  if (data.type === 'file') {
    console.log('size     ' + data.size);
    console.log('type     ' + data.contentType);
    console.log('sha256   ' + data.sha256);
  } else if (data.share) {
    console.log('share    ' + data.share.slug + '  ' + base + '/s/' + data.share.slug + '/');
  } else {
    console.log('share    (not shared)');
  }
  return 0;
}

async function cmdMkdir(args, flags) {
  const target = args[0];
  if (!target) throw new Error('mkdir needs a path');
  const base = baseUrl(flags.url);
  const token = await requireToken();
  const data = await apiJson(base + '/api/fs/dir', { token, body: { path: fsPath(target) } });
  console.log('created  ' + data.path);
  return 0;
}

async function cmdCp(args, flags) {
  if (!args[0] || !args[1]) throw new Error('cp needs source and destination paths');
  const base = baseUrl(flags.url);
  const token = await requireToken();
  const data = await apiJson(base + '/api/fs/copy', {
    token,
    body: { from: fsPath(args[0]), to: fsPath(args[1]), recursive: flags.recursive === true },
  });
  console.log('copied   ' + data.from + ' -> ' + data.to + '  (' + data.copied + ' file' + (data.copied === 1 ? '' : 's') + ')');
  return 0;
}

async function cmdFsMove(args, flags) {
  if (!args[0] || !args[1]) throw new Error('mv needs source and destination paths');
  const base = baseUrl(flags.url);
  const token = await requireToken();
  const data = await apiJson(base + '/api/fs/move', {
    token,
    body: { from: fsPath(args[0]), to: fsPath(args[1]) },
  });
  console.log('moved    ' + data.from + ' -> ' + data.to);
  return 0;
}

async function cmdFsRm(args, flags) {
  const target = args[0];
  if (!target) throw new Error('rm needs a path');
  const base = baseUrl(flags.url);
  const token = await requireToken();
  const params = new URLSearchParams({ path: fsPath(target) });
  if (flags.recursive) params.set('recursive', '1');
  const data = await apiJson(base + '/api/fs?' + params.toString(), { method: 'DELETE', token });
  console.log('deleted  ' + data.path + '  (' + data.files + ' files, ' + data.dirs + ' dirs)');
  return 0;
}

async function cmdPut(args, flags) {
  if (!args[0] || !args[1]) throw new Error('put needs a local file/folder and a remote path');
  const base = baseUrl(flags.url);
  const token = await requireToken();
  const local = args[0];
  const remote = fsPath(args[1]);
  const info = await stat(local);
  const uploads = [];
  let baseRemote;
  if (info.isDirectory()) {
    await collectUploads(local, local, uploads);
    baseRemote = remote.replace(/\/+$/, '');
  } else if (info.isFile()) {
    uploads.push({ file: local, uploadPath: path.basename(local) });
    baseRemote = remote.endsWith('/') ? remote.replace(/\/+$/, '') : null;
  } else {
    throw new Error('put needs a regular file or folder');
  }
  for (const upload of uploads) {
    const bytes = new Uint8Array(await readFile(upload.file));
    if (bytes.byteLength > MAX_UPLOAD_BYTES) {
      throw new Error(upload.file + ' is ' + formatBytes(bytes.byteLength) + '; limit is ' + formatBytes(MAX_UPLOAD_BYTES));
    }
    const target = baseRemote !== null
      ? (baseRemote === '' ? '/' : baseRemote + '/') + upload.uploadPath
      : remote;
    const res = await fetch(base + '/api/fs/file?path=' + encodeURIComponent(target), {
      method: 'PUT',
      headers: {
        authorization: 'Bearer ' + token,
        'content-type': contentTypeFor(upload.uploadPath),
      },
      body: bytes,
    });
    const data = await res.json().catch(() => ({}));
    if (!res.ok) throw new Error(data.message || data.error || ('HTTP ' + res.status));
    console.log('uploaded ' + target + '  ' + formatBytes(bytes.byteLength));
  }
  return 0;
}

async function cmdShare(args, flags) {
  const target = args[0];
  if (!target) throw new Error('share needs a directory path');
  const base = baseUrl(flags.url);
  const token = await requireToken();
  const body = { path: fsPath(target) };
  const slug = flags.slug || flags.name;
  if (slug) body.slug = slug;
  if (flags.exact) body.exact = true;
  if (flags.title !== undefined) body.title = flags.title;
  if (flags.description !== undefined) body.description = flags.description;
  if (flags.public) body.public = true;
  if (flags.entry !== undefined) body.entry = flags.entry;
  if (flags['entry-mode'] !== undefined) body.entryMode = flags['entry-mode'];
  if (flags.kind !== undefined) body.kind = flags.kind;
  if (flags.access !== undefined) {
    try { body.access = JSON.parse(flags.access); } catch { throw new Error('--access must be valid JSON'); }
  }
  const data = await apiJson(base + '/api/shares', { token, body });
  if (flags.json) {
    console.log(JSON.stringify(data, null, 2));
    return 0;
  }
  console.log((data.created ? 'shared   ' : 'updated  ') + data.share.slug + '  ' + base + '/s/' + data.share.slug + '/');
  console.log('path     ' + data.share.path);
  return 0;
}

async function cmdShares(flags) {
  const base = baseUrl(flags.url);
  const token = await readToken();
  const data = await apiJson(base + '/api/shares', { token });
  if (flags.json) {
    console.log(JSON.stringify(data, null, 2));
    return 0;
  }
  const shares = data.shares || [];
  if (shares.length === 0) {
    console.log('(no shared directories)');
    return 0;
  }
  for (const share of shares) {
    console.log(share.slug.padEnd(28) + ' ' + share.path.padEnd(28) + ' ' +
      (share.kind || '').padEnd(10) + ' ' + (share.accessSummary || '') + '  ' + base + share.url);
  }
  return 0;
}

async function cmdUnshare(args, flags) {
  const target = args[0];
  if (!target) throw new Error('unshare needs a directory path or slug');
  const base = baseUrl(flags.url);
  const token = await requireToken();
  let slug = target;
  if (target.startsWith('/')) {
    const listed = await apiJson(base + '/api/shares', { token });
    const found = (listed.shares || []).find((share) => share.path === fsPath(target));
    if (!found) throw new Error('no shared stache at ' + target);
    slug = found.slug;
  }
  const data = await apiJson(base + '/api/shares/' + encodeURIComponent(slug), { method: 'DELETE', token });
  console.log('unshared ' + data.slug + '  (' + data.path + ' remains in the filesystem)');
  return 0;
}

async function cmdGet(args, flags) {
  const target = args[0];
  if (!target) throw new Error('get needs a stache slug or URL');
  const extraFile = args[1];
  const token = await readToken();

  let url;
  if (target.startsWith('/')) {
    url = baseUrl(flags.url) + '/api/fs/file?path=' + encodeURIComponent(target);
  } else if (/^https?:\/\//i.test(target)) {
    const parsed = new URL(target);
    if (extraFile) {
      parsed.pathname = parsed.pathname.replace(/\/+$/, '') + '/' + extraFile.replace(/^\/+/, '');
    }
    url = parsed.toString();
  } else {
    const base = baseUrl(flags.url);
    const clean = target.replace(/^\/+|\/+$/g, '');
    const suffix = extraFile ? extraFile.replace(/^\/+/, '') : '';
    url = base + '/s/' + clean + '/' + suffix;
  }

  const headers = {};
  if (token) headers.authorization = 'Bearer ' + token;
  const res = await fetch(url, { headers });
  if (!res.ok) {
    const text = await res.text();
    process.stderr.write(text + (text.endsWith('\n') ? '' : '\n'));
    return 1;
  }
  const bytes = new Uint8Array(await res.arrayBuffer());
  process.stdout.write(bytes);
  return 0;
}

async function cmdPush(inputs, flags) {
  if (inputs.length === 0) throw new Error('push needs at least one file or folder');
  if (flags.as && inputs.length > 1) throw new Error('--as only works with a single file');
  if (flags.to && flags.folder !== undefined) {
    throw new Error('--folder only applies to a new stache; use "stache mv ' + flags.to + ' <folder>" instead');
  }
  if (flags.to && flags.space) {
    throw new Error('--space only applies to a new stache; an existing stache keeps its space');
  }
  const base = baseUrl(flags.url);
  const token = await requireToken();

  const uploads = [];
  let folderSeed = '';
  for (const input of inputs) {
    const info = await stat(input);
    if (info.isDirectory()) {
      if (flags.as) throw new Error('--as only works with a single file');
      if (!folderSeed) folderSeed = path.basename(path.resolve(input));
      await collectUploads(input, input, uploads);
    } else if (info.isFile()) {
      uploads.push({ file: input, uploadPath: flags.as || path.basename(input) });
    } else {
      console.error('skipped ' + input);
    }
  }
  if (uploads.length === 0) throw new Error('nothing to upload');
  uploads.sort((a, b) => a.uploadPath.localeCompare(b.uploadPath));

  let slug = flags.to || null;
  for (const upload of uploads) {
    const bytes = new Uint8Array(await readFile(upload.file));
    if (bytes.byteLength === 0) throw new Error(upload.file + ' is empty');
    if (bytes.byteLength > MAX_UPLOAD_BYTES) {
      throw new Error(upload.file + ' is ' + formatBytes(bytes.byteLength) + '; limit is ' + formatBytes(MAX_UPLOAD_BYTES));
    }
    upload.bytes = bytes;
  }

  if (!slug) {
    let nextTitle = flags.title;
    if (!nextTitle) {
      for (const upload of uploads) {
        if (!/\.html?$/i.test(upload.uploadPath)) continue;
        nextTitle = htmlTitle(new TextDecoder().decode(upload.bytes.subarray(0, 262144)));
        if (nextTitle) break;
      }
    }
    // A folder is more than the sum of its first file; title it after the
    // folder unless an HTML page already carries a better name.
    if (!nextTitle && folderSeed) nextTitle = prettyName(folderSeed);
    const first = uploads[0];
    const seed = flags.name
      ? undefined
      : (folderSeed || seedFromFile(first.file, first.uploadPath) || undefined);
    const created = await apiJson(base + '/api/stashes', {
      token,
      body: {
        name: flags.name,
        seed: seed,
        exact: flags.exact,
        title: nextTitle || undefined,
        public: flags.public,
        folder: flags.folder,
        space: flags.space || 'me',
      },
    });
    slug = created.name;
    console.log(
      'created  ' + slug + '  ' + base + created.url +
        (created.space ? '  space ' + created.space : '') +
        (created.folder ? '  folder ' + created.folder : ''),
    );
    if (!nextTitle && !flags.name && !seed) {
      console.error('tip: pass --title "Robot sim report" (or --name robot-sim) so the stache is not named after the file.');
    }
  }

  let landing = '';
  for (const upload of uploads) {
    const encoded = upload.uploadPath.split('/').map(encodeURIComponent).join('/');
    const res = await fetch(base + '/api/stashes/' + encodeURIComponent(slug) + '/files/' + encoded, {
      method: 'PUT',
      headers: {
        authorization: 'Bearer ' + token,
        'content-type': contentTypeFor(upload.uploadPath),
        ...(flags['if-match'] ? { 'if-match': '"' + flags['if-match'] + '"' } : {}),
      },
      body: upload.bytes,
    });
    const data = await res.json().catch(() => ({}));
    if (!res.ok) {
      if (res.status === 409 && data.buildId) {
        throw new Error(
          (data.message || 'conflict') +
            ' (current build ' + data.buildId + '); re-read, then push with --if-match ' + data.buildId,
        );
      }
      throw new Error(data.message || data.error || ('HTTP ' + res.status));
    }
    if (data.entry !== undefined) landing = data.entry;
    console.log('uploaded ' + upload.uploadPath + '  ' + formatBytes(upload.bytes.byteLength));
  }
  console.log('');
  if (landing) console.log('landing  ' + base + '/s/' + slug + '/' + landing);
  else console.log('landing  ' + base + '/s/' + slug + '/?view=files');
  if (flags.space) console.log('space    ' + flags.space);
  if (flags.folder) console.log('folder   ' + flags.folder);
  console.log('live at ' + base + '/s/' + slug + '/');
  return 0;
}

async function cmdRm(args, flags) {
  const slug = args[0];
  if (!slug) throw new Error('rm needs a path or stache slug');
  if (slug.startsWith('/')) return cmdFsRm(args, flags);
  const base = baseUrl(flags.url);
  const token = await requireToken();
  await apiJson(base + '/api/stashes/' + encodeURIComponent(slug), { method: 'DELETE', token });
  console.log('deleted ' + slug);
  return 0;
}

async function cmdTitle(args, flags) {
  const slug = args[0];
  const title = args.slice(1).join(' ').trim();
  if (!slug || !title) throw new Error('title needs a slug and a title');
  const base = baseUrl(flags.url);
  const token = await requireToken();
  const data = await apiJson(base + '/api/stashes/' + encodeURIComponent(slug), {
    method: 'PATCH',
    token,
    body: { title },
  });
  console.log('renamed ' + data.name + ' -> ' + data.title);
  return 0;
}

async function cmdFiles(args, flags) {
  const slug = args[0];
  if (!slug) throw new Error('files needs a stache slug');
  const base = baseUrl(flags.url);
  const token = await readToken();
  const data = await apiJson(base + '/api/stashes/' + encodeURIComponent(slug), { token });
  const entry = data.entry || '';
  const mode = data.entryMode || 'auto';
  console.log('kind     ' + (data.kind === 'collection' ? 'files' : data.kind));
  console.log('space    ' + (data.space || '/'));
  console.log('folder   ' + (data.folder || '/'));
  console.log('landing  ' + (entry ? base + '/s/' + slug + '/' + entry : base + '/s/' + slug + '/?view=files'));
  console.log('mode     ' + mode);
  console.log('');
  for (const file of data.files || []) {
    const marker = file.path === entry ? '*' : ' ';
    console.log(marker + ' ' + file.path.padEnd(46) + ' ' + formatBytes(file.size).padStart(9) + '  ' + file.contentType);
  }
  return 0;
}

async function cmdEntry(args, flags) {
  const slug = args[0];
  if (!slug) throw new Error('entry needs a stache slug');
  const chosen = [flags.entry !== undefined, flags.files, flags.auto].filter(Boolean).length;
  if (chosen === 0) throw new Error('entry needs --entry <path>, --files or --auto');
  if (chosen > 1) throw new Error('use only one of --entry, --files or --auto');
  const body = flags.entry !== undefined
    ? { entryMode: 'pinned', entry: flags.entry }
    : flags.files
      ? { entryMode: 'pinned', entry: '' }
      : { entryMode: 'auto' };
  const base = baseUrl(flags.url);
  const token = await requireToken();
  const data = await apiJson(base + '/api/stashes/' + encodeURIComponent(slug), {
    method: 'PATCH',
    token,
    body: body,
  });
  if (data.entry) console.log('landing  ' + base + '/s/' + slug + '/' + data.entry);
  else console.log('landing  ' + base + '/s/' + slug + '/?view=files');
  return 0;
}

async function cmdMv(args, flags) {
  const slug = args[0];
  const target = args[1];
  if (!slug || target === undefined) {
    throw new Error('mv needs a source and destination path');
  }
  if (slug.startsWith('/')) return cmdFsMove(args, flags);
  const folder = target === '/' ? '' : target;
  const base = baseUrl(flags.url);
  const token = await requireToken();
  const data = await apiJson(base + '/api/stashes/' + encodeURIComponent(slug), {
    method: 'PATCH',
    token,
    body: { folder: folder },
  });
  console.log('moved    ' + data.name + ' -> ' + (data.folder || '/'));
  console.log('url      ' + base + '/s/' + encodeURIComponent(data.name) + '/');
  return 0;
}

async function cmdMvFolder(args, flags) {
  const from = args[0];
  const target = args[1];
  if (!from || target === undefined) {
    throw new Error('mv-folder needs a source folder and a destination (use / to move it to the root)');
  }
  if (!flags.space) throw new Error('mv-folder needs --space <id>; folders never cross spaces');
  const base = baseUrl(flags.url);
  const token = await requireToken();
  const data = await apiJson(base + '/api/folders/move', {
    method: 'POST',
    token,
    body: { space: flags.space, from: from, to: target === '/' ? '' : target },
  });
  console.log(
    'moved    ' + data.moved + ' stache' + (data.moved === 1 ? '' : 's') +
      ' ' + from + '/ -> ' + (data.to ? data.to + '/' : '/') + '  in ' + data.space,
  );
  return 0;
}

async function cmdState(args, flags) {
  let slug = args[0];
  if (!slug) throw new Error('state needs a stache slug or shared directory path');
  const op = (args[1] || 'get').toLowerCase();
  const base = baseUrl(flags.url);
  const token = await readToken();
  if (slug.startsWith('/')) {
    const listed = await apiJson(base + '/api/shares', { token });
    const found = (listed.shares || []).find((share) => share.path === fsPath(slug));
    if (!found) throw new Error('no shared stache at ' + slug);
    slug = found.slug;
  }
  const endpoint = base + '/api/stashes/' + encodeURIComponent(slug) + '/state';

  if (op === 'get') {
    const doc = await apiJson(endpoint, { token });
    console.log(JSON.stringify(doc, null, 2));
    return 0;
  }
  const required = await requireToken();
  if (op === 'reset') {
    const doc = await apiJson(endpoint, { method: 'DELETE', token: required });
    console.log(JSON.stringify(doc, null, 2));
    return 0;
  }
  if (op === 'patch' || op === 'put') {
    if (!args[2]) throw new Error('state ' + op + ' needs a JSON argument');
    const body = JSON.parse(args[2]);
    const doc = await apiJson(endpoint, { method: op.toUpperCase(), token: required, body });
    console.log(JSON.stringify(doc, null, 2));
    return 0;
  }
  throw new Error('unknown state op "' + op + '" (expected get, patch, put, reset)');
}

async function cmdVersions(args, flags) {
  const slug = args[0];
  if (!slug) throw new Error('versions needs a stache slug');
  const base = baseUrl(flags.url);
  const token = await readToken();
  const data = await apiJson(base + '/api/stashes/' + encodeURIComponent(slug) + '/versions', { token });
  const versions = data.versions || [];
  if (flags.json) {
    console.log(JSON.stringify(data, null, 2));
    return 0;
  }
  if (versions.length === 0) {
    console.log('no saved versions');
    return 0;
  }
  for (const version of versions) {
    const when = String(version.createdAt || '').replace('T', ' ').slice(0, 19);
    const files = (version.files || []).map((file) => file.path).join(', ');
    console.log(
      version.id + '  ' + when + '  ' + version.reason.padEnd(9) + '  ' +
        (version.label ? version.label + '  ' : '') + files,
    );
  }
  console.log('\nrestore with: stache restore ' + slug + ' <version>');
  return 0;
}

async function cmdRestore(args, flags) {
  const slug = args[0];
  if (!slug) throw new Error('restore needs a stache slug');
  const base = baseUrl(flags.url);
  const token = await requireToken();
  let id = args[1];
  if (!id) {
    const listed = await apiJson(base + '/api/stashes/' + encodeURIComponent(slug) + '/versions', { token });
    id = listed.versions && listed.versions[0] && listed.versions[0].id;
    if (!id) throw new Error('no saved versions to restore');
  }
  const data = await apiJson(
    base + '/api/stashes/' + encodeURIComponent(slug) + '/versions/' + encodeURIComponent(id) + '/restore',
    { method: 'POST', token, body: {} },
  );
  console.log('restored ' + id + '  build ' + data.buildId);
  for (const file of data.files || []) console.log('  ' + file);
  return 0;
}

async function cmdComments(args, flags) {
  const slug = args[0];
  if (!slug) throw new Error('comments needs a stache slug');
  const base = baseUrl(flags.url);
  const token = await readToken();
  const data = await apiJson(base + '/api/stashes/' + encodeURIComponent(slug) + '/comments', { token });
  const all = data.comments || [];
  const shown = flags.all ? all : all.filter((comment) => !comment.resolvedAt);
  if (flags.json) {
    console.log(JSON.stringify({ ...data, comments: shown }, null, 2));
    return 0;
  }
  if (shown.length === 0) {
    console.log(flags.all ? 'no review notes' : 'no open review notes');
    return 0;
  }
  for (const comment of shown) {
    const status = comment.resolvedAt ? 'resolved' : 'open';
    console.log(
      comment.id.slice(0, 8) + '  ' + status.padEnd(8) + '  ' +
        (comment.file || '(stache)') + '  ' + comment.authorName + '  ' +
        String(comment.createdAt || '').slice(0, 10),
    );
    for (const line of String(comment.body || '').split('\n')) console.log('    ' + line);
  }
  if (data.open > shown.length) {
    console.log('\n' + data.open + ' open; run with --all to include resolved notes');
  }
  return 0;
}

async function cmdComment(args, flags) {
  const slug = args[0];
  const body = args.slice(1).join(' ').trim();
  if (!slug || !body) throw new Error('comment needs a slug and some text');
  const base = baseUrl(flags.url);
  const token = await requireToken();
  const data = await apiJson(base + '/api/stashes/' + encodeURIComponent(slug) + '/comments', {
    method: 'POST',
    token,
    body: { body: body, file: flags.file || '' },
  });
  console.log('added ' + String(data.comment.id).slice(0, 8) + '  (' + data.open + ' open)');
  return 0;
}

async function cmdResolve(args, flags) {
  const slug = args[0];
  const id = args[1];
  if (!slug || !id) throw new Error('resolve needs a slug and a comment id');
  const base = baseUrl(flags.url);
  const token = await requireToken();
  const data = await apiJson(
    base + '/api/stashes/' + encodeURIComponent(slug) + '/comments/' + encodeURIComponent(id),
    { method: 'PATCH', token, body: { resolved: true } },
  );
  console.log('resolved ' + String(data.comment.id).slice(0, 8) + '  (' + data.open + ' open)');
  return 0;
}

async function cmdToken() {
  const token = await requireToken();
  process.stdout.write(token + '\n');
  return 0;
}

async function main() {
  const { command, args, flags } = parseArgs(process.argv.slice(2));
  let code = 0;
  if (command === 'help') console.log(USAGE);
  else if (command === 'login') code = await cmdLogin(flags);
  else if (command === 'logout') code = await cmdLogout();
  else if (command === 'whoami') code = await cmdWhoami(flags);
  else if (command === 'spaces') code = await cmdSpaces(flags);
  else if (command === 'search') code = await cmdSearch(args, flags);
  else if (command === 'mcp') code = await cmdMcp(flags);
  else if (command === 'ls') code = await cmdLs(args, flags);
  else if (command === 'stat') code = await cmdStat(args, flags);
  else if (command === 'mkdir') code = await cmdMkdir(args, flags);
  else if (command === 'cp') code = await cmdCp(args, flags);
  else if (command === 'put') code = await cmdPut(args, flags);
  else if (command === 'cat') code = await cmdGet(args, flags);
  else if (command === 'share') code = await cmdShare(args, flags);
  else if (command === 'shares') code = await cmdShares(flags);
  else if (command === 'unshare') code = await cmdUnshare(args, flags);
  else if (command === 'get') code = await cmdGet(args, flags);
  else if (command === 'push') code = await cmdPush(args, flags);
  else if (command === 'files') code = await cmdFiles(args, flags);
  else if (command === 'entry') code = await cmdEntry(args, flags);
  else if (command === 'title') code = await cmdTitle(args, flags);
  else if (command === 'mv') code = await cmdMv(args, flags);
  else if (command === 'mv-folder') code = await cmdMvFolder(args, flags);
  else if (command === 'rm') code = await cmdRm(args, flags);
  else if (command === 'versions') code = await cmdVersions(args, flags);
  else if (command === 'restore') code = await cmdRestore(args, flags);
  else if (command === 'comments') code = await cmdComments(args, flags);
  else if (command === 'comment') code = await cmdComment(args, flags);
  else if (command === 'resolve') code = await cmdResolve(args, flags);
  else if (command === 'state') code = await cmdState(args, flags);
  else if (command === 'token') code = await cmdToken();
  else {
    console.error('unknown command "' + command + '"\n');
    console.error(USAGE);
    code = 2;
  }
  process.exitCode = code;
}

main().catch((err) => {
  console.error('stache: ' + (err instanceof Error ? err.message : String(err)));
  process.exitCode = 1;
});
`;

export function renderCliScript(origin: string): string {
  return CLI_TEMPLATE.replaceAll("{{ORIGIN}}", origin.replace(/\/+$/, ""));
}
