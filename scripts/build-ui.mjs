import { build } from "esbuild";
import { mkdir, readFile, writeFile } from "node:fs/promises";
import { createHash } from "node:crypto";
import path from "node:path";
import { fileURLToPath } from "node:url";

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
const outDir = path.join(root, "internal/ui/dist");

await mkdir(outDir, { recursive: true });

await build({
  entryPoints: {
    app: path.join(root, "ui/main.ts"),
    editor: path.join(root, "editor/main.ts"),
  },
  bundle: true,
  format: "esm",
  platform: "browser",
  target: ["es2022"],
  minify: true,
  sourcemap: false,
  outdir: outDir,
  legalComments: "none",
  define: {
    "process.env.NODE_ENV": '"production"',
    global: "globalThis",
  },
});

const hashOf = async (name) =>
  createHash("sha256").update(await readFile(path.join(outDir, name))).digest("hex").slice(0, 10);
const cssHash = await hashOf("app.css");
const jsHash = await hashOf("app.js");
const edCssHash = await hashOf("editor.css");
const edJsHash = await hashOf("editor.js");

const indexHTML = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<meta name="robots" content="noindex,nofollow">
<meta name="description" content="Stache — self-hosted files, docs, and small apps.">
<title>stache</title>
<link rel="icon" type="image/svg+xml" href="/favicon.svg">
<link rel="alternate" type="text/plain" title="Stache agent guide" href="/llms.txt">
<link rel="stylesheet" href="/assets/app.css?v=${cssHash}">
<script>window.__STACHE_EDITOR__={js:"/assets/editor.js?v=${edJsHash}",css:"/assets/editor.css?v=${edCssHash}"};</script>
</head>
<body>
<div id="app"></div>
<noscript><p>Stache requires JavaScript for the app. Agents: read <a href="/llms.txt">/llms.txt</a>.</p></noscript>
<script type="module" src="/assets/app.js?v=${jsHash}"></script>
</body>
</html>
`;

await writeFile(path.join(outDir, "index.html"), indexHTML, "utf8");
console.log("build-ui: wrote internal/ui/dist/{app,editor}.{js,css} and index.html");
