package main

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"time"
)

type LatencyStats struct {
	Min  float64 `json:"minMs"`
	Mean float64 `json:"meanMs"`
	P50  float64 `json:"p50Ms"`
	P95  float64 `json:"p95Ms"`
	P99  float64 `json:"p99Ms"`
	Max  float64 `json:"maxMs"`
}

type Result struct {
	Group        string       `json:"group"`
	Name         string       `json:"name"`
	Workers      int          `json:"workers"`
	Requests     int          `json:"requests"`
	Errors       int          `json:"errors"`
	WallSeconds  float64      `json:"wallSeconds"`
	RPS          float64      `json:"rps"`
	Bytes        int64        `json:"bytes"`
	MBps         float64      `json:"mbps,omitempty"`
	Latency      LatencyStats `json:"latencyMs"`
	CPUSeconds   float64      `json:"cpuSeconds,omitempty"`
	CPUCores     float64      `json:"cpuCores,omitempty"`
	PeakRSSMB    float64      `json:"peakRssMb,omitempty"`
	ErrorSamples []string     `json:"errorSamples,omitempty"`
	Notes        string       `json:"notes,omitempty"`
}

type Probe struct {
	Group     string  `json:"group"`
	Name      string  `json:"name"`
	Pass      bool    `json:"pass"`
	Expected  string  `json:"expected"`
	Status    int     `json:"status,omitempty"`
	ElapsedMs float64 `json:"elapsedMs"`
	Detail    string  `json:"detail,omitempty"`
}

type probeOutcome struct {
	status int
	pass   bool
	detail string
}

type sample struct {
	latency time.Duration
	bytes   int64
	errMsg  string
}

type runnerFunc func(ctx context.Context, worker, iter int) (int64, error)

const maxErrorSamples = 8

func (b *Bench) runFixed(group, name string, workers, perWorker int, fn runnerFunc) Result {
	if workers <= 0 {
		workers = 1
	}
	if perWorker <= 0 {
		perWorker = 1
	}
	start := time.Now()
	mark := b.monitor.Mark()
	all := make([][]sample, workers)
	errs := make([]string, 0)
	var errMu sync.Mutex
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			local := make([]sample, 0, perWorker)
			for i := 0; i < perWorker; i++ {
				t0 := time.Now()
				n, err := fn(context.Background(), w, i)
				s := sample{latency: time.Since(t0), bytes: n}
				if err != nil {
					s.errMsg = err.Error()
					errMu.Lock()
					if len(errs) < maxErrorSamples {
						errs = append(errs, err.Error())
					}
					errMu.Unlock()
				}
				local = append(local, s)
			}
			all[w] = local
		}(w)
	}
	wg.Wait()
	wall := time.Since(start)
	res := buildResult(group, name, workers, all, errs, wall, start, b.monitor.Since(mark), &mark)
	return res
}

func (b *Bench) runTimed(group, name string, workers int, duration time.Duration, fn runnerFunc) Result {
	if workers <= 0 {
		workers = 1
	}
	start := time.Now()
	mark := b.monitor.Mark()
	deadline := start.Add(duration)
	all := make([][]sample, workers)
	errs := make([]string, 0)
	var errMu sync.Mutex
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			local := make([]sample, 0, 64)
			for i := 0; time.Now().Before(deadline); i++ {
				t0 := time.Now()
				n, err := fn(context.Background(), w, i)
				s := sample{latency: time.Since(t0), bytes: n}
				if err != nil {
					s.errMsg = err.Error()
					errMu.Lock()
					if len(errs) < maxErrorSamples {
						errs = append(errs, err.Error())
					}
					errMu.Unlock()
				}
				local = append(local, s)
			}
			all[w] = local
		}(w)
	}
	wg.Wait()
	wall := time.Since(start)
	return buildResult(group, name, workers, all, errs, wall, start, b.monitor.Since(mark), &mark)
}

func buildResult(group, name string, workers int, all [][]sample, errs []string, wall time.Duration, start time.Time, end monitorMark, begin *monitorMark) Result {
	total := 0
	errCount := 0
	var bytes int64
	lats := make([]time.Duration, 0, 256)
	for _, local := range all {
		total += len(local)
		for _, s := range local {
			lats = append(lats, s.latency)
			bytes += s.bytes
			if s.errMsg != "" {
				errCount++
			}
		}
	}
	res := Result{
		Group:        group,
		Name:         name,
		Workers:      workers,
		Requests:     total,
		Errors:       errCount,
		WallSeconds:  wall.Seconds(),
		Bytes:        bytes,
		ErrorSamples: errs,
	}
	if wall > 0 {
		res.RPS = float64(total) / wall.Seconds()
		if bytes > 0 {
			res.MBps = float64(bytes) / wall.Seconds() / 1e6
		}
	}
	res.Latency = latencyStats(lats)
	res.CPUSeconds = end.cpuSeconds - begin.cpuSeconds
	if res.CPUSeconds < 0 {
		res.CPUSeconds = 0
	}
	if wall > 0 {
		res.CPUCores = res.CPUSeconds / wall.Seconds()
	}
	res.PeakRSSMB = float64(end.peakRSSBytes) / (1 << 20)
	return res
}

func latencyStats(lats []time.Duration) LatencyStats {
	if len(lats) == 0 {
		return LatencyStats{}
	}
	sorted := append([]time.Duration(nil), lats...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	var sum time.Duration
	for _, l := range sorted {
		sum += l
	}
	return LatencyStats{
		Min:  ms(sorted[0]),
		Mean: float64(sum) / float64(len(sorted)) / float64(time.Millisecond),
		P50:  percentileMs(sorted, 0.50),
		P95:  percentileMs(sorted, 0.95),
		P99:  percentileMs(sorted, 0.99),
		Max:  ms(sorted[len(sorted)-1]),
	}
}

func percentileMs(sorted []time.Duration, p float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	idx := int(math.Ceil(p*float64(len(sorted)))) - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(sorted) {
		idx = len(sorted) - 1
	}
	return ms(sorted[idx])
}

func ms(d time.Duration) float64 {
	return float64(d) / float64(time.Millisecond)
}

// singleResult builds a Result from an already-collected set of latencies,
// used for scenarios whose work is not a uniform worker loop (SSE fanout,
// history commits, etc.).
func (b *Bench) singleResult(group, name string, workers int, samples []sample, wall time.Duration, start time.Time, begin monitorMark, notes string) Result {
	errs := make([]string, 0)
	all := make([][]sample, 0, 1)
	local := make([]sample, 0, len(samples))
	local = append(local, samples...)
	for _, s := range samples {
		if s.errMsg != "" && len(errs) < maxErrorSamples {
			errs = append(errs, s.errMsg)
		}
	}
	all = append(all, local)
	res := buildResult(group, name, workers, all, errs, wall, start, b.monitor.Since(begin), &begin)
	res.Notes = strings.TrimSpace(notes)
	return res
}

func (b *Bench) addResult(r Result) {
	b.results = append(b.results, r)
	logProgress("bench %-56s req=%-6d err=%-4d rps=%-9.1f p50=%-8.2f p95=%-8.2f p99=%-8.2f",
		r.Name, r.Requests, r.Errors, r.RPS, r.Latency.P50, r.Latency.P95, r.Latency.P99)
}

func (b *Bench) probe(group, name, expected string, fn func() probeOutcome) {
	start := time.Now()
	out := fn()
	elapsed := ms(time.Since(start))
	p := Probe{
		Group:     group,
		Name:      name,
		Pass:      out.pass,
		Expected:  expected,
		Status:    out.status,
		ElapsedMs: round3(elapsed),
		Detail:    truncate(strings.TrimSpace(out.detail), 500),
	}
	b.probes = append(b.probes, p)
	state := "PASS"
	if !p.Pass {
		state = "FAIL"
	}
	logProgress("probe %-56s %s status=%d %.1fms %s", name, state, p.Status, elapsed, truncate(p.Detail, 100))
}

func round3(v float64) float64 {
	return math.Round(v*1000) / 1000
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}

func truncate(s string, n int) string {
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

func formatMs(v float64) string {
	switch {
	case v == 0:
		return "0"
	case v < 1:
		return fmt.Sprintf("%.3f", v)
	case v < 100:
		return fmt.Sprintf("%.2f", v)
	default:
		return fmt.Sprintf("%.1f", v)
	}
}
