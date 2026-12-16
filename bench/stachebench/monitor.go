package main

import (
	"bufio"
	"fmt"
	"log"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

type monitorMark struct {
	at           time.Time
	cpuSeconds   float64
	rssBytes     uint64
	peakRSSBytes uint64
}

type monitorSample struct {
	at       time.Time
	rssBytes uint64
}

type Monitor struct {
	mu      sync.Mutex
	pid     int
	samples []monitorSample
	stop    chan struct{}
	done    chan struct{}
}

func newMonitor() *Monitor {
	m := &Monitor{
		samples: make([]monitorSample, 0, 2048),
		stop:    make(chan struct{}),
		done:    make(chan struct{}),
	}
	go m.loop()
	return m
}

func (m *Monitor) Close() {
	select {
	case <-m.stop:
	default:
		close(m.stop)
	}
	<-m.done
}

func (m *Monitor) SetPID(pid int) {
	m.mu.Lock()
	m.pid = pid
	m.samples = m.samples[:0]
	m.mu.Unlock()
}

func (m *Monitor) loop() {
	defer close(m.done)
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-m.stop:
			return
		case <-ticker.C:
			m.mu.Lock()
			pid := m.pid
			m.mu.Unlock()
			if pid <= 0 {
				continue
			}
			if _, rss, err := readProc(pid); err == nil {
				m.mu.Lock()
				m.samples = append(m.samples, monitorSample{at: time.Now(), rssBytes: rss})
				if len(m.samples) > 4096 {
					copy(m.samples, m.samples[len(m.samples)-2048:])
					m.samples = m.samples[:2048]
				}
				m.mu.Unlock()
			}
		}
	}
}

func (m *Monitor) Mark() monitorMark {
	m.mu.Lock()
	pid := m.pid
	m.mu.Unlock()
	now := time.Now()
	cpu, rss := 0.0, uint64(0)
	if pid > 0 {
		if c, r, err := readProc(pid); err == nil {
			cpu, rss = c, r
		}
	}
	return monitorMark{at: now, cpuSeconds: cpu, rssBytes: rss, peakRSSBytes: rss}
}

// Since returns an end mark carrying absolute CPU seconds (so callers can
// subtract begin.cpuSeconds) and the peak RSS observed since begin.
func (m *Monitor) Since(begin monitorMark) monitorMark {
	end := m.Mark()
	out := monitorMark{
		at:           end.at,
		cpuSeconds:   end.cpuSeconds,
		rssBytes:     end.rssBytes,
		peakRSSBytes: maxUint64(begin.rssBytes, end.rssBytes),
	}
	m.mu.Lock()
	for _, s := range m.samples {
		if s.at.After(begin.at) && !s.at.After(end.at) && s.rssBytes > out.peakRSSBytes {
			out.peakRSSBytes = s.rssBytes
		}
	}
	m.mu.Unlock()
	return out
}

func readProc(pid int) (cpuSeconds float64, rssBytes uint64, err error) {
	statRaw, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return 0, 0, err
	}
	// Fields after the last ')' start at field 3 (state); utime is field 14,
	// stime is field 15, so indices 11 and 12 after the closing parenthesis.
	s := string(statRaw)
	idx := strings.LastIndexByte(s, ')')
	if idx < 0 || idx+2 >= len(s) {
		return 0, 0, fmt.Errorf("unexpected /proc/%d/stat", pid)
	}
	fields := strings.Fields(s[idx+2:])
	if len(fields) < 13 {
		return 0, 0, fmt.Errorf("short /proc/%d/stat", pid)
	}
	utime, _ := strconv.ParseInt(fields[11], 10, 64)
	stime, _ := strconv.ParseInt(fields[12], 10, 64)
	cpuSeconds = float64(utime+stime) / 100.0

	statusRaw, err := os.Open(fmt.Sprintf("/proc/%d/status", pid))
	if err == nil {
		defer statusRaw.Close()
		sc := bufio.NewScanner(statusRaw)
		for sc.Scan() {
			line := sc.Text()
			if strings.HasPrefix(line, "VmRSS:") {
				parts := strings.Fields(line)
				if len(parts) >= 2 {
					kb, _ := strconv.ParseUint(parts[1], 10, 64)
					rssBytes = kb * 1024
				}
				break
			}
		}
	}
	return cpuSeconds, rssBytes, nil
}

func maxUint64(a, b uint64) uint64 {
	if a > b {
		return a
	}
	return b
}

func logProgress(format string, args ...any) {
	log.Printf(format, args...)
}
