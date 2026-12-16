package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

type serverProc struct {
	cmd     *exec.Cmd
	pid     int
	logPath string
	done    chan error
}

func freePort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port, nil
}

func filteredEnv(overrides map[string]string) []string {
	dropPrefixes := []string{"STACHE_", "GOOGLE_", "AUTH_"}
	dropExact := map[string]bool{
		"PUBLIC_ORIGIN": true, "CONTENT_ORIGIN": true, "ADMIN_EMAILS": true, "DEV_MODE": true, "SESSION_SECRET": true,
	}
	env := make([]string, 0, len(os.Environ())+len(overrides))
	for _, kv := range os.Environ() {
		key := kv
		if i := strings.IndexByte(kv, '='); i >= 0 {
			key = kv[:i]
		}
		skip := dropExact[key]
		for _, p := range dropPrefixes {
			if strings.HasPrefix(key, p) {
				skip = true
				break
			}
		}
		if !skip {
			env = append(env, kv)
		}
	}
	for k, v := range overrides {
		env = append(env, k+"="+v)
	}
	return env
}

func runCLI(bin, dataDir string, args ...string) (string, error) {
	cmd := exec.Command(bin, args...)
	cmd.Env = filteredEnv(map[string]string{
		"STACHE_GIT_HISTORY": "0",
		"STACHE_DATA_DIR":    dataDir,
	})
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("stache %s: %w (%s)", strings.Join(args, " "), err, truncate(stderr.String(), 300))
	}
	return strings.TrimSpace(stdout.String()), nil
}

func (b *Bench) startServer(history bool, phase string) error {
	shellPort, err := freePort()
	if err != nil {
		return err
	}
	contentPort, err := freePort()
	if err != nil {
		return err
	}
	publicOrigin := fmt.Sprintf("http://127.0.0.1:%d", shellPort)
	contentOrigin := fmt.Sprintf("http://127.0.0.1:%d", contentPort)
	historyEnv := "0"
	if history {
		historyEnv = "1"
	}
	env := filteredEnv(map[string]string{
		"ADMIN_EMAILS":          "admin@local",
		"DEV_MODE":              "1",
		"PUBLIC_ORIGIN":         publicOrigin,
		"CONTENT_ORIGIN":        contentOrigin,
		"SESSION_SECRET":        "bench-session-secret",
		"STACHE_ADMIN_TOKEN":    b.adminToken,
		"STACHE_GIT_HISTORY":    historyEnv,
		"STACHE_DATA_DIR":       b.dataDir,
		"STACHE_CONTENT_LISTEN": fmt.Sprintf("127.0.0.1:%d", contentPort),
	})
	logPath := filepath.Join(b.outDir, "server-"+phase+".log")
	logFile, err := os.Create(logPath)
	if err != nil {
		return err
	}
	cmd := exec.Command(b.bin, "serve",
		"-listen", fmt.Sprintf("127.0.0.1:%d", shellPort),
		"-content-listen", fmt.Sprintf("127.0.0.1:%d", contentPort),
		"-data", b.dataDir,
		"-public-origin", publicOrigin,
		"-content-origin", contentOrigin,
	)
	cmd.Env = env
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	if err := cmd.Start(); err != nil {
		logFile.Close()
		return fmt.Errorf("start stache: %w", err)
	}
	proc := &serverProc{
		cmd:     cmd,
		pid:     cmd.Process.Pid,
		logPath: logPath,
		done:    make(chan error, 1),
	}
	go func() { proc.done <- cmd.Wait() }()
	b.server = proc
	b.shellBase = publicOrigin
	b.contentBase = contentOrigin
	b.monitor.SetPID(proc.pid)
	logProgress("started stache phase=%s pid=%d shell=%s content=%s history=%v", phase, proc.pid, publicOrigin, contentOrigin, history)
	// Wait for health.
	ctx := context.Background()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case <-proc.done:
			logFile.Close()
			logTail := readTail(logPath, 2000)
			return fmt.Errorf("stache exited during startup: %s", logTail)
		default:
		}
		status, _, err := b.client.get(ctx, publicOrigin, "/health", "")
		if err == nil && status == http.StatusOK {
			// logFile is owned by child; parent copy can be closed.
			logFile.Close()
			return nil
		}
		time.Sleep(50 * time.Millisecond)
	}
	_ = proc.cmd.Process.Kill()
	logFile.Close()
	return fmt.Errorf("stache did not become healthy; log: %s", readTail(logPath, 2000))
}

func (b *Bench) stopServer() {
	proc := b.server
	if proc == nil {
		return
	}
	b.monitor.SetPID(0)
	_ = proc.cmd.Process.Signal(syscall.SIGTERM)
	select {
	case <-proc.done:
	case <-time.After(20 * time.Second):
		logProgress("server pid=%d did not exit after SIGTERM; killing", proc.pid)
		_ = proc.cmd.Process.Kill()
		select {
		case <-proc.done:
		case <-time.After(2 * time.Second):
		}
	}
	b.server = nil
}

func readTail(path string, max int) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	s := strings.TrimSpace(string(data))
	if len(s) > max {
		s = s[len(s)-max:]
	}
	return s
}

func dirSize(path string) (int64, error) {
	var total int64
	err := filepath.WalkDir(path, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}
		if d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		total += info.Size()
		return nil
	})
	return total, err
}
