# Stache benchmark report — after-fixes-20261216

Generated: 2026-12-16T11:31:00Z  
Binary: `/tmp/opencode/stache` (version `dev`)  
Host: instabox-1984-ibx · linux/amd64 · 4 CPUs · 7.8 GiB RAM · go1.27.1  
Profile: full · seed: 0.44s · data dir before cleanup: 81.6 MiB

## Datasets

| Bucket | Path | Rows | Size (MiB) |
| --- | --- | ---: | ---: |
| bench | `/crm/small.sqlite` | 1000 | 0.33 |
| bench | `/crm/medium.sqlite` | 20000 | 6.11 |
| bench | `/crm/medium2.sqlite` | 20000 | 6.11 |
| bench | `/crm/large.sqlite` | 100000 | 30.66 |
| bench2 | `/crm/other.sqlite` | 20000 | 6.11 |

## Summary

- **Correctness probes:** 66 passed, **0 failed** (of 66)
- **Benchmark scenarios:** 70 scenarios, 94013 requests, 0 request errors (0 scenarios with errors)

## Correctness and failure probes

| Group | Probe | Result | Expected | Status | ms | Detail |
| --- | --- | --- | --- | ---: | ---: | --- |
| fs | health | PASS | 200 | 200 | 0.2 | {"ok":true} |
| fs | put file | PASS | 200 | 200 | 0.3 | {"bucket":"bench","file":{"contentType":"text/plain; charset=utf-8","path":"/probe/crud.txt","sha256":"b36caa9f1b7d9a45a195ce773623fea7888bbe8760d5ac2f8f00756b689b0d73","size":15}} |
| fs | get file content+sha | PASS | 200 matching bytes | 200 | 0.1 | hello benchmark |
| fs | stat size+sha256 | PASS | 200 size=15 non-empty sha | 200 | 0.5 | size=15 sha=b36caa9f1b7d9a45… |
| fs | list directory | PASS | 200 contains crud.txt | 200 | 0.2 | bytes=244 has=true |
| fs | move file | PASS | 200 | 200 | 0.2 | {"from":"/probe/crud.txt","from_bucket":"bench","ok":true,"to":"/probe/crud-moved.txt","to_bucket":"bench"} |
| fs | copy file | PASS | 200 | 200 | 0.3 | {"from":"/probe/crud-moved.txt","from_bucket":"bench","ok":true,"to":"/probe/crud-copy.txt","to_bucket":"bench"} |
| fs | delete file | PASS | 200 | 200 | 0.1 | {"bucket":"bench","deleted":true,"path":"/probe/crud-copy.txt"} |
| fs | create-only conflict | PASS | 409 | 409 | 0.3 | {"actual":"5ab775379b00e0ca28b6ee8c0b71b2e54307875de77c156356740d946a181be6","error":"conflict","expected":"","message":"conflict on /files/small.txt: expected sha256 \"\", actual \"5ab775379b00e0ca28b6ee8c0b71b2e54307875de77c156356740d946a… |
| fs | if-match conflict | PASS | 409 with hashes | 409 | 0.2 | {"actual":"5ab775379b00e0ca28b6ee8c0b71b2e54307875de77c156356740d946a181be6","error":"conflict","expected":"deadbeef","message":"conflict on /files/small.txt: expected sha256 \"deadbeef\", actual \"5ab775379b00e0ca28b6ee8c0b71b2e54307875de7… |
| fs | if-match success | PASS | 200 | 200 | 0.5 | {"bucket":"bench","file":{"contentType":"text/plain; charset=utf-8","path":"/probe/cas.txt","sha256":"26962497140a5929f99bc4c5f5b53dd202c8b490fd7d3694e4c86ea8aca9ce21","size":6}} |
| auth | unauthenticated list | PASS | 401 | 401 | 0.1 | {"error":"unauthorized"} |
| auth | bad bearer token | PASS | 401 | 401 | 0.1 | {"error":"unauthorized"} |
| auth | path traversal ../ | PASS | 400 | 400 | 0.2 | {"error":"bad_request","message":"invalid path"} |
| auth | blocked .env path | PASS | 400 | 400 | 0.1 | {"error":"bad_request","message":"invalid path"} |
| auth | read-only token blocks PUT | PASS | 403 | 403 | 0.1 | {"error":"forbidden","message":"This token is read-only."} |
| auth | read-only token allows GET | PASS | 200 | 200 | 0.2 | bytes=4096 |
| auth | scoped token inside prefix | PASS | 200 | 200 | 0.2 | {"bucket":"bench","entries":[{"name":"AGENTS.md","path":"/crm/AGENTS.md","type":"file","size":107,"contentType":"text/markdown; charset=utf-8","updatedAt":"2026-12-16T11:30:12.63549833Z","shared":false},{"name":"large.sqlite","path":"/crm/large.sqlite","type":"file","size":32153600,"contentType":"ap… |
| auth | scoped token outside prefix | PASS | 403 | 403 | 0.1 | {"error":"forbidden"} |
| auth | scoped token wrong bucket | PASS | 403 | 403 | 0.1 | {"error":"forbidden"} |
| auth | scoped token cannot run js | PASS | 403 | 403 | 0.1 | {"error":"forbidden","message":"Path-scoped tokens cannot run scripts."} |
| auth | scoped token cannot diff | PASS | 403 | 403 | 0.2 | {"error":"forbidden","message":"Scoped tokens and view grants cannot manage bucket-level settings."} |
| auth | scoped token cannot create tokens | PASS | 403 | 403 | 0.1 | {"error":"forbidden","message":"This token cannot create tokens."} |
| content | content origin health | PASS | 200 | 200 | 0.3 | {"ok":true} |
| content | public shared file via content API | PASS | 200 | 200 | 0.1 | # Shared hello  Public benchmark artifact for content-origin tests. |
| content | public share viewer | PASS | 200 | 200 | 0.3 | <!doctype html> <html lang="en"> <head> <meta charset="utf-8"> <meta name="viewport" content="width=device-width,initial-scale=1"> <meta name="color-scheme" content="light dark"> <meta name="robots" content="noindex,nofollow"> <title>hello</title> <link rel="icon" type="image/svg+xml" href="/favicon… |
| content | content origin hides /mcp | PASS | 404 | 404 | 0.1 | 404 page not found |
| content | content origin hides /api/history | PASS | 404 | 404 | 0.1 | 404 page not found |
| content | content origin hides /api/tokens | PASS | 404 | 404 | 0.0 | 404 page not found |
| content | content origin hides sqlite diff | PASS | 404 | 404 | 0.1 | 404 page not found |
| content | content origin sqlite query | PASS | 200 | 200 | 0.5 | {"path":"/crm/small.sqlite","sha256":"30eb4ce940c519a96204ec843264fabb8c66027484f1d132fcbe4a48ba624eed","columns":["count(*)"],"rows":[[1000]],"rowCount":1,"truncated":false} |
| limits | 50 MiB upload accepted | PASS | 200 | 200 | 120.2 | {"bucket":"bench","file":{"contentType":"application/octet-stream","path":"/limits/50m.bin","sha256":"8ad1e3f72210a17164fcbe92656166388f745c1ccd1edebdc708432ca93ec016","size":52428800}} |
| limits | 50 MiB + 1 upload rejected | PASS | 413 | 413 | 16.7 | {"error":"too_large","maxBytes":52428800} |
| sqlite | batch RETURNING rows | PASS | 200 with rows | 200 | 0.7 | {"path":"/probe/probe.sqlite","sha256":"775c827c3f8c7bbee7561b2af79e3c114e02cb75e93acf7da11559f559169c72","size":16384,"statements":[{"columns":["id","name"],"rows":[[1,"returned-parent"]],"rowCount":1,"rowsAffected":1,"lastInsertRowid":1},{"rowsAffected":1,"lastInsertRowid":1},{"columns":["id","bod… |
| sqlite | FK violation rolls back batch | PASS | 400 and zero rows committed | 200 | 0.8 | {"path":"/probe/probe.sqlite","sha256":"775c827c3f8c7bbee7561b2af79e3c114e02cb75e93acf7da11559f559169c72","columns":["c"],"rows":[[0]],"rowCount":1,"truncated":false} |
| sqlite | authorizer blocks ATTACH | PASS | 400 | 400 | 0.3 | {"error":"sqlite_error","message":"authorization denied: not authorized (23)"} |
| sqlite | authorizer blocks writable_schema | PASS | 400 | 400 | 0.3 | {"error":"sqlite_error","message":"authorization denied: not authorized (23)"} |
| sqlite | exec rejects transaction control | PASS | 400 | 400 | 0.3 | {"error":"sqlite_error","message":"authorization denied: not authorized (23) (sqlite_exec already runs your SQL inside an automatic transaction; remove BEGIN/COMMIT/ROLLBACK and send statements directly; ATTACH/DETACH, unsafe PRAGMAs, and l… |
| sqlite | expected_sha256 conflict | PASS | 409 | 409 | 0.1 | {"actual":"775c827c3f8c7bbee7561b2af79e3c114e02cb75e93acf7da11559f559169c72","error":"conflict","expected":"deadbeef","message":"conflict on /probe/probe.sqlite: expected sha256 \"deadbeef\", actual \"775c827c3f8c7bbee7561b2af79e3c114e02cb7… |
| sqlite | actor attribution in trigger | PASS | 200 admin@local/bearer | 200 | 0.7 | {"path":"/probe/probe.sqlite","sha256":"a4ada7e5a56d1add0f0f74000378cd4d90c70bdd1730619d189d7706649a94f8","columns":["actor","via"],"rows":[["admin@local","bearer"]],"rowCount":1,"truncated":false} |
| js | trivial script | PASS | 200 result 4 | 200 | 0.4 | {"output":"","result":4,"committed":true,"dryRun":false} |
| js | sandbox globals unavailable | PASS | 200 sandboxed | 200 | 0.2 | {"output":"","result":"sandboxed","committed":true,"dryRun":false} |
| js | script error rolls back writes | PASS | error and file absent | 500 | 0.3 | script_status=500 file_status=404 |
| js | infinite loop timeout | PASS | error within 2s | 500 | 200.6 | elapsed=200ms {"error":"internal","message":"script timed out after 200ms"} |
| search | grep finds needle | PASS | 200 matches | 200 | 6.4 | bytes=1108 {"bucket":"bench","matches":[{"path":"/search/doc-0000.md","line":3,"text":"needle-in-haystack appears in this benchmark document"},{"path":"/search/doc-0100.md… |
| search | glob finds markdown | PASS | 200 matches | 200 | 0.8 | {"jsonrpc":"2.0","id":1,"result":{"content":[{"text":"{\n  \"bucket\": \"bench\",\n  \"matches\": [\n    \"/search/doc-0000.md\",\n    \"/search/doc-0001.md\",\n    \"/search/doc-0002.md\",\n    \"/se… |
| mcp | initialize | PASS | 200 serverInfo | 200 | 0.3 | {"jsonrpc":"2.0","id":1,"result":{"capabilities":{"resources":{},"tools":{}},"instructions":"Stache is a set of independent filesystem buckets (for example team and mdp). Every filesystem, share, state, search, history, … |
| mcp | tools/list has new tools | PASS | 200 sqlite_batch/get_context/sqlite_diff/sqlite_schema | 200 | 0.5 | bytes=16389 |
| mcp | write_file + read_file | PASS | 200 content roundtrip | 200 | 0.6 | {"jsonrpc":"2.0","id":1,"result":{"content":[{"text":"{\n  \"bucket\": \"bench\",\n  \"content\": \"mcp-content-123\",\n  \"offset\": 1,\n  \"path\": \"/probe/mcp-write.txt\",\n  \"sha256\": \"b449f34… |
| mcp | get_context loads ancestor AGENTS.md | PASS | 200 contains both rules | 200 | 0.2 | {"jsonrpc":"2.0","id":1,"result":{"content":[{"text":"{\n  \"bucket\": \"bench\",\n  \"combined\": \"# /AGENTS.md\\n\\n# Bench bucket rules\\n\\nAll benchmark agents must record an audit row for CRM writes.\\n\\n\\n---\\n\\n# /crm/AGENTS.md… |
| mcp | ls includes contextFiles hint | PASS | 200 crm/AGENTS.md | 200 | 0.3 | bytes=1499 |
| mcp | read-only scope denies write_file | PASS | 200 JSON-RPC isError | 200 | 0.1 | {"jsonrpc":"2.0","id":1,"result":{"content":[{"text":"{\n  \"error\": \"forbidden: token is read-only\"\n}","type":"text"}],"isError":true}} |
| mcp | requires bearer auth | PASS | 401 | 401 | 0.1 | {"error":"unauthorized","message":"Bearer token required for /mcp."} |
| sse | watch delivers event with actor | PASS | event path=crm/sse-probe.txt kind=write actor=admin@local | 200 | 0.7 | path=/crm/sse-probe.txt kind=write actor="admin@local" |
| sse | path filter excludes sibling | PASS | no event for sibling; matching event delivered | 200 | 302.5 | path=/crm/watchscope/ok.txt |
| sse | anonymous public watcher omits actor | PASS | event has empty actor | 200 | 0.6 | path=/shared/anonwatch.txt actor="" |
| slow | writer during long read on same DB | PASS | both 200 (writer waits for reader) | 200 | 6516.6 | read: status=200 err=<nil> dur=6.5s; write: status=200 dur=6.27s body={"path":"/crm/large.sqlite","sha256":"48db130229795420574b855f65cf0adde1741959d7a11e8ad87865bad619de57","size":32194560,"rowsAffected":1,"lastInsertRowid":0} |
| slow | sqlite 10s query timeout | PASS | error response at ~10s (not >12s) | 400 | 10003.0 | elapsed=10.00s body={"error":"sqlite_error","message":"context deadline exceeded"} |
| history | data persists across restart | PASS | 200 file+db intact | 200 | 21.2 | file_bytes=4096 db={"path":"/crm/large.sqlite","sha256":"48db130229795420574b855f65cf0adde1741959d7a11e8ad87865bad619de57","columns":["coun… |
| history | sqlite_diff schema+row semantics | PASS | 200 totalChanges=10 contacts(+2,~3) audit(+5) | 200 | 647.8 | total=10 contactsOK=true auditOK=true body={"path":"/crm/large.sqlite","fromSha":"46e46ee4797eecc4177b318071758df0d755676f","toSha":"75a741ad8cf5e7ce902f7be74ffb06834aad2f28","beforeSha256":"48db130229795420574b855f65cf0add… |
| history | historical sqlite query old value | PASS | 200 qualified | 200 | 79.0 | {"path":"/crm/large.sqlite","sha256":"48db130229795420574b855f65cf0adde1741959d7a11e8ad87865bad619de57","columns":["stage"],"rows":[["qualified"]],"rowCount":1,"truncated":false} |
| history | historical sqlite schema | PASS | 200 rowCount=100000 | 200 | 82.8 | bytes=3104 hasRowCount=true |
| history | history log | PASS | 200 entries | 200 | 2.1 | {"bucket":"bench","enabled":true,"entries":[{"sha":"75a741ad8cf5e7ce902f7be74ffb06834aad2f28","shortSha":"75a741ad","timestamp":"2026-12-16T11:30:57Z","message":"bench: CRM semantic edits"},{"sha":"46e46ee4797eecc4177b318071758df0d755676f",… |
| history | content origin hides sqlite diff | PASS | 404 | 404 | 0.4 | 404 page not found |
| history | scoped token denied diff | PASS | 403 | 403 | 0.4 | {"error":"forbidden","message":"Scoped tokens and view grants cannot manage bucket-level settings."} |
| history | history restore file | PASS | 200 and content restored | 200 | 81.1 | file_status=200 content="v1" |

## Benchmarks

Latency in milliseconds; MB/s is payload bytes moved per second; CPU cores = process CPU seconds / wall seconds; RSS is server peak RSS during the scenario.

| Group | Scenario | Workers | Req | Err | RPS | p50 | p95 | p99 | max | MB/s | CPU cores | Peak RSS MiB | Notes |
| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | --- |
| http | baseline/health | 32 | 3200 | 0 | 161714.4 | 0.153 | 0.433 | 0.811 | 2.15 | 1.9 | 1.52 | 150.5 |  |
| http | baseline/llms.txt | 32 | 1600 | 0 | 50138.7 | 0.390 | 1.90 | 2.36 | 3.07 | 572.7 | 1.88 | 150.5 |  |
| http | http/file GET 4KB | 32 | 1600 | 0 | 23171.1 | 0.517 | 3.63 | 21.13 | 22.95 | 94.9 | 1.45 | 34.6 |  |
| http | http/file GET 1MB | 16 | 400 | 0 | 4533.0 | 2.74 | 7.72 | 10.48 | 15.68 | 4753.2 | 0.79 | 34.7 |  |
| http | http/file GET 16MB | 8 | 80 | 0 | 374.9 | 18.81 | 33.81 | 46.37 | 46.37 | 6289.5 | 0.56 | 33.5 |  |
| http | http/file GET 16MB 1 worker | 1 | 10 | 0 | 299.7 | 3.18 | 3.87 | 3.87 | 3.87 | 5028.0 | 0.30 | 33.0 |  |
| http | http/stat 4KB (personal token) | 16 | 400 | 0 | 37920.2 | 0.235 | 1.07 | 2.51 | 4.45 | 10.7 | 1.90 | 33.6 |  |
| http | http/stat 4KB (admin token) | 16 | 400 | 0 | 66763.5 | 0.103 | 0.370 | 2.12 | 2.81 | 18.8 | 1.67 | 35.0 |  |
| http | http/stat 4KB (personal token, 64w) | 64 | 640 | 0 | 21760.8 | 0.445 | 6.41 | 20.00 | 20.20 | 6.1 | 1.02 | 35.8 |  |
| http | http/stat 4KB (admin token, 64w) | 64 | 640 | 0 | 56545.9 | 0.458 | 2.92 | 3.54 | 5.30 | 15.9 | 1.77 | 35.9 |  |
| http | http/stat 16MB (hashes whole file) | 8 | 80 | 0 | 4208.5 | 0.221 | 13.50 | 18.03 | 18.03 | 1.2 | 3.16 | 35.9 |  |
| http | http/list 1k entries | 8 | 160 | 0 | 1178.6 | 5.73 | 11.54 | 15.06 | 17.21 | 220.4 | 2.95 | 43.5 |  |
| http | http/list 5k entries | 8 | 80 | 0 | 232.0 | 28.52 | 59.05 | 80.72 | 80.72 | 221.4 | 3.10 | 74.4 |  |
| http | http/PUT 1KB 1 worker | 1 | 50 | 0 | 4085.8 | 0.213 | 0.455 | 0.661 | 0.661 | 4.2 | 1.63 | 58.3 |  |
| http | http/PUT 1KB 16 workers same bucket | 16 | 160 | 0 | 13342.8 | 1.13 | 2.33 | 2.80 | 3.00 | 13.7 | 1.67 | 52.1 |  |
| http | http/PUT 1KB 16 workers two buckets | 16 | 160 | 0 | 18185.6 | 0.642 | 1.45 | 2.60 | 3.61 | 18.6 | 3.41 | 39.6 |  |
| http | http/PUT 1MB 4 workers | 4 | 40 | 0 | 1007.1 | 3.79 | 5.24 | 6.46 | 6.46 | 1056.0 | 2.01 | 46.7 |  |
| http | http/PUT 16MB 1 worker | 1 | 5 | 0 | 55.4 | 17.53 | 21.61 | 21.61 | 21.61 | 929.0 | 1.22 | 74.3 |  |
| http | http/PUT 16MB 4 workers | 4 | 20 | 0 | 72.1 | 52.74 | 54.49 | 65.43 | 65.43 | 1210.3 | 1.48 | 175.9 |  |
| http | http/delete 1KB file (7k-file bucket) | 1 | 20 | 0 | 9334.1 | 0.061 | 0.223 | 0.551 | 0.551 | 0.6 | 0.00 | 144.9 |  |
| http | http/move 1KB file (7k-file bucket) | 1 | 20 | 0 | 7952.4 | 0.108 | 0.193 | 0.196 | 0.196 | 0.9 | 0.00 | 144.9 |  |
| js | js/trivial script | 8 | 160 | 0 | 53747.2 | 0.100 | 0.312 | 0.461 | 0.473 | 3.1 | 3.36 | 147.1 |  |
| js | js/create 10 files per script | 4 | 40 | 0 | 3853.5 | 0.984 | 1.36 | 1.49 | 1.49 | 9.3 | 0.96 | 147.9 |  |
| js | js/compute 100k loop | 4 | 40 | 0 | 372.8 | 8.90 | 15.93 | 17.88 | 17.88 | 0.0 | 3.17 | 147.9 |  |
| js | js/sqlite query point (small db) | 4 | 40 | 0 | 2467.9 | 1.03 | 2.52 | 4.06 | 4.06 | 0.1 | 2.47 | 46.2 |  |
| search | search/grep 1000 files | 4 | 40 | 0 | 633.9 | 5.42 | 8.17 | 10.84 | 10.84 | 0.7 | 0.32 | 46.2 |  |
| search | search/glob 1000 files | 4 | 80 | 0 | 6931.8 | 0.501 | 0.996 | 1.57 | 1.57 | 5.1 | 3.47 | 47.8 |  |
| mcp | mcp/initialize | 32 | 1600 | 0 | 56929.0 | 0.424 | 1.24 | 1.73 | 5.90 | 70.7 | 1.78 | 47.8 |  |
| mcp | mcp/tools/list | 32 | 640 | 0 | 12181.8 | 2.03 | 5.60 | 9.24 | 13.50 | 199.6 | 2.28 | 49.8 |  |
| mcp | mcp/tools/call stat 4KB | 16 | 320 | 0 | 44727.9 | 0.273 | 0.687 | 1.16 | 1.23 | 20.0 | 1.40 | 48.4 |  |
| mcp | mcp/tools/call read_file 4KB | 16 | 320 | 0 | 15479.6 | 0.749 | 2.32 | 3.89 | 4.56 | 180.2 | 1.93 | 48.9 |  |
| mcp | mcp/tools/call read_file 1MB | 8 | 40 | 0 | 141.6 | 44.65 | 82.93 | 87.89 | 87.89 | 409.9 | 1.77 | 130.3 |  |
| mcp | mcp/tools/call sqlite_query point (medium) | 8 | 120 | 0 | 7067.2 | 0.796 | 2.12 | 2.88 | 2.91 | 5.9 | 1.18 | 93.8 |  |
| mcp | mcp/tools/call write_file 1KB | 8 | 80 | 0 | 13747.6 | 0.355 | 1.17 | 1.74 | 1.74 | 14.1 | 3.44 | 96.5 |  |
| sqlite | sqlite/query point small | 8 | 240 | 0 | 6945.6 | 0.935 | 2.34 | 4.05 | 4.48 | 3.4 | 2.32 | 96.5 |  |
| sqlite | sqlite/query point medium | 8 | 240 | 0 | 7721.3 | 0.822 | 2.04 | 2.85 | 3.39 | 3.9 | 2.57 | 79.7 |  |
| sqlite | sqlite/query point large | 8 | 240 | 0 | 6918.5 | 0.727 | 2.00 | 5.01 | 8.97 | 3.4 | 2.02 | 46.8 |  |
| sqlite | sqlite/query index range (large, 50 rows) | 8 | 200 | 0 | 5800.2 | 1.19 | 2.39 | 3.35 | 3.46 | 16.9 | 2.61 | 45.8 |  |
| sqlite | sqlite/query full aggregate (large) | 4 | 40 | 0 | 14.9 | 265.7 | 284.3 | 290.9 | 290.9 | 0.0 | 2.17 | 77.9 |  |
| sqlite | sqlite/query 500 rows (large) | 4 | 60 | 0 | 1776.9 | 2.19 | 3.30 | 4.39 | 4.39 | 226.1 | 3.26 | 53.2 |  |
| sqlite | sqlite/schema (large) | 4 | 60 | 0 | 2158.8 | 1.78 | 2.63 | 4.00 | 4.00 | 6.7 | 2.16 | 54.5 |  |
| sqlite | sqlite/exec update small 1w | 1 | 30 | 0 | 1646.7 | 0.598 | 0.826 | 0.878 | 0.878 | 0.3 | 0.55 | 50.5 |  |
| sqlite | sqlite/exec update medium 1w | 1 | 20 | 0 | 253.2 | 3.88 | 4.28 | 4.66 | 4.66 | 0.0 | 1.14 | 50.4 |  |
| sqlite | sqlite/exec update large 1w | 1 | 20 | 0 | 52.8 | 18.76 | 19.87 | 20.48 | 20.48 | 0.0 | 0.98 | 49.2 |  |
| sqlite | sqlite/exec update large 4w | 4 | 40 | 0 | 53.9 | 73.18 | 78.86 | 79.36 | 79.36 | 0.0 | 1.02 | 49.8 |  |
| sqlite | sqlite/batch 50 updates (large) | 1 | 10 | 0 | 50.0 | 19.75 | 21.47 | 21.47 | 21.47 | 0.1 | 1.05 | 49.6 |  |
| sqlite | sqlite/concurrent writers same DB medium 16w | 16 | 80 | 0 | 258.2 | 61.45 | 63.89 | 64.27 | 64.27 | 0.0 | 1.07 | 50.0 |  |
| sqlite | sqlite/writers 2 DBs same bucket 16w | 16 | 80 | 0 | 537.3 | 29.31 | 31.27 | 33.17 | 33.17 | 0.1 | 2.01 | 50.1 |  |
| sqlite | sqlite/writers 2 DBs across buckets 16w | 16 | 80 | 0 | 556.2 | 27.99 | 29.78 | 31.71 | 31.71 | 0.1 | 2.09 | 49.9 |  |
| sqlite | sqlite/readers during writers (8r+2w, large) | 8 | 1952 | 0 | 483.4 | 2.50 | 60.84 | 89.42 | 152.9 | 0.2 | 3.69 | 51.2 |  |
| sqlite | sqlite/writers during readers (2w+8r, large) | 2 | 143 | 0 | 35.4 | 52.66 | 96.05 | 108.2 | 118.4 | 0.0 | 3.69 | 51.2 |  |
| sse | sse/fanout 1 subscribers x 60 writes | 1 | 60 | 0 | 4243.7 | 0.201 | 0.443 | 1.07 | 1.07 | - | 1.41 | 51.2 | writes=60 maxWrite=1.08ms delivered=60/60 |
| sse | sse/fanout 10 subscribers x 60 writes | 10 | 600 | 0 | 40240.8 | 0.242 | 0.467 | 0.554 | 1.000 | - | 1.34 | 49.9 | writes=60 maxWrite=0.51ms delivered=600/600 |
| sse | sse/fanout 50 subscribers x 60 writes | 50 | 3000 | 0 | 107741.2 | 0.455 | 0.790 | 1.72 | 1.86 | - | 1.80 | 50.8 | writes=60 maxWrite=1.75ms delivered=3000/3000 |
| mixed | mixed fs+sqlite+mcp W=1 | 1 | 11154 | 0 | 2230.2 | 0.214 | 2.31 | 2.96 | 3.78 | 45.3 | 1.27 | 51.3 |  |
| mixed | mixed fs+sqlite+mcp W=8 | 8 | 29589 | 0 | 5914.4 | 0.666 | 4.88 | 7.82 | 19.30 | 120.2 | 2.69 | 61.0 |  |
| mixed | mixed fs+sqlite+mcp W=32 | 32 | 32741 | 0 | 6539.9 | 3.49 | 14.39 | 22.60 | 58.56 | 133.0 | 2.71 | 69.6 |  |
| history | history/commit initial seed (bench) | 1 | 1 | 0 | 1.7 | 574.0 | 574.0 | 574.0 | 574.0 | - | 0.00 | 23.6 | sha=46e46ee4 |
| history | history/commit initial seed (bench2) | 1 | 1 | 0 | 21.2 | 47.26 | 47.26 | 47.26 | 47.26 | - | 0.00 | 23.6 | sha=0a8646f2 |
| history | history/commit after SQLite edits | 1 | 1 | 0 | 2.7 | 373.6 | 373.6 | 373.6 | 373.6 | - | 0.00 | 24.3 | from=46e46ee4 to=75a741ad |
| history | sqlite/diff small (commit to commit) | 1 | 5 | 0 | 53.4 | 18.54 | 19.31 | 19.31 | 19.31 | 0.1 | 0.43 | 386.1 |  |
| history | sqlite/historical query point small | 1 | 5 | 0 | 106.1 | 9.42 | 9.58 | 9.58 | 9.58 | 0.1 | 0.00 | 386.1 |  |
| history | sqlite/diff medium (commit to commit) | 1 | 3 | 0 | 8.8 | 119.1 | 120.3 | 120.3 | 120.3 | 0.0 | 1.20 | 386.1 |  |
| history | sqlite/historical query point medium | 1 | 3 | 0 | 51.7 | 18.83 | 23.36 | 23.36 | 23.36 | 0.0 | 0.86 | 98.5 |  |
| history | sqlite/diff large (commit to commit) | 1 | 2 | 0 | 1.6 | 611.2 | 612.1 | 612.1 | 612.1 | 0.0 | 1.28 | 386.9 |  |
| history | sqlite/historical query point large | 1 | 2 | 0 | 13.3 | 68.63 | 81.19 | 81.19 | 81.19 | 0.0 | 0.73 | 348.8 |  |
| history | sqlite/historical schema large | 1 | 3 | 0 | 15.0 | 66.56 | 67.20 | 67.20 | 67.20 | 0.0 | 0.55 | 329.2 |  |
| history | history/log large db path | 1 | 10 | 0 | 749.8 | 1.18 | 2.23 | 2.23 | 2.23 | 0.2 | 0.75 | 177.0 |  |
| history | history/show 1MB file | 1 | 10 | 0 | 433.5 | 2.28 | 2.64 | 2.64 | 2.64 | 454.6 | 0.00 | 177.0 |  |
| history | history/commit incremental 100 files + full scan | 1 | 3 | 0 | 19.3 | 32.24 | 90.81 | 90.81 | 90.81 | - | 0.06 | 177.0 | reps=3 files_per_rep=100 maxCommit=90.8ms |
