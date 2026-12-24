package sysinfo

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestParseCPUStat(t *testing.T) {
	idle, total, ok := parseCPUStat("cpu  100 0 50 800 20 0 0 0 0 0\ncpu0 50 0 25 400 10 0 0 0 0 0\n")
	if !ok {
		t.Fatal("expected ok")
	}
	if idle != 820 { // idle(800)+iowait(20)
		t.Fatalf("idle=%d want 820", idle)
	}
	if total != 970 {
		t.Fatalf("total=%d want 970", total)
	}
	if _, _, ok := parseCPUStat("intr 123\n"); ok {
		t.Fatal("non-cpu line must not parse")
	}
}

func TestParseMemInfo(t *testing.T) {
	total, avail := parseMemInfo("MemTotal:       2048000 kB\nMemFree:         512000 kB\nMemAvailable:   1024000 kB\n")
	if total != 2048000 || avail != 1024000 {
		t.Fatalf("total=%d avail=%d", total, avail)
	}
	// Fallback path when MemAvailable is absent.
	total, avail = parseMemInfo("MemTotal: 1000 kB\nMemFree: 200 kB\nBuffers: 100 kB\nCached: 300 kB\n")
	if total != 1000 || avail != 600 {
		t.Fatalf("fallback total=%d avail=%d", total, avail)
	}
}

func TestParseLoadAndUptime(t *testing.T) {
	l := parseLoadAvg("0.52 0.58 0.59 1/234 5678\n")
	if l[0] != 0.52 || l[2] != 0.59 {
		t.Fatalf("load=%v", l)
	}
	u, ok := parseUptime("12345.67 23456.78\n")
	if !ok || u != 12345.67 {
		t.Fatalf("uptime=%v ok=%v", u, ok)
	}
}

func TestParseOSRelease(t *testing.T) {
	got := parseOSRelease("NAME=\"Debian GNU/Linux\"\nPRETTY_NAME=\"Debian GNU/Linux 13 (trixie)\"\nID=debian\n")
	if got != "Debian GNU/Linux 13 (trixie)" {
		t.Fatalf("os-release=%q", got)
	}
}

func TestNormalizeArch(t *testing.T) {
	for in, want := range map[string]string{"amd64": "amd64", "arm64": "arm64", "arm": "armhf"} {
		if got := NormalizeArch(in); got != want {
			t.Fatalf("NormalizeArch(%s)=%s want %s", in, got, want)
		}
	}
}

// TestCollectorSample builds a fixture /proc and /sys tree and verifies a full
// sample, including CPU delta across two reads and thermal-zone temperature.
func TestCollectorSample(t *testing.T) {
	root := t.TempDir()
	write := func(rel, content string) {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("proc/stat", "cpu  100 0 50 800 20 0 0 0 0 0\n")
	write("proc/meminfo", "MemTotal: 2048000 kB\nMemAvailable: 1024000 kB\n")
	write("proc/loadavg", "0.10 0.20 0.30 1/100 1\n")
	write("proc/uptime", "3600.00 7000.00\n")
	write("proc/sys/kernel/osrelease", "6.6.31-v8+\n")
	write("proc/sys/kernel/hostname", "living-pi\n")
	write("etc/os-release", "PRETTY_NAME=\"Debian GNU/Linux 13 (trixie)\"\n")
	write("sys/class/thermal/thermal_zone0/temp", "45000\n")

	c := NewRooted(root, root)
	m := c.Sample()
	if m.CPUPercent != 0 {
		t.Fatalf("first sample cpu should be 0, got %v", m.CPUPercent)
	}
	if m.MemTotalMB != 2000 || m.MemUsedMB != 1000 || m.MemPercent != 50 {
		t.Fatalf("mem=%+v", m)
	}
	if m.TempC != 45 {
		t.Fatalf("temp=%v want 45", m.TempC)
	}
	if m.Kernel != "6.6.31-v8+" || m.Hostname != "living-pi" {
		t.Fatalf("kernel/hostname=%q %q", m.Kernel, m.Hostname)
	}
	if m.Distro != "Debian GNU/Linux 13 (trixie)" {
		t.Fatalf("distro=%q", m.Distro)
	}

	// Second sample: total 970->1170 (dTot 200), idle 820->920 (dIdle 100) -> 50%.
	write("proc/stat", "cpu  150 0 100 900 20 0 0 0 0 0\n")
	m2 := c.Sample()
	if m2.CPUPercent < 49 || m2.CPUPercent > 51 {
		t.Fatalf("second sample cpu=%v want ~50", m2.CPUPercent)
	}
}

func TestParseProcSelfStat(t *testing.T) {
	// utime=300, stime=200; comm deliberately contains a space and the parser
	// must anchor on the last ')' like the server's metrics package does.
	line := "4242 (hifi hub-agent) S 1 4242 4242 0 -1 4194560 100 0 0 0 300 200 0 0 20 0 12 0 999 12345678 5000\n"
	ticks, ok := parseProcSelfStat(line)
	if !ok || ticks != 500 {
		t.Fatalf("ticks=%d ok=%v want 500", ticks, ok)
	}
	for _, bad := range []string{"", "garbage", "4242 (x) S 1 2", "4242 (x) S 1 2 3 4 5 6 7 8 9 a b c"} {
		if _, ok := parseProcSelfStat(bad); ok {
			t.Fatalf("%q must not parse", bad)
		}
	}
}

func TestParseProcSelfStatm(t *testing.T) {
	rss, ok := parseProcSelfStatm("7000 5000 300 200 100 400 0\n")
	if !ok || rss != 5000 {
		t.Fatalf("rss=%d ok=%v want 5000", rss, ok)
	}
	if _, ok := parseProcSelfStatm("7000\n"); ok {
		t.Fatal("truncated statm must not parse")
	}
}

// TestCollectorProcessSample covers the agent's own usage: the first sample
// reports zero CPU (no delta yet), the second converts the tick delta over the
// wall time into a percentage, and RSS follows statm times the page size.
func TestCollectorProcessSample(t *testing.T) {
	root := t.TempDir()
	write := func(rel, content string) {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("proc/self/stat", "4242 (hifihub-agent) S 1 4242 4242 0 -1 4194560 100 0 0 0 300 200 0 0 20 0 12 0 999 12345678 5000\n")
	write("proc/self/statm", "7000 5000 300 200 100 400 0\n")
	c := NewRooted(root, root)
	m := c.Sample()
	if m.ProcCPUPercent != 0 {
		t.Fatalf("first process sample cpu should be 0, got %v", m.ProcCPUPercent)
	}
	wantMB := float64(5000*int64(os.Getpagesize())) / (1024 * 1024)
	if m.ProcMemMB != wantMB {
		t.Fatalf("proc mem=%v want %v", m.ProcMemMB, wantMB)
	}
	// 200 extra ticks (2 CPU-seconds at USER_HZ=100) over a pinned 2s wall delta
	// is 100% of one core.
	write("proc/self/stat", "4242 (hifihub-agent) S 1 4242 4242 0 -1 4194560 100 0 0 0 400 300 0 0 20 0 12 0 999 12345678 5000\n")
	c.prevProcTime = time.Now().Add(-2 * time.Second)
	m2 := c.Sample()
	if m2.ProcCPUPercent < 99 || m2.ProcCPUPercent > 101 {
		t.Fatalf("process cpu=%v want ~100", m2.ProcCPUPercent)
	}
}

// A platform without /proc/self leaves the process fields at zero rather than
// failing the whole sample.
func TestCollectorProcessSampleMissingProcSelf(t *testing.T) {
	root := t.TempDir()
	c := NewRooted(root, root)
	m := c.Sample()
	if m.ProcCPUPercent != 0 || m.ProcMemMB != 0 {
		t.Fatalf("expected zero process metrics, got %+v", m)
	}
}
