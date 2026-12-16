package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

type Options struct {
	Bin   string
	Data  string
	Out   string
	RunID string
	Quick bool
	Keep  bool
}

type RunMeta struct {
	RunID         string        `json:"runId"`
	GeneratedAt   string        `json:"generatedAt"`
	Host          string        `json:"host"`
	GOOS          string        `json:"goos"`
	GOARCH        string        `json:"goarch"`
	GoVersion     string        `json:"goVersion"`
	StacheVersion string        `json:"stacheVersion"`
	Binary        string        `json:"binary"`
	NumCPU        int           `json:"numCpu"`
	MemTotalBytes uint64        `json:"memTotalBytes"`
	DataDir       string        `json:"dataDir"`
	DataDirBytes  int64         `json:"dataDirBytes"`
	SeedSeconds   float64       `json:"seedSeconds"`
	Quick         bool          `json:"quick"`
	Datasets      []DatasetInfo `json:"datasets"`
}

type Report struct {
	Meta    RunMeta  `json:"meta"`
	Probes  []Probe  `json:"probes"`
	Results []Result `json:"results"`
}

type Bench struct {
	opts   Options
	bin    string
	quick  bool
	outDir string

	dataDir       string
	adminToken    string
	fullToken     string
	readOnlyToken string
	scopedToken   string
	bench2Token   string

	shellBase   string
	contentBase string
	client      *Client
	monitor     *Monitor
	server      *serverProc

	results  []Result
	probes   []Probe
	datasets []DatasetInfo
	seedSecs float64
	runStart time.Time
}

func main() {
	binDefault := os.Getenv("STACHE_BENCH_BIN")
	if binDefault == "" {
		binDefault = "./stache"
	}
	bin := flag.String("bin", binDefault, "path to a built stache binary")
	data := flag.String("data", "", "empty data directory to use (default: fresh temp dir)")
	out := flag.String("out", "bench/results", "directory for Markdown/JSON reports and server logs")
	runID := flag.String("run-id", time.Now().UTC().Format("20060102-150405"), "identifier used in report filenames")
	quick := flag.Bool("quick", false, "reduced iterations and no slow timeout/lock probes")
	keep := flag.Bool("keep", false, "keep the temporary data directory after the run")
	flag.Parse()

	log.SetFlags(log.Ltime)
	log.SetPrefix("[stache-bench] ")

	absBin, err := filepath.Abs(*bin)
	if err != nil {
		log.Fatalf("resolve bin: %v", err)
	}
	if st, err := os.Stat(absBin); err != nil || st.IsDir() {
		log.Fatalf("stache binary %q not found; build it with: CGO_ENABLED=0 go build -o /tmp/opencode/stache ./cmd/stache", *bin)
	}
	outDir, err := filepath.Abs(*out)
	if err != nil {
		log.Fatalf("resolve out: %v", err)
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		log.Fatalf("mkdir out: %v", err)
	}
	dataDir := strings.TrimSpace(*data)
	if dataDir == "" {
		dataDir, err = os.MkdirTemp("", "stache-bench-data-*")
		if err != nil {
			log.Fatalf("temp data dir: %v", err)
		}
	} else {
		dataDir, err = filepath.Abs(dataDir)
		if err != nil {
			log.Fatalf("resolve data: %v", err)
		}
		if entries, err := os.ReadDir(dataDir); err == nil && len(entries) > 0 {
			log.Fatalf("data directory %s is not empty; refusing to overwrite", dataDir)
		}
		if err := os.MkdirAll(dataDir, 0o755); err != nil {
			log.Fatalf("mkdir data: %v", err)
		}
	}

	b := &Bench{
		opts: Options{
			Bin:   absBin,
			Data:  dataDir,
			Out:   outDir,
			RunID: *runID,
			Quick: *quick,
			Keep:  *keep,
		},
		bin:        absBin,
		quick:      *quick,
		outDir:     outDir,
		dataDir:    dataDir,
		adminToken: "stache-bench-admin-token-local-only",
		client:     newClient(),
		monitor:    newMonitor(),
		runStart:   time.Now().UTC(),
	}
	defer b.monitor.Close()
	defer func() {
		b.stopServer()
		if !*keep && strings.TrimSpace(*data) == "" {
			_ = os.RemoveAll(dataDir)
		} else {
			logProgress("kept data dir: %s", dataDir)
		}
	}()

	if err := b.run(); err != nil {
		log.Fatalf("benchmark failed: %v", err)
	}
}

func (b *Bench) run() error {
	logProgress("run=%s quick=%v bin=%s data=%s", b.opts.RunID, b.quick, b.bin, b.dataDir)
	if err := b.prepareData(); err != nil {
		return fmt.Errorf("prepare data: %w", err)
	}
	if err := b.startServer(false, "main"); err != nil {
		return err
	}
	if err := b.createShare(); err != nil {
		return err
	}
	seedStart := time.Now()
	if err := b.seedSQLite(); err != nil {
		return fmt.Errorf("seed sqlite: %w", err)
	}
	b.seedSecs = time.Since(seedStart).Seconds()

	if err := b.runProbesMain(); err != nil {
		return fmt.Errorf("probes: %w", err)
	}
	b.runPerfHTTP()
	b.runPerfJS()
	b.runPerfSearch()
	b.runPerfMCP()
	b.runPerfSQLite()
	b.runSSEBench()
	b.runMixed()
	b.runSlowProbes()
	b.stopServer()

	if err := b.cleanupMainArtifacts(); err != nil {
		return fmt.Errorf("cleanup main artifacts: %w", err)
	}
	if err := b.startServer(true, "history"); err != nil {
		return err
	}
	if err := b.runHistoryPhase(); err != nil {
		return fmt.Errorf("history phase: %w", err)
	}
	b.stopServer()

	if err := b.writeReports(); err != nil {
		return err
	}
	return nil
}

func (b *Bench) writeReports() error {
	dataBytes, _ := dirSize(b.dataDir)
	host, _ := os.Hostname()
	versionOut := ""
	if cmd := exec.Command(b.bin, "version"); cmd != nil {
		cmd.Env = filteredEnv(map[string]string{})
		if out, err := cmd.Output(); err == nil {
			versionOut = strings.TrimSpace(string(out))
		}
	}
	meta := RunMeta{
		RunID:         b.opts.RunID,
		GeneratedAt:   time.Now().UTC().Format(time.RFC3339),
		Host:          host,
		GOOS:          runtime.GOOS,
		GOARCH:        runtime.GOARCH,
		GoVersion:     runtime.Version(),
		StacheVersion: versionOut,
		Binary:        b.bin,
		NumCPU:        runtime.NumCPU(),
		MemTotalBytes: memTotalBytes(),
		DataDir:       b.dataDir,
		DataDirBytes:  dataBytes,
		SeedSeconds:   round2(b.seedSecs),
		Quick:         b.quick,
		Datasets:      b.datasets,
	}
	report := Report{Meta: meta, Probes: b.probes, Results: b.results}
	jsonPath := filepath.Join(b.outDir, fmt.Sprintf("bench-%s.json", b.opts.RunID))
	mdPath := filepath.Join(b.outDir, fmt.Sprintf("bench-%s.md", b.opts.RunID))
	raw, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(jsonPath, append(raw, '\n'), 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(mdPath, []byte(renderMarkdown(report)), 0o644); err != nil {
		return err
	}
	logProgress("")
	logProgress("report JSON: %s", jsonPath)
	logProgress("report MD:   %s", mdPath)
	failedProbes := 0
	for _, p := range b.probes {
		if !p.Pass {
			failedProbes++
		}
	}
	failedBench := 0
	for _, r := range b.results {
		if r.Errors > 0 {
			failedBench++
		}
	}
	logProgress("summary: probes=%d failed_probes=%d scenarios=%d scenarios_with_errors=%d",
		len(b.probes), failedProbes, len(b.results), failedBench)
	for _, p := range b.probes {
		if !p.Pass {
			logProgress("FAILED PROBE: %s — expected %s, got status=%d %s", p.Name, p.Expected, p.Status, truncate(p.Detail, 200))
		}
	}
	for _, r := range b.results {
		if r.Errors > 0 {
			logProgress("BENCH ERRORS: %s — %d/%d errors: %s", r.Name, r.Errors, r.Requests, truncate(strings.Join(r.ErrorSamples, " | "), 240))
		}
	}
	return nil
}

func memTotalBytes() uint64 {
	raw, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(line, "MemTotal:") {
			fields := strings.Fields(line)
			if len(fields) >= 2 {
				kb, _ := strconv.ParseUint(fields[1], 10, 64)
				return kb * 1024
			}
		}
	}
	return 0
}

func mdEscape(s string) string {
	s = strings.ReplaceAll(s, "|", "\\|")
	s = strings.ReplaceAll(s, "\n", " ")
	return s
}

func renderMarkdown(r Report) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "# Stache benchmark report — %s\n\n", r.Meta.RunID)
	fmt.Fprintf(&sb, "Generated: %s  \n", r.Meta.GeneratedAt)
	fmt.Fprintf(&sb, "Binary: `%s` (version `%s`)  \n", r.Meta.Binary, r.Meta.StacheVersion)
	fmt.Fprintf(&sb, "Host: %s · %s/%s · %d CPUs · %.1f GiB RAM · %s  \n", r.Meta.Host, r.Meta.GOOS, r.Meta.GOARCH, r.Meta.NumCPU, float64(r.Meta.MemTotalBytes)/(1<<30), r.Meta.GoVersion)
	fmt.Fprintf(&sb, "Profile: %s · seed: %.2fs · data dir before cleanup: %.1f MiB\n\n", profileName(r.Meta.Quick), r.Meta.SeedSeconds, float64(r.Meta.DataDirBytes)/(1<<20))

	if len(r.Meta.Datasets) > 0 {
		sb.WriteString("## Datasets\n\n")
		sb.WriteString("| Bucket | Path | Rows | Size (MiB) |\n| --- | --- | ---: | ---: |\n")
		for _, d := range r.Meta.Datasets {
			fmt.Fprintf(&sb, "| %s | `%s` | %d | %.2f |\n", d.Bucket, d.Path, d.Rows, float64(d.SizeBytes)/(1<<20))
		}
		sb.WriteString("\n")
	}

	passed, failed := 0, 0
	for _, p := range r.Probes {
		if p.Pass {
			passed++
		} else {
			failed++
		}
	}
	benchErrors := 0
	totalReq := 0
	totalErr := 0
	for _, res := range r.Results {
		totalReq += res.Requests
		totalErr += res.Errors
		if res.Errors > 0 {
			benchErrors++
		}
	}
	sb.WriteString("## Summary\n\n")
	fmt.Fprintf(&sb, "- **Correctness probes:** %d passed, **%d failed** (of %d)\n", passed, failed, len(r.Probes))
	fmt.Fprintf(&sb, "- **Benchmark scenarios:** %d scenarios, %d requests, %d request errors (%d scenarios with errors)\n", len(r.Results), totalReq, totalErr, benchErrors)
	if failed > 0 {
		sb.WriteString("\n### Failed probes\n\n")
		for _, p := range r.Probes {
			if !p.Pass {
				fmt.Fprintf(&sb, "- **%s** (%s): expected %s; got status %d — %s\n", p.Name, p.Group, p.Expected, p.Status, mdEscape(p.Detail))
			}
		}
	}
	if benchErrors > 0 {
		sb.WriteString("\n### Scenarios with request errors\n\n")
		for _, res := range r.Results {
			if res.Errors > 0 {
				fmt.Fprintf(&sb, "- **%s**: %d/%d errors — %s\n", res.Name, res.Errors, res.Requests, mdEscape(strings.Join(res.ErrorSamples, " | ")))
			}
		}
	}
	sb.WriteString("\n## Correctness and failure probes\n\n")
	sb.WriteString("| Group | Probe | Result | Expected | Status | ms | Detail |\n| --- | --- | --- | --- | ---: | ---: | --- |\n")
	for _, p := range r.Probes {
		state := "PASS"
		if !p.Pass {
			state = "**FAIL**"
		}
		fmt.Fprintf(&sb, "| %s | %s | %s | %s | %d | %.1f | %s |\n",
			p.Group, mdEscape(p.Name), state, mdEscape(p.Expected), p.Status, p.ElapsedMs, mdEscape(p.Detail))
	}
	sb.WriteString("\n## Benchmarks\n\n")
	sb.WriteString("Latency in milliseconds; MB/s is payload bytes moved per second; CPU cores = process CPU seconds / wall seconds; RSS is server peak RSS during the scenario.\n\n")
	sb.WriteString("| Group | Scenario | Workers | Req | Err | RPS | p50 | p95 | p99 | max | MB/s | CPU cores | Peak RSS MiB | Notes |\n")
	sb.WriteString("| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | --- |\n")
	for _, res := range r.Results {
		mbps := "-"
		if res.MBps > 0 {
			mbps = fmt.Sprintf("%.1f", res.MBps)
		}
		fmt.Fprintf(&sb, "| %s | %s | %d | %d | %d | %.1f | %s | %s | %s | %s | %s | %.2f | %.1f | %s |\n",
			res.Group, mdEscape(res.Name), res.Workers, res.Requests, res.Errors, res.RPS,
			formatMs(res.Latency.P50), formatMs(res.Latency.P95), formatMs(res.Latency.P99), formatMs(res.Latency.Max),
			mbps, res.CPUCores, res.PeakRSSMB, mdEscape(res.Notes))
	}
	return sb.String()
}

func profileName(quick bool) string {
	if quick {
		return "quick"
	}
	return "full"
}
