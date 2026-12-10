# Contributing

Thanks for taking a look. stache is a small project with a strong preference for
boring, reversible changes.

## Development

```bash
npm install
cp .dev.vars.example .dev.vars
npm run dev
```

Then sign in at `http://localhost:8787/dev/login?email=you@example.com&next=/`.

Useful checks before opening a pull request:

```bash
npm run typecheck
npm test
```

Both are also run by CI. There is no linter or formatter step; match the style of
the file you are editing.

## What to work on

- Bug reports and small fixes are always welcome.
- For a larger feature, open an issue first so we can agree on the shape. The
  project deliberately avoids a plugin system, a client framework and a database.
- Security reports go through [`SECURITY.md`](SECURITY.md), not a public issue.

## Ground rules

- **R2 stays the source of truth.** Do not add a second index that has to be
  kept in sync.
- **Keep the Worker dependency-free** beyond the current tree. The editor is the
  one place where a client bundle is allowed.
- **Fail closed.** New permission checks should deny by default and be explicit
  about who is allowed.
- **Update the docs and tests** when behavior changes. `README.md`, `docs/api.md`
  and `docs/architecture.md` are part of the product.
- **No secrets in the repo.** `.dev.vars`, `.env`, account IDs and tokens stay
  local. If you find one committed, report it privately.

## Editor changes

`editor/` is bundled into `src/generated/editor-assets.ts` by
`scripts/build-editor.mjs`. Do not edit `src/generated/` by hand. The
`predev`, `pretest`, `pretypecheck` and `predeploy` hooks rebuild it, so
`npm test` and `npm run deploy` are enough.

## Commit style

Short imperative subjects, lowercase, no prefix conventions. Examples from the
history:

```text
editor: open the collab socket with the page's own scheme
auth: default login and personal access tokens to 30 days
serve: open external links in new tab across all HTML stashes
```

Explain the failure mode in the body when it is not obvious. A commit that fixes
a bug should say what was broken and why the fix is safe.

## Pull request checklist

- [ ] `npm run typecheck` passes
- [ ] `npm test` passes
- [ ] New behavior is covered by a test, or the reason it cannot be is in the PR
- [ ] User-facing copy says "stache"/"staches", not "stash"
- [ ] Docs updated if routes, config or permissions changed
- [ ] No credentials, account IDs or `.dev.vars` content
