package update

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// The maintenance scrub recovers the residue the update pipeline itself produces:
// staged bundles that a finished (or abandoned) upgrade left behind, half-written
// cache tempers, and /dl/ packages for versions nothing targets any more. Everything
// here works off the naming patterns those writers already use — the scan never
// recurses into a directory and never touches a name it cannot parse, so the stage
// tree's only deletable contents are files this package knows it wrote.

var (
	// ErrScrubPreviewMismatch reports the tree moved between preview and execution.
	ErrScrubPreviewMismatch = errors.New("暂存清理预览已过期，请重新预览")
	// ErrScrubActive refuses a scrub while a self-upgrade owns the stage directory.
	ErrScrubActive = errors.New("服务端自升级正在进行中，暂存清理已拒绝")
	// ErrScrubItems rejects ids outside the fixed whitelist.
	ErrScrubItems = errors.New("暂存清理项无效")
)

// The scrub item ids. They are also the console's row keys, so a rename here is a
// contract break in both directions.
const (
	ScrubItemStage = "stage"
	ScrubItemFeed  = "feed-cache"
	ScrubItemDist  = "dist-packages"
)

// Staleness windows. 30d for the channel cache mirrors the reasoning behind the
// database-side retention: anything the poller refreshed recently is an asset, not
// residue. A .tmp younger than an hour may still belong to an in-flight write.
const (
	scrubFeedKeepAge = 30 * 24 * time.Hour
	scrubTmpFreshAge = time.Hour
)

type ScrubItem struct {
	ID        string `json:"id"`
	Count     int    `json:"count"`
	Bytes     int64  `json:"bytes"`
	Deletable bool   `json:"deletable"`
	// Reason is a machine code (unwritable|upgrade_in_progress|feed_unreachable)
	// the console turns into its own wording; empty means "clear to go".
	Reason string `json:"reason,omitempty"`
}

type ScrubPreview struct {
	Items        []ScrubItem `json:"items"`
	PreviewToken string      `json:"preview_token"`
}

type ScrubOutcome struct {
	ID      string `json:"id"`
	Deleted int    `json:"deleted"`
	Bytes   int64  `json:"bytes"`
}

type ScrubReport struct {
	Items      []ScrubOutcome `json:"items"`
	FreedBytes int64          `json:"freed_bytes"`
}

// scrubCandidate is one file or directory the whitelist scan wants gone. size is
// resolved at scan time so the preview needs no second walk during execution.
type scrubCandidate struct {
	id   string
	name string // base name; the token and the deletion both use it under the item root
	path string
	dir  bool
	size int64
}

func scrubDiskSize(path string, dir bool) int64 {
	if !dir {
		if fi, err := os.Stat(path); err == nil {
			return fi.Size()
		}
		return 0
	}
	var total int64
	_ = filepath.WalkDir(path, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if fi, err := d.Info(); err == nil {
			total += fi.Size()
		}
		return nil
	})
	return total
}

// scrubVersionBefore returns the dot-separated version that leads rest, up to the
// first separator — "1.2.3" out of "1.2.3-audio-arm64.deb". Empty when the shape
// is not a version at all.
func scrubVersionBefore(rest, sep string) string {
	v := rest
	if i := strings.Index(v, sep); i >= 0 {
		v = v[:i]
	}
	if v == "" || strings.ContainsAny(v, "_/") {
		return ""
	}
	for _, seg := range strings.Split(v, ".") {
		if seg == "" {
			return ""
		}
		for _, c := range seg {
			if c < '0' || c > '9' {
				return ""
			}
		}
	}
	return v
}

// stageBusy reports whether the self-update machine currently owns the stage
// directory: a run in flight, a staged binary awaiting restart, or a handoff
// request the root helper has not consumed yet. While any of that holds, every
// version-shaped name stays put — a staged bundle that looks stale may be the
// exact bytes the next retry needs.
func (s *Service) stageBusy() bool {
	switch s.ServerStatus().State {
	case "applying", "restarting", "staged":
		return true
	}
	if s.opt.StageDir == "" {
		return false
	}
	_, err := os.Stat(filepath.Join(s.opt.StageDir, pendingMarker))
	return err == nil
}

// scrubStageCands walks the stage directory's top level only (the writers here
// never nest deeper than one directory) and keeps names the pattern table cannot
// recognise. The pending handoff marker is never a candidate by itself: the root
// helper consumes it, and a scrub racing that consumption is not worth the bytes.
func (s *Service) scrubStageCands(busy bool) []scrubCandidate {
	stage := s.opt.StageDir
	if stage == "" || busy {
		return nil
	}
	entries, err := os.ReadDir(stage)
	if err != nil {
		return nil
	}
	cur := s.opt.Current
	var cands []scrubCandidate
	add := func(e fs.DirEntry, name string) {
		fi, err := e.Info()
		if err != nil || fi.Mode()&os.ModeSymlink != 0 {
			return
		}
		path := filepath.Join(stage, name)
		cands = append(cands, scrubCandidate{id: ScrubItemStage, name: name, path: path, dir: e.IsDir(), size: scrubDiskSize(path, e.IsDir())})
	}
	for _, e := range entries {
		name := e.Name()
		switch {
		case name == pendingMarker:
			// Always kept; see the comment above.
		case name == appliedMarker || name == rejectedMarker:
			// Landing was decided the moment the marker appeared; once no request is
			// in flight the answer is pure residue — unless the marker is so fresh a
			// restart-decision pass could still be reading it out of band.
			if fi, err := e.Info(); err == nil && time.Since(fi.ModTime()) < scrubTmpFreshAge {
				break
			}
			add(e, name)
		case name == pendingMarker+".writing":
			// A torn write the next handoff would overwrite anyway.
			add(e, name)
		case strings.HasPrefix(name, "extracted-"):
			if v := strings.TrimPrefix(name, "extracted-"); v != cur && updateVersionShape(v) {
				add(e, name)
			}
		case strings.HasPrefix(name, "terminal-"):
			if v := scrubVersionBefore(strings.TrimPrefix(name, "terminal-"), "-"); v != "" && v != cur {
				add(e, name)
			}
		case strings.HasPrefix(name, "pin-"):
			rest := strings.TrimPrefix(name, "pin-")
			if !strings.HasPrefix(rest, "Zephyr-HiFi-Kit-terminal-") {
				break
			}
			if v := scrubVersionBefore(strings.TrimPrefix(rest, "Zephyr-HiFi-Kit-terminal-"), "-"); v != "" && v != cur {
				add(e, name)
			}
		case strings.HasPrefix(name, "SHA256SUMS-"):
			if v := strings.TrimPrefix(name, "SHA256SUMS-"); v != cur && updateVersionShape(v) {
				add(e, name)
			}
		case strings.HasPrefix(name, "Zephyr-HiFi-Kit-server-"):
			v := strings.TrimSuffix(strings.TrimPrefix(name, "Zephyr-HiFi-Kit-server-"), ".tar.gz")
			v = strings.TrimSuffix(v, ".asc")
			if v != cur && updateVersionShape(v) {
				add(e, name)
			}
		case strings.HasPrefix(name, "Zephyr-HiFi-Kit-terminal-"):
			if v := scrubVersionBefore(strings.TrimPrefix(name, "Zephyr-HiFi-Kit-terminal-"), "-"); v != "" && v != cur {
				add(e, name)
			}
		case strings.HasPrefix(name, "hifihub-agent_"):
			if v := scrubVersionBefore(strings.TrimPrefix(name, "hifihub-agent_"), "_"); v != "" && v != cur {
				add(e, name)
			}
		}
	}
	return cands
}

// updateVersionShape accepts dotted versions of any length; the stage writers use
// metrics.Version-shaped strings, which are looser than the release feed's.
func updateVersionShape(v string) bool {
	if v == "" || strings.ContainsAny(v, `/\_`) || strings.Contains(v, "..") {
		return false
	}
	for _, seg := range strings.Split(v, ".") {
		if seg == "" {
			return false
		}
		digits := false
		for _, c := range seg {
			if c == 'v' || c == 'r' {
				continue
			}
			if c < '0' || c > '9' {
				return false
			}
			digits = true
		}
		if !digits {
			return false
		}
	}
	return true
}

// scrubFeedCands covers the signed-channel cache: every .tmp is residue once the
// atomic rename had its chance, and the cached document itself is only worth
// asking about when the poller has not refreshed it in a month.
func (s *Service) scrubFeedCands(now time.Time) []scrubCandidate {
	dir := s.opt.FeedCacheDir
	if dir == "" {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var cands []scrubCandidate
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		fi, err := e.Info()
		if err != nil || fi.Mode()&os.ModeSymlink != 0 {
			continue
		}
		name := e.Name()
		keep := false
		switch {
		case strings.HasSuffix(name, ".tmp"):
			keep = now.Sub(fi.ModTime()) < scrubTmpFreshAge
		case name == "channel-manifest.json":
			keep = now.Sub(fi.ModTime()) < scrubFeedKeepAge
		}
		if keep {
			continue
		}
		path := filepath.Join(dir, name)
		cands = append(cands, scrubCandidate{id: ScrubItemFeed, name: name, path: path, size: fi.Size()})
	}
	return cands
}

// scrubDistCands lists /dl/ packages for versions nobody targets any more: not the
// server's own version, not a fleet target, not the version the Android manifest
// currently offers. Names outside the package patterns (the SHA256SUMS ledger, the
// sidecar json files, anything a mirror dropped there) are never candidates.
func (s *Service) scrubDistCands(keep map[string]bool) []scrubCandidate {
	dir := s.opt.DistDir
	if dir == "" {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var cands []scrubCandidate
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		fi, err := e.Info()
		if err != nil || fi.Mode()&os.ModeSymlink != 0 {
			continue
		}
		name := e.Name()
		v := ""
		switch {
		case strings.HasPrefix(name, "hifihub-agent_"):
			v = scrubVersionBefore(strings.TrimPrefix(name, "hifihub-agent_"), "_")
		case strings.HasPrefix(name, "Zephyr-HiFi-Kit-terminal-"):
			v = scrubVersionBefore(strings.TrimPrefix(name, "Zephyr-HiFi-Kit-terminal-"), "-")
		case strings.HasPrefix(name, "Zephyr-Connect-Endpoint-") && strings.HasSuffix(name, ".apk"):
			v = strings.TrimSuffix(strings.TrimPrefix(name, "Zephyr-Connect-Endpoint-"), ".apk")
		}
		if v == "" || keep[v] {
			continue
		}
		path := filepath.Join(dir, name)
		cands = append(cands, scrubCandidate{id: ScrubItemDist, name: name, path: path, size: fi.Size()})
	}
	return cands
}

// distKeepVersions gathers every version a /dl/ file may still be serving.
func (s *Service) distKeepVersions() map[string]bool {
	keep := map[string]bool{}
	if s.opt.Current != "" {
		keep[s.opt.Current] = true
	}
	fleet := s.FleetStatus()
	if fleet.Target != "" {
		keep[fleet.Target] = true
	}
	for _, n := range fleet.Nodes {
		if n.Target != "" {
			keep[n.Target] = true
		}
		if n.AvailableVersion != "" {
			keep[n.AvailableVersion] = true
		}
	}
	if pub, ok := s.publishedAndroidVersion(); ok {
		keep[pub] = true
	}
	return keep
}

// scrubProbeWritable is the actual-writability check the decisions asked for: a
// stale root-owned directory reads as undeletable with a reason instead of
// aborting the whole pass at the first EACCES.
func scrubProbeWritable(dir string) bool {
	if dir == "" {
		return false
	}
	f, err := os.Create(filepath.Join(dir, ".zephyr-scrub-probe"))
	if err != nil {
		return false
	}
	_ = f.Close()
	_ = os.Remove(filepath.Join(dir, ".zephyr-scrub-probe"))
	return true
}

func (s *Service) scrubCands(now time.Time, busy bool) map[string][]scrubCandidate {
	return map[string][]scrubCandidate{
		ScrubItemStage: s.scrubStageCands(busy),
		ScrubItemFeed:  s.scrubFeedCands(now),
		ScrubItemDist:  s.scrubDistCands(s.distKeepVersions()),
	}
}

// scrubToken binds the preview: sorted "id/name/size" lines over every whitelisted
// item, hashed. Execution re-derives the same all-items digest — an operator who
// checked one row still aborts if any row moved, because the digest they were
// shown covered the whole tree.
func scrubToken(byID map[string][]scrubCandidate) string {
	var lines []string
	for _, id := range scrubAllIDs {
		for _, c := range byID[id] {
			lines = append(lines, fmt.Sprintf("%s/%s/%d", id, c.name, c.size))
		}
	}
	sort.Strings(lines)
	sum := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	return hex.EncodeToString(sum[:])
}

// scrubAllIDs fixes both the preview's row order and the token's coverage.
var scrubAllIDs = []string{ScrubItemStage, ScrubItemFeed, ScrubItemDist}

// ScrubPreview answers the maintenance card. It never deletes and never polls the
// feed: the dist row's grey-out reads the offline state the machine already holds.
func (s *Service) ScrubPreview() ScrubPreview {
	now := time.Now()
	busy := s.stageBusy()
	byID := s.scrubCands(now, busy)
	roots := map[string]string{ScrubItemStage: s.opt.StageDir, ScrubItemFeed: s.opt.FeedCacheDir, ScrubItemDist: s.opt.DistDir}
	offline := s.ServerStatus().State == "offline"
	var items []ScrubItem
	for _, id := range scrubAllIDs {
		it := ScrubItem{ID: id, Deletable: true}
		switch {
		case roots[id] == "":
			it.Reason = "not_configured"
			it.Deletable = false
		case busy && id == ScrubItemStage:
			it.Reason = "upgrade_in_progress"
			it.Deletable = false
		case offline && id == ScrubItemDist:
			it.Reason = "feed_unreachable"
			it.Deletable = false
		case !scrubProbeWritable(roots[id]):
			it.Reason = "unwritable"
			it.Deletable = false
		}
		for _, c := range byID[id] {
			it.Count++
			it.Bytes += c.size
		}
		items = append(items, it)
	}
	return ScrubPreview{Items: items, PreviewToken: scrubToken(byID)}
}

// Scrub deletes exactly the whitelisted candidates behind the checked ids. A
// candidate that vanished or turned unwritable since the preview is skipped and
// counted nowhere; the rest of the pass continues, and the per-item report says
// honestly how much was reclaimed. Dist deletions drop their SHA256SUMS line in
// the same step so /dl/ never advertises bytes it no longer serves.
func (s *Service) Scrub(ids []string, token string) (ScrubReport, error) {
	if len(ids) == 0 {
		return ScrubReport{}, ErrScrubItems
	}
	for _, id := range ids {
		if id != ScrubItemStage && id != ScrubItemFeed && id != ScrubItemDist {
			return ScrubReport{}, ErrScrubItems
		}
	}
	now := time.Now()
	busy := s.stageBusy()
	byID := s.scrubCands(now, busy)
	if busy && containsID(ids, ScrubItemStage) {
		return ScrubReport{}, ErrScrubActive
	}
	if scrubToken(byID) != token {
		return ScrubReport{}, ErrScrubPreviewMismatch
	}
	report := ScrubReport{}
	for _, id := range ids {
		out := ScrubOutcome{ID: id}
		for _, c := range byID[id] {
			var err error
			if c.dir {
				err = os.RemoveAll(c.path)
			} else {
				err = os.Remove(c.path)
			}
			if err != nil {
				continue
			}
			if id == ScrubItemDist && !c.dir {
				dropDistSum(s.opt.DistDir, c.name)
			}
			out.Deleted++
			out.Bytes += c.size
		}
		report.Items = append(report.Items, out)
		report.FreedBytes += out.Bytes
	}
	return report, nil
}

func containsID(ids []string, want string) bool {
	for _, id := range ids {
		if id == want {
			return true
		}
	}
	return false
}
