# stache benchmark suite

Black-box load, stress, and failure-mode suite for the Go `stache` binary. It
launches an isolated server with a throwaway data directory (unless `-data` is
given), seeds two buckets, tokens, public shares, 7k+ regular files, and five
SQLite CRM databases, then runs correctness probes and benchmark scenarios
against the real HTTP/content origins and `/mcp`.

## Run

```bash
# Full profile (about one minute on a 4-vCPU box):
./bench/run.sh

# Faster pass, fewer iterations and no slow timeout/lock probes:
./bench/run.sh -quick

# Keep the generated data directory and server logs for inspection:
./bench/run.sh -keep -run-id my-run -out bench/results
```

`bench/run.sh` builds `cmd/stache` as a static binary into
`/tmp/opencode/stache` (override with `STACHE_BENCH_BIN=...`) and then runs
`go run ./bench/stachebench`. Reports are written as Markdown and JSON to
`bench/results/bench-<run-id>.{md,json}` along with the server logs.

Direct invocation:

```bash
CGO_ENABLED=0 go build -o /tmp/opencode/stache ./cmd/stache
go run ./bench/stachebench -bin /tmp/opencode/stache -out bench/results
```

Flags:

| Flag | Meaning |
| --- | --- |
| `-bin` | Path to a built `stache` binary (default `./stache` or `STACHE_BENCH_BIN`) |
| `-out` | Report and server-log directory (default `bench/results`) |
| `-run-id` | Suffix for generated report files |
| `-quick` | Reduced iterations, shorter mixed-load window, skip slow probes |
| `-data` | Use a specific empty data directory instead of a temp dir |
| `-keep` | Keep the temp data directory after the run |

## What it covers

Seeded datasets:

- `/crm/small.sqlite`: 1,000 contacts (~0.33 MiB)
- `/crm/medium.sqlite` and `/crm/medium2.sqlite`: 20,000 contacts (~6.1 MiB)
- `/crm/large.sqlite`: 100,000 contacts (~30.7 MiB)
- `bench2/crm/other.sqlite`: 20,000 contacts (~6.1 MiB)
- 4 KiB / 1 MiB / 16 MiB files, 1k and 5k entry directories, and a 1,000-file
  markdown search corpus

Probes (all fail-closed / semantics checks):

- File CRUD, CAS (`If-Match`, `If-None-Match`), path traversal, `.env` block
- Read-only and bucket/path-scoped tokens (HTTP + MCP), two-origin route separation
- 50 MiB upload boundary and 413 rejection
- SQLite FK enforcement/rollback, `RETURNING`, authorizer restrictions,
  `stache_actor()` trigger attribution, semantic diff, historical queries/schema
- JS sandbox globals, rollback on error, infinite-loop timeout
- Search, SSE event delivery/path filtering/anonymous actor stripping
- MCP initialize, tool discovery, `AGENTS.md` context discovery, read-only scope
- Slow probes: a concurrent long read vs. writer on one SQLite DB, and the 10s
  SQLite query timeout

Benchmark scenarios:

- HTTP: static/large-file reads, stat (whole-file hashing), directory listings,
  writes (single/multi-worker, one/two buckets), move/delete in a 7k-file bucket,
  personal vs static-admin token auth scaling
- JavaScript: script overhead, multi-file commits, CPU loop, SQLite query
- Search: ripgrep grep over 1k files, glob
- MCP: initialize, tools/list, stat/read_file, sqlite_query, write_file
- SQLite: point/range/aggregate/500-row queries, schema, exec/batch scaling with
  DB size, same-DB/2-DB writers, concurrent readers+writers
- SSE: fanout to 1/10/50 subscribers with end-to-end delivery latency and loss
- Mixed timed workload at 1/8/32 workers
- History: initial/incremental commits, semantic diff, historical queries/schema,
  log/show, restore
- Every scenario records client latency (p50/p95/p99/max), throughput, payload
  throughput, server CPU cores used, and server peak RSS for the scenario.

## Reading results

- `MB/s` is payload bytes moved per second (response bytes for reads/MCP, sent
  bytes for writes).
- `CPU cores` is server process CPU seconds divided by wall seconds.
- `Peak RSS MiB` is the server's absolute peak RSS during that scenario.
- Probe failures are real findings, not test failures: the suite continues and
  records them in the report and JSON.

Expect numbers to vary with disk, CPU count, and whether the OS filesystem cache
is warm. Run with the same `-bin`, profile, and host for comparisons.
