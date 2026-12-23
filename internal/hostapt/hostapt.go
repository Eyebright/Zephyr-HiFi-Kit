// Package hostapt reads the OS package state of the machine the server itself runs on.
//
// It is the read-only half of what a terminal's agent reports for os-check, measured in
// this process: which packages have a candidate ready, and whether the box wants a
// reboot. Installing anything is out of scope by construction — the service runs as an
// unprivileged user under ProtectSystem=strict, so it cannot write /var/lib/apt/lists
// even if it were asked, and a server that quietly replaced its own libraries would
// explain nothing when playback changed under it. The refresh and the upgrade therefore
// stay the operator's, and what this package can honestly say is offered with the
// command that performs them.
//
// Because the index cannot be refreshed here, its age is reported instead of hidden: a
// "nothing to upgrade" line read from a week-old index is not the same fact, and the
// console has to be able to tell them apart.
package hostapt

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"hifihub/server/internal/domain"
)

const (
	// checkTimeout bounds one read. apt list parses every loaded index, which is slow
	// on a busy archive but never slow enough to be worth waiting out silently.
	checkTimeout = 60 * time.Second
	// IndexStaleAfter is when a read starts being reported as stale rather than as an
	// answer. The threshold is the console's cue to show the refresh command first.
	IndexStaleAfter = 24 * time.Hour
	// UpgradeCommand is what the operator runs on the host. Exported into the payload so
	// the copy button and this package can never disagree about what was recommended.
	UpgradeCommand = "sudo apt-get update && sudo apt full-upgrade"

	aptBinary    = "apt-get"
	aptListDir   = "/var/lib/apt/lists"
	rebootMarker = "/var/run/reboot-required"
)

// Report is one read of the host's package situation. The first three tags are the shape
// the stored osupdates row already uses for an agent's report, which is what lets the
// drawer stay one renderer for both node kinds; the rest is host-only context.
type Report struct {
	// Available is false when this machine has no apt; the read is then a statement
	// about the platform, not about the system being up to date.
	Available bool   `json:"available"`
	Detail    string `json:"detail,omitempty"`
	// LastCheck, Packages and RebootRequired decode into domain.OSUpdateState on the way
	// to storage, so their names are the agent's names.
	LastCheck      int64              `json:"last_check"`
	Packages       []domain.OSPackage `json:"packages"`
	Upgradable     int                `json:"upgradable"`
	ListsAgeSec    int64              `json:"lists_age_sec"` // -1 when the index timestamps are unreadable
	StaleIndex     bool               `json:"stale_index"`
	RebootRequired bool               `json:"reboot_required"`
	// RefreshCommand is offered whenever the index is too old for the count to mean
	// "current"; it is text for the operator, never something this process runs.
	RefreshCommand string `json:"refresh_command,omitempty"`
}

// runner executes one command and returns its combined output. Tests replace it.
type runner func(ctx context.Context, name string, args ...string) (string, error)

// Check reads this machine. The returned transcript is what the console stores as the
// command log, so it names what was run and what could not be done here.
func Check(ctx context.Context) (Report, string) {
	return check(ctx, execRun, exec.LookPath, aptListDir, rebootMarker, time.Now)
}

func execRun(ctx context.Context, name string, args ...string) (string, error) {
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	return string(out), err
}

func check(ctx context.Context, run runner, look func(string) (string, error), listsDir, rebootPath string, now func() time.Time) (Report, string) {
	rep := Report{LastCheck: now().Unix(), Packages: []domain.OSPackage{}, ListsAgeSec: -1}
	var log strings.Builder
	if _, err := look(aptBinary); err != nil {
		rep.Detail = "此系统没有 apt，无法检查软件包更新"
		log.WriteString(rep.Detail + "\n")
		return rep, log.String()
	}
	rep.Available = true

	age, ageOK := indexAge(listsDir, now)
	rep.ListsAgeSec = age
	rep.StaleIndex = !ageOK || age > int64(IndexStaleAfter.Seconds())
	if rep.StaleIndex {
		rep.RefreshCommand = UpgradeCommand
		if ageOK {
			rep.Detail = "软件包索引已过期，需先刷新才能给出准确的可升级数量"
		} else {
			rep.Detail = "读不到软件包索引时间，数量仅代表上次刷新时的状态"
		}
		fmt.Fprintf(&log, "提示：%s（索引距今 %s）\n", rep.Detail, humanAge(age, ageOK))
	}

	// Deliberately no apt-get update: this user cannot write the index, and a failed
	// refresh would either hang on a prompt or report a lie. Read what is there.
	cctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	out, err := run(cctx, "apt", "list", "--upgradable")
	log.WriteString("$ apt list --upgradable\n")
	log.WriteString(out)
	if !strings.HasSuffix(out, "\n") {
		log.WriteString("\n")
	}
	pkgs := ParseUpgradable(out)
	if err != nil {
		// apt list warns on stderr for held or phased packages, which still leaves a
		// usable list, so this is a note rather than a failure.
		fmt.Fprintf(&log, "apt list 警告: %v\n", err)
	}
	rep.Packages = pkgs
	rep.Upgradable = len(pkgs)
	rep.RebootRequired = exists(rebootPath)
	if rep.RebootRequired {
		log.WriteString("需要重启：" + rebootMarker + " 存在\n")
	}
	if rep.Upgradable == 0 {
		log.WriteString("当前索引下没有可升级的软件包。\n")
	}
	fmt.Fprintf(&log, "\n本机不代执行系统变更。请在主机上运行：%s\n", UpgradeCommand)
	return rep, log.String()
}

// ParseUpgradable turns `apt list --upgradable` output into packages. Lines look like
//
//	name/suite candidate arch [upgradable from: current]
//
// The "Listing..." header and any line without the upgradable marker are ignored, and a
// multi-suite qualifier (name/stable,now) is cut at the slash. Pure so a fixture pins it
// on any platform, including the Windows host where apt does not exist.
func ParseUpgradable(out string) []domain.OSPackage {
	var pkgs []domain.OSPackage
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		idx := strings.Index(line, "[upgradable from:")
		if idx < 0 {
			continue
		}
		fields := strings.Fields(line[:idx])
		if len(fields) < 2 {
			continue
		}
		name := fields[0]
		if slash := strings.Index(name, "/"); slash >= 0 {
			name = name[:slash]
		}
		rest := line[idx+len("[upgradable from:"):]
		if end := strings.Index(rest, "]"); end >= 0 {
			rest = rest[:end]
		}
		pkgs = append(pkgs, domain.OSPackage{
			Name: name, Current: strings.TrimSpace(rest), Candidate: fields[1],
		})
	}
	return pkgs
}

// indexAge returns the age in seconds of the newest index file, which is how apt itself
// decides whether the cached lists are usable.
func indexAge(dir string, now func() time.Time) (int64, bool) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return -1, false
	}
	var newest time.Time
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if !strings.HasSuffix(name, ".Packages") && !strings.HasSuffix(name, ".Sources") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			if info, err = os.Stat(filepath.Join(dir, name)); err != nil {
				continue
			}
		}
		if m := info.ModTime(); m.After(newest) {
			newest = m
		}
	}
	if newest.IsZero() {
		return -1, false
	}
	age := int64(now().Sub(newest).Seconds())
	if age < 0 {
		age = 0
	}
	return age, true
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func humanAge(age int64, ok bool) string {
	if !ok {
		return "未知"
	}
	d := time.Duration(age) * time.Second
	switch {
	case d < time.Hour:
		if d < time.Minute {
			return "不足 1 分钟"
		}
		return fmt.Sprintf("%d 分钟", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%.1f 小时", d.Hours())
	default:
		return fmt.Sprintf("%.1f 天", d.Hours()/24)
	}
}
