package hostinfo

import (
	"os"
	"path/filepath"
	"testing"
)

func writeFixture(t *testing.T, root, rel, content string) {
	t.Helper()
	path := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestParseCPUStat(t *testing.T) {
	// user nice system idle iowait irq softirq steal guest guest_nice
	idle, total, ok := parseCPUStat("cpu  100 0 100 800 100 5 5 0 0 0\ncpu0 50 0 50 400 50 2 2 0 0 0\n")
	if !ok {
		t.Fatal("parseCPUStat rejected an aggregate line")
	}
	// iowait counts as idle, so the idle figure is 800 + 100 and the total is every
	// field on the aggregate line only; the cpu0 row must not be double counted.
	if idle != 900 || total != 1110 {
		t.Fatalf("parseCPUStat = idle %d total %d, want 900 and 1110", idle, total)
	}
	if _, _, ok := parseCPUStat("intr 12345\n"); ok {
		t.Fatal("parseCPUStat accepted a line that is not the aggregate cpu row")
	}
	if _, _, ok := parseCPUStat(""); ok {
		t.Fatal("parseCPUStat accepted an unreadable /proc/stat")
	}
}

func TestParseMemInfo(t *testing.T) {
	total, avail := parseMemInfo("MemTotal:       16384000 kB\nMemFree:         1024000 kB\nMemAvailable:    8192000 kB\nBuffers:          512000 kB\nCached:          4096000 kB\n")
	if total != 16384000 || avail != 8192000 {
		t.Fatalf("parseMemInfo = %d/%d, want 16384000/8192000", total, avail)
	}
	// A kernel without MemAvailable is reconstructed the way the kernel itself
	// reports it; reading only MemFree would call a well cached box nearly full.
	total, avail = parseMemInfo("MemTotal:       8192000 kB\nMemFree:         512000 kB\nBuffers:         256000 kB\nCached:         2048000 kB\n")
	if total != 8192000 || avail != 2816000 {
		t.Fatalf("parseMemInfo fallback = %d/%d, want 8192000/2816000", total, avail)
	}
	if total, avail := parseMemInfo(""); total != 0 || avail != 0 {
		t.Fatalf("parseMemInfo on unreadable input = %d/%d, want zeros", total, avail)
	}
}

func TestParseLoadAvgAndUptime(t *testing.T) {
	load := parseLoadAvg("0.52 0.47 0.41 1/234 98765\n")
	if load != [3]float64{0.52, 0.47, 0.41} {
		t.Fatalf("parseLoadAvg = %v", load)
	}
	if got := parseLoadAvg(""); got != [3]float64{} {
		t.Fatalf("parseLoadAvg on empty input = %v, want zeros", got)
	}
	up, ok := parseUptime("3600.42 12345.67\n")
	if !ok || up != 3600.42 {
		t.Fatalf("parseUptime = %v %v, want 3600.42 true", up, ok)
	}
	if up, ok := parseUptime(""); up != 0 || ok {
		t.Fatalf("parseUptime on empty input = %v %v, want 0 false", up, ok)
	}
}

// The sampler is the part that cannot be tested against the build host: a Windows
// CI box has no /proc, so the fixture root is what proves the arithmetic and the
// "no sensor" behaviour.
func TestSamplerFromFixture(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, "proc/sys/kernel/hostname", "zephyr-hifi\n")
	writeFixture(t, root, "proc/stat", "cpu  100 0 100 800 100 5 5 0 0 0\n")
	writeFixture(t, root, "proc/meminfo", "MemTotal:       16384000 kB\nMemFree:         1024000 kB\nMemAvailable:    8192000 kB\nBuffers:          512000 kB\nCached:          4096000 kB\n")
	writeFixture(t, root, "proc/loadavg", "0.52 0.47 0.41 1/234 98765\n")
	writeFixture(t, root, "proc/uptime", "86400.10 302400.00\n")
	writeFixture(t, root, "etc/os-release", "# comment\nPRETTY_NAME=\"Debian GNU/Linux 12 (bookworm)\"\nNAME=Debian\nID=debian\nVERSION_ID=\"12\"\nVERSION_CODENAME=bookworm\n")
	writeFixture(t, root, "sys/class/thermal/thermal_zone0/temp", "48500\n")
	writeFixture(t, root, "sys/class/thermal/thermal_zone1/temp", "55123\n")

	s := NewSampler(root)
	first := s.Sample()
	// Nothing has been watched yet, so the honest answer about usage is zero. The
	// console must not read this as an idle machine, which is why collected_at is
	// part of the payload rather than an assumption.
	if first.CPUPercent != 0 {
		t.Fatalf("first sample cpu = %v, want 0 before any interval was watched", first.CPUPercent)
	}
	if first.Hostname != "zephyr-hifi" {
		t.Fatalf("hostname = %q", first.Hostname)
	}
	if first.Cores < 1 {
		t.Fatalf("cores = %d", first.Cores)
	}
	if first.CollectedAt < 1700000000 {
		t.Fatalf("collected_at = %d", first.CollectedAt)
	}
	// KB to MB, and used is total minus available: the 16 GB fixture with 8 GB
	// available is a half full machine, not a 15 GB one.
	if first.MemTotalMB != 16000 || first.MemUsedMB != 8000 {
		t.Fatalf("memory = %v/%v MB, want 8000 used of 16000 total", first.MemUsedMB, first.MemTotalMB)
	}
	if first.MemPercent < 49.9 || first.MemPercent > 50.1 {
		t.Fatalf("memory percent = %v, want about 50", first.MemPercent)
	}
	if first.Load != [3]float64{0.52, 0.47, 0.41} {
		t.Fatalf("load = %v", first.Load)
	}
	if first.UptimeSec != 86400.10 {
		t.Fatalf("uptime = %v", first.UptimeSec)
	}
	// The hottest sensor, not the first one listed: an operator asking "is this box
	// running hot" means the package that would throttle.
	if first.TempC != 55.123 {
		t.Fatalf("temp = %v, want the hottest zone at 55.123", first.TempC)
	}
	if first.DistroID != "debian" || first.DistroVersion != "12" || first.DistroCodename != "bookworm" {
		t.Fatalf("distro fields = %q %q %q", first.DistroID, first.DistroVersion, first.DistroCodename)
	}

	// Half the interval idle out of a thousand extra ticks is 20 % busy.
	writeFixture(t, root, "proc/stat", "cpu  200 0 200 1600 100 5 5 0 0 0\n")
	second := s.Sample()
	if second.CPUPercent < 19.9 || second.CPUPercent > 20.1 {
		t.Fatalf("second sample cpu = %v, want about 20", second.CPUPercent)
	}
}

func TestSamplerTemperatureFallbacks(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, "proc/stat", "cpu  1 1 1 1 1 1 1 1 1 1\n")
	writeFixture(t, root, "sys/class/hwmon/hwmon0/temp1_input", "61000\n")
	writeFixture(t, root, "sys/class/hwmon/hwmon0/temp2_input", "not a number\n")
	if got := NewSampler(root).Sample().TempC; got != 61 {
		t.Fatalf("hwmon fallback temp = %v, want 61", got)
	}

	// A machine with no exposed sensor reads zero, which the console renders as
	// "not detected". Reporting 0 °C as a measurement would be a lie of the same
	// shape as reporting an idle CPU before watching one.
	if got := NewSampler(t.TempDir()).Sample().TempC; got != 0 {
		t.Fatalf("sensorless temp = %v, want 0", got)
	}
}
