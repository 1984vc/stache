package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func (b *Bench) historyCommit(ctx context.Context, bucket, message string) (string, bool, int, []byte, error) {
	status, body, err := b.client.doJSON(ctx, b.shellBase, http.MethodPost, "/api/history/commit", b.fullToken, map[string]any{"bucket": bucket, "message": message})
	if err != nil {
		return "", false, status, nil, err
	}
	if status != 200 {
		return "", false, status, body, fmt.Errorf("history commit status %d: %s", status, truncate(string(body), 200))
	}
	var out struct {
		Committed bool   `json:"committed"`
		SHA       string `json:"sha"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return "", false, status, body, err
	}
	return out.SHA, out.Committed, status, body, nil
}

func (b *Bench) runHistoryPhase() error {
	ctx := context.Background()
	// Persistence across the server restart.
	b.probe("history", "data persists across restart", "200 file+db intact", func() probeOutcome {
		status, data, err := b.client.getFile(ctx, b.shellBase, b.fullToken, "bench", "/files/small.txt")
		if err != nil {
			return probeOutcome{detail: err.Error()}
		}
		if status != 200 || len(data) != 4096 {
			return probeOutcome{status: status, detail: fmt.Sprintf("file status=%d len=%d", status, len(data))}
		}
		qstatus, qbody, err := b.client.sqliteQuery(ctx, b.shellBase, b.fullToken, "bench", "/crm/large.sqlite", "SELECT count(*) FROM contacts", nil, 0, "")
		if err != nil {
			return probeOutcome{detail: err.Error()}
		}
		ok := qstatus == 200 && strings.Contains(string(qbody), "[100000]")
		return probeOutcome{status: qstatus, pass: ok, detail: fmt.Sprintf("file_bytes=%d db=%s", len(data), truncate(string(qbody), 120))}
	})

	// Initial history commits (seed includes ~7k files and multiple SQLite DBs).
	start := time.Now()
	mark := b.monitor.Mark()
	shaA, committed, status, body, err := b.historyCommit(ctx, "bench", "bench: initial seed")
	wall := time.Since(start)
	sampleA := sample{latency: wall}
	if err != nil || !committed || shaA == "" {
		msg := fmt.Sprintf("commit A failed status=%d err=%v body=%s", status, err, truncate(string(body), 200))
		sampleA = sample{latency: wall, errMsg: msg}
		b.addResult(b.singleResult("history", "history/commit initial seed (bench)", 1, []sample{sampleA}, wall, start, mark, msg))
		return fmt.Errorf("initial history commit failed: %s", msg)
	}
	b.addResult(b.singleResult("history", "history/commit initial seed (bench)", 1, []sample{sampleA}, wall, start, mark, "sha="+shortSHA(shaA)))

	start2 := time.Now()
	mark2 := b.monitor.Mark()
	sha2, committed2, status2, body2, err2 := b.historyCommit(ctx, "bench2", "bench2: initial seed")
	wall2 := time.Since(start2)
	sample2 := sample{latency: wall2}
	notes2 := "sha=" + shortSHA(sha2)
	if err2 != nil || !committed2 {
		sample2.errMsg = fmt.Sprintf("status=%d err=%v body=%s", status2, err2, truncate(string(body2), 160))
		notes2 = sample2.errMsg
	}
	b.addResult(b.singleResult("history", "history/commit initial seed (bench2)", 1, []sample{sample2}, wall2, start2, mark2, notes2))

	// Apply identical semantic edits to all benchmark databases, then commit once.
	updates := []struct {
		label string
		path  string
	}{
		{"small", "/crm/small.sqlite"},
		{"medium", "/crm/medium.sqlite"},
		{"large", "/crm/large.sqlite"},
	}
	for _, u := range updates {
		stmts := []sqlStmt{
			{SQL: "UPDATE contacts SET stage = 'champion', score = score + 11, version = version + 1 WHERE id IN (1, 2, 3)"},
			{SQL: "INSERT INTO contacts (name, email, company, stage, score, owner, notes) VALUES (?, ?, ?, ?, ?, ?, ?)", Params: []any{"New One " + u.label, "new1-" + u.label + "@example.com", "Company New", "lead", 42, "owner-new", "inserted by history benchmark"}},
			{SQL: "INSERT INTO contacts (name, email, company, stage, score, owner, notes) VALUES (?, ?, ?, ?, ?, ?, ?)", Params: []any{"New Two " + u.label, "new2-" + u.label + "@example.com", "Company New", "lead", 43, "owner-new", "inserted by history benchmark"}},
		}
		status, body, err := b.client.sqliteBatch(ctx, b.shellBase, b.fullToken, "bench", u.path, stmts, false, nil)
		if err != nil || status != 200 {
			return fmt.Errorf("history update %s failed: status=%d err=%v body=%s", u.label, status, err, truncate(string(body), 200))
		}
	}
	start3 := time.Now()
	mark3 := b.monitor.Mark()
	shaB, committedB, statusB, bodyB, errB := b.historyCommit(ctx, "bench", "bench: CRM semantic edits")
	wall3 := time.Since(start3)
	sampleB := sample{latency: wall3}
	notesB := "from=" + shortSHA(shaA) + " to=" + shortSHA(shaB)
	if errB != nil || !committedB || shaB == "" {
		sampleB.errMsg = fmt.Sprintf("status=%d err=%v body=%s", statusB, errB, truncate(string(bodyB), 200))
		notesB = sampleB.errMsg
		b.addResult(b.singleResult("history", "history/commit after SQLite edits", 1, []sample{sampleB}, wall3, start3, mark3, notesB))
		return fmt.Errorf("commit B failed: %s", sampleB.errMsg)
	}
	b.addResult(b.singleResult("history", "history/commit after SQLite edits", 1, []sample{sampleB}, wall3, start3, mark3, notesB))

	// --- History correctness probes ---
	b.probe("history", "sqlite_diff schema+row semantics", "200 totalChanges=10 contacts(+2,~3) audit(+5)", func() probeOutcome {
		payload := map[string]any{"bucket": "bench", "path": "/crm/large.sqlite", "from_sha": shaA, "to_sha": shaB}
		status, body, err := b.client.doJSON(ctx, b.shellBase, http.MethodPost, "/api/fs/sqlite/diff", b.fullToken, payload)
		if err != nil {
			return probeOutcome{detail: err.Error()}
		}
		var d struct {
			TotalChanges int `json:"totalChanges"`
			Tables       []struct {
				Name          string `json:"name"`
				InsertedCount int    `json:"insertedCount"`
				UpdatedCount  int    `json:"updatedCount"`
				DeletedCount  int    `json:"deletedCount"`
			} `json:"tables"`
		}
		_ = json.Unmarshal(body, &d)
		contactsOK := false
		auditOK := false
		for _, t := range d.Tables {
			if t.Name == "contacts" && t.InsertedCount == 2 && t.UpdatedCount == 3 && t.DeletedCount == 0 {
				contactsOK = true
			}
			if t.Name == "audit_log" && t.InsertedCount == 5 && t.UpdatedCount == 0 {
				auditOK = true
			}
		}
		ok := status == 200 && d.TotalChanges == 10 && contactsOK && auditOK
		return probeOutcome{status: status, pass: ok, detail: fmt.Sprintf("total=%d contactsOK=%v auditOK=%v body=%s", d.TotalChanges, contactsOK, auditOK, truncate(string(body), 180))}
	})
	b.probe("history", "historical sqlite query old value", "200 qualified", func() probeOutcome {
		status, body, err := b.client.sqliteQuery(ctx, b.shellBase, b.fullToken, "bench", "/crm/large.sqlite", "SELECT stage FROM contacts WHERE id = 1", nil, 0, shaA)
		if err != nil {
			return probeOutcome{detail: err.Error()}
		}
		ok := status == 200 && strings.Contains(string(body), "qualified") && !strings.Contains(string(body), "champion")
		return probeOutcome{status: status, pass: ok, detail: truncate(string(body), 220)}
	})
	b.probe("history", "historical sqlite schema", "200 rowCount=100000", func() probeOutcome {
		url := qpath("/api/fs/sqlite/schema", map[string]string{"bucket": "bench", "path": "/crm/large.sqlite", "sha": shaA})
		status, body, err := b.client.get(ctx, b.shellBase, url, b.fullToken)
		if err != nil {
			return probeOutcome{detail: err.Error()}
		}
		ok := status == 200 && strings.Contains(string(body), `"rowCount":100000`)
		return probeOutcome{status: status, pass: ok, detail: fmt.Sprintf("bytes=%d hasRowCount=%v", len(body), strings.Contains(string(body), `"rowCount":100000`))}
	})
	b.probe("history", "history log", "200 entries", func() probeOutcome {
		status, body, err := b.client.get(ctx, b.shellBase, "/api/history?bucket=bench&limit=10&path=/crm/large.sqlite", b.fullToken)
		if err != nil {
			return probeOutcome{detail: err.Error()}
		}
		ok := status == 200 && strings.Contains(string(body), shaA) && strings.Contains(string(body), shaB)
		return probeOutcome{status: status, pass: ok, detail: truncate(string(body), 240)}
	})
	b.probe("history", "content origin hides sqlite diff", "404", func() probeOutcome {
		status, body, err := b.client.doJSON(ctx, b.contentBase, http.MethodPost, "/api/fs/sqlite/diff", b.fullToken, map[string]any{"bucket": "bench", "path": "/crm/small.sqlite"})
		if err != nil {
			return probeOutcome{detail: err.Error()}
		}
		return probeOutcome{status: status, pass: status == 404, detail: truncate(string(body), 160)}
	})
	b.probe("history", "scoped token denied diff", "403", func() probeOutcome {
		status, body, err := b.client.doJSON(ctx, b.shellBase, http.MethodPost, "/api/fs/sqlite/diff", b.scopedToken, map[string]any{"bucket": "bench", "path": "/crm/small.sqlite"})
		if err != nil {
			return probeOutcome{detail: err.Error()}
		}
		return probeOutcome{status: status, pass: status == 403, detail: truncate(string(body), 160)}
	})

	// --- History performance ---
	for _, u := range updates {
		u := u
		payload := map[string]any{"bucket": "bench", "path": u.path, "from_sha": shaA, "to_sha": shaB}
		reps := map[string]int{"small": 5, "medium": 3, "large": 2}[u.label]
		b.addResult(b.runFixed("history", "sqlite/diff "+u.label+" (commit to commit)", 1, b.scaleN(reps, 1), func(ctx context.Context, w, i int) (int64, error) {
			status, body, err := b.client.doJSON(ctx, b.shellBase, http.MethodPost, "/api/fs/sqlite/diff", b.fullToken, payload)
			if err != nil {
				return 0, err
			}
			if err := httpStatusError("sqlite diff", status, body); err != nil {
				return 0, err
			}
			return int64(len(body)), nil
		}))
		b.addResult(b.runFixed("history", "sqlite/historical query point "+u.label, 1, b.scaleN(reps, 1), func(ctx context.Context, w, i int) (int64, error) {
			status, body, err := b.client.sqliteQuery(ctx, b.shellBase, b.fullToken, "bench", u.path, "SELECT * FROM contacts WHERE id = ?", []any{1 + w + i}, 0, shaA)
			if err != nil {
				return 0, err
			}
			if err := httpStatusError("sqlite historical query", status, body); err != nil {
				return 0, err
			}
			return int64(len(body)), nil
		}))
	}
	schemaHistURL := qpath("/api/fs/sqlite/schema", map[string]string{"bucket": "bench", "path": "/crm/large.sqlite", "sha": shaA})
	b.addResult(b.runFixed("history", "sqlite/historical schema large", 1, b.scaleN(3, 1), func(ctx context.Context, w, i int) (int64, error) {
		status, body, err := b.client.get(ctx, b.shellBase, schemaHistURL, b.fullToken)
		if err != nil {
			return 0, err
		}
		if err := httpStatusError("historical schema", status, body); err != nil {
			return 0, err
		}
		return int64(len(body)), nil
	}))
	b.addResult(b.runFixed("history", "history/log large db path", 1, b.scaleN(10, 3), func(ctx context.Context, w, i int) (int64, error) {
		status, body, err := b.client.get(ctx, b.shellBase, "/api/history?bucket=bench&limit=30&path=/crm/large.sqlite", b.fullToken)
		if err != nil {
			return 0, err
		}
		if err := httpStatusError("history log", status, body); err != nil {
			return 0, err
		}
		return int64(len(body)), nil
	}))
	b.addResult(b.runFixed("history", "history/show 1MB file", 1, b.scaleN(10, 3), func(ctx context.Context, w, i int) (int64, error) {
		url := qpath("/api/history/show", map[string]string{"bucket": "bench", "sha": shaA, "path": "/files/medium.bin"})
		status, body, err := b.client.get(ctx, b.shellBase, url, b.fullToken)
		if err != nil {
			return 0, err
		}
		if err := httpStatusError("history show", status, body); err != nil {
			return 0, err
		}
		if len(body) != 1<<20 {
			return 0, fmt.Errorf("history show: got %d bytes want %d", len(body), 1<<20)
		}
		return int64(len(body)), nil
	}))

	// Incremental commits: stage 100 small files directly on disk each round,
	// then time POST /api/history/commit (which scans/stages the whole bucket).
	commitReps := b.scaleN(3, 1)
	commitSamples := make([]sample, 0, commitReps)
	commitWallStart := time.Now()
	commitMark := b.monitor.Mark()
	commitMax := time.Duration(0)
	for rep := 0; rep < commitReps; rep++ {
		dir := filepath.Join(b.dataDir, "bench", "history", "batch", fmt.Sprintf("rep-%d", rep))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		for j := 0; j < 100; j++ {
			if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("f-%03d.txt", j)), []byte(fmt.Sprintf("history batch %d/%d %s", rep, j, strings.Repeat("x", 64))), 0o644); err != nil {
				return err
			}
		}
		t0 := time.Now()
		sha, committed, status, body, err := b.historyCommit(ctx, "bench", fmt.Sprintf("bench: incremental batch %d", rep))
		dur := time.Since(t0)
		if dur > commitMax {
			commitMax = dur
		}
		s := sample{latency: dur}
		if err != nil || !committed || sha == "" {
			s.errMsg = fmt.Sprintf("status=%d err=%v body=%s", status, err, truncate(string(body), 160))
		}
		commitSamples = append(commitSamples, s)
	}
	commitWall := time.Since(commitWallStart)
	notesCommit := fmt.Sprintf("reps=%d files_per_rep=100 maxCommit=%.1fms", commitReps, ms(commitMax))
	b.addResult(b.singleResult("history", "history/commit incremental 100 files + full scan", 1, commitSamples, commitWall, commitWallStart, commitMark, notesCommit))

	// Restore probe.
	b.probe("history", "history restore file", "200 and content restored", func() probeOutcome {
		status, body, err := b.client.putFile(ctx, b.shellBase, b.fullToken, "bench", "/probe/history.txt", []byte("v1"), nil)
		if err != nil || status != 200 {
			return probeOutcome{status: status, detail: fmt.Sprintf("put v1: err=%v body=%s", err, truncate(string(body), 160))}
		}
		shaV1, committed, status, body, err := b.historyCommit(ctx, "bench", "bench: history probe v1")
		if err != nil || !committed || shaV1 == "" {
			return probeOutcome{status: status, detail: fmt.Sprintf("commit v1: err=%v body=%s", err, truncate(string(body), 160))}
		}
		status, body, err = b.client.putFile(ctx, b.shellBase, b.fullToken, "bench", "/probe/history.txt", []byte("v2"), nil)
		if err != nil || status != 200 {
			return probeOutcome{status: status, detail: fmt.Sprintf("put v2: err=%v body=%s", err, truncate(string(body), 160))}
		}
		status, body, err = b.client.doJSON(ctx, b.shellBase, http.MethodPost, "/api/history/restore", b.fullToken, map[string]any{"bucket": "bench", "sha": shaV1, "path": "/probe/history.txt"})
		if err != nil {
			return probeOutcome{detail: err.Error()}
		}
		if status != 200 {
			return probeOutcome{status: status, detail: truncate(string(body), 200)}
		}
		gstatus, data, err := b.client.getFile(ctx, b.shellBase, b.fullToken, "bench", "/probe/history.txt")
		if err != nil {
			return probeOutcome{detail: err.Error()}
		}
		ok := gstatus == 200 && string(data) == "v1"
		return probeOutcome{status: status, pass: ok, detail: fmt.Sprintf("file_status=%d content=%q", gstatus, truncate(string(data), 40))}
	})
	return nil
}

func shortSHA(sha string) string {
	if len(sha) > 8 {
		return sha[:8]
	}
	return sha
}
