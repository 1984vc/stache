---
title: Hello, stache
description: What this project is, how a stash ships, and how state works.
---

# Hello, stache

A **stash** is a small artifact that lives in git and is served from Cloudflare:
a markdown doc, a single HTML file, a built app, or just a PDF. The Worker never
holds the content — builds land in R2 and the Worker serves them from there.

## How a build happens

```bash
npm run stache -- publish
```

For every directory under `stashes/`, the CLI hashes the source (ignoring
`dist/` and `node_modules/`), compares it with the `sourceHash` in
`stashes/<name>/latest.json` in R2, and skips anything unchanged. A changed stash
is built, uploaded under `stashes/<name>/<buildId>/`, and only then does
`latest.json` point at it.

| Kind | You add | The build does |
| --- | --- | --- |
| `markdown` | `index.md` | Renders every `.md` file with the shared template |
| `static` | `index.html` | Copies the directory, CSP hashes the inline scripts |
| `app` | `package.json` + `build` | Installs, builds, copies `dist/` |
| `file` | A single `.pdf` or image | Copies it and serves it inline |

## State in five lines

Every stash can keep a small JSON document in a Durable Object. Viewers read it;
writes are an explicit grant in `stash.yaml`.

```html
<script src="/sdk/v1.js"></script>
<script>
  const doc = await Stache.get();
  await Stache.update((value) => ({ ...value, votes: (value?.votes ?? 0) + 1 }));
</script>
```

The same document is available to a bot:

```bash
curl -H "Authorization: Bearer $STACHE_TOKEN" \
  https://stache.1984.vc/api/stashes/hello/state
```

## Things worth knowing

- [x] Every stash is permissioned, and `*@1984.vc` is a valid wildcard
- [x] `public: true` skips the login requirement entirely
- [x] Writes always need an identity, even on a public stash
- [ ] Add your own stash under `stashes/<name>/`

> Content is served with a strict CSP: no external scripts, fonts or fetch
> targets unless the stash asks for them in `security.connect`.

---

Built from the same repo it documents. See `README.md` for the full reference.
