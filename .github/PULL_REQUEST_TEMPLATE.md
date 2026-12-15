## What changed

<!-- A short description, and the failure mode if this fixes a bug. -->

## Why

<!-- The user-visible reason, not just the implementation. -->

## Checks

- [ ] `go vet ./...`
- [ ] `go test ./...` (or `go test -race ./...`)
- [ ] `npm run build:ui` if UI/editor assets changed
- [ ] Docs, `/llms.txt`, and MCP tool descriptions updated if routes, config or permissions changed
- [ ] No credentials, account IDs, `.env`, or `.dev.vars` content

## Notes for review

<!-- Screenshots for UI changes, or a curl/WS transcript for API changes. -->
