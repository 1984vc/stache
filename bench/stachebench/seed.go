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

type DatasetInfo struct {
	Bucket    string `json:"bucket"`
	Path      string `json:"path"`
	Rows      int    `json:"rows"`
	SizeBytes int64  `json:"sizeBytes"`
}

func (b *Bench) prepareData() error {
	if err := os.MkdirAll(b.dataDir, 0o755); err != nil {
		return err
	}
	for _, slug := range []string{"bench", "bench2"} {
		if _, err := runCLI(b.bin, b.dataDir, "bucket", "create",
			"--data", b.dataDir,
			"--slug", slug,
			"--title", strings.ToUpper(slug[:1])+slug[1:],
			"--admins", "admin@local,bench@example.com",
		); err != nil {
			return err
		}
	}
	if err := seedDirectFiles(b.dataDir); err != nil {
		return err
	}
	tokenSpecs := []struct {
		name, scope, bucket, prefix string
		dst                         *string
	}{
		{"bench-full", "full", "", "", &b.fullToken},
		{"bench-readonly", "read", "", "", &b.readOnlyToken},
		{"bench-crm-agent", "full", "bench", "/crm", &b.scopedToken},
		{"bench-bucket2", "full", "bench2", "", &b.bench2Token},
	}
	for _, spec := range tokenSpecs {
		args := []string{"token", "create", "--data", b.dataDir, "--email", "admin@local", "--name", spec.name, "--scope", spec.scope}
		if spec.bucket != "" {
			args = append(args, "--bucket", spec.bucket)
		}
		if spec.prefix != "" {
			args = append(args, "--prefix", spec.prefix)
		}
		out, err := runCLI(b.bin, b.dataDir, args...)
		if err != nil {
			return err
		}
		tok := strings.TrimSpace(out)
		if !strings.HasPrefix(tok, "stache_") {
			return fmt.Errorf("unexpected token output for %s: %q", spec.name, tok)
		}
		*spec.dst = tok
	}
	return nil
}

func seedDirectFiles(dataDir string) error {
	benchRoot := filepath.Join(dataDir, "bench")
	bench2Root := filepath.Join(dataDir, "bench2")
	small := makePattern(4096, 7)
	medium := makePattern(1<<20, 11)
	large := makePattern(16<<20, 13)

	writes := []struct {
		root string
		rel  string
		data []byte
	}{
		{benchRoot, "AGENTS.md", []byte("# Bench bucket rules\n\nAll benchmark agents must record an audit row for CRM writes.\n")},
		{benchRoot, "crm/AGENTS.md", []byte("# CRM bucket rules\n\nUse version columns for optimistic row updates and write atomically with sqlite_batch.\n")},
		{benchRoot, "files/small.txt", small},
		{benchRoot, "files/medium.bin", medium},
		{benchRoot, "files/large.bin", large},
		{bench2Root, "files/medium.bin", medium},
		{benchRoot, "shared/hello.md", []byte("# Shared hello\n\nPublic benchmark artifact for content-origin tests.\n")},
		{benchRoot, "shared/data.json", []byte("{\"ok\":true,\"service\":\"stache\",\"purpose\":\"benchmark\"}\n")},
	}
	for _, w := range writes {
		if err := writeSeedFile(w.root, w.rel, w.data); err != nil {
			return err
		}
	}
	// Directory listings.
	for i := 0; i < 1000; i++ {
		body := []byte(fmt.Sprintf("entry %04d: %s\n", i, strings.Repeat("listing-payload ", 14)))
		if err := writeSeedFile(benchRoot, fmt.Sprintf("files/many/file-%04d.txt", i), body); err != nil {
			return err
		}
	}
	for i := 0; i < 5000; i++ {
		body := []byte(fmt.Sprintf("entry %05d: %s\n", i, strings.Repeat("payload ", 16)))
		if err := writeSeedFile(benchRoot, fmt.Sprintf("files/many5k/file-%05d.txt", i), body); err != nil {
			return err
		}
	}
	// Search corpus.
	for i := 0; i < 1000; i++ {
		needle := "ordinary filler text for corpus searching"
		if i%100 == 0 {
			needle = "needle-in-haystack appears in this benchmark document"
		}
		body := []byte(fmt.Sprintf("# Document %04d\n\n%s\n\n%s\n", i, needle, strings.Repeat("lorem ipsum dolor sit amet consectetur adipiscing elit ", 18)))
		if err := writeSeedFile(benchRoot, fmt.Sprintf("search/doc-%04d.md", i), body); err != nil {
			return err
		}
	}
	// Pre-created files for delete/move scenarios (RefreshShares walks the whole bucket).
	oneKB := makePattern(1024, 17)
	for i := 0; i < 20; i++ {
		if err := writeSeedFile(benchRoot, fmt.Sprintf("perf/delete/del-%02d.txt", i), oneKB); err != nil {
			return err
		}
		if err := writeSeedFile(benchRoot, fmt.Sprintf("perf/move/mv-%02d.txt", i), oneKB); err != nil {
			return err
		}
	}
	return nil
}

func makePattern(n int, seed int) []byte {
	buf := make([]byte, n)
	for i := range buf {
		buf[i] = byte((i*31 + seed) % 251)
	}
	return buf
}

func writeSeedFile(root, rel string, data []byte) error {
	abs := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		return err
	}
	return os.WriteFile(abs, data, 0o644)
}

func (b *Bench) createShare() error {
	payload := map[string]any{
		"bucket": "bench",
		"path":   "/shared",
		"slug":   "bench-shared",
		"title":  "Benchmark Shared",
		"access": map[string]any{
			"public":  true,
			"members": false,
			"emails":  []string{},
			"roles":   []string{},
			"write":   false,
		},
	}
	status, body, err := b.client.doJSON(context.Background(), b.shellBase, http.MethodPost, "/api/shares", b.fullToken, payload)
	if err != nil {
		return err
	}
	if status != http.StatusCreated && status != http.StatusOK {
		return fmt.Errorf("create share: status %d: %s", status, truncate(string(body), 300))
	}
	return nil
}

func (b *Bench) seedSQLite() error {
	start := time.Now()
	specs := []DatasetInfo{
		{Bucket: "bench", Path: "/crm/small.sqlite", Rows: 1000},
		{Bucket: "bench", Path: "/crm/medium.sqlite", Rows: 20000},
		{Bucket: "bench", Path: "/crm/medium2.sqlite", Rows: 20000},
		{Bucket: "bench", Path: "/crm/large.sqlite", Rows: 100000},
		{Bucket: "bench2", Path: "/crm/other.sqlite", Rows: 20000},
	}
	for i := range specs {
		spec := &specs[i]
		if err := b.seedOneSQLite(*spec); err != nil {
			return err
		}
		abs := filepath.Join(b.dataDir, spec.Bucket, filepath.FromSlash(strings.TrimPrefix(spec.Path, "/")))
		info, err := os.Stat(abs)
		if err == nil {
			spec.SizeBytes = info.Size()
		}
		logProgress("seeded %s%s rows=%d size=%.2f MiB", spec.Bucket, spec.Path, spec.Rows, float64(spec.SizeBytes)/(1<<20))
	}
	b.datasets = specs
	logProgress("SQLite seed complete in %.2fs", time.Since(start).Seconds())
	return nil
}

func (b *Bench) seedOneSQLite(spec DatasetInfo) error {
	ctx := context.Background()
	schema := []sqlStmt{
		{SQL: `CREATE TABLE contacts (
			id INTEGER PRIMARY KEY,
			name TEXT NOT NULL,
			email TEXT NOT NULL UNIQUE,
			company TEXT,
			stage TEXT NOT NULL DEFAULT 'lead',
			score INTEGER NOT NULL DEFAULT 0,
			owner TEXT,
			notes TEXT,
			version INTEGER NOT NULL DEFAULT 1,
			created_at TEXT NOT NULL DEFAULT (datetime('now'))
		)`},
		{SQL: `CREATE INDEX idx_contacts_stage ON contacts(stage)`},
		{SQL: `CREATE INDEX idx_contacts_score ON contacts(score)`},
		{SQL: `CREATE TABLE audit_log (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			contact_id INTEGER,
			action TEXT NOT NULL,
			actor TEXT,
			via TEXT,
			at TEXT NOT NULL DEFAULT (datetime('now'))
		)`},
	}
	status, body, err := b.client.sqliteBatch(ctx, b.shellBase, b.fullToken, spec.Bucket, spec.Path, schema, true, nil)
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return fmt.Errorf("seed schema %s/%s: status %d: %s", spec.Bucket, spec.Path, status, truncate(string(body), 300))
	}
	insertSQL := fmt.Sprintf(`WITH RECURSIVE seq(x) AS (SELECT 1 UNION ALL SELECT x+1 FROM seq WHERE x < %d)
INSERT INTO contacts (name, email, company, stage, score, owner, notes, version)
SELECT 'Contact '||x,
       'contact'||x||'@example.com',
       'Company '||(x%%500),
       CASE x%%5 WHEN 0 THEN 'lead' WHEN 1 THEN 'qualified' WHEN 2 THEN 'proposal' WHEN 3 THEN 'customer' ELSE 'churned' END,
       (x*37)%%100,
       'owner'||(x%%10),
       'Notes for contact '||x||' - lorem ipsum dolor sit amet, consectetur adipiscing elit, sed do eiusmod tempor incididunt ut labore et dolore magna aliqua.',
       1
FROM seq;`, spec.Rows)
	status, body, err = b.client.sqliteExec(ctx, b.shellBase, b.fullToken, spec.Bucket, spec.Path, insertSQL, nil, false, nil)
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return fmt.Errorf("seed rows %s/%s: status %d: %s", spec.Bucket, spec.Path, status, truncate(string(body), 300))
	}
	triggers := `CREATE TRIGGER contacts_ai AFTER INSERT ON contacts BEGIN
  INSERT INTO audit_log(contact_id, action, actor, via) VALUES (NEW.id, 'insert', stache_actor(), stache_actor_via());
END;
CREATE TRIGGER contacts_au AFTER UPDATE ON contacts BEGIN
  INSERT INTO audit_log(contact_id, action, actor, via) VALUES (NEW.id, 'update', stache_actor(), stache_actor_via());
END;`
	status, body, err = b.client.sqliteExec(ctx, b.shellBase, b.fullToken, spec.Bucket, spec.Path, triggers, nil, false, nil)
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return fmt.Errorf("seed triggers %s/%s: status %d: %s", spec.Bucket, spec.Path, status, truncate(string(body), 300))
	}
	return nil
}

func (b *Bench) cleanupMainArtifacts() error {
	dirs := []string{"bench/perf", "bench/mixed", "bench/js", "bench/watch", "bench/probe", "bench/limits", "bench2/perf", "bench2/mixed", "bench2/js", "bench2/probe"}
	for _, rel := range dirs {
		if err := os.RemoveAll(filepath.Join(b.dataDir, filepath.FromSlash(rel))); err != nil {
			return err
		}
	}
	return nil
}

func mustJSON(v any) []byte {
	raw, _ := json.Marshal(v)
	return raw
}
