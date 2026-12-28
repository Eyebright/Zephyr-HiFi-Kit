package library

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Duplicate folders are the same recordings indexed twice: an album that lives on the NAS
// and again inside a netdisk archive, or one 分卷 collection mirrored into another volume of
// the very same netdisk. tracks.dup_of cannot see either case — it compares files inside one
// folder of one source — so an album card answers with the same track list two, three or
// four times, and the "N 个来源" badge under-reports it because it counts sources, not copies.
//
// This pass compares folders rather than files. Two folders match when the same file names
// carry the same byte sizes: a folder whose every file matches another folder is a full
// duplicate, and a folder that reaches that conclusion for at least dupPartialPercent of its
// files (against the smaller side) is a partial one, listed but never pre-selected, so a
// truncated copy still needs a human. Members that match are unioned into one group, so a
// four-way mirror is one review item with four choices instead of six pairwise notes.
//
// Nothing here deletes a file. The only action the review list authorises appends the chosen
// folders to mounts.ignore_dirs (see ignore.go), which drops index rows the same way a
// vanished file does and is undone by editing that field. The table is derived state like
// artist_index: RefreshDupDirs rebuilds it after a scan that moved rows, EnsureDupDirs fills
// it on the first boot after an upgrade, and the library JSON backup leaves it out because an
// import recomputes it.
const (
	// dupPartialPercent is how much of the smaller folder must agree on names and sizes
	// before a non-identical pair is worth showing. Below it, two folders that merely
	// share a track listing are a coincidence, not a duplicate.
	dupPartialPercent = 90
	// dupAlbumGroupCap bounds the pairwise pass. Folders are only compared across
	// name-and-size lines when the album tag says they are the same release, and a tag
	// shared by more than this many folders is a junk value rather than one release.
	dupAlbumGroupCap = 32
	// DupDirMaxGroups bounds what one rebuild stores, largest reclaim first. Measured against a
	// 108k-row index of three-way mirrors: 2000 groups is 6000 folder rows, a rebuild of ~0.5s, and
	// a worst-case read — every group reviewed, so all of them come back — of 2.3 MiB of JSON.
	// That is what a settings card can carry; 3000 groups already costs 3.5 MiB to list the folders
	// worth least. Raising the cap also keeps a decided group's verdict inside the stored table,
	// which is what stops a group the operator dismissed from reopening on the next rebuild.
	DupDirMaxGroups = 2000
	// dupDirViewGroups bounds how many unreviewed groups one read hands the console.
	// Reviewed groups are never bounded — see ListDupDirs.
	dupDirViewGroups = 200
	// DupDirMaxItems bounds one confirmation. It matches the exclusion list's own entry
	// cap, so a batch that could never be written is refused before anything is touched.
	DupDirMaxItems = MaxIgnoreEntries
	// dupDirKeySep joins a source id and a folder path into one map key, matching the
	// separator copyMarks uses: a folder belongs to exactly one source.
	dupDirKeySep = "\x00"
)

// dupDirStatus is what dup_dirs.status holds for one member.
const (
	dupDirPending   = "pending"
	dupDirExcluded  = "excluded"
	dupDirDismissed = "dismissed"
)

// DupDirVerdict labels a group: every folder holds the identical file set, or they only
// overlap by dupPartialPercent.
const (
	DupDirVerdictFull    = "full"
	DupDirVerdictPartial = "partial"
)

// ErrDupDirsPreviewMismatch means the list moved under the console — a scan rebuilt it, or
// another confirmation ran first — so the operator must look at the new numbers before
// excluding anything. ErrDupDirsSelection means a chosen folder is no longer a choice that
// can be made, or the batch would leave a group with nothing kept.
var (
	ErrDupDirsPreviewMismatch = errors.New("重复目录清单已变化，请重新读取后再确认")
	ErrDupDirsSelection       = errors.New("重复目录选择无效")
)

// dupDirTrack is one indexed audio row as the folder comparison sees it: the source-relative
// path it was indexed under, and its byte size. The folder and the lowercased file name are
// derived from that path by dupDirEntries.
type dupDirTrack struct {
	sourceID string
	path     string
	size     int64
	album    string
	artist   string
}

// dupDirEntry is one folder those rows live in. files maps a lowercased name to every byte
// size that name carries inside the folder, which is what lets two folders holding the same
// names at different sizes (a re-encode, not a copy) stay unlinked.
type dupDirEntry struct {
	key      string
	sourceID string
	dir      string
	files    map[string][]int64
	albums   map[string]int
	artists  map[string]int
	count    int
	bytes    int64
	album    string
	artist   string
	sig      string
	// usable is cleared when a file reports no size: a name-only match over two different
	// releases is exactly the false positive this list must never offer.
	usable bool
}

// DupDirClusterMember is one folder of a detected group.
type DupDirClusterMember struct {
	SourceID string
	Dir      string
	Album    string
	Artist   string
	Files    int
	Bytes    int64
	// Matched counts this folder's files that the kept copy also holds, and Overlap is
	// that as a percentage of the folder — 100 for the kept copy itself.
	Matched int
	Overlap int
	Keep    bool
}

// DupDirCluster is one set of folders holding the same recordings, largest loss first.
type DupDirCluster struct {
	ID      int
	Verdict string
	Album   string
	Artist  string
	// DropFiles and DropBytes are what the index would lose if every non-kept member were
	// excluded. The files on disk stay either way.
	DropFiles int
	DropBytes int64
	Members   []DupDirClusterMember
}

// dupDirSplitRel splits an indexed file's source-relative path into the folder it sits in
// and its file name. rel_path is written with forward slashes by every walk, so no
// separator folding is needed here.
func dupDirSplitRel(rel string) (dir, name string) {
	rel = strings.Trim(rel, "/")
	i := strings.LastIndexByte(rel, '/')
	if i <= 0 {
		return "", rel
	}
	return rel[:i], rel[i+1:]
}

// dupDirEntries groups rows by folder. A folder at the source root is never clustered: an
// exclusion entry is always a folder below the root, so duplicates sitting there could be
// listed but never acted on, and offering them would propose an entry the writer refuses.
func dupDirEntries(tracks []dupDirTrack) map[string]*dupDirEntry {
	byKey := map[string]*dupDirEntry{}
	for _, t := range tracks {
		dir, name := dupDirSplitRel(t.path)
		if name == "" {
			continue
		}
		lower := strings.ToLower(name)
		key := t.sourceID + dupDirKeySep + strings.ToLower(dir)
		e := byKey[key]
		if e == nil {
			e = &dupDirEntry{
				key: key, sourceID: t.sourceID, dir: dir,
				files: map[string][]int64{}, albums: map[string]int{}, artists: map[string]int{},
				usable: true,
			}
			byKey[key] = e
		}
		if dir == "" || t.size <= 0 {
			e.usable = false
		}
		e.files[lower] = append(e.files[lower], t.size)
		e.count++
		e.bytes += t.size
		if t.album != "" {
			e.albums[t.album]++
		}
		if t.artist != "" {
			e.artists[t.artist]++
		}
	}
	return byKey
}

// dupDirSignature hashes a folder's name-and-size multiset. Two folders with the same
// signature hold the same files twice over, which is the whole 分卷 mirror case; building it
// also leaves every size list sorted, which is what dupDirShared walks.
func dupDirSignature(e *dupDirEntry) string {
	names := make([]string, 0, len(e.files))
	for name := range e.files {
		names = append(names, name)
	}
	sort.Strings(names)
	var b strings.Builder
	for _, name := range names {
		sizes := e.files[name]
		sort.Slice(sizes, func(i, j int) bool { return sizes[i] < sizes[j] })
		b.WriteString(name)
		b.WriteByte('=')
		for i, size := range sizes {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString(strconv.FormatInt(size, 10))
		}
		b.WriteByte(';')
	}
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:16])
}

// dupDirShared counts the name-and-size pairs two folders have in common. Both sides arrive
// sorted from dupDirSignature, so this is a read-only merge over each name's size list.
func dupDirShared(a, b *dupDirEntry) int {
	shared := 0
	for name, sizes := range a.files {
		other, ok := b.files[name]
		if !ok {
			continue
		}
		i, j := 0, 0
		for i < len(sizes) && j < len(other) {
			switch {
			case sizes[i] < other[j]:
				i++
			case sizes[i] > other[j]:
				j++
			default:
				shared++
				i++
				j++
			}
		}
	}
	return shared
}

// dupDirUnion groups folders that were judged to hold the same recordings.
type dupDirUnion struct{ parent map[string]string }

func newDupDirUnion(keys []string) *dupDirUnion {
	u := &dupDirUnion{parent: make(map[string]string, len(keys))}
	for _, key := range keys {
		u.parent[key] = key
	}
	return u
}

func (u *dupDirUnion) find(key string) string {
	if u.parent[key] == key {
		return key
	}
	u.parent[key] = u.find(u.parent[key])
	return u.parent[key]
}

func (u *dupDirUnion) union(a, b string) {
	ra, rb := u.find(a), u.find(b)
	if ra == rb {
		return
	}
	if ra > rb {
		ra, rb = rb, ra
	}
	u.parent[rb] = ra
}

// dupDirDominant picks the tag most folders' rows agree on, so one stray file in a folder
// cannot rename the group. Ties fall to the alphabetically first value to keep the answer
// stable across rebuilds.
func dupDirDominant(counts map[string]int) string {
	best, bestCount := "", 0
	for value, n := range counts {
		if n > bestCount || (n == bestCount && value < best) {
			best, bestCount = value, n
		}
	}
	return best
}

// dupDirKeepRank decides which copy a group suggests keeping: the source a listener reaches
// for first. A folder on the server's own disk answers without a network round trip, an SMB
// share is still the local LAN, and a netdisk copy has to be fetched — so the netdisk side of
// a duplicate pair is what gets pre-selected for exclusion, which is also what keeps the
// album card playable when the cloud token has expired.
func dupDirKeepRank(kind string) int {
	switch kind {
	case "local":
		return 0
	case "smb":
		return 1
	case kindWebDAV:
		return 2
	case kindBaidu:
		return 3
	default:
		return 4
	}
}

// dupDirLess orders a group's members the way the keep choice is made, so the first member is
// the one to keep and the list the console renders needs no further sorting.
func dupDirLess(a, b *dupDirEntry, rank func(sourceID string) int) bool {
	ra, rb := rank(a.sourceID), rank(b.sourceID)
	if ra != rb {
		return ra < rb
	}
	if a.count != b.count {
		return a.count > b.count
	}
	if a.bytes != b.bytes {
		return a.bytes > b.bytes
	}
	if len(a.dir) != len(b.dir) {
		return len(a.dir) < len(b.dir)
	}
	return strings.ToLower(a.dir) < strings.ToLower(b.dir)
}

// dupDirClusters is the whole rule, as a pure function of the indexed rows and a way to look
// up a source's kind — no database, so the thresholds can be tested against a folder layout
// written out by hand.
func dupDirClusters(tracks []dupDirTrack, rank func(sourceID string) int) []DupDirCluster {
	byKey := dupDirEntries(tracks)
	keys := make([]string, 0, len(byKey))
	bySig := map[string][]string{}
	for key, e := range byKey {
		if !e.usable {
			continue
		}
		e.sig = dupDirSignature(e)
		e.album = dupDirDominant(e.albums)
		e.artist = dupDirDominant(e.artists)
		keys = append(keys, key)
		bySig[e.sig] = append(bySig[e.sig], key)
	}
	u := newDupDirUnion(keys)
	// Exact mirrors: same names at the same sizes. This is what catches a whole archive
	// copied into two volumes of one netdisk, where no album tag is present to help.
	for _, group := range bySig {
		for i := 1; i < len(group); i++ {
			u.union(group[0], group[i])
		}
	}
	// Partial duplicates are only looked for inside one album tag: comparing every folder
	// against every other folder is quadratic in the library, and the pairs worth showing
	// are the ones the album card already renders side by side.
	byAlbum := map[string][]string{}
	overcap := map[string]bool{}
	for _, key := range keys {
		e := byKey[key]
		if e.album == "" {
			continue
		}
		tag := strings.ToLower(e.artist + dupDirKeySep + e.album)
		if overcap[tag] {
			continue
		}
		byAlbum[tag] = append(byAlbum[tag], key)
		if len(byAlbum[tag]) > dupAlbumGroupCap {
			byAlbum[tag] = nil
			overcap[tag] = true
		}
	}
	for _, group := range byAlbum {
		for i := 0; i < len(group); i++ {
			for j := i + 1; j < len(group); j++ {
				a, b := byKey[group[i]], byKey[group[j]]
				if a.sig == b.sig {
					continue
				}
				smaller := a.count
				if b.count < smaller {
					smaller = b.count
				}
				if smaller <= 0 || dupDirShared(a, b)*100 < dupPartialPercent*smaller {
					continue
				}
				u.union(group[i], group[j])
			}
		}
	}
	rooted := map[string][]string{}
	for _, key := range keys {
		root := u.find(key)
		rooted[root] = append(rooted[root], key)
	}
	out := []DupDirCluster{}
	for _, group := range rooted {
		if len(group) < 2 {
			continue
		}
		entries := make([]*dupDirEntry, 0, len(group))
		for _, key := range group {
			entries = append(entries, byKey[key])
		}
		sort.Slice(entries, func(i, j int) bool { return dupDirLess(entries[i], entries[j], rank) })
		keep := entries[0]
		verdict := DupDirVerdictFull
		cluster := DupDirCluster{Verdict: verdict, Album: keep.album, Artist: keep.artist}
		for _, e := range entries {
			if e.sig != keep.sig {
				cluster.Verdict = DupDirVerdictPartial
			}
			matched := dupDirShared(keep, e)
			overlap := 0
			if e.count > 0 {
				overlap = (matched*100 + e.count/2) / e.count
			}
			cluster.Members = append(cluster.Members, DupDirClusterMember{
				SourceID: e.sourceID, Dir: e.dir, Album: e.album, Artist: e.artist,
				Files: e.count, Bytes: e.bytes, Matched: matched, Overlap: overlap,
				Keep: e.key == keep.key,
			})
			if e.key != keep.key {
				cluster.DropFiles += e.count
				cluster.DropBytes += e.bytes
			}
		}
		out = append(out, cluster)
	}
	// Largest index bloat first: the folder set worth hours of scrolling through a netdisk
	// is the one worth deciding on. Ties break on the tag and then the path so two rebuilds
	// of the same library number their groups identically.
	sort.Slice(out, func(i, j int) bool {
		if out[i].DropBytes != out[j].DropBytes {
			return out[i].DropBytes > out[j].DropBytes
		}
		if out[i].Album != out[j].Album {
			return out[i].Album < out[j].Album
		}
		return out[i].Members[0].Dir < out[j].Members[0].Dir
	})
	for i := range out {
		out[i].ID = i + 1
	}
	return out
}

// dupDirTracks reads the library in the shape the rule wants: one row per indexed file,
// grouped by the folder it lives in, with the same album-grouping artist the browse view
// uses so a partial duplicate is judged against the card the operator is looking at.
// Rows marked as timestamped copies are left out — they are already hidden from every count.
func (s *Service) dupDirTracks(ctx context.Context) ([]dupDirTrack, error) {
	rows, err := s.reader().QueryContext(ctx, `SELECT source_id,rel_path,size,
			COALESCE(NULLIF(album_group_artist,''),COALESCE(NULLIF(album_artist,''),artist)),album
		FROM tracks WHERE dup_of=''`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []dupDirTrack{}
	for rows.Next() {
		var t dupDirTrack
		if err := rows.Scan(&t.sourceID, &t.path, &t.size, &t.artist, &t.album); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// dupDirKinds maps a source to its kind, which is what decides the copy a group keeps.
func (s *Service) dupDirKinds(ctx context.Context) (map[string]string, error) {
	rows, err := s.reader().QueryContext(ctx, `SELECT id,kind FROM mounts`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, kind string
		if err := rows.Scan(&id, &kind); err != nil {
			return nil, err
		}
		out[id] = kind
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// dupDirVerdicts reads back the operator's decisions so a rebuild can carry them forward.
func (s *Service) dupDirVerdicts(ctx context.Context) (map[string]string, error) {
	rows, err := s.reader().QueryContext(ctx, `SELECT source_id,dir,status FROM dup_dirs WHERE status<>`+dupDirSQLLiteral(dupDirPending))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var sourceID, dir, status string
		if err := rows.Scan(&sourceID, &dir, &status); err != nil {
			return nil, err
		}
		out[sourceID+dupDirKeySep+strings.ToLower(dir)] = status
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// dupDirIgnored is each source's parsed exclusion list, used to re-check a stored
// 'excluded' member: an operator who empties the field brought those folders back, and the
// review list has to offer them again rather than report a decision that no longer exists.
func (s *Service) dupDirIgnored(ctx context.Context) (map[string]ignoreDirs, error) {
	rows, err := s.reader().QueryContext(ctx, `SELECT id,ignore_dirs FROM mounts`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]ignoreDirs{}
	for rows.Next() {
		var id, raw string
		if err := rows.Scan(&id, &raw); err != nil {
			return nil, err
		}
		out[id] = parseIgnoreDirs(raw)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// dupDirSQLLiteral quotes a constant inside a statement built from this package's own values,
// never from a request.
func dupDirSQLLiteral(v string) string { return "'" + strings.ReplaceAll(v, "'", "''") + "'" }

// RefreshDupDirs rebuilds the review list from the current index and reports how many
// folder rows it wrote. Every row is read before anything is written — the store is a single
// SQLite connection, so an open cursor beside these statements would wait on itself — and the
// whole rebuild runs in one transaction, so a console reading mid-scan never sees half a list.
func (s *Service) RefreshDupDirs(ctx context.Context) (int, error) {
	tracks, err := s.dupDirTracks(ctx)
	if err != nil {
		return 0, err
	}
	kinds, err := s.dupDirKinds(ctx)
	if err != nil {
		return 0, err
	}
	verdicts, err := s.dupDirVerdicts(ctx)
	if err != nil {
		return 0, err
	}
	ignored, err := s.dupDirIgnored(ctx)
	if err != nil {
		return 0, err
	}
	clusters := dupDirClusters(tracks, func(sourceID string) int { return dupDirKeepRank(kinds[sourceID]) })
	if len(clusters) > DupDirMaxGroups {
		// The cap is what keeps a wholesale archive mirror from turning the review panel into
		// an infinite list; the folders that were dropped are the smallest ones.
		slog.Warn("重复目录分组超出上限，仅保留待清理体积最大的分组", "groups", len(clusters), "cap", DupDirMaxGroups)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM dup_dirs`); err != nil {
		return 0, err
	}
	now := time.Now().Unix()
	written := 0
	// One prepared statement for the whole rebuild: at the cap that is 6000 rows, and re-parsing
	// the INSERT for each of them measured as ~60ms of a ~580ms rebuild.
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO dup_dirs
		(source_id,dir,grp,verdict,files,bytes,matched,overlap,keep_flag,status,album,artist,updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`)
	if err != nil {
		return 0, err
	}
	defer stmt.Close()
	for _, cluster := range clusters {
		if cluster.ID > DupDirMaxGroups {
			break
		}
		for _, member := range cluster.Members {
			status := dupDirPending
			switch verdicts[member.SourceID+dupDirKeySep+strings.ToLower(member.Dir)] {
			case dupDirDismissed:
				status = dupDirDismissed
			case dupDirExcluded:
				if g, ok := ignored[member.SourceID]; ok && g.dir(member.Dir) {
					status = dupDirExcluded
				}
			}
			keep := 0
			if member.Keep {
				keep = 1
			}
			if _, err := stmt.ExecContext(ctx,
				member.SourceID, member.Dir, cluster.ID, cluster.Verdict, member.Files, member.Bytes,
				member.Matched, member.Overlap, keep, status, member.Album, member.Artist, now); err != nil {
				return written, err
			}
			written++
		}
	}
	return written, tx.Commit()
}

// EnsureDupDirs fills the list once at startup, which is what shows the review panel real
// numbers on the first boot after an upgrade instead of waiting for the next scan.
func (s *Service) EnsureDupDirs(ctx context.Context) error {
	written, err := s.RefreshDupDirs(ctx)
	if err != nil {
		return err
	}
	slog.Info("重复目录复核清单已重建", "rows", written)
	return nil
}

// refreshDupDirsAfter rebuilds the review list following a write that can change which folders
// mirror each other: a source deletion, a catalog swap on restore or import, a tag rewrite that
// moves tracks between album cards. The scan paths call RefreshDupDirs themselves because they
// know whether rows moved; here a failure is only a list that is stale until the next scan, so it
// is logged and never fails a write that already succeeded.
func (s *Service) refreshDupDirsAfter(ctx context.Context, what string) {
	if _, err := s.RefreshDupDirs(ctx); err != nil {
		slog.Warn("重复目录复核清单刷新失败（"+what+"）", "err", err)
	}
}

// DupDirMember is one folder of a group as the console reads it. The source's kind, title and
// current exclusion list are already in the console's /mounts read, so they are not repeated
// here; the row identity is (source_id, dir), which is also what the exclusion is written with.
type DupDirMember struct {
	SourceID string `json:"source_id"`
	Dir      string `json:"dir"`
	Album    string `json:"album"`
	Artist   string `json:"artist"`
	Files    int    `json:"files"`
	Bytes    int64  `json:"bytes"`
	Matched  int    `json:"matched"`
	Overlap  int    `json:"overlap"`
	Keep     bool   `json:"keep"`
	Status   string `json:"status"`
}

// DupDirGroup is one review item.
type DupDirGroup struct {
	ID        int            `json:"id"`
	Verdict   string         `json:"verdict"`
	Album     string         `json:"album"`
	Artist    string         `json:"artist"`
	Generated int64          `json:"generated_at"`
	DropFiles int            `json:"drop_files"`
	DropBytes int64          `json:"drop_bytes"`
	Members   []DupDirMember `json:"members"`
}

// DupDirReview is the panel's whole read. PreviewToken covers every stored row, decided
// status included, so a confirmation made against a stale view is refused rather than
// applied to folders the operator never saw.
type DupDirReview struct {
	Groups        []DupDirGroup `json:"groups"`
	GroupTotal    int           `json:"group_total"`
	GroupLimit    int           `json:"group_limit"`
	PendingTotal  int           `json:"pending_total"`
	ReviewedTotal int           `json:"reviewed_total"`
	MemberTotal   int           `json:"member_total"`
	Dismissed     int           `json:"dismissed"`
	Truncated     bool          `json:"truncated"`
	PreviewToken  string        `json:"preview_token"`
	GeneratedAt   int64         `json:"generated_at"`
}

// ListDupDirs reads the stored findings, largest reclaim first. `limit` bounds the unreviewed
// groups only: a finished group is the record of a decision the operator made, so cutting it off
// the end of a page would hide it from the 已复核 tab and make its undo unreachable (both write
// paths resolve a selection against this read). The stored table is already capped at
// DupDirMaxGroups, so returning every reviewed group cannot blow up the payload.
func (s *Service) ListDupDirs(ctx context.Context, limit int) (DupDirReview, error) {
	if limit <= 0 || limit > DupDirMaxGroups {
		limit = dupDirViewGroups
	}
	rows, err := s.reader().QueryContext(ctx, `SELECT grp,source_id,dir,verdict,files,bytes,matched,overlap,keep_flag,status,album,artist,updated_at
		FROM dup_dirs ORDER BY grp,keep_flag DESC,source_id,dir`)
	if err != nil {
		return DupDirReview{}, err
	}
	defer rows.Close()
	out := DupDirReview{Groups: []DupDirGroup{}}
	byGroup := map[int]*DupDirGroup{}
	order := []int{}
	token := sha256.New()
	for rows.Next() {
		var grp, files, matched, overlap, keep int
		var member DupDirMember
		var verdict, status string
		var bytes, updated int64
		if err := rows.Scan(&grp, &member.SourceID, &member.Dir, &verdict, &files, &bytes, &matched, &overlap, &keep, &status, &member.Album, &member.Artist, &updated); err != nil {
			return DupDirReview{}, err
		}
		member.Files, member.Bytes, member.Matched, member.Overlap = files, bytes, matched, overlap
		member.Keep, member.Status = keep == 1, status
		out.MemberTotal++
		if status == dupDirDismissed {
			out.Dismissed++
		}
		if updated > out.GeneratedAt {
			out.GeneratedAt = updated
		}
		// The token is built from the whole table, not the page: a group that scrolled off the
		// end still changes what a confirmation is allowed to touch.
		fmt.Fprintf(token, "%d\x1f%s\x1f%s\x1f%s\x1f%d\x1f%d\x1f%d\x1f%d\x1f%d\x1f%s\x1f%s\x1f%s\x1f%d\n",
			grp, member.SourceID, member.Dir, verdict, files, bytes, matched, overlap, keep, status,
			member.Album, member.Artist, updated)
		group, ok := byGroup[grp]
		if !ok {
			group = &DupDirGroup{ID: grp, Verdict: verdict, Album: member.Album, Artist: member.Artist, Generated: updated}
			byGroup[grp] = group
			order = append(order, grp)
		}
		if updated > group.Generated {
			group.Generated = updated
		}
		group.Members = append(group.Members, member)
		if !member.Keep && member.Status == dupDirPending {
			group.DropFiles += member.Files
			group.DropBytes += member.Bytes
		}
	}
	if err := rows.Err(); err != nil {
		return DupDirReview{}, err
	}
	out.PreviewToken = hex.EncodeToString(token.Sum(nil))
	out.GroupTotal = len(order)
	out.GroupLimit = limit
	open, done := []int{}, []int{}
	for _, grp := range order {
		if dupGroupHasPending(byGroup[grp]) {
			open = append(open, grp)
		} else {
			done = append(done, grp)
		}
	}
	out.PendingTotal, out.ReviewedTotal = len(open), len(done)
	for _, grp := range open {
		if len(out.Groups) >= limit {
			out.Truncated = true
			break
		}
		out.Groups = append(out.Groups, *byGroup[grp])
	}
	for _, grp := range done {
		out.Groups = append(out.Groups, *byGroup[grp])
	}
	return out, nil
}

// dupGroupHasPending reports whether a group still awaits a decision. The suggested-keep row
// stays pending for the life of the group — keep is a flag, not a verdict — so only the redundant
// copies decide whether the review item is finished.
func dupGroupHasPending(g *DupDirGroup) bool {
	for _, m := range g.Members {
		if !m.Keep && m.Status == dupDirPending {
			return true
		}
	}
	return false
}

// DupDirSelection names one folder the operator chose to act on.
type DupDirSelection struct {
	SourceID string `json:"source_id"`
	Dir      string `json:"dir"`
}

func dupDirSelectionKey(sourceID, dir string) string {
	return sourceID + dupDirKeySep + strings.ToLower(strings.Trim(dir, "/"))
}

// DupDirSourceReport says what one source's exclusion list became, so the console can report
// the new entry count and start that source's incremental scan.
type DupDirSourceReport struct {
	SourceID string `json:"source_id"`
	Added    int    `json:"added"`
	Entries  int    `json:"entries"`
}

// DupDirExcludeResult is the outcome of one confirmation.
type DupDirExcludeResult struct {
	Excluded int                  `json:"excluded"`
	Sources  []DupDirSourceReport `json:"sources"`
}

// matchDupDirs resolves a confirmation against the stored list. It returns the chosen
// members grouped by source, and refuses a selection that is unknown, already decided, or
// would leave a group with nothing indexed at all — excluding every copy of an album is how
// a review meant to tidy the library ends up emptying it.
func matchDupDirs(view DupDirReview, items []DupDirSelection) (map[string][]DupDirMember, error) {
	if len(items) == 0 {
		return nil, fmt.Errorf("%w：没有选择任何目录", ErrDupDirsSelection)
	}
	if len(items) > DupDirMaxItems {
		return nil, fmt.Errorf("%w：一次最多处理 %d 个目录", ErrDupDirsSelection, DupDirMaxItems)
	}
	want := map[string]bool{}
	for _, item := range items {
		if strings.TrimSpace(item.SourceID) == "" || strings.Trim(item.Dir, "/") == "" {
			return nil, fmt.Errorf("%w：目录必须同时给出音乐源和路径", ErrDupDirsSelection)
		}
		want[dupDirSelectionKey(item.SourceID, item.Dir)] = true
	}
	bySource := map[string][]DupDirMember{}
	for _, group := range view.Groups {
		pending, retained, picked := 0, 0, 0
		chosen := []DupDirMember{}
		for _, member := range group.Members {
			switch member.Status {
			case dupDirPending:
				pending++
			case dupDirDismissed:
				retained++
			}
			if !want[dupDirSelectionKey(member.SourceID, member.Dir)] {
				continue
			}
			if member.Status != dupDirPending {
				return nil, fmt.Errorf("%w：%s 已经处理过，请重新读取清单", ErrDupDirsSelection, member.Dir)
			}
			chosen = append(chosen, member)
			picked++
			delete(want, dupDirSelectionKey(member.SourceID, member.Dir))
		}
		if picked == 0 {
			continue
		}
		if pending-picked+retained <= 0 {
			label := group.Album
			if label == "" {
				label = group.Members[0].Dir
			}
			return nil, fmt.Errorf("%w：%s 的这几份都选了，会一份都不剩；每组请至少保留一份", ErrDupDirsSelection, label)
		}
		for _, member := range chosen {
			bySource[member.SourceID] = append(bySource[member.SourceID], member)
		}
	}
	if len(want) > 0 {
		return nil, fmt.Errorf("%w：%d 个目录已不在清单里，曲库可能刚扫描过", ErrDupDirsSelection, len(want))
	}
	if len(bySource) == 0 {
		return nil, fmt.Errorf("%w：没有可排除的目录", ErrDupDirsSelection)
	}
	return bySource, nil
}

// ExcludeDupDirs appends the chosen folders to each source's mounts.ignore_dirs. It is the
// only action this review list can take: files on the netdisk and on the NAS are never
// touched, and the whole change is undone by editing 忽略目录 back.
//
// Sources are written one at a time in a stable order, and a source whose list would become
// invalid — too long, too many entries, or a folder name carrying characters an entry cannot
// hold — fails that source's write with the reason naming the entry, before any row of the
// review list is marked for it. An earlier source in the same batch may already have been
// written; the console refreshes the list on any error, so what remains pending is visible.
func (s *Service) ExcludeDupDirs(ctx context.Context, previewToken string, items []DupDirSelection) (DupDirExcludeResult, error) {
	if strings.TrimSpace(previewToken) == "" {
		return DupDirExcludeResult{}, ErrDupDirsPreviewMismatch
	}
	view, err := s.ListDupDirs(ctx, 0)
	if err != nil {
		return DupDirExcludeResult{}, err
	}
	if previewToken != view.PreviewToken {
		return DupDirExcludeResult{}, ErrDupDirsPreviewMismatch
	}
	bySource, err := matchDupDirs(view, items)
	if err != nil {
		return DupDirExcludeResult{}, err
	}
	sources := make([]string, 0, len(bySource))
	for id := range bySource {
		sources = append(sources, id)
	}
	sort.Strings(sources)
	result := DupDirExcludeResult{Sources: []DupDirSourceReport{}}
	now := time.Now().Unix()
	for _, id := range sources {
		members := bySource[id]
		sort.Slice(members, func(i, j int) bool { return strings.ToLower(members[i].Dir) < strings.ToLower(members[j].Dir) })
		var current, name string
		// The name goes into a refusal so the operator sees which source said no, not a bare id.
		if err := s.reader().QueryRowContext(ctx, `SELECT ignore_dirs,COALESCE(NULLIF(label,''),NULLIF(share,''),NULLIF(target,''),id) FROM mounts WHERE id=?`, id).Scan(&current, &name); err != nil {
			// The source row is gone (or unreadable): the list the console is holding no
			// longer describes this library, which is exactly what a re-read answers.
			return result, fmt.Errorf("%w：读取该音乐源的忽略目录失败（%v）", ErrDupDirsPreviewMismatch, err)
		}
		merged := current
		for _, member := range members {
			merged += "\n" + member.Dir
		}
		next, err := NormalizeIgnoreDirs(merged)
		if err != nil {
			return result, fmt.Errorf("%s：%w", name, err)
		}
		before, after := dupDirEntryCount(current), dupDirEntryCount(next)
		if after != before {
			if _, err := s.db.ExecContext(ctx, `UPDATE mounts SET ignore_dirs=? WHERE id=?`, next, id); err != nil {
				return result, fmt.Errorf("写入忽略目录失败: %w", err)
			}
		}
		for _, member := range members {
			if _, err := s.db.ExecContext(ctx, `UPDATE dup_dirs SET status=?,updated_at=? WHERE source_id=? AND dir=?`,
				dupDirExcluded, now, member.SourceID, member.Dir); err != nil {
				return result, err
			}
		}
		added := after - before
		if added > len(members) {
			added = len(members)
		}
		if added < 0 {
			// The list already carried these folders, or held an entry the normalizer folded
			// away; every chosen folder is still marked, so the count of new entries says zero.
			added = 0
		}
		result.Excluded += len(members)
		result.Sources = append(result.Sources, DupDirSourceReport{SourceID: id, Added: added, Entries: after})
	}
	return result, nil
}

// dupDirEntryCount counts the lines a normalized mounts.ignore_dirs value holds. The
// canonical form is newline-separated with no blank line, so this is a split and not a parse.
func dupDirEntryCount(raw string) int {
	if raw == "" {
		return 0
	}
	return strings.Count(strings.Trim(raw, "\n"), "\n") + 1
}

// DismissDupDirs marks chosen folders as "not a duplicate, leave it alone" so an intentional
// second release stops being offered, or undoes that mark. Index rows and exclusion lists are
// untouched; a rebuild keeps the mark while the folder still clusters with another copy.
func (s *Service) DismissDupDirs(ctx context.Context, previewToken string, items []DupDirSelection, undo bool) (int, error) {
	if strings.TrimSpace(previewToken) == "" {
		return 0, ErrDupDirsPreviewMismatch
	}
	view, err := s.ListDupDirs(ctx, 0)
	if err != nil {
		return 0, err
	}
	if previewToken != view.PreviewToken {
		return 0, ErrDupDirsPreviewMismatch
	}
	if len(items) == 0 || len(items) > DupDirMaxItems {
		return 0, fmt.Errorf("%w：一次最多处理 %d 个目录", ErrDupDirsSelection, DupDirMaxItems)
	}
	want := map[string]bool{}
	for _, item := range items {
		if strings.TrimSpace(item.SourceID) == "" || strings.Trim(item.Dir, "/") == "" {
			return 0, fmt.Errorf("%w：目录必须同时给出音乐源和路径", ErrDupDirsSelection)
		}
		want[dupDirSelectionKey(item.SourceID, item.Dir)] = true
	}
	now := time.Now().Unix()
	changed := 0
	for _, group := range view.Groups {
		for _, member := range group.Members {
			key := dupDirSelectionKey(member.SourceID, member.Dir)
			if !want[key] {
				continue
			}
			delete(want, key)
			to := dupDirDismissed
			if undo {
				to = dupDirPending
				if member.Status != dupDirDismissed {
					continue
				}
			} else if member.Status != dupDirPending {
				return changed, fmt.Errorf("%w：%s 已经处理过，请重新读取清单", ErrDupDirsSelection, member.Dir)
			}
			if _, err := s.db.ExecContext(ctx, `UPDATE dup_dirs SET status=?,updated_at=? WHERE source_id=? AND dir=?`,
				to, now, member.SourceID, member.Dir); err != nil {
				return changed, err
			}
			changed++
		}
	}
	if len(want) > 0 {
		return changed, fmt.Errorf("%w：%d 个目录已不在清单里，曲库可能刚扫描过", ErrDupDirsSelection, len(want))
	}
	if changed == 0 && !undo {
		return 0, fmt.Errorf("%w：没有可标记的目录", ErrDupDirsSelection)
	}
	return changed, nil
}
