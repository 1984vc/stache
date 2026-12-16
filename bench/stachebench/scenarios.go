package main

import (
	"context"
	"fmt"
	"net/http"
	"time"
)

func (b *Bench) runPerfHTTP() {
	small := makePattern(4<<10, 1)
	medium := makePattern(1<<20, 2)
	large := makePattern(16<<20, 3)
	oneKB := makePattern(1024, 4)

	b.addResult(b.runFixed("http", "baseline/health", 32, b.scaleN(100, 20), func(ctx context.Context, w, i int) (int64, error) {
		status, _, body, err := b.client.doRaw(ctx, http.MethodGet, b.shellBase+"/health", "", nil, nil)
		if err != nil {
			return 0, err
		}
		if err := httpStatusError("health", status, body); err != nil {
			return 0, err
		}
		return int64(len(body)), nil
	}))
	b.addResult(b.runFixed("http", "baseline/llms.txt", 32, b.scaleN(50, 10), func(ctx context.Context, w, i int) (int64, error) {
		status, body, err := b.client.get(ctx, b.shellBase, "/llms.txt", "")
		if err != nil {
			return 0, err
		}
		if err := httpStatusError("llms", status, body); err != nil {
			return 0, err
		}
		return int64(len(body)), nil
	}))

	getFile := func(name, path, bucket string, workers, reps int, payload []byte) Result {
		return b.runFixed("http", name, workers, b.scaleN(reps, maxInt(1, reps/5)), func(ctx context.Context, w, i int) (int64, error) {
			status, data, err := b.client.getFile(ctx, b.shellBase, b.fullToken, bucket, path)
			if err != nil {
				return 0, err
			}
			if err := httpStatusError("get file", status, data); err != nil {
				return 0, err
			}
			if len(data) != len(payload) {
				return 0, fmt.Errorf("short read: got %d want %d", len(data), len(payload))
			}
			return int64(len(data)), nil
		})
	}
	b.addResult(getFile("http/file GET 4KB", "/files/small.txt", "bench", 32, 50, small))
	b.addResult(getFile("http/file GET 1MB", "/files/medium.bin", "bench", 16, 25, medium))
	b.addResult(getFile("http/file GET 16MB", "/files/large.bin", "bench", 8, 10, large))
	b.addResult(getFile("http/file GET 16MB 1 worker", "/files/large.bin", "bench", 1, 10, large))

	statPath4k := qpath("/api/fs/stat", map[string]string{"bucket": "bench", "path": "/files/small.txt"})
	statPath16m := qpath("/api/fs/stat", map[string]string{"bucket": "bench", "path": "/files/large.bin"})
	b.addResult(b.runFixed("http", "http/stat 4KB (personal token)", 16, b.scaleN(25, 5), func(ctx context.Context, w, i int) (int64, error) {
		status, body, err := b.client.get(ctx, b.shellBase, statPath4k, b.fullToken)
		if err != nil {
			return 0, err
		}
		if err := httpStatusError("stat", status, body); err != nil {
			return 0, err
		}
		return int64(len(body)), nil
	}))
	b.addResult(b.runFixed("http", "http/stat 4KB (admin token)", 16, b.scaleN(25, 5), func(ctx context.Context, w, i int) (int64, error) {
		status, body, err := b.client.get(ctx, b.shellBase, statPath4k, b.adminToken)
		if err != nil {
			return 0, err
		}
		if err := httpStatusError("stat admin", status, body); err != nil {
			return 0, err
		}
		return int64(len(body)), nil
	}))
	b.addResult(b.runFixed("http", "http/stat 4KB (personal token, 64w)", 64, b.scaleN(10, 3), func(ctx context.Context, w, i int) (int64, error) {
		status, body, err := b.client.get(ctx, b.shellBase, statPath4k, b.fullToken)
		if err != nil {
			return 0, err
		}
		if err := httpStatusError("stat personal 64w", status, body); err != nil {
			return 0, err
		}
		return int64(len(body)), nil
	}))
	b.addResult(b.runFixed("http", "http/stat 4KB (admin token, 64w)", 64, b.scaleN(10, 3), func(ctx context.Context, w, i int) (int64, error) {
		status, body, err := b.client.get(ctx, b.shellBase, statPath4k, b.adminToken)
		if err != nil {
			return 0, err
		}
		if err := httpStatusError("stat admin 64w", status, body); err != nil {
			return 0, err
		}
		return int64(len(body)), nil
	}))
	b.addResult(b.runFixed("http", "http/stat 16MB (hashes whole file)", 8, b.scaleN(10, 2), func(ctx context.Context, w, i int) (int64, error) {
		status, body, err := b.client.get(ctx, b.shellBase, statPath16m, b.fullToken)
		if err != nil {
			return 0, err
		}
		if err := httpStatusError("stat large", status, body); err != nil {
			return 0, err
		}
		return int64(len(body)), nil
	}))

	list1k := qpath("/api/fs/list", map[string]string{"bucket": "bench", "path": "/files/many"})
	list5k := qpath("/api/fs/list", map[string]string{"bucket": "bench", "path": "/files/many5k"})
	b.addResult(b.runFixed("http", "http/list 1k entries", 8, b.scaleN(20, 4), func(ctx context.Context, w, i int) (int64, error) {
		status, body, err := b.client.get(ctx, b.shellBase, list1k, b.fullToken)
		if err != nil {
			return 0, err
		}
		if err := httpStatusError("list 1k", status, body); err != nil {
			return 0, err
		}
		return int64(len(body)), nil
	}))
	b.addResult(b.runFixed("http", "http/list 5k entries", 8, b.scaleN(10, 2), func(ctx context.Context, w, i int) (int64, error) {
		status, body, err := b.client.get(ctx, b.shellBase, list5k, b.fullToken)
		if err != nil {
			return 0, err
		}
		if err := httpStatusError("list 5k", status, body); err != nil {
			return 0, err
		}
		return int64(len(body)), nil
	}))

	put := func(name, bucket, pathPrefix string, workers, reps int, data []byte, unique bool) Result {
		return b.runFixed("http", name, workers, b.scaleN(reps, maxInt(1, reps/5)), func(ctx context.Context, w, i int) (int64, error) {
			path := pathPrefix
			if unique {
				path = fmt.Sprintf("%s/w%d-i%d.bin", pathPrefix, w, i)
			} else {
				path = fmt.Sprintf("%s-w%d.bin", pathPrefix, w)
			}
			status, body, err := b.client.putFile(ctx, b.shellBase, b.fullToken, bucket, path, data, nil)
			if err != nil {
				return 0, err
			}
			if err := httpStatusError("put file", status, body); err != nil {
				return 0, err
			}
			return int64(len(data)), nil
		})
	}
	b.addResult(put("http/PUT 1KB 1 worker", "bench", "/perf/put1k/w0", 1, 50, oneKB, true))
	b.addResult(put("http/PUT 1KB 16 workers same bucket", "bench", "/perf/put1k/same", 16, 10, oneKB, true))
	b.addResult(b.runFixed("http", "http/PUT 1KB 16 workers two buckets", 16, b.scaleN(10, 3), func(ctx context.Context, w, i int) (int64, error) {
		bucket := "bench"
		if w%2 == 1 {
			bucket = "bench2"
		}
		path := fmt.Sprintf("/perf/put1k/%s-w%d-i%d.bin", bucket, w, i)
		status, body, err := b.client.putFile(ctx, b.shellBase, b.fullToken, bucket, path, oneKB, nil)
		if err != nil {
			return 0, err
		}
		if err := httpStatusError("put two buckets", status, body); err != nil {
			return 0, err
		}
		return int64(len(oneKB)), nil
	}))
	b.addResult(put("http/PUT 1MB 4 workers", "bench", "/perf/put1m", 4, 10, medium, false))
	b.addResult(put("http/PUT 16MB 1 worker", "bench", "/perf/put16m/one", 1, 5, large, false))
	b.addResult(put("http/PUT 16MB 4 workers", "bench", "/perf/put16m/four", 4, 5, large, false))

	b.addResult(b.runFixed("http", "http/delete 1KB file (7k-file bucket)", 1, b.scaleN(20, 5), func(ctx context.Context, w, i int) (int64, error) {
		path := fmt.Sprintf("/perf/delete/del-%02d.txt", i)
		status, body, err := b.client.deletePath(ctx, b.shellBase, b.fullToken, "bench", path, false)
		if err != nil {
			return 0, err
		}
		if err := httpStatusError("delete file", status, body); err != nil {
			return 0, err
		}
		return int64(len(body)), nil
	}))
	b.addResult(b.runFixed("http", "http/move 1KB file (7k-file bucket)", 1, b.scaleN(20, 5), func(ctx context.Context, w, i int) (int64, error) {
		payload := map[string]any{
			"bucket": "bench",
			"from":   fmt.Sprintf("/perf/move/mv-%02d.txt", i),
			"to":     fmt.Sprintf("/perf/move/moved-%02d.txt", i),
		}
		status, body, err := b.client.doJSON(ctx, b.shellBase, http.MethodPost, "/api/fs/move", b.fullToken, payload)
		if err != nil {
			return 0, err
		}
		if err := httpStatusError("move file", status, body); err != nil {
			return 0, err
		}
		return int64(len(body)), nil
	}))
}

func (b *Bench) runPerfJS() {
	b.addResult(b.runFixed("js", "js/trivial script", 8, b.scaleN(20, 5), func(ctx context.Context, w, i int) (int64, error) {
		status, body, err := b.client.doJSON(ctx, b.shellBase, http.MethodPost, "/api/fs/js", b.fullToken, map[string]any{"bucket": "bench", "code": "return 2 + 2;"})
		if err != nil {
			return 0, err
		}
		if err := httpStatusError("js trivial", status, body); err != nil {
			return 0, err
		}
		return int64(len(body)), nil
	}))
	b.addResult(b.runFixed("js", "js/create 10 files per script", 4, b.scaleN(10, 3), func(ctx context.Context, w, i int) (int64, error) {
		code := fmt.Sprintf(`for (let j = 0; j < 10; j++) { fs.write('/js/w%d-i%d-' + j + '.txt', 'payload ' + j); } return 10;`, w, i)
		status, body, err := b.client.doJSON(ctx, b.shellBase, http.MethodPost, "/api/fs/js", b.fullToken, map[string]any{"bucket": "bench", "code": code})
		if err != nil {
			return 0, err
		}
		if err := httpStatusError("js create files", status, body); err != nil {
			return 0, err
		}
		return int64(len(body)), nil
	}))
	b.addResult(b.runFixed("js", "js/compute 100k loop", 4, b.scaleN(10, 3), func(ctx context.Context, w, i int) (int64, error) {
		code := `let s = 0; for (let i = 0; i < 100000; i++) { s += i % 7; } return s;`
		status, body, err := b.client.doJSON(ctx, b.shellBase, http.MethodPost, "/api/fs/js", b.fullToken, map[string]any{"bucket": "bench", "code": code})
		if err != nil {
			return 0, err
		}
		if err := httpStatusError("js compute", status, body); err != nil {
			return 0, err
		}
		return int64(len(body)), nil
	}))
	b.addResult(b.runFixed("js", "js/sqlite query point (small db)", 4, b.scaleN(10, 3), func(ctx context.Context, w, i int) (int64, error) {
		code := `const r = sqlite.query('/crm/small.sqlite', 'SELECT count(*) AS c FROM contacts'); return r.rows[0][0];`
		status, body, err := b.client.doJSON(ctx, b.shellBase, http.MethodPost, "/api/fs/js", b.fullToken, map[string]any{"bucket": "bench", "code": code})
		if err != nil {
			return 0, err
		}
		if err := httpStatusError("js sqlite query", status, body); err != nil {
			return 0, err
		}
		return int64(len(body)), nil
	}))
}

func (b *Bench) runPerfSearch() {
	searchPath := qpath("/api/search", map[string]string{"bucket": "bench", "path": "/search", "q": "needle-in-haystack", "limit": "20"})
	b.addResult(b.runFixed("search", "search/grep 1000 files", 4, b.scaleN(10, 3), func(ctx context.Context, w, i int) (int64, error) {
		status, body, err := b.client.get(ctx, b.shellBase, searchPath, b.fullToken)
		if err != nil {
			return 0, err
		}
		if err := httpStatusError("search grep", status, body); err != nil {
			return 0, err
		}
		return int64(len(body)), nil
	}))
	globBody, _ := mcpBody("tools/call", map[string]any{
		"name":      "glob_files",
		"arguments": map[string]any{"bucket": "bench", "path": "/search", "pattern": "**/*.md", "limit": 20},
	})
	b.addResult(b.runFixed("search", "search/glob 1000 files", 4, b.scaleN(20, 5), func(ctx context.Context, w, i int) (int64, error) {
		status, _, body, err := b.client.doRaw(ctx, http.MethodPost, b.shellBase+"/mcp", b.fullToken, globBody, map[string]string{"Content-Type": "application/json"})
		if err != nil {
			return 0, err
		}
		if err := httpStatusError("glob", status, body); err != nil {
			return 0, err
		}
		if err := checkMCPResponse(body); err != nil {
			return 0, err
		}
		return int64(len(body)), nil
	}))
}

func (b *Bench) runPerfMCP() {
	initBody, _ := mcpBody("initialize", map[string]any{})
	toolsBody, _ := mcpBody("tools/list", map[string]any{})
	statBody, _ := mcpBody("tools/call", map[string]any{"name": "stat", "arguments": map[string]any{"bucket": "bench", "path": "/files/small.txt"}})
	read4kBody, _ := mcpBody("tools/call", map[string]any{"name": "read_file", "arguments": map[string]any{"bucket": "bench", "path": "/files/small.txt"}})
	read1mBody, _ := mcpBody("tools/call", map[string]any{"name": "read_file", "arguments": map[string]any{"bucket": "bench", "path": "/files/medium.bin"}})

	staticMCP := func(name string, workers, reps int, requestBody []byte) Result {
		return b.runFixed("mcp", name, workers, b.scaleN(reps, maxInt(1, reps/5)), func(ctx context.Context, w, i int) (int64, error) {
			status, _, body, err := b.client.doRaw(ctx, http.MethodPost, b.shellBase+"/mcp", b.fullToken, requestBody, map[string]string{"Content-Type": "application/json"})
			if err != nil {
				return 0, err
			}
			if err := httpStatusError("mcp", status, body); err != nil {
				return 0, err
			}
			if err := checkMCPResponse(body); err != nil {
				return 0, err
			}
			return int64(len(body)), nil
		})
	}
	b.addResult(staticMCP("mcp/initialize", 32, 50, initBody))
	b.addResult(staticMCP("mcp/tools/list", 32, 20, toolsBody))
	b.addResult(staticMCP("mcp/tools/call stat 4KB", 16, 20, statBody))
	b.addResult(staticMCP("mcp/tools/call read_file 4KB", 16, 20, read4kBody))
	b.addResult(staticMCP("mcp/tools/call read_file 1MB", 8, 5, read1mBody))

	b.addResult(b.runFixed("mcp", "mcp/tools/call sqlite_query point (medium)", 8, b.scaleN(15, 4), func(ctx context.Context, w, i int) (int64, error) {
		id := 1 + (w*131+i*17)%20000
		body, _ := mcpBody("tools/call", map[string]any{
			"name": "sqlite_query",
			"arguments": map[string]any{
				"bucket": "bench",
				"path":   "/crm/medium.sqlite",
				"sql":    "SELECT * FROM contacts WHERE id = ?",
				"params": []any{id},
			},
		})
		status, _, resp, err := b.client.doRaw(ctx, http.MethodPost, b.shellBase+"/mcp", b.fullToken, body, map[string]string{"Content-Type": "application/json"})
		if err != nil {
			return 0, err
		}
		if err := httpStatusError("mcp sqlite", status, resp); err != nil {
			return 0, err
		}
		if err := checkMCPResponse(resp); err != nil {
			return 0, err
		}
		return int64(len(resp)), nil
	}))
	b.addResult(b.runFixed("mcp", "mcp/tools/call write_file 1KB", 8, b.scaleN(10, 3), func(ctx context.Context, w, i int) (int64, error) {
		path := fmt.Sprintf("/perf/mcp/w%d-i%d.txt", w, i)
		body, _ := mcpBody("tools/call", map[string]any{
			"name":      "write_file",
			"arguments": map[string]any{"bucket": "bench", "path": path, "content": string(makePattern(1024, (w+i)%250))},
		})
		status, _, resp, err := b.client.doRaw(ctx, http.MethodPost, b.shellBase+"/mcp", b.fullToken, body, map[string]string{"Content-Type": "application/json"})
		if err != nil {
			return 0, err
		}
		if err := httpStatusError("mcp write", status, resp); err != nil {
			return 0, err
		}
		if err := checkMCPResponse(resp); err != nil {
			return 0, err
		}
		return int64(1024), nil
	}))
}

func (b *Bench) runPerfSQLite() {
	dbSpecs := []struct {
		label string
		path  string
		rows  int
	}{
		{"small", "/crm/small.sqlite", 1000},
		{"medium", "/crm/medium.sqlite", 20000},
		{"large", "/crm/large.sqlite", 100000},
	}
	for _, db := range dbSpecs {
		db := db
		b.addResult(b.runFixed("sqlite", "sqlite/query point "+db.label, 8, b.scaleN(30, 6), func(ctx context.Context, w, i int) (int64, error) {
			id := 1 + (w*131+i*17)%db.rows
			status, body, err := b.client.sqliteQuery(ctx, b.shellBase, b.fullToken, "bench", db.path, "SELECT * FROM contacts WHERE id = ?", []any{id}, 0, "")
			if err != nil {
				return 0, err
			}
			if err := httpStatusError("sqlite query point", status, body); err != nil {
				return 0, err
			}
			return int64(len(body)), nil
		}))
	}
	b.addResult(b.runFixed("sqlite", "sqlite/query index range (large, 50 rows)", 8, b.scaleN(25, 5), func(ctx context.Context, w, i int) (int64, error) {
		status, body, err := b.client.sqliteQuery(ctx, b.shellBase, b.fullToken, "bench", "/crm/large.sqlite", "SELECT id, name, email, stage FROM contacts WHERE stage = ? ORDER BY id LIMIT 50", []any{"customer"}, 0, "")
		if err != nil {
			return 0, err
		}
		if err := httpStatusError("sqlite index range", status, body); err != nil {
			return 0, err
		}
		return int64(len(body)), nil
	}))
	b.addResult(b.runFixed("sqlite", "sqlite/query full aggregate (large)", 4, b.scaleN(10, 2), func(ctx context.Context, w, i int) (int64, error) {
		status, body, err := b.client.sqliteQuery(ctx, b.shellBase, b.fullToken, "bench", "/crm/large.sqlite", "SELECT stage, count(*) AS n, avg(score) AS avg_score FROM contacts GROUP BY stage", nil, 0, "")
		if err != nil {
			return 0, err
		}
		if err := httpStatusError("sqlite aggregate", status, body); err != nil {
			return 0, err
		}
		return int64(len(body)), nil
	}))
	b.addResult(b.runFixed("sqlite", "sqlite/query 500 rows (large)", 4, b.scaleN(15, 3), func(ctx context.Context, w, i int) (int64, error) {
		status, body, err := b.client.sqliteQuery(ctx, b.shellBase, b.fullToken, "bench", "/crm/large.sqlite", "SELECT * FROM contacts ORDER BY id LIMIT 500", nil, 500, "")
		if err != nil {
			return 0, err
		}
		if err := httpStatusError("sqlite 500 rows", status, body); err != nil {
			return 0, err
		}
		return int64(len(body)), nil
	}))
	schemaURL := qpath("/api/fs/sqlite/schema", map[string]string{"bucket": "bench", "path": "/crm/large.sqlite"})
	b.addResult(b.runFixed("sqlite", "sqlite/schema (large)", 4, b.scaleN(15, 3), func(ctx context.Context, w, i int) (int64, error) {
		status, body, err := b.client.get(ctx, b.shellBase, schemaURL, b.fullToken)
		if err != nil {
			return 0, err
		}
		if err := httpStatusError("sqlite schema", status, body); err != nil {
			return 0, err
		}
		return int64(len(body)), nil
	}))

	execUpdate := func(dbLabel, path string, rows, workers, reps int) Result {
		return b.runFixed("sqlite", fmt.Sprintf("sqlite/exec update %s %dw", dbLabel, workers), workers, b.scaleN(reps, maxInt(1, reps/5)), func(ctx context.Context, w, i int) (int64, error) {
			id := 1 + (w*37+i*13)%rows
			status, body, err := b.client.sqliteExec(ctx, b.shellBase, b.fullToken, "bench", path, "UPDATE contacts SET score = (score + 1) % 100, version = version + 1 WHERE id = ?", []any{id}, false, nil)
			if err != nil {
				return 0, err
			}
			if err := httpStatusError("sqlite exec update", status, body); err != nil {
				return 0, err
			}
			return int64(len(body)), nil
		})
	}
	b.addResult(execUpdate("small", "/crm/small.sqlite", 1000, 1, 30))
	b.addResult(execUpdate("medium", "/crm/medium.sqlite", 20000, 1, 20))
	b.addResult(execUpdate("large", "/crm/large.sqlite", 100000, 1, 20))
	b.addResult(execUpdate("large", "/crm/large.sqlite", 100000, 4, 10))

	batchStmts := make([]sqlStmt, 0, 50)
	for j := 0; j < 50; j++ {
		batchStmts = append(batchStmts, sqlStmt{SQL: "UPDATE contacts SET score = (score + 1) % 100, version = version + 1 WHERE id = ?", Params: []any{1 + (j*97)%100000}})
	}
	b.addResult(b.runFixed("sqlite", "sqlite/batch 50 updates (large)", 1, b.scaleN(10, 3), func(ctx context.Context, w, i int) (int64, error) {
		status, body, err := b.client.sqliteBatch(ctx, b.shellBase, b.fullToken, "bench", "/crm/large.sqlite", batchStmts, false, nil)
		if err != nil {
			return 0, err
		}
		if err := httpStatusError("sqlite batch", status, body); err != nil {
			return 0, err
		}
		return int64(len(body)), nil
	}))

	b.addResult(b.runFixed("sqlite", "sqlite/concurrent writers same DB medium 16w", 16, b.scaleN(5, 2), func(ctx context.Context, w, i int) (int64, error) {
		id := 1 + (w*53+i*11)%20000
		status, body, err := b.client.sqliteExec(ctx, b.shellBase, b.fullToken, "bench", "/crm/medium.sqlite", "UPDATE contacts SET score = (score + 1) % 100, version = version + 1 WHERE id = ?", []any{id}, false, nil)
		if err != nil {
			return 0, err
		}
		if err := httpStatusError("sqlite concurrent same", status, body); err != nil {
			return 0, err
		}
		return int64(len(body)), nil
	}))
	b.addResult(b.runFixed("sqlite", "sqlite/writers 2 DBs same bucket 16w", 16, b.scaleN(5, 2), func(ctx context.Context, w, i int) (int64, error) {
		path := "/crm/medium.sqlite"
		if w%2 == 1 {
			path = "/crm/medium2.sqlite"
		}
		id := 1 + (w*53+i*11)%20000
		status, body, err := b.client.sqliteExec(ctx, b.shellBase, b.fullToken, "bench", path, "UPDATE contacts SET score = (score + 1) % 100, version = version + 1 WHERE id = ?", []any{id}, false, nil)
		if err != nil {
			return 0, err
		}
		if err := httpStatusError("sqlite 2db same bucket", status, body); err != nil {
			return 0, err
		}
		return int64(len(body)), nil
	}))
	b.addResult(b.runFixed("sqlite", "sqlite/writers 2 DBs across buckets 16w", 16, b.scaleN(5, 2), func(ctx context.Context, w, i int) (int64, error) {
		bucket, path := "bench", "/crm/medium.sqlite"
		if w%2 == 1 {
			bucket, path = "bench2", "/crm/other.sqlite"
		}
		id := 1 + (w*53+i*11)%20000
		status, body, err := b.client.sqliteExec(ctx, b.shellBase, b.fullToken, bucket, path, "UPDATE contacts SET score = (score + 1) % 100, version = version + 1 WHERE id = ?", []any{id}, false, nil)
		if err != nil {
			return 0, err
		}
		if err := httpStatusError("sqlite 2db buckets", status, body); err != nil {
			return 0, err
		}
		return int64(len(body)), nil
	}))

	// Concurrent readers and writers on the large DB for a short timed window.
	dur := b.timedDuration(4 * time.Second)
	readerCh := make(chan Result, 1)
	writerCh := make(chan Result, 1)
	go func() {
		readerCh <- b.runTimed("sqlite", "sqlite/readers during writers (8r+2w, large)", 8, dur, func(ctx context.Context, w, i int) (int64, error) {
			id := 1 + (w*131+i*17)%100000
			status, body, err := b.client.sqliteQuery(ctx, b.shellBase, b.fullToken, "bench", "/crm/large.sqlite", "SELECT * FROM contacts WHERE id = ?", []any{id}, 0, "")
			if err != nil {
				return 0, err
			}
			if err := httpStatusError("sqlite read during write", status, body); err != nil {
				return 0, err
			}
			return int64(len(body)), nil
		})
	}()
	go func() {
		writerCh <- b.runTimed("sqlite", "sqlite/writers during readers (2w+8r, large)", 2, dur, func(ctx context.Context, w, i int) (int64, error) {
			id := 1 + (w*37+i*13)%100000
			status, body, err := b.client.sqliteExec(ctx, b.shellBase, b.fullToken, "bench", "/crm/large.sqlite", "UPDATE contacts SET score = (score + 1) % 100, version = version + 1 WHERE id = ?", []any{id}, false, nil)
			if err != nil {
				return 0, err
			}
			if err := httpStatusError("sqlite write during read", status, body); err != nil {
				return 0, err
			}
			return int64(len(body)), nil
		})
	}()
	b.addResult(<-readerCh)
	b.addResult(<-writerCh)
}

func (b *Bench) runMixed() {
	dur := b.timedDuration(5 * time.Second)
	small := makePattern(4096, 21)
	writePayload := makePattern(1024, 22)
	listPath := qpath("/api/fs/list", map[string]string{"bucket": "bench", "path": "/files/many"})
	statPath := qpath("/api/fs/stat", map[string]string{"bucket": "bench", "path": "/files/small.txt"})
	mcpStatBody, _ := mcpBody("tools/call", map[string]any{"name": "stat", "arguments": map[string]any{"bucket": "bench", "path": "/files/small.txt"}})
	mixedFn := func(ctx context.Context, w, i int) (int64, error) {
		op := i % 10
		switch {
		case op <= 2:
			status, data, err := b.client.getFile(ctx, b.shellBase, b.fullToken, "bench", "/files/small.txt")
			if err != nil {
				return 0, err
			}
			if err := httpStatusError("mixed get", status, data); err != nil {
				return 0, err
			}
			if len(data) != len(small) {
				return 0, fmt.Errorf("mixed get short read")
			}
			return int64(len(data)), nil
		case op == 3:
			status, body, err := b.client.get(ctx, b.shellBase, listPath, b.fullToken)
			if err != nil {
				return 0, err
			}
			if err := httpStatusError("mixed list", status, body); err != nil {
				return 0, err
			}
			return int64(len(body)), nil
		case op == 4:
			status, body, err := b.client.get(ctx, b.shellBase, statPath, b.fullToken)
			if err != nil {
				return 0, err
			}
			if err := httpStatusError("mixed stat", status, body); err != nil {
				return 0, err
			}
			return int64(len(body)), nil
		case op == 5 || op == 6:
			id := 1 + (w*131+i*17)%20000
			status, body, err := b.client.sqliteQuery(ctx, b.shellBase, b.fullToken, "bench", "/crm/medium.sqlite", "SELECT * FROM contacts WHERE id = ?", []any{id}, 0, "")
			if err != nil {
				return 0, err
			}
			if err := httpStatusError("mixed sqlite", status, body); err != nil {
				return 0, err
			}
			return int64(len(body)), nil
		case op == 7 || op == 8:
			path := fmt.Sprintf("/mixed/w%d-i%d.txt", w, i)
			status, body, err := b.client.putFile(ctx, b.shellBase, b.fullToken, "bench", path, writePayload, nil)
			if err != nil {
				return 0, err
			}
			if err := httpStatusError("mixed put", status, body); err != nil {
				return 0, err
			}
			return int64(len(writePayload)), nil
		default:
			status, _, body, err := b.client.doRaw(ctx, http.MethodPost, b.shellBase+"/mcp", b.fullToken, mcpStatBody, map[string]string{"Content-Type": "application/json"})
			if err != nil {
				return 0, err
			}
			if err := httpStatusError("mixed mcp", status, body); err != nil {
				return 0, err
			}
			if err := checkMCPErrorFast(body); err != nil {
				return 0, err
			}
			return int64(len(body)), nil
		}
	}
	b.addResult(b.runTimed("mixed", "mixed fs+sqlite+mcp W=1", 1, dur, mixedFn))
	b.addResult(b.runTimed("mixed", "mixed fs+sqlite+mcp W=8", 8, dur, mixedFn))
	b.addResult(b.runTimed("mixed", "mixed fs+sqlite+mcp W=32", 32, dur, mixedFn))
}

func checkMCPErrorFast(body []byte) error {
	// Fast check for tool-level errors without a full struct decode on the hot path.
	if !containsBytes(body, []byte(`"isError":true`)) && !containsBytes(body, []byte(`"error":{`)) {
		return nil
	}
	return checkMCPResponse(body)
}

func containsBytes(b, sub []byte) bool {
	return len(sub) == 0 || (len(b) >= len(sub) && indexBytes(b, sub) >= 0)
}

func indexBytes(b, sub []byte) int {
	for i := 0; i+len(sub) <= len(b); i++ {
		match := true
		for j := range sub {
			if b[i+j] != sub[j] {
				match = false
				break
			}
		}
		if match {
			return i
		}
	}
	return -1
}

func (b *Bench) scaleN(full, quick int) int {
	if b.quick {
		if quick < 1 {
			return 1
		}
		return quick
	}
	if full < 1 {
		return 1
	}
	return full
}

func (b *Bench) timedDuration(full time.Duration) time.Duration {
	if b.quick {
		d := full / 4
		if d < 500*time.Millisecond {
			return 500 * time.Millisecond
		}
		return d
	}
	return full
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
