# Baseline findings — 2026-12-16

Full report: [`results/bench-baseline-20261216.md`](results/bench-baseline-20261216.md)
(raw JSON: [`results/bench-baseline-20261216.json`](results/bench-baseline-20261216.json))

Environment: 4 vCPU, 7.8 GiB RAM, Linux amd64, loopback client+server on the
same sandbox. 66 probes (65 passed, 1 failed); 70 benchmark scenarios, 49,884
requests, 0 request errors. If history is enabled the 60s auto-commit loop can
add background git work in production; benchmark load phases ran with history
off and a dedicated history phase ran with history on.

## After fixes — 2026-12-16

Report: [`results/bench-after-fixes-20261216.md`](results/bench-after-fixes-20261216.md)
(raw JSON: [`results/bench-after-fixes-20261216.json`](results/bench-after-fixes-20261216.json))

After implementing items 1-5: 66/66 probes pass (including writer during a
6.5s read on the same DB, which now succeeds after waiting), 70 scenarios,
94,013 requests, 0 request errors. Key before → after p50 / throughput / peak
RSS changes on the same 4-vCPU sandbox:

| Scenario | Before | After |
| --- | --- | --- |
| `sqlite/query point large` (30.7 MiB DB) | 36.8ms, 188 req/s | 0.73ms, 6.9k req/s |
| `sqlite/query index range large` | 33.6ms, 197 req/s | 1.19ms, 5.8k req/s |
| `sqlite/schema large` | 67.2ms, 51 req/s, 342 MiB RSS | 1.78ms, 2.2k req/s, 55 MiB RSS |
| `sqlite/exec update large` 1w | 45.9ms, 20 req/s | 18.8ms, 53 req/s |
| `sqlite/batch 50 updates large` | 58.6ms, 17 req/s | 19.8ms, 50 req/s |
| `sqlite/concurrent writers medium 16w` | 138ms p50, 109 req/s | 61ms p50, 258 req/s |
| `http/stat 16MB` | 23.6ms, 294 req/s, 265 MiB RSS | 0.22ms (cached; first hash once), 4.2k req/s, 36 MiB RSS |
| `http/delete`/`move` 1KB in 7k-file bucket | 3.2ms / 1.9ms | 0.06ms / 0.11ms |
| `mcp/tools/call sqlite_query point medium` | 10.7ms, 468 req/s | 0.80ms, 7.1k req/s |
| `mixed fs+sqlite+mcp W=32` | 3.2k req/s, p50 8.1ms | 6.5k req/s, p50 3.5ms |
| `writer during long read` probe | 400 `SQLITE_BUSY` after 5s | 200 after waiting (6.3s) |

Residual items: personal-token auth at 64 workers improved p50 (1.6ms → 0.45ms)
and 16-worker throughput (22k → 38k req/s) but still trails static admin tokens
(56k req/s); MCP `read_file` of a 1 MiB binary is still ~45ms p50 (dominated by
JSON response encoding, not the extra stat); semantic `sqlite_diff` on the
30.7 MiB DB is still ~611ms with ~400 MiB peak RSS.

## Failure

**A read that holds a SQLite shared lock for >5s makes a concurrent write fail
with `SQLITE_BUSY`.** The read itself completed successfully after 6.9s, while
the writer gave up after 5.03s with `database is locked (5) (SQLITE_BUSY)`.
The write path uses `busy_timeout=5000ms` while query timeout is 10s, so any
analytics/large read longer than 5s can reject writes on the same DB. Candidate
fixes: align write `busy_timeout` with the 10s query ceiling (and ensure exec
timeout still covers it), or use WAL mode (with checkpoint/journal handling), or
retry on busy.

## Where it struggles

1. **Every SQLite point read pays whole-file hashing.** `sqlitefs.Query` hashes
   the entire DB file after each query to return `sha256`. Point query p50 was
   1.8ms (0.33 MiB), 5.2ms (6.1 MiB), 36.8ms (30.7 MiB); throughput fell from
   3.8k to 188 req/s. Range query on the large DB was 197 req/s (p50 33.6ms,
   p99 108ms); a 4-worker full aggregate was 339ms p50. This is the biggest
   read-scaling cost for CRM DBs.
2. **SQLite writes serialize per file and hash the DB twice** (pre-write CAS
   hash + post-write sha). Single-row update p50: 1.2ms small, 12.7ms medium,
   45.9ms large; 4 writers on the large DB raised p50 to 190ms with throughput
   stuck near 20/s. 16 concurrent writers on one medium DB: p99 183ms.
   Splitting writes across two DBs roughly doubled throughput (109 -> 181-194
   req/s).
3. **Personal-token auth is a serial bottleneck.** At 64 workers, a 4 KiB stat
   with a personal token reached 19.9k req/s and p99 11.7ms vs 36.3k req/s and
   p99 3.1ms for the static admin token. `auth.Store` uses a single SQLite
   connection (`SetMaxOpenConns(1)`) for token lookups. Mixed load plateaued at
   ~2.3k-3.2k req/s (8-32 workers, 3.3 cores used, p99 14-38ms).
4. **Large-file/stat and SQLite inspection paths spike memory.**
   - `stat` on a 16 MiB file at 8 workers: p50 23.6ms, p99 57.3ms, peak RSS
     265 MiB — `store.Stat` reads the whole file into memory to hash it.
   - Live `sqlite_schema` on the 30.7 MiB DB: p50 67.2ms, 50.8 req/s, peak RSS
     342 MiB (`Schema` reads the entire DB into memory and copies it to a temp
     file).
   - Semantic `sqlite_diff` on the 30.7 MiB DB: p50 612ms, peak RSS 375 MiB;
     historical query/schema on that DB: ~66-76ms each and peak RSS >400 MiB.
   - MCP `read_file` of a 1 MiB file: 133 req/s, p50 46.7ms, p99 95.3ms
     (vs HTTP GET 1 MiB at 6.1k req/s) due to full-file read + stat hash +
     JSON encoding.
5. **Whole-bucket operations are O(bucket size).** `Share.RefreshShares` walks
   every bucket file on delete/move/share changes. In a 7k-file bucket, delete
   p50 3.2ms and move p50 1.9ms despite 1 KiB files; okay at 7k files but this
   grows with bucket size. Directory list of 5k entries was p50 30.6ms / 207
   req/s.

## Healthy areas

- Static/health 155k req/s; HTTP GET 4 KiB 28k req/s, 1 MiB 6.1k req/s,
  16 MiB 6.4 GB/s aggregate; 50 MiB upload accepted in ~130ms and 50 MiB+1
  rejected with 413.
- CAS, token scoping, two-origin separation, SQL sandbox, actor triggers, JS
  timeout/rollback, MCP gating, and SSE path/actor filtering all passed.
- SSE fanout scaled to 50 subscribers x 60 writes with 3,000/3,000 deliveries,
  p99 1.75ms, no errors.
- Bulk history commits and JS/SQLite batch operations are fast at the seeded
  scale (initial 7k-file commit 587ms; incremental 100-file commit 33-91ms;
  50-update SQLite batch and one single update both ~46-59ms on the 30.7 MiB DB).

## Suggested follow-ups

1. Fix SQLite busy/read-lock interaction (raise write busy timeout to cover the
   10s query timeout, or move SQLite files to WAL with proper checkpointing).
2. Make read `sha256` optional/lazy or cache it by file identity, and avoid
   whole-file reads in `stat`/`read_file`/schema/diff where possible; stream
   hashes in `store.Stat`.
3. Consider more auth DB read concurrency (WAL already enabled) or a short-lived
   token verification cache.
4. Avoid full-bucket `RefreshShares` walks on single-file mutations (watch
   `.stache/share.json` or update the in-memory share index incrementally).
5. Keep history diff memory bounded or stream table comparisons for larger DBs.
