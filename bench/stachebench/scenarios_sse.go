package main

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"
)

func (b *Bench) runSSEBench() {
	subCounts := []int{1, 10, 50}
	if b.quick {
		subCounts = []int{1, 10}
	}
	nEvents := b.scaleN(60, 15)
	ctx := context.Background()
	for _, subs := range subCounts {
		streams := make([]*sseStream, 0, subs)
		openErr := error(nil)
		for i := 0; i < subs; i++ {
			s, err := b.client.openSSE(b.shellBase, b.fullToken, "bench", "/crm")
			if err != nil {
				openErr = err
				break
			}
			streams = append(streams, s)
		}
		if openErr != nil {
			for _, s := range streams {
				s.Close()
			}
			b.addResult(Result{
				Group:        "sse",
				Name:         fmt.Sprintf("sse/fanout %d subscribers x %d writes", subs, nEvents),
				Workers:      subs,
				Requests:     subs * nEvents,
				Errors:       subs * nEvents,
				ErrorSamples: []string{"open SSE: " + openErr.Error()},
				Notes:        "failed to open streams",
			})
			continue
		}
		start := time.Now()
		mark := b.monitor.Mark()
		prefix := fmt.Sprintf("/crm/sse-fanout-%d-", subs)
		starts := make(map[string]time.Time, nEvents)
		writeErrors := make([]string, 0)
		var maxWrite time.Duration
		for k := 0; k < nEvents; k++ {
			path := fmt.Sprintf("%s%03d.txt", prefix, k)
			t0 := time.Now()
			status, body, err := b.client.putFile(ctx, b.shellBase, b.fullToken, "bench", path, []byte("sse-payload"), nil)
			writeDur := time.Since(t0)
			if writeDur > maxWrite {
				maxWrite = writeDur
			}
			starts[fmt.Sprintf("%s%03d.txt", prefix, k)] = t0
			if err != nil {
				if len(writeErrors) < maxErrorSamples {
					writeErrors = append(writeErrors, err.Error())
				}
			} else if status != http.StatusOK {
				if len(writeErrors) < maxErrorSamples {
					writeErrors = append(writeErrors, fmt.Sprintf("write status %d: %s", status, truncate(string(body), 120)))
				}
			}
		}
		samples := make([]sample, 0, subs*nEvents)
		delivered := 0
		for _, s := range streams {
			seen := make(map[string]bool, nEvents)
			deadline := time.After(3 * time.Second)
			for len(seen) < nEvents {
				select {
				case d, ok := <-s.Events:
					if !ok {
						goto drained
					}
					if !strings.HasPrefix(d.Event.Path, prefix) {
						continue
					}
					if t0, ok := starts[d.Event.Path]; ok && !seen[d.Event.Path] {
						seen[d.Event.Path] = true
						lat := d.ReceivedAt.Sub(t0)
						if lat < 0 {
							lat = 0
						}
						samples = append(samples, sample{latency: lat})
						delivered++
					}
				case <-deadline:
					goto drained
				}
			}
		drained:
			for path := range starts {
				if !seen[path] {
					samples = append(samples, sample{errMsg: "missing event " + path})
				}
			}
		}
		wall := time.Since(start)
		notes := fmt.Sprintf("writes=%d maxWrite=%.2fms delivered=%d/%d", nEvents, ms(maxWrite), delivered, subs*nEvents)
		if len(writeErrors) > 0 {
			notes += " writeErrors=" + strings.Join(writeErrors, "; ")
		}
		res := b.singleResult("sse", fmt.Sprintf("sse/fanout %d subscribers x %d writes", subs, nEvents), subs, samples, wall, start, mark, notes)
		b.addResult(res)
		for _, s := range streams {
			s.Close()
		}
	}
}
