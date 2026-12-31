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
	// The database-side rows. update-nodes removes fleet bookkeeping for terminals
	// that are gone or long-offline; volume-discoveries removes USB candidates the
	// operator never confirmed within the staleness window; browse-cache is
	// report-only because its generations prune themselves.
	ScrubItemUpdateNodes = "update-nodes"
	ScrubItemDiscoveries = "volume-discoveries"
	ScrubItemBrowseCache = "browse-cache"
	// command-history and task-history are the two tables nothing else ever reclaims:
	// finished agent commands (with their log payloads) and terminal-state jobs only
	// leave the database when a node is deleted. They scrub on a deliberately longer
	// window than the row items — the command log is often the only evidence of what
	// the server did to a terminal, and an investigation may start months late.
	ScrubItemCommands = "command-history"
	ScrubItemJobs     = "task-history"
)

// scrubRowStaleDays is the shared staleness window for the database rows, aligned
// with the feed cache's 30 days. Predicates floor it to local midnight so the
// preview token stays reproducible within one day instead of racing the clock.
const scrubRowStaleDays = 30

// scrubHistoryStaleDays is the window for the two history tables; see the ids note.
const scrubHistoryStaleDays = 90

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

// The whitelist order: file scans first, then the database row items. scrubAllIDs
// drives the preview rows and the id validation; the two halves drive the token
// lines, and only the file half is walked for deletion — row items delete by SQL.
var (
	scrubFileIDs = []string{ScrubItemStage, ScrubItemFeed, ScrubItemDist}
	scrubRowIDs  = []string{ScrubItemUpdateNodes, ScrubItemDiscoveries, ScrubItemBrowseCache, ScrubItemCommands, ScrubItemJobs}
	scrubAllIDs  = append(append([]string{}, scrubFileIDs...), scrubRowIDs...)
)

func isScrubRowItem(id string) bool {
	switch id {
	case ScrubItemUpdateNodes, ScrubItemDiscoveries, ScrubItemBrowseCache, ScrubItemCommands, ScrubItemJobs:
		return true
	}
	return false
}

// scrubToken binds the preview: sorted "id/name/size" lines over every file
// candidate plus one aggregate line per deletable row item, hashed. Execution
// re-derives the same digest — an operator who checked one row still aborts if any
// row moved, because the digest they were shown covered the whole tree. The
// report-only browse cache stays out of the binding: it churns with ordinary
// browsing and nothing here deletes it.
func scrubToken(byID map[string][]scrubCandidate, rows map[string]scrubRowCount) string {
	var lines []string
	for _, id := range scrubFileIDs {
		for _, c := range byID[id] {
			lines = append(lines, fmt.Sprintf("%s/%s/%d", id, c.name, c.size))
		}
	}
	for _, id := range scrubRowIDs {
		if id == ScrubItemBrowseCache {
			continue
		}
		if rc, ok := rows[id]; ok {
			lines = append(lines, fmt.Sprintf("%s/rows/%d", id, rc.count))
		}
	}
	sort.Strings(lines)
	sum := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	return hex.EncodeToString(sum[:])
}

// ScrubPreview answers the maintenance card. It never deletes and never polls the
// feed: the dist row's grey-out reads the offline state the machine already holds.
func (s *Service) ScrubPreview() ScrubPreview {
	now := time.Now()
	busy := s.stageBusy()
	byID := s.scrubCands(now, busy)
	rows := s.scrubRows(now)
	roots := map[string]string{ScrubItemStage: s.opt.StageDir, ScrubItemFeed: s.opt.FeedCacheDir, ScrubItemDist: s.opt.DistDir}
	offline := s.ServerStatus().State == "offline"
	var items []ScrubItem
	for _, id := range scrubAllIDs {
		it := ScrubItem{ID: id, Deletable: true}
		if isScrubRowItem(id) {
			rc, ok := rows[id]
			switch {
			case !ok:
				it.Reason = "unwritable"
				it.Deletable = false
			case id == ScrubItemBrowseCache:
				it.Reason = "auto_prune"
				it.Deletable = false
			}
			it.Count = rc.count
			it.Bytes = rc.bytes
			items = append(items, it)
			continue
		}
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
	return ScrubPreview{Items: items, PreviewToken: scrubToken(byID, rows)}
}

// scrubRowCount is the database rows' preview answer: candidate count and, where
// cheap to aggregate, bytes. A failed query degrades that item to undeletable with
// a reason instead of sinking the whole list.
type scrubRowCount struct {
	count int
	bytes int64
	ok    bool
}

// scrubDayFloor is the shared cutoff shape for the row predicates: midnight of the
// day `days` ago. Flooring to a day boundary keeps the preview token valid across a
// whole day instead of letting the clock drift it apart.
func scrubDayFloor(now time.Time, days int) int64 {
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	return day.AddDate(0, 0, -days).Unix()
}

const (
	scrubUpdateNodesWhere = `v.node_id IS NULL OR (v.status = 'offline' AND v.last_seen < ?)`
	scrubDiscoveryWhere   = `state = 'pending' AND last_seen < ?`
	// Terminal on both sides: a pending command or a running job is somebody's live
	// work, and the finished_at guard keeps rows the writers never stamped from
	// leaving on a date-shape technicality.
	scrubCommandWhere = `status = 'done' AND finished_at > 0 AND finished_at < ?`
	scrubJobWhere     = `state IN ('done','failed_rolledback','failed_unrecovered') AND finished_at > 0 AND finished_at < ?`
)

func (s *Service) scrubRows(now time.Time) map[string]scrubRowCount {
	out := map[string]scrubRowCount{}
	if s.db == nil {
		return out
	}
	cutoff := scrubDayFloor(now, scrubRowStaleDays)
	history := scrubDayFloor(now, scrubHistoryStaleDays)
	var n int
	// Convergence bookkeeping for terminals the registry no longer holds, plus
	// still-listed terminals offline past the window: either way nothing will
	// retry these rows, and fleetTick reloads the table wholesale each pass.
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM update_nodes u LEFT JOIN nodes v ON v.node_id = u.node_id WHERE `+scrubUpdateNodesWhere, cutoff).Scan(&n); err == nil {
		out[ScrubItemUpdateNodes] = scrubRowCount{count: n, ok: true}
	}
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM volume_discoveries WHERE `+scrubDiscoveryWhere, cutoff).Scan(&n); err == nil {
		out[ScrubItemDiscoveries] = scrubRowCount{count: n, ok: true}
	}
	var bytes int64
	if err := s.db.QueryRow(`SELECT COUNT(*), COALESCE(SUM(LENGTH(body)), 0) FROM browse_cache`).Scan(&n, &bytes); err == nil {
		out[ScrubItemBrowseCache] = scrubRowCount{count: n, bytes: bytes, ok: true}
	}
	// The history tables' bytes ride along for the report line: command rows carry
	// agent logs and job rows carry phase JSON, so a row count alone hides bloat.
	if err := s.db.QueryRow(`SELECT COUNT(*), COALESCE(SUM(LENGTH(log)+LENGTH(data)), 0) FROM commands WHERE `+scrubCommandWhere, history).Scan(&n, &bytes); err == nil {
		out[ScrubItemCommands] = scrubRowCount{count: n, bytes: bytes, ok: true}
	}
	if err := s.db.QueryRow(`SELECT COUNT(*), COALESCE(SUM(LENGTH(COALESCE(phases,''))+COALESCE(LENGTH(reason),0)), 0) FROM jobs WHERE `+scrubJobWhere, history).Scan(&n, &bytes); err == nil {
		out[ScrubItemJobs] = scrubRowCount{count: n, bytes: bytes, ok: true}
	}
	return out
}

// Scrub deletes exactly the whitelisted candidates behind the checked ids. A
// candidate that vanished or turned unwritable since the preview is skipped and
// counted nowhere; the rest of the pass continues, and the per-item report says
// honestly how much was reclaimed. Dist deletions drop their SHA256SUMS line in
// the same step so /dl/ never advertises bytes it no longer serves. Row items
// delete under the same predicate the preview counted with: the token binds the
// counts, RowsAffected reports what actually left. The report-only browse cache
// is never executable.
func (s *Service) Scrub(ids []string, token string) (ScrubReport, error) {
	if len(ids) == 0 {
		return ScrubReport{}, ErrScrubItems
	}
	for _, id := range ids {
		if !containsID(scrubAllIDs, id) || id == ScrubItemBrowseCache {
			return ScrubReport{}, ErrScrubItems
		}
	}
	now := time.Now()
	busy := s.stageBusy()
	byID := s.scrubCands(now, busy)
	rows := s.scrubRows(now)
	if busy && containsID(ids, ScrubItemStage) {
		return ScrubReport{}, ErrScrubActive
	}
	if scrubToken(byID, rows) != token {
		return ScrubReport{}, ErrScrubPreviewMismatch
	}
	report := ScrubReport{}
	for _, id := range ids {
		out := ScrubOutcome{ID: id}
		if isScrubRowItem(id) {
			out.Deleted = s.scrubDeleteRows(id, now)
			report.Items = append(report.Items, out)
			continue
		}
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

// scrubDeleteRows applies one row item's deletion with the preview's cutoff. A
// failed statement reports zero rather than a half-truth; the token match already
// proved the tables were readable, so a failure here means the rows moved under us.
// SQLite has no multi-table DELETE, hence the id-list subquery for the join case.
func (s *Service) scrubDeleteRows(id string, now time.Time) int {
	if s.db == nil {
		return 0
	}
	var query string
	var cutoff int64
	switch id {
	case ScrubItemUpdateNodes:
		cutoff = scrubDayFloor(now, scrubRowStaleDays)
		query = `DELETE FROM update_nodes WHERE node_id IN (
			SELECT u.node_id FROM update_nodes u LEFT JOIN nodes v ON v.node_id = u.node_id
			WHERE ` + scrubUpdateNodesWhere + `)`
	case ScrubItemDiscoveries:
		cutoff = scrubDayFloor(now, scrubRowStaleDays)
		query = `DELETE FROM volume_discoveries WHERE ` + scrubDiscoveryWhere
	case ScrubItemCommands:
		cutoff = scrubDayFloor(now, scrubHistoryStaleDays)
		query = `DELETE FROM commands WHERE ` + scrubCommandWhere
	case ScrubItemJobs:
		cutoff = scrubDayFloor(now, scrubHistoryStaleDays)
		query = `DELETE FROM jobs WHERE ` + scrubJobWhere
	default:
		return 0
	}
	res, err := s.db.Exec(query, cutoff)
	if err != nil {
		return 0
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0
	}
	return int(n)
}

func containsID(ids []string, want string) bool {
	for _, id := range ids {
		if id == want {
			return true
		}
	}
	return false
}
