# Contributing

Thanks for taking a look. stache is a small project with a strong preference for boring, reversible changes.

## Development

```bash
npm ci
npm run build:ui
go build -o stache ./cmd/stache

ADMIN_EMAILS=you@example.com DEV_MODE=1 PUBLIC_ORIGIN=http://127.0.0.1:8080 \
  ./stache serve -listen 127.0.0.1:8080 -data ./data
```

Then sign in at `http://127.0.0.1:8080/dev/login?email=you@example.com&next=/` and create a bucket:

```bash
./stache bucket create --data ./data --slug team --title Team --admins '*@example.com'
```

Useful checks before opening a pull request:

```bash
go vet ./...
go test ./...
go test -race ./...
npm run build:ui
```

CI runs the UI build, `go test -race ./...`, and a static Linux binary build. Match the style of the file you are editing.

## What to work on

- Bug reports and small fixes are always welcome.
- For a larger feature, open an issue first so we can agree on the shape. The project deliberately avoids a plugin system, a client framework, and an external database.
- Security reports go through [`SECURITY.md`](SECURITY.md), not a public issue.

## Ground rules

- **Plain files stay the source of truth.** Do not add a second index that has to be kept in sync with bucket files, `.stache/bucket.json`, or `.stache/share.json`.
- **Keep the binary boring.** No new always-on service or external database. Storage is the filesystem plus per-share/auth SQLite files; optional `git` and `rg` are external tools with graceful fallbacks.
- **Fail closed.** New permission checks should deny by default and be explicit about who is allowed. View grants must stay scoped to bucket + path and never expose `.stache`.
- **SQLite stays sandboxed.** Route all user SQL through `internal/sqlitefs`; do not open user databases directly.
- **Update the docs and tests** when behavior changes. `README.md`, `AGENTS.md`, `docs/api.md`, `docs/architecture.md`, `docs/filesystem.md`, `docs/buckets.md`, and `docs/self-hosting.md` are part of the product. Keep `/llms.txt` and MCP tool definitions in sync with new tools.
- **No secrets in the repo.** `.env`, `.dev.vars`, tokens, OAuth client secrets, and snapshot contents stay local. If you find one committed, report it privately.

## UI and editor changes

`ui/` (workspace app) and `editor/` (TipTap + Yjs client) are bundled by `scripts/build-ui.mjs` into `internal/ui/dist/{app,editor}.{js,css}` and `index.html`, which are embedded into the Go binary. Do not edit `internal/ui/dist/` by hand; run `npm run build:ui`.

Hero/guide copy for agents lives in `internal/guides/stache-apps.md` and is embedded at build time.

## Commit style

Short imperative subjects, lowercase, no prefix conventions. Examples from the history:

```text
security: sandbox SQLite, scope view grants, enforce CSRF/OAuth checks, and harden search/sessions
feat(apps): expose path-scoped FS and SQLite APIs on content origin
docs: rewrite README and add Instabox snapshot on every deploy
```

Explain the failure mode in the body when it is not obvious. A commit that fixes a bug should say what was broken and why the fix is safe.

## Pull request checklist

- [ ] `go vet ./...` passes
- [ ] `go test ./...` (and ideally `go test -race ./...`) passes
- [ ] `npm run build:ui` passes if UI/editor assets changed
- [ ] New behavior is covered by a test, or the reason it cannot be is in the PR
- [ ] User-facing copy says "stache"/"staches", not "stash"
- [ ] Docs, `/llms.txt`, and MCP tool descriptions updated if routes, config, or permissions changed
- [ ] No credentials, account IDs, `.env`, or `.dev.vars` content
