package main

import (
	"context"
	"fmt"
	"net/http"
	"time"
)

func (b *Bench) runSlowProbes() {
	if b.quick {
		return
	}
	// A long-running read on the large DB holds a SQLite shared lock; probe
	// whether a concurrent write succeeds or hits the 5s busy timeout.
	b.probe("slow", "writer during long read on same DB", "both 200 (writer waits for reader)", func() probeOutcome {
		readCtx, cancelRead := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancelRead()
		type readRes struct {
			status int
			body   []byte
			err    error
			dur    time.Duration
		}
		ch := make(chan readRes, 1)
		readSQL := "WITH RECURSIVE c(x) AS (SELECT count(*) FROM contacts UNION ALL SELECT x+1 FROM c WHERE x < 40000000) SELECT sum(x) FROM c"
		go func() {
			t0 := time.Now()
			status, body, err := b.client.sqliteQuery(readCtx, b.shellBase, b.fullToken, "bench", "/crm/large.sqlite", readSQL, nil, 0, "")
			ch <- readRes{status: status, body: body, err: err, dur: time.Since(t0)}
		}()
		time.Sleep(250 * time.Millisecond)
		w0 := time.Now()
		writeStatus, writeBody, writeErr := b.client.sqliteExec(context.Background(), b.shellBase, b.fullToken, "bench", "/crm/large.sqlite", "UPDATE contacts SET score = (score + 1) % 100 WHERE id = 1", nil, false, nil)
		writeDur := time.Since(w0)
		rr := <-ch
		ok := rr.err == nil && rr.status == http.StatusOK && writeErr == nil && writeStatus == http.StatusOK
		detail := fmt.Sprintf("read: status=%d err=%v dur=%.1fs; write: status=%d dur=%.2fs body=%s",
			rr.status, rr.err, rr.dur.Seconds(), writeStatus, writeDur.Seconds(), truncate(string(writeBody), 160))
		return probeOutcome{status: writeStatus, pass: ok, detail: detail}
	})

	// Query timeout is 10s; use a query that would naturally take ~14s.
	b.probe("slow", "sqlite 10s query timeout", "error response at ~10s (not >12s)", func() probeOutcome {
		runCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		sqlText := "WITH RECURSIVE c(x) AS (SELECT count(*) FROM contacts UNION ALL SELECT x+1 FROM c WHERE x < 150000000) SELECT sum(x) FROM c"
		t0 := time.Now()
		status, body, err := b.client.sqliteQuery(runCtx, b.shellBase, b.fullToken, "bench", "/crm/large.sqlite", sqlText, nil, 0, "")
		dur := time.Since(t0)
		if err != nil {
			return probeOutcome{detail: fmt.Sprintf("client error after %.2fs: %v", dur.Seconds(), err)}
		}
		ok := status >= 400 && dur <= 12*time.Second
		return probeOutcome{status: status, pass: ok, detail: fmt.Sprintf("elapsed=%.2fs body=%s", dur.Seconds(), truncate(string(body), 200))}
	})
}
