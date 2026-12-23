// Live resource usage of the machine running the server. A terminal reports these
// numbers about itself in its heartbeat; the host has no agent to ask, so this file
// is where the server reads its own /proc and /sys. Every parser is a pure function
// over file contents — the same shape the terminal-side collector uses — so a fixture
// test pins the arithmetic on any build platform, including the Windows host where
// none of these files exist.
package hostinfo

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Stats is one point-in-time read of the machine. Fields a platform cannot expose
// stay zero, which the console renders as "未检测到" rather than as an idle machine:
// a missing temperature and a 0 °C sensor are not the same claim.
type Stats struct {
	Hostname       string     `json:"hostname"`
	Arch           string     `json:"arch"`
	Cores          int        `json:"cores"`
	CPUPercent     float64    `json:"cpu_percent"`
	MemTotalMB     float64    `json:"mem_total_mb"`
	MemUsedMB      float64    `json:"mem_used_mb"`
	MemPercent     float64    `json:"mem_percent"`
	Load           [3]float64 `json:"load"`
	UptimeSec      float64    `json:"uptime_sec"`
	TempC          float64    `json:"temp_c"`
	DistroID       string     `json:"distro_id,omitempty"`
	DistroVersion  string     `json:"distro_version,omitempty"`
	DistroCodename string     `json:"distro_codename,omitempty"`
	// CollectedAt is when the sample was taken, so a caller that caches the read
	// can say how stale it is instead of presenting a number as current.
	CollectedAt int64 `json:"collected_at"`
}

// Sampler reads /proc and /sys under one root. CPU usage is a delta between two
// samples of /proc/stat, so the first Sample of a process reports zero and every
// later one reports the interval it actually watched.
type Sampler struct {
	root string

	mu        sync.Mutex
	prevIdle  uint64
	prevTotal uint64
	hasPrev   bool
}

// liveSampler is the process-wide reader. Sharing it matters: the heartbeat and a
// console read would otherwise each report the interval since their own first
// sample, and two callers of the same machine would show different CPU numbers.
var liveSampler = &Sampler{root: "/"}

// Sample reads the running machine. Safe to call from any goroutine.
func Sample() Stats { return liveSampler.sample() }

// NewSampler returns a reader rooted somewhere else, for tests that hand a
// fixture directory instead of the real /proc.
func NewSampler(root string) *Sampler { return &Sampler{root: root} }

// Sample gathers one snapshot from this sampler's root.
func (s *Sampler) Sample() Stats { return s.sample() }

func (s *Sampler) sample() Stats {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := Stats{
		Hostname:    s.hostname(),
		Arch:        runtime.GOARCH,
		Cores:       runtime.NumCPU(),
		CollectedAt: time.Now().Unix(),
	}
	if idle, total, ok := parseCPUStat(s.read("proc/stat")); ok {
		if s.hasPrev && total > s.prevTotal {
			dTotal := total - s.prevTotal
			dIdle := idle - s.prevIdle
			if dIdle < 0 {
				dIdle = 0
			}
			st.CPUPercent = 100 * float64(dTotal-dIdle) / float64(dTotal)
		}
		s.prevIdle, s.prevTotal, s.hasPrev = idle, total, true
	}
	total, avail := parseMemInfo(s.read("proc/meminfo"))
	st.MemTotalMB = float64(total) / 1024
	used := total - avail
	if used < 0 {
		used = 0
	}
	st.MemUsedMB = float64(used) / 1024
	if total > 0 {
		st.MemPercent = 100 * float64(used) / float64(total)
	}
	st.Load = parseLoadAvg(s.read("proc/loadavg"))
	st.UptimeSec, _ = parseUptime(s.read("proc/uptime"))
	st.TempC = s.temperature()
	osr := parseOSRelease(s.read("etc/os-release"))
	st.DistroID = osr.ID
	st.DistroVersion = osr.VersionID
	st.DistroCodename = osr.VersionCodename
	return st
}

func (s *Sampler) read(rel string) string {
	data, err := os.ReadFile(filepath.Join(s.root, rel))
	if err != nil {
		return ""
	}
	return string(data)
}

// hostname prefers the kernel's copy (the same file a terminal reads) and falls
// back to the C library, which is the only source on Windows.
func (s *Sampler) hostname() string {
	if name := strings.TrimSpace(s.read("proc/sys/kernel/hostname")); name != "" {
		return name
	}
	name, _ := os.Hostname()
	return name
}

// temperature is the hottest sensor the machine reports, which is what an
// operator reads as "is this box running hot". Thermal zones first, hwmon second;
// both are millidegrees C. No sensor at all is zero, and the console says so.
func (s *Sampler) temperature() float64 {
	var best float64
	found := false
	zones, _ := filepath.Glob(filepath.Join(s.root, "sys/class/thermal/thermal_zone*/temp"))
	for _, path := range zones {
		if v, ok := readMilliDeg(path); ok && (!found || v > best) {
			best, found = v, true
		}
	}
	if found {
		return best
	}
	hwmons, _ := filepath.Glob(filepath.Join(s.root, "sys/class/hwmon/hwmon*/temp*_input"))
	for _, path := range hwmons {
		if v, ok := readMilliDeg(path); ok && (!found || v > best) {
			best, found = v, true
		}
	}
	return best
}

func readMilliDeg(path string) (float64, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	n, err := strconv.ParseInt(strings.TrimSpace(string(data)), 10, 64)
	if err != nil {
		return 0, false
	}
	return float64(n) / 1000, true
}

// --- pure parsers ---

// parseCPUStat returns idle ticks and total ticks from the aggregate "cpu" line.
// iowait counts toward idle: time spent waiting on a disk is not the machine
// working, and a console that showed it as load would send the operator looking
// for a process that does not exist.
func parseCPUStat(content string) (idle, total uint64, ok bool) {
	line, _, _ := strings.Cut(content, "\n")
	if !strings.HasPrefix(line, "cpu ") && !strings.HasPrefix(line, "cpu\t") {
		return 0, 0, false
	}
	var sum uint64
	for i, field := range strings.Fields(line)[1:] {
		n, err := strconv.ParseUint(field, 10, 64)
		if err != nil {
			continue
		}
		sum += n
		if i == 3 {
			idle = n
		}
		if i == 4 {
			idle += n
		}
	}
	return idle, sum, sum > 0
}

// parseMemInfo returns MemTotal and the available amount. Older kernels have no
// MemAvailable, so the fallback reconstructs it the way the kernel does.
func parseMemInfo(content string) (totalKB, availKB uint64) {
	var free, buffers, cached uint64
	for _, line := range strings.Split(content, "\n") {
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		fields := strings.Fields(value)
		if len(fields) == 0 {
			continue
		}
		n, _ := strconv.ParseUint(fields[0], 10, 64)
		switch strings.TrimSpace(key) {
		case "MemTotal":
			totalKB = n
		case "MemAvailable":
			availKB = n
		case "MemFree":
			free = n
		case "Buffers":
			buffers = n
		case "Cached":
			cached = n
		}
	}
	if availKB == 0 {
		availKB = free + buffers + cached
	}
	return totalKB, availKB
}

func parseLoadAvg(content string) [3]float64 {
	var out [3]float64
	fields := strings.Fields(content)
	for i := 0; i < 3 && i < len(fields); i++ {
		out[i], _ = strconv.ParseFloat(fields[i], 64)
	}
	return out
}

func parseUptime(content string) (float64, bool) {
	fields := strings.Fields(content)
	if len(fields) == 0 {
		return 0, false
	}
	v, err := strconv.ParseFloat(fields[0], 64)
	return v, err == nil
}
