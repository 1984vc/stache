# Stache benchmark report — baseline-20261216

Generated: 2026-12-16T11:14:05Z  
Binary: `/tmp/opencode/stache` (version `dev`)  
Host: instabox-1984-ibx · linux/amd64 · 4 CPUs · 7.8 GiB RAM · go1.27.1  
Profile: full · seed: 0.48s · data dir before cleanup: 81.6 MiB

## Datasets

| Bucket | Path | Rows | Size (MiB) |
| --- | --- | ---: | ---: |
| bench | `/crm/small.sqlite` | 1000 | 0.33 |
| bench | `/crm/medium.sqlite` | 20000 | 6.11 |
| bench | `/crm/medium2.sqlite` | 20000 | 6.11 |
| bench | `/crm/large.sqlite` | 100000 | 30.66 |
| bench2 | `/crm/other.sqlite` | 20000 | 6.11 |

## Summary

- **Correctness probes:** 65 passed, **1 failed** (of 66)
- **Benchmark scenarios:** 70 scenarios, 49884 requests, 0 request errors (0 scenarios with errors)

### Failed probes

- **writer during long read on same DB** (slow): expected both 200 (writer waits for reader); got status 400 — read: status=200 err=<nil> dur=6.9s; write: status=400 dur=5.03s body={"error":"sqlite_error","message":"database is locked (5) (SQLITE_BUSY)"}

## Correctness and failure probes

| Group | Probe | Result | Expected | Status | ms | Detail |
| --- | --- | --- | --- | ---: | ---: | --- |
| fs | health | PASS | 200 | 200 | 0.2 | {"ok":true} |
| fs | put file | PASS | 200 | 200 | 0.6 | {"bucket":"bench","file":{"contentType":"text/plain; charset=utf-8","path":"/probe/crud.txt","sha256":"b36caa9f1b7d9a45a195ce773623fea7888bbe8760d5ac2f8f00756b689b0d73","size":15}} |
| fs | get file content+sha | PASS | 200 matching bytes | 200 | 0.2 | hello benchmark |
| fs | stat size+sha256 | PASS | 200 size=15 non-empty sha | 200 | 0.3 | size=15 sha=b36caa9f1b7d9a45… |
| fs | list directory | PASS | 200 contains crud.txt | 200 | 0.4 | bytes=244 has=true |
| fs | move file | PASS | 200 | 200 | 3.7 | {"from":"/probe/crud.txt","from_bucket":"bench","ok":true,"to":"/probe/crud-moved.txt","to_bucket":"bench"} |
| fs | copy file | PASS | 200 | 200 | 0.5 | {"from":"/probe/crud-moved.txt","from_bucket":"bench","ok":true,"to":"/probe/crud-copy.txt","to_bucket":"bench"} |
| fs | delete file | PASS | 200 | 200 | 3.4 | {"bucket":"bench","deleted":true,"path":"/probe/crud-copy.txt"} |
| fs | create-only conflict | PASS | 409 | 409 | 0.4 | {"actual":"5ab775379b00e0ca28b6ee8c0b71b2e54307875de77c156356740d946a181be6","error":"conflict","expected":"","message":"conflict on /files/small.txt: expected sha256 \"\", actual \"5ab775379b00e0ca28b6ee8c0b71b2e54307875de77c156356740d946a… |
| fs | if-match conflict | PASS | 409 with hashes | 409 | 0.2 | {"actual":"5ab775379b00e0ca28b6ee8c0b71b2e54307875de77c156356740d946a181be6","error":"conflict","expected":"deadbeef","message":"conflict on /files/small.txt: expected sha256 \"deadbeef\", actual \"5ab775379b00e0ca28b6ee8c0b71b2e54307875de7… |
| fs | if-match success | PASS | 200 | 200 | 0.7 | {"bucket":"bench","file":{"contentType":"text/plain; charset=utf-8","path":"/probe/cas.txt","sha256":"26962497140a5929f99bc4c5f5b53dd202c8b490fd7d3694e4c86ea8aca9ce21","size":6}} |
| auth | unauthenticated list | PASS | 401 | 401 | 0.2 | {"error":"unauthorized"} |
| auth | bad bearer token | PASS | 401 | 401 | 0.2 | {"error":"unauthorized"} |
| auth | path traversal ../ | PASS | 400 | 400 | 0.2 | {"error":"bad_request","message":"invalid path"} |
| auth | blocked .env path | PASS | 400 | 400 | 0.1 | {"error":"bad_request","message":"invalid path"} |
| auth | read-only token blocks PUT | PASS | 403 | 403 | 0.2 | {"error":"forbidden","message":"This token is read-only."} |
| auth | read-only token allows GET | PASS | 200 | 200 | 0.2 | bytes=4096 |
| auth | scoped token inside prefix | PASS | 200 | 200 | 0.2 | {"bucket":"bench","entries":[{"name":"AGENTS.md","path":"/crm/AGENTS.md","type":"file","size":107,"contentType":"text/markdown; charset=utf-8","updatedAt":"2026-12-16T11:13:06.522041489Z","shared":false},{"name":"large.sqlite","path":"/crm/large.sqlite","type":"file","size":32153600,"contentType":"a… |
| auth | scoped token outside prefix | PASS | 403 | 403 | 0.1 | {"error":"forbidden"} |
| auth | scoped token wrong bucket | PASS | 403 | 403 | 0.1 | {"error":"forbidden"} |
| auth | scoped token cannot run js | PASS | 403 | 403 | 0.2 | {"error":"forbidden","message":"Path-scoped tokens cannot run scripts."} |
| auth | scoped token cannot diff | PASS | 403 | 403 | 0.2 | {"error":"forbidden","message":"Scoped tokens and view grants cannot manage bucket-level settings."} |
| auth | scoped token cannot create tokens | PASS | 403 | 403 | 0.1 | {"error":"forbidden","message":"This token cannot create tokens."} |
| content | content origin health | PASS | 200 | 200 | 0.3 | {"ok":true} |
| content | public shared file via content API | PASS | 200 | 200 | 0.1 | # Shared hello  Public benchmark artifact for content-origin tests. |
| content | public share viewer | PASS | 200 | 200 | 0.3 | <!doctype html> <html lang="en"> <head> <meta charset="utf-8"> <meta name="viewport" content="width=device-width,initial-scale=1"> <meta name="color-scheme" content="light dark"> <meta name="robots" content="noindex,nofollow"> <title>hello</title> <link rel="icon" type="image/svg+xml" href="/favicon… |
| content | content origin hides /mcp | PASS | 404 | 404 | 0.1 | 404 page not found |
| content | content origin hides /api/history | PASS | 404 | 404 | 0.1 | 404 page not found |
| content | content origin hides /api/tokens | PASS | 404 | 404 | 0.1 | 404 page not found |
| content | content origin hides sqlite diff | PASS | 404 | 404 | 0.1 | 404 page not found |
| content | content origin sqlite query | PASS | 200 | 200 | 0.8 | {"path":"/crm/small.sqlite","sha256":"b696598616817e264003f2730e189b2479a93d144e449c5ee978186002a2c553","columns":["count(*)"],"rows":[[1000]],"rowCount":1,"truncated":false} |
| limits | 50 MiB upload accepted | PASS | 200 | 200 | 125.2 | {"bucket":"bench","file":{"contentType":"application/octet-stream","path":"/limits/50m.bin","sha256":"8ad1e3f72210a17164fcbe92656166388f745c1ccd1edebdc708432ca93ec016","size":52428800}} |
| limits | 50 MiB + 1 upload rejected | PASS | 413 | 413 | 13.5 | {"error":"too_large","maxBytes":52428800} |
| sqlite | batch RETURNING rows | PASS | 200 with rows | 200 | 0.9 | {"path":"/probe/probe.sqlite","sha256":"775c827c3f8c7bbee7561b2af79e3c114e02cb75e93acf7da11559f559169c72","size":16384,"statements":[{"columns":["id","name"],"rows":[[1,"returned-parent"]],"rowCount":1,"rowsAffected":1,"lastInsertRowid":1},{"rowsAffected":1,"lastInsertRowid":1},{"columns":["id","bod… |
| sqlite | FK violation rolls back batch | PASS | 400 and zero rows committed | 200 | 1.0 | {"path":"/probe/probe.sqlite","sha256":"775c827c3f8c7bbee7561b2af79e3c114e02cb75e93acf7da11559f559169c72","columns":["c"],"rows":[[0]],"rowCount":1,"truncated":false} |
| sqlite | authorizer blocks ATTACH | PASS | 400 | 400 | 0.3 | {"error":"sqlite_error","message":"authorization denied: not authorized (23)"} |
| sqlite | authorizer blocks writable_schema | PASS | 400 | 400 | 0.3 | {"error":"sqlite_error","message":"authorization denied: not authorized (23)"} |
| sqlite | exec rejects transaction control | PASS | 400 | 400 | 0.4 | {"error":"sqlite_error","message":"authorization denied: not authorized (23) (sqlite_exec already runs your SQL inside an automatic transaction; remove BEGIN/COMMIT/ROLLBACK and send statements directly; ATTACH/DETACH, unsafe PRAGMAs, and l… |
| sqlite | expected_sha256 conflict | PASS | 409 | 409 | 0.2 | {"actual":"775c827c3f8c7bbee7561b2af79e3c114e02cb75e93acf7da11559f559169c72","error":"conflict","expected":"deadbeef","message":"conflict on /probe/probe.sqlite: expected sha256 \"deadbeef\", actual \"775c827c3f8c7bbee7561b2af79e3c114e02cb7… |
| sqlite | actor attribution in trigger | PASS | 200 admin@local/bearer | 200 | 0.8 | {"path":"/probe/probe.sqlite","sha256":"a4ada7e5a56d1add0f0f74000378cd4d90c70bdd1730619d189d7706649a94f8","columns":["actor","via"],"rows":[["admin@local","bearer"]],"rowCount":1,"truncated":false} |
| js | trivial script | PASS | 200 result 4 | 200 | 0.5 | {"output":"","result":4,"committed":true,"dryRun":false} |
| js | sandbox globals unavailable | PASS | 200 sandboxed | 200 | 0.3 | {"output":"","result":"sandboxed","committed":true,"dryRun":false} |
| js | script error rolls back writes | PASS | error and file absent | 500 | 0.6 | script_status=500 file_status=404 |
| js | infinite loop timeout | PASS | error within 2s | 500 | 200.8 | elapsed=200ms {"error":"internal","message":"script timed out after 200ms"} |
| search | grep finds needle | PASS | 200 matches | 200 | 6.5 | bytes=1108 {"bucket":"bench","matches":[{"path":"/search/doc-0000.md","line":3,"text":"needle-in-haystack appears in this benchmark document"},{"path":"/search/doc-0100.md… |
| search | glob finds markdown | PASS | 200 matches | 200 | 0.8 | {"jsonrpc":"2.0","id":1,"result":{"content":[{"text":"{\n  \"bucket\": \"bench\",\n  \"matches\": [\n    \"/search/doc-0000.md\",\n    \"/search/doc-0001.md\",\n    \"/search/doc-0002.md\",\n    \"/se… |
| mcp | initialize | PASS | 200 serverInfo | 200 | 0.2 | {"jsonrpc":"2.0","id":1,"result":{"capabilities":{"resources":{},"tools":{}},"instructions":"Stache is a set of independent filesystem buckets (for example team and mdp). Every filesystem, share, state, search, history, … |
| mcp | tools/list has new tools | PASS | 200 sqlite_batch/get_context/sqlite_diff/sqlite_schema | 200 | 0.4 | bytes=16389 |
| mcp | write_file + read_file | PASS | 200 content roundtrip | 200 | 0.5 | {"jsonrpc":"2.0","id":1,"result":{"content":[{"text":"{\n  \"bucket\": \"bench\",\n  \"content\": \"mcp-content-123\",\n  \"offset\": 1,\n  \"path\": \"/probe/mcp-write.txt\",\n  \"sha256\": \"b449f34… |
| mcp | get_context loads ancestor AGENTS.md | PASS | 200 contains both rules | 200 | 0.6 | {"jsonrpc":"2.0","id":1,"result":{"content":[{"text":"{\n  \"bucket\": \"bench\",\n  \"combined\": \"# /AGENTS.md\\n\\n# Bench bucket rules\\n\\nAll benchmark agents must record an audit row for CRM writes.\\n\\n\\n---\\n\\n# /crm/AGENTS.md… |
| mcp | ls includes contextFiles hint | PASS | 200 crm/AGENTS.md | 200 | 0.3 | bytes=1499 |
| mcp | read-only scope denies write_file | PASS | 200 JSON-RPC isError | 200 | 0.2 | {"jsonrpc":"2.0","id":1,"result":{"content":[{"text":"{\n  \"error\": \"forbidden: token is read-only\"\n}","type":"text"}],"isError":true}} |
| mcp | requires bearer auth | PASS | 401 | 401 | 0.1 | {"error":"unauthorized","message":"Bearer token required for /mcp."} |
| sse | watch delivers event with actor | PASS | event path=crm/sse-probe.txt kind=write actor=admin@local | 200 | 0.8 | path=/crm/sse-probe.txt kind=write actor="admin@local" |
| sse | path filter excludes sibling | PASS | no event for sibling; matching event delivered | 200 | 302.6 | path=/crm/watchscope/ok.txt |
| sse | anonymous public watcher omits actor | PASS | event has empty actor | 200 | 0.7 | path=/shared/anonwatch.txt actor="" |
| slow | writer during long read on same DB | **FAIL** | both 200 (writer waits for reader) | 400 | 6917.0 | read: status=200 err=<nil> dur=6.9s; write: status=400 dur=5.03s body={"error":"sqlite_error","message":"database is locked (5) (SQLITE_BUSY)"} |
| slow | sqlite 10s query timeout | PASS | error response at ~10s (not >12s) | 400 | 10005.7 | elapsed=10.01s body={"error":"sqlite_error","message":"context deadline exceeded"} |
| history | data persists across restart | PASS | 200 file+db intact | 200 | 21.5 | file_bytes=4096 db={"path":"/crm/large.sqlite","sha256":"97b3bdaf3ec2085fda94ac39225859f39982de5fe5e831f6cbeefecc1254f386","columns":["coun… |
| history | sqlite_diff schema+row semantics | PASS | 200 totalChanges=10 contacts(+2,~3) audit(+5) | 200 | 615.1 | total=10 contactsOK=true auditOK=true body={"path":"/crm/large.sqlite","fromSha":"7f713afbf4fff7521a840da75d2f03f23888aef8","toSha":"124aa7489ca9d0baac63bf51b0195f7ca7aa17ab","beforeSha256":"97b3bdaf3ec2085fda94ac39225859f3… |
| history | historical sqlite query old value | PASS | 200 qualified | 200 | 74.3 | {"path":"/crm/large.sqlite","sha256":"97b3bdaf3ec2085fda94ac39225859f39982de5fe5e831f6cbeefecc1254f386","columns":["stage"],"rows":[["qualified"]],"rowCount":1,"truncated":false} |
| history | historical sqlite schema | PASS | 200 rowCount=100000 | 200 | 77.9 | bytes=3104 hasRowCount=true |
| history | history log | PASS | 200 entries | 200 | 2.5 | {"bucket":"bench","enabled":true,"entries":[{"sha":"124aa7489ca9d0baac63bf51b0195f7ca7aa17ab","shortSha":"124aa748","timestamp":"2026-12-16T11:14:01Z","message":"bench: CRM semantic edits"},{"sha":"7f713afbf4fff7521a840da75d2f03f23888aef8",… |
| history | content origin hides sqlite diff | PASS | 404 | 404 | 0.5 | 404 page not found |
| history | scoped token denied diff | PASS | 403 | 403 | 0.4 | {"error":"forbidden","message":"Scoped tokens and view grants cannot manage bucket-level settings."} |
| history | history restore file | PASS | 200 and content restored | 200 | 88.9 | file_status=200 content="v1" |

## Benchmarks

Latency in milliseconds; MB/s is payload bytes moved per second; CPU cores = process CPU seconds / wall seconds; RSS is server peak RSS during the scenario.

| Group | Scenario | Workers | Req | Err | RPS | p50 | p95 | p99 | max | MB/s | CPU cores | Peak RSS MiB | Notes |
| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | --- |
| http | baseline/health | 32 | 3200 | 0 | 149360.3 | 0.173 | 0.435 | 0.804 | 1.48 | 1.8 | 1.40 | 147.1 |  |
| http | baseline/llms.txt | 32 | 1600 | 0 | 57757.2 | 0.406 | 1.43 | 1.84 | 3.15 | 659.8 | 2.17 | 143.5 |  |
| http | http/file GET 4KB | 32 | 1600 | 0 | 28346.6 | 0.786 | 2.94 | 4.20 | 7.49 | 116.1 | 1.77 | 33.8 |  |
| http | http/file GET 1MB | 16 | 400 | 0 | 6075.4 | 2.05 | 5.47 | 8.04 | 11.45 | 6370.6 | 0.76 | 33.2 |  |
| http | http/file GET 16MB | 8 | 80 | 0 | 401.5 | 16.21 | 31.13 | 39.35 | 39.35 | 6736.3 | 0.45 | 32.4 |  |
| http | http/file GET 16MB 1 worker | 1 | 10 | 0 | 274.7 | 3.44 | 4.35 | 4.35 | 4.35 | 4608.9 | 0.27 | 32.4 |  |
| http | http/stat 4KB (personal token) | 16 | 400 | 0 | 22174.7 | 0.498 | 1.66 | 2.78 | 3.16 | 6.2 | 1.66 | 33.0 |  |
| http | http/stat 4KB (admin token) | 16 | 400 | 0 | 43828.4 | 0.240 | 0.859 | 1.26 | 2.03 | 12.3 | 2.19 | 33.0 |  |
| http | http/stat 4KB (personal token, 64w) | 64 | 640 | 0 | 19861.8 | 1.60 | 11.12 | 11.74 | 12.14 | 5.6 | 1.24 | 34.5 |  |
| http | http/stat 4KB (admin token, 64w) | 64 | 640 | 0 | 36316.9 | 1.60 | 2.35 | 3.06 | 4.55 | 10.2 | 1.70 | 35.0 |  |
| http | http/stat 16MB (hashes whole file) | 8 | 80 | 0 | 293.6 | 23.60 | 42.33 | 57.30 | 57.30 | 0.1 | 3.27 | 265.4 |  |
| http | http/list 1k entries | 8 | 160 | 0 | 1205.2 | 5.57 | 12.53 | 15.43 | 17.55 | 225.3 | 3.16 | 179.7 |  |
| http | http/list 5k entries | 8 | 80 | 0 | 207.2 | 30.65 | 64.18 | 92.88 | 92.88 | 197.8 | 3.16 | 66.9 |  |
| http | http/PUT 1KB 1 worker | 1 | 50 | 0 | 3447.3 | 0.240 | 0.644 | 0.844 | 0.844 | 3.5 | 1.38 | 53.4 |  |
| http | http/PUT 1KB 16 workers same bucket | 16 | 160 | 0 | 11624.2 | 1.06 | 2.33 | 3.52 | 4.13 | 11.9 | 2.18 | 45.1 |  |
| http | http/PUT 1KB 16 workers two buckets | 16 | 160 | 0 | 11491.5 | 0.923 | 2.84 | 4.04 | 4.11 | 11.8 | 1.44 | 38.4 |  |
| http | http/PUT 1MB 4 workers | 4 | 40 | 0 | 734.8 | 4.72 | 9.42 | 12.74 | 12.74 | 770.4 | 2.20 | 39.7 |  |
| http | http/PUT 16MB 1 worker | 1 | 5 | 0 | 46.5 | 20.72 | 24.90 | 24.90 | 24.90 | 780.6 | 1.21 | 84.1 |  |
| http | http/PUT 16MB 4 workers | 4 | 20 | 0 | 62.1 | 60.97 | 63.64 | 75.40 | 75.40 | 1041.2 | 1.43 | 173.2 |  |
| http | http/delete 1KB file (7k-file bucket) | 1 | 20 | 0 | 299.6 | 3.19 | 4.53 | 4.64 | 4.64 | 0.0 | 1.35 | 139.7 |  |
| http | http/move 1KB file (7k-file bucket) | 1 | 20 | 0 | 478.0 | 1.89 | 3.05 | 4.59 | 4.59 | 0.1 | 1.43 | 37.5 |  |
| js | js/trivial script | 8 | 160 | 0 | 12074.6 | 0.520 | 1.41 | 1.96 | 2.34 | 0.7 | 1.51 | 37.3 |  |
| js | js/create 10 files per script | 4 | 40 | 0 | 424.7 | 1.34 | 69.40 | 70.22 | 70.22 | 1.0 | 0.32 | 37.4 |  |
| js | js/compute 100k loop | 4 | 40 | 0 | 369.6 | 9.24 | 14.02 | 23.26 | 23.26 | 0.0 | 3.33 | 38.2 |  |
| js | js/sqlite query point (small db) | 4 | 40 | 0 | 1638.1 | 2.03 | 3.98 | 6.52 | 6.52 | 0.1 | 2.87 | 39.7 |  |
| search | search/grep 1000 files | 4 | 40 | 0 | 467.6 | 7.84 | 12.47 | 17.00 | 17.00 | 0.5 | 0.23 | 39.7 |  |
| search | search/glob 1000 files | 4 | 80 | 0 | 2432.8 | 1.24 | 3.19 | 4.54 | 4.54 | 1.8 | 2.13 | 38.6 |  |
| mcp | mcp/initialize | 32 | 1600 | 0 | 20384.2 | 1.13 | 3.98 | 6.25 | 8.69 | 25.3 | 1.53 | 38.6 |  |
| mcp | mcp/tools/list | 32 | 640 | 0 | 8157.1 | 2.85 | 8.40 | 13.53 | 16.30 | 133.7 | 2.29 | 40.6 |  |
| mcp | mcp/tools/call stat 4KB | 16 | 320 | 0 | 14217.4 | 0.792 | 2.30 | 3.46 | 4.64 | 6.4 | 2.22 | 40.6 |  |
| mcp | mcp/tools/call read_file 4KB | 16 | 320 | 0 | 8973.1 | 1.47 | 3.55 | 4.87 | 5.82 | 104.4 | 1.96 | 39.0 |  |
| mcp | mcp/tools/call read_file 1MB | 8 | 40 | 0 | 133.3 | 46.67 | 86.20 | 95.27 | 95.27 | 385.9 | 1.90 | 133.2 |  |
| mcp | mcp/tools/call sqlite_query point (medium) | 8 | 120 | 0 | 467.6 | 10.71 | 31.51 | 61.58 | 69.76 | 0.4 | 1.95 | 47.1 |  |
| mcp | mcp/tools/call write_file 1KB | 8 | 80 | 0 | 6183.1 | 0.990 | 2.30 | 4.12 | 4.12 | 6.3 | 2.32 | 37.9 |  |
| sqlite | sqlite/query point small | 8 | 240 | 0 | 3772.9 | 1.82 | 4.10 | 5.69 | 7.89 | 1.9 | 2.52 | 38.7 |  |
| sqlite | sqlite/query point medium | 8 | 240 | 0 | 919.3 | 5.24 | 17.26 | 28.84 | 38.13 | 0.5 | 3.52 | 37.6 |  |
| sqlite | sqlite/query point large | 8 | 240 | 0 | 187.9 | 36.76 | 72.15 | 115.0 | 151.6 | 0.1 | 3.57 | 38.0 |  |
| sqlite | sqlite/query index range (large, 50 rows) | 8 | 200 | 0 | 197.2 | 33.63 | 78.50 | 107.8 | 164.4 | 0.6 | 3.76 | 38.7 |  |
| sqlite | sqlite/query full aggregate (large) | 4 | 40 | 0 | 11.1 | 339.5 | 614.4 | 648.9 | 648.9 | 0.0 | 1.82 | 54.1 |  |
| sqlite | sqlite/query 500 rows (large) | 4 | 60 | 0 | 85.3 | 36.33 | 78.78 | 144.5 | 144.5 | 10.9 | 2.12 | 43.1 |  |
| sqlite | sqlite/schema (large) | 4 | 60 | 0 | 50.8 | 67.25 | 126.4 | 145.7 | 145.7 | 0.2 | 1.93 | 341.6 |  |
| sqlite | sqlite/exec update small 1w | 1 | 30 | 0 | 551.2 | 1.23 | 4.62 | 4.72 | 4.72 | 0.1 | 0.55 | 281.4 |  |
| sqlite | sqlite/exec update medium 1w | 1 | 20 | 0 | 74.1 | 12.68 | 16.44 | 17.06 | 17.06 | 0.0 | 0.78 | 282.8 |  |
| sqlite | sqlite/exec update large 1w | 1 | 20 | 0 | 20.5 | 45.85 | 61.31 | 62.87 | 62.87 | 0.0 | 0.86 | 284.4 |  |
| sqlite | sqlite/exec update large 4w | 4 | 40 | 0 | 20.4 | 189.9 | 223.5 | 249.0 | 249.0 | 0.0 | 0.85 | 287.5 |  |
| sqlite | sqlite/batch 50 updates (large) | 1 | 10 | 0 | 17.1 | 58.63 | 82.62 | 82.62 | 82.62 | 0.0 | 0.75 | 289.1 |  |
| sqlite | sqlite/concurrent writers same DB medium 16w | 16 | 80 | 0 | 108.9 | 137.9 | 173.7 | 182.7 | 182.7 | 0.0 | 0.95 | 295.7 |  |
| sqlite | sqlite/writers 2 DBs same bucket 16w | 16 | 80 | 0 | 193.5 | 69.09 | 126.0 | 134.6 | 134.6 | 0.0 | 1.62 | 301.2 |  |
| sqlite | sqlite/writers 2 DBs across buckets 16w | 16 | 80 | 0 | 180.9 | 80.09 | 108.3 | 112.3 | 112.3 | 0.0 | 1.51 | 304.9 |  |
| sqlite | sqlite/readers during writers (8r+2w, large) | 8 | 448 | 0 | 111.2 | 62.57 | 146.0 | 177.2 | 217.8 | 0.1 | 2.74 | 283.9 |  |
| sqlite | sqlite/writers during readers (2w+8r, large) | 2 | 43 | 0 | 10.5 | 140.3 | 386.5 | 607.7 | 607.7 | 0.0 | 2.72 | 283.9 |  |
| sse | sse/fanout 1 subscribers x 60 writes | 1 | 60 | 0 | 1911.8 | 0.473 | 1.28 | 1.39 | 1.39 | - | 0.96 | 38.9 | writes=60 maxWrite=1.32ms delivered=60/60 |
| sse | sse/fanout 10 subscribers x 60 writes | 10 | 600 | 0 | 24332.9 | 0.363 | 0.781 | 0.906 | 1.11 | - | 0.81 | 38.2 | writes=60 maxWrite=0.90ms delivered=600/600 |
| sse | sse/fanout 50 subscribers x 60 writes | 50 | 3000 | 0 | 111683.5 | 0.406 | 0.812 | 1.75 | 2.25 | - | 1.12 | 39.6 | writes=60 maxWrite=1.75ms delivered=3000/3000 |
| mixed | mixed fs+sqlite+mcp W=1 | 1 | 3357 | 0 | 671.1 | 0.437 | 4.81 | 5.84 | 10.48 | 13.6 | 1.04 | 39.8 |  |
| mixed | mixed fs+sqlite+mcp W=8 | 8 | 11618 | 0 | 2321.3 | 2.50 | 9.78 | 13.95 | 24.30 | 47.2 | 2.92 | 44.9 |  |
| mixed | mixed fs+sqlite+mcp W=32 | 32 | 15984 | 0 | 3187.7 | 8.11 | 25.59 | 38.07 | 76.08 | 65.0 | 3.33 | 48.4 |  |
| history | history/commit initial seed (bench) | 1 | 1 | 0 | 1.7 | 586.9 | 586.9 | 586.9 | 586.9 | - | 0.02 | 24.3 | sha=7f713afb |
| history | history/commit initial seed (bench2) | 1 | 1 | 0 | 21.7 | 46.02 | 46.02 | 46.02 | 46.02 | - | 0.00 | 25.1 | sha=d587cc61 |
| history | history/commit after SQLite edits | 1 | 1 | 0 | 2.7 | 372.7 | 372.7 | 372.7 | 372.7 | - | 0.05 | 25.5 | from=7f713afb to=124aa748 |
| history | sqlite/diff small (commit to commit) | 1 | 5 | 0 | 50.2 | 20.05 | 21.81 | 21.81 | 21.81 | 0.1 | 0.40 | 386.7 |  |
| history | sqlite/historical query point small | 1 | 5 | 0 | 99.7 | 9.97 | 10.47 | 10.47 | 10.47 | 0.0 | 0.20 | 386.7 |  |
| history | sqlite/diff medium (commit to commit) | 1 | 3 | 0 | 8.8 | 114.0 | 117.0 | 117.0 | 117.0 | 0.0 | 1.23 | 386.7 |  |
| history | sqlite/historical query point medium | 1 | 3 | 0 | 51.6 | 19.18 | 19.85 | 19.85 | 19.85 | 0.0 | 0.69 | 106.4 |  |
| history | sqlite/diff large (commit to commit) | 1 | 2 | 0 | 1.6 | 611.9 | 666.5 | 666.5 | 666.5 | 0.0 | 1.26 | 375.0 |  |
| history | sqlite/historical query point large | 1 | 2 | 0 | 12.9 | 76.22 | 79.37 | 79.37 | 79.37 | 0.0 | 0.71 | 411.1 |  |
| history | sqlite/historical schema large | 1 | 3 | 0 | 14.9 | 65.97 | 69.63 | 69.63 | 69.63 | 0.0 | 0.55 | 411.1 |  |
| history | history/log large db path | 1 | 10 | 0 | 609.8 | 1.52 | 2.29 | 2.29 | 2.29 | 0.2 | 0.61 | 254.2 |  |
| history | history/show 1MB file | 1 | 10 | 0 | 374.0 | 2.44 | 3.56 | 3.56 | 3.56 | 392.2 | 0.37 | 254.2 |  |
| history | history/commit incremental 100 files + full scan | 1 | 3 | 0 | 19.1 | 32.77 | 91.36 | 91.36 | 91.36 | - | 0.00 | 254.2 | reps=3 files_per_rep=100 maxCommit=91.4ms |
