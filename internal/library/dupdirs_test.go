package library

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// dupRank is the source-kind lookup the cluster builder needs; the pure tests below name
// sources by role rather than by id so a rank change shows up as a flipped keep flag.
func dupRank(sourceID string) int {
	switch sourceID {
	case "local":
		return dupDirKeepRank("local")
	case "nas":
		return dupDirKeepRank("smb")
	case "webdav":
		return dupDirKeepRank(kindWebDAV)
	case "baidu":
		return dupDirKeepRank(kindBaidu)
	default:
		return dupDirKeepRank("unknown")
	}
}

func dupTrack(source, dir, name string, size int64, album, artist string) dupDirTrack {
	return dupDirTrack{
		sourceID: source,
		path:     dir + "/" + name,
		size:     size,
		album:    album,
		artist:   artist,
	}
}

// findDupCluster picks one group out of the builder's output by its kept folder, since the
// result is ordered by reclaimable bytes rather than by insertion.
func findDupCluster(t *testing.T, clusters []DupDirCluster, dir string) DupDirCluster {
	t.Helper()
	for _, c := range clusters {
		if len(c.Members) > 0 && c.Members[0].Dir == dir {
			return c
		}
	}
	t.Fatalf("no cluster kept by %q: %+v", dir, clusters)
	return DupDirCluster{}
}

func TestDupDirClustersMirrorsAcrossSources(t *testing.T) {
	album, artist := "Paris", "Sebastian Sternal Trio"
	tracks := []dupDirTrack{
		dupTrack("nas", "Sebastian Sternal Trio/Paris", "01.dsf", 1000, album, artist),
		dupTrack("nas", "Sebastian Sternal Trio/Paris", "02.dsf", 2000, album, artist),
		dupTrack("nas", "Sebastian Sternal Trio/Paris", "03.dsf", 3000, album, artist),
		// The same release inside a netdisk archive folder: same names, same sizes.
		dupTrack("webdav", "归档/Sebastian Sternal Trio - Paris", "01.dsf", 1000, album, artist),
		dupTrack("webdav", "归档/Sebastian Sternal Trio - Paris", "02.dsf", 2000, album, artist),
		dupTrack("webdav", "归档/Sebastian Sternal Trio - Paris", "03.dsf", 3000, "", ""),
	}
	clusters := dupDirClusters(tracks, dupRank)
	if len(clusters) != 1 {
		t.Fatalf("clusters = %d, want 1: %+v", len(clusters), clusters)
	}
	c := clusters[0]
	if c.Verdict != DupDirVerdictFull {
		t.Errorf("verdict = %q, want full", c.Verdict)
	}
	if len(c.Members) != 2 {
		t.Fatalf("members = %d, want 2", len(c.Members))
	}
	// The NAS copy is kept: a share on the LAN answers without a network round trip.
	if c.Members[0].SourceID != "nas" || !c.Members[0].Keep {
		t.Errorf("kept member = %+v, want the smb copy", c.Members[0])
	}
	if c.Members[1].SourceID != "webdav" || c.Members[1].Keep {
		t.Errorf("second member = %+v, want the netdisk copy not kept", c.Members[1])
	}
	if c.Members[1].Overlap != 100 || c.Members[1].Matched != 3 {
		t.Errorf("overlap = %d%% over %d files, want 100%% over 3", c.Members[1].Overlap, c.Members[1].Matched)
	}
	if c.DropFiles != 3 || c.DropBytes != 6000 {
		t.Errorf("drop = %d files / %d bytes, want 3 / 6000", c.DropFiles, c.DropBytes)
	}
	// The archive folder has no album tag of its own, so the group is labelled from the
	// kept copy — that is the card the operator recognises.
	if c.Album != album || c.Artist != artist {
		t.Errorf("label = %q / %q, want %q / %q", c.Artist, c.Album, artist, album)
	}
}

func TestDupDirClustersIgnoreUnusableFolders(t *testing.T) {
	cases := []struct {
		name   string
		tracks []dupDirTrack
	}{
		{
			// A folder at the source root has no path an exclusion entry can hold.
			name: "root folder",
			tracks: []dupDirTrack{
				dupTrack("nas", "", "01.flac", 100, "A", "X"),
				dupTrack("webdav", "", "01.flac", 100, "A", "X"),
			},
		},
		{
			// A size of zero means the probe never answered; a name match alone is not evidence.
			name: "unsized files",
			tracks: []dupDirTrack{
				dupTrack("nas", "X/A", "01.flac", 0, "A", "X"),
				dupTrack("webdav", "Y/A", "01.flac", 0, "A", "X"),
			},
		},
		{
			// Same names, different bytes: a re-encode, not a second copy of the same file.
			name: "re-encoded",
			tracks: []dupDirTrack{
				dupTrack("nas", "X/A", "01.flac", 100, "A", "X"),
				dupTrack("webdav", "Y/A", "01.flac", 250, "A", "X"),
			},
		},
		{
			// Below dupPartialPercent: sharing one track listing is a coincidence.
			name: "partial under threshold",
			tracks: []dupDirTrack{
				dupTrack("nas", "X/A", "01.flac", 100, "A", "X"),
				dupTrack("nas", "X/A", "02.flac", 100, "A", "X"),
				dupTrack("nas", "X/A", "03.flac", 100, "A", "X"),
				dupTrack("webdav", "Y/A", "01.flac", 100, "A", "X"),
				dupTrack("webdav", "Y/A", "09.flac", 100, "A", "X"),
			},
		},
	}
	for _, c := range cases {
		if got := dupDirClusters(c.tracks, dupRank); len(got) != 0 {
			t.Errorf("%s: clusters = %+v, want none", c.name, got)
		}
	}
}

func TestDupDirClustersPartialAboveThreshold(t *testing.T) {
	album, artist := "Solitude", "Alpha"
	tracks := []dupDirTrack{dupTrack("webdav", "Alpha/Solitude", "00 cover.txt", 50, "", "")}
	for i := 1; i <= 10; i++ {
		name := "0" + string(rune('0'+i)) + ".flac"
		if i == 10 {
			name = "10.flac"
		}
		tracks = append(tracks, dupTrack("nas", "Alpha/Solitude", name, int64(100*i), album, artist))
	}
	// The truncated netdisk copy holds 9 of the 10 files: 90% of the smaller side.
	for i := 1; i <= 9; i++ {
		name := "0" + string(rune('0'+i)) + ".flac"
		tracks = append(tracks, dupTrack("webdav", "Alpha/Solitude (2)", name, int64(100*i), album, artist))
	}
	clusters := dupDirClusters(tracks, dupRank)
	if len(clusters) != 1 {
		t.Fatalf("clusters = %d, want 1: %+v", len(clusters), clusters)
	}
	c := clusters[0]
	if c.Verdict != DupDirVerdictPartial {
		t.Errorf("verdict = %q, want partial", c.Verdict)
	}
	if c.Members[0].Overlap != 100 {
		t.Errorf("kept copy overlap = %d%%, want 100%%", c.Members[0].Overlap)
	}
	if c.Members[1].Overlap != 100 {
		t.Errorf("partial copy overlap = %d%% of its own files, want 100%% (9 of 9 audio + cover)", c.Members[1].Overlap)
	}
	// A non-kept partial member is listed but the console pre-selects only pending rows;
	// the verdict is what tells the operator it is not a mirror.
	if c.Members[1].Keep {
		t.Error("partial copy must not be the kept one")
	}
}

func TestDupDirClustersFourWayMirrorIsOneGroup(t *testing.T) {
	tracks := []dupDirTrack{}
	for _, source := range []string{"local", "nas", "webdav", "baidu"} {
		for _, name := range []string{"01.flac", "02.flac"} {
			tracks = append(tracks, dupTrack(source, "Box/Set "+source, name, 700, "Box", "Composer"))
		}
	}
	clusters := dupDirClusters(tracks, dupRank)
	if len(clusters) != 1 {
		t.Fatalf("clusters = %d, want one group of four: %+v", len(clusters), clusters)
	}
	c := clusters[0]
	if len(c.Members) != 4 {
		t.Fatalf("members = %d, want 4", len(c.Members))
	}
	// Kept order is the keep preference: local disk, then SMB, then each netdisk.
	want := []string{"local", "nas", "webdav", "baidu"}
	for i, source := range want {
		if c.Members[i].SourceID != source {
			t.Errorf("member %d = %s, want %s", i, c.Members[i].SourceID, source)
		}
		if c.Members[i].Keep != (i == 0) {
			t.Errorf("member %d keep = %v, want %v", i, c.Members[i].Keep, i == 0)
		}
	}
	if c.DropFiles != 6 || c.DropBytes != 4200 {
		t.Errorf("drop = %d files / %d bytes, want 6 / 4200", c.DropFiles, c.DropBytes)
	}
}

func TestDupDirClustersOrdersByReclaimableBytes(t *testing.T) {
	tracks := []dupDirTrack{
		dupTrack("nas", "Small/One", "01.flac", 100, "One", "X"),
		dupTrack("webdav", "Mirror/One", "01.flac", 100, "One", "X"),
		dupTrack("nas", "Big/Two", "01.flac", 9000, "Two", "Y"),
		dupTrack("webdav", "Mirror/Two", "01.flac", 9000, "Two", "Y"),
	}
	clusters := dupDirClusters(tracks, dupRank)
	if len(clusters) != 2 {
		t.Fatalf("clusters = %d, want 2", len(clusters))
	}
	if clusters[0].DropBytes != 9000 || clusters[1].DropBytes != 100 {
		t.Fatalf("order = %d then %d, want largest reclaim first", clusters[0].DropBytes, clusters[1].DropBytes)
	}
	if clusters[0].ID != 1 || clusters[1].ID != 2 {
		t.Errorf("group ids = %d, %d, want 1, 2", clusters[0].ID, clusters[1].ID)
	}
}

func TestDupDirClustersSkipsJunkAlbumTags(t *testing.T) {
	// One shared album tag on more folders than dupAlbumGroupCap is a junk value
	// ("Studio") rather than one release, so the pairwise pass never runs over it.
	tracks := []dupDirTrack{}
	for i := 0; i <= dupAlbumGroupCap; i++ {
		dir := "Vault/Release " + string(rune('A'+i%26)) + strings.Repeat("k", i)
		// Each folder differs by one byte, so nothing matches exactly either.
		tracks = append(tracks, dupTrack("nas", dir, "01.flac", int64(1000+i), "Studio", "Various"))
	}
	if got := dupDirClusters(tracks, dupRank); len(got) != 0 {
		t.Fatalf("clusters = %+v, want none over the album cap", got)
	}
}

// dupMountSource inserts a source row with the columns the review path reads: kind decides
// the kept copy, ignore_dirs is what the confirmation writes.
func dupMountSource(t *testing.T, s *Service, id, kind string) {
	t.Helper()
	_, err := s.db.Exec(`INSERT INTO mounts(id,host,share,target,kind,label,version,writable,status,detail,created_at,mounted_at,ignore_dirs)
		VALUES(?,?,?,?,?,?,?,0,?,?,?,?, '')`,
		id, "cloud", id, "/srv/"+id, kind, id, "v3", StatusMounted, "", 1, 0)
	if err != nil {
		t.Fatal(err)
	}
}

func dupSeedFile(t *testing.T, s *Service, id, source, rel string, size int64, album, artist string) {
	t.Helper()
	seedGroupedTrack(t, s, Track{
		ID: id, SourceID: source, Title: rel, Artist: artist, Album: album,
		RelPath: rel, Decodable: true, DurationMS: 1000, AddedAt: size,
		AlbumGroupArtist: artist, AlbumGroupKind: AlbumGroupSingle,
	})
	if _, err := s.db.Exec(`UPDATE tracks SET size=? WHERE id=?`, size, id); err != nil {
		t.Fatal(err)
	}
}

// dupMirror seeds the reported shape: one album on an SMB share and the identical file set
// inside a netdisk archive folder.
func dupMirror(t *testing.T, s *Service) (nas, cloud string) {
	t.Helper()
	nas, cloud = "mnt-nas", "mnt-cloud"
	dupMountSource(t, s, nas, "smb")
	dupMountSource(t, s, cloud, kindWebDAV)
	album, artist := "Paris", "Sebastian Sternal Trio"
	for i, size := range []int64{1000, 2000, 3000} {
		name := "0" + string(rune('1'+i)) + ".dsf"
		dupSeedFile(t, s, "n"+name, nas, "Sebastian Sternal Trio/Paris/"+name, size, album, artist)
		dupSeedFile(t, s, "c"+name, cloud, "归档/Sebastian Sternal Trio - Paris/"+name, size, album, artist)
	}
	return nas, cloud
}

func TestRefreshAndListDupDirs(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	nas, cloud := dupMirror(t, s)
	ctx := context.Background()
	written, err := s.RefreshDupDirs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// One row per folder, not per file: the review decides on directories.
	if written != 2 {
		t.Fatalf("rows = %d, want 2", written)
	}
	// A second rebuild is idempotent: the table is derived state, not a queue.
	if again, err := s.RefreshDupDirs(ctx); err != nil || again != written {
		t.Fatalf("rebuild = %d (%v), want %d", again, err, written)
	}
	review, err := s.ListDupDirs(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	if review.GroupTotal != 1 || review.GroupLimit != dupDirViewGroups || review.MemberTotal != 2 {
		t.Fatalf("review = %+v, want 1 group of 2 members", review)
	}
	if review.Truncated || review.Dismissed != 0 || review.PreviewToken == "" || review.GeneratedAt <= 0 {
		t.Fatalf("review fields = %+v", review)
	}
	if len(review.Groups) != 1 || len(review.Groups[0].Members) != 2 {
		t.Fatalf("groups = %+v", review.Groups)
	}
	group := review.Groups[0]
	if group.Verdict != DupDirVerdictFull || group.Album != "Paris" || group.Artist != "Sebastian Sternal Trio" {
		t.Fatalf("group = %+v", group)
	}
	// Both folders are listed, so the console can offer each one; the
	// kept side is the smb one and drop_* counts only the folder meant to go.
	if group.DropFiles != 3 || group.DropBytes != 6000 {
		t.Errorf("drop = %d files / %d bytes, want 3 / 6000", group.DropFiles, group.DropBytes)
	}
	keeps := 0
	for _, member := range group.Members {
		if member.Status != dupDirPending {
			t.Errorf("member %+v status = %q, want pending", member, member.Status)
		}
		if member.Keep {
			keeps++
			if member.SourceID != nas {
				t.Errorf("kept member is %s, want %s", member.SourceID, nas)
			}
		}
		if member.SourceID == cloud && strings.ToLower(member.Dir) != "归档/sebastian sternal trio - paris" {
			t.Errorf("cloud member dir = %q", member.Dir)
		}
	}
	if keeps != 1 {
		t.Errorf("keep flags = %d, want exactly 1", keeps)
	}
	// A read is a pure read: two reads of an unchanged table hand back the same token.
	again, err := s.ListDupDirs(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	if again.PreviewToken != review.PreviewToken {
		t.Fatal("preview token moved without a write")
	}
	if got, err := s.ListDupDirs(ctx, 1); err != nil || len(got.Groups) != 1 || got.Truncated {
		t.Fatalf("limit above group count = %+v (%v)", got, err)
	}
	// The limit truncates the page but never the token, so a group that scrolled off the
	// end still cannot be confirmed against a stale view.
	if got, err := s.ListDupDirs(ctx, 0); err != nil || got.GroupLimit != dupDirViewGroups {
		t.Fatalf("default limit = %+v (%v)", got, err)
	}
}

// dupSeedAlbum mirrors one album across the two sources dupMirror created, scaled so several
// groups rank differently by reclaimable size.
func dupSeedAlbum(t *testing.T, s *Service, nas, cloud, album string, unit int64) {
	t.Helper()
	artist := "Matching Artist"
	for i, n := range []string{"01", "02", "03"} {
		dupSeedFile(t, s, "n"+album+n, nas, artist+"/"+album+"/"+n+".dsf", unit*int64(i+1), album, artist)
		dupSeedFile(t, s, "c"+album+n, cloud, "归档/"+album+"/"+n+".dsf", unit*int64(i+1), album, artist)
	}
}

// Reviewed groups are the record of what the operator decided; a tight page limit may cut open
// ones off the end but must never hide a decided group, or its undo becomes unreachable.
func TestListDupDirsReturnsEveryReviewedGroup(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	nas, cloud := dupMirror(t, s)
	dupSeedAlbum(t, s, nas, cloud, "Tokyo", 500)
	dupSeedAlbum(t, s, nas, cloud, "Oslo", 300)
	ctx := context.Background()
	if _, err := s.RefreshDupDirs(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE dup_dirs SET status=? WHERE grp=(SELECT MAX(grp) FROM dup_dirs) AND keep_flag=0`,
		dupDirDismissed); err != nil {
		t.Fatal(err)
	}
	full, err := s.ListDupDirs(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	if full.GroupTotal != 3 || full.PendingTotal != 2 || full.ReviewedTotal != 1 {
		t.Fatalf("totals = %+v, want 3 groups / 2 pending / 1 reviewed", full)
	}
	if len(full.Groups) != 3 || full.Truncated {
		t.Fatalf("full read = %d groups truncated=%v, want 3 with no truncation", len(full.Groups), full.Truncated)
	}
	tight, err := s.ListDupDirs(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	if tight.PendingTotal != 2 || tight.ReviewedTotal != 1 || !tight.Truncated {
		t.Fatalf("tight totals = %+v, want the cap to report 2 pending / 1 reviewed and truncate", tight)
	}
	if len(tight.Groups) != 2 {
		t.Fatalf("tight page = %d groups, want the largest open one plus every reviewed one", len(tight.Groups))
	}
	if tight.Groups[0].Album != "Paris" || tight.Groups[1].Album != "Oslo" {
		t.Fatalf("tight page order = %q then %q, want Paris then the reviewed Oslo",
			tight.Groups[0].Album, tight.Groups[1].Album)
	}
	for _, m := range tight.Groups[1].Members {
		if !m.Keep && m.Status != dupDirDismissed {
			t.Errorf("reviewed member %+v, want the decision carried on the row", m)
		}
	}
}

func TestExcludeDupDirsWritesIgnoreDirsOnly(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	_, cloud := dupMirror(t, s)
	ctx := context.Background()
	if _, err := s.RefreshDupDirs(ctx); err != nil {
		t.Fatal(err)
	}
	review, err := s.ListDupDirs(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	dir := review.Groups[0].Members[1].Dir
	result, err := s.ExcludeDupDirs(ctx, review.PreviewToken, []DupDirSelection{{SourceID: cloud, Dir: dir}})
	if err != nil {
		t.Fatalf("ExcludeDupDirs: %v", err)
	}
	if result.Excluded != 1 || len(result.Sources) != 1 {
		t.Fatalf("result = %+v, want one folder in one source", result)
	}
	report := result.Sources[0]
	if report.SourceID != cloud || report.Added != 1 || report.Entries != 1 {
		t.Fatalf("report = %+v, want %s +1 entry of 1", report, cloud)
	}
	var ignore string
	if err := s.db.QueryRow(`SELECT ignore_dirs FROM mounts WHERE id=?`, cloud).Scan(&ignore); err != nil {
		t.Fatal(err)
	}
	if ignore != dir {
		t.Fatalf("ignore_dirs = %q, want %q", ignore, dir)
	}
	// The kept copy is untouched, and the NAS source gains nothing at all.
	var nasIgnore string
	if err := s.db.QueryRow(`SELECT ignore_dirs FROM mounts WHERE id=?`, "mnt-nas").Scan(&nasIgnore); err != nil {
		t.Fatal(err)
	}
	if nasIgnore != "" {
		t.Fatalf("smb ignore_dirs = %q, want untouched", nasIgnore)
	}
	after, err := s.ListDupDirs(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	if after.Dismissed != 0 || after.PreviewToken == review.PreviewToken {
		t.Fatalf("review after exclude = %+v", after)
	}
	statuses := map[string]string{}
	for _, member := range after.Groups[0].Members {
		statuses[member.SourceID+"\x00"+member.Dir] = member.Status
	}
	if statuses[cloud+"\x00"+dir] != dupDirExcluded {
		t.Errorf("excluded member status = %q, want excluded", statuses[cloud+"\x00"+dir])
	}
	if statuses["mnt-nas"+"\x00"+"Sebastian Sternal Trio/Paris"] != dupDirPending {
		t.Errorf("kept member status changed after exclusion")
	}
}

func TestExcludeDupDirsRejectsBadSelections(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	nas, cloud := dupMirror(t, s)
	ctx := context.Background()
	if _, err := s.RefreshDupDirs(ctx); err != nil {
		t.Fatal(err)
	}
	review, err := s.ListDupDirs(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	dir := review.Groups[0].Members[1].Dir
	items := []DupDirSelection{{SourceID: cloud, Dir: dir}}

	if _, err := s.ExcludeDupDirs(ctx, " ", items); !errors.Is(err, ErrDupDirsPreviewMismatch) {
		t.Errorf("blank token: err = %v, want preview mismatch", err)
	}
	if _, err := s.ExcludeDupDirs(ctx, "deadbeef", items); !errors.Is(err, ErrDupDirsPreviewMismatch) {
		t.Errorf("stale token: err = %v, want preview mismatch", err)
	}
	if _, err := s.ExcludeDupDirs(ctx, review.PreviewToken, nil); !errors.Is(err, ErrDupDirsSelection) {
		t.Errorf("empty batch: err = %v, want invalid selection", err)
	}
	if _, err := s.ExcludeDupDirs(ctx, review.PreviewToken, []DupDirSelection{{SourceID: cloud}}); !errors.Is(err, ErrDupDirsSelection) {
		t.Errorf("missing dir: err = %v, want invalid selection", err)
	}
	if _, err := s.ExcludeDupDirs(ctx, review.PreviewToken, []DupDirSelection{{SourceID: cloud, Dir: "没有/这个目录"}}); !errors.Is(err, ErrDupDirsSelection) {
		t.Errorf("unknown folder: err = %v, want invalid selection", err)
	}
	// Excluding both copies of the album empties the library instead of tidying it.
	both := []DupDirSelection{
		{SourceID: cloud, Dir: dir},
		{SourceID: nas, Dir: review.Groups[0].Members[0].Dir},
	}
	if _, err := s.ExcludeDupDirs(ctx, review.PreviewToken, both); !errors.Is(err, ErrDupDirsSelection) {
		t.Errorf("whole group: err = %v, want invalid selection", err)
	}
	var ignore string
	if err := s.db.QueryRow(`SELECT ignore_dirs FROM mounts WHERE id=?`, cloud).Scan(&ignore); err != nil {
		t.Fatal(err)
	}
	if ignore != "" {
		t.Fatalf("rejected batch still wrote ignore_dirs = %q", ignore)
	}
	// More folders than the exclusion list can ever hold is refused up front.
	big := make([]DupDirSelection, 0, DupDirMaxItems+1)
	for i := 0; i <= DupDirMaxItems; i++ {
		big = append(big, DupDirSelection{SourceID: cloud, Dir: "x/" + string(rune('a'+i%26)) + string(rune('a'+i/26))})
	}
	if _, err := s.ExcludeDupDirs(ctx, review.PreviewToken, big); !errors.Is(err, ErrDupDirsSelection) {
		t.Errorf("oversized batch: err = %v, want invalid selection", err)
	}
}

func TestDismissDupDirsSurvivesRebuild(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	_, cloud := dupMirror(t, s)
	ctx := context.Background()
	if _, err := s.RefreshDupDirs(ctx); err != nil {
		t.Fatal(err)
	}
	review, err := s.ListDupDirs(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	dir := review.Groups[0].Members[1].Dir
	items := []DupDirSelection{{SourceID: cloud, Dir: dir}}
	changed, err := s.DismissDupDirs(ctx, review.PreviewToken, items, false)
	if err != nil {
		t.Fatalf("DismissDupDirs: %v", err)
	}
	if changed != 1 {
		t.Fatalf("changed = %d, want 1", changed)
	}
	// A dismissal is a mark, not a write: no source's exclusion list moves.
	var ignore string
	if err := s.db.QueryRow(`SELECT ignore_dirs FROM mounts WHERE id=?`, cloud).Scan(&ignore); err != nil {
		t.Fatal(err)
	}
	if ignore != "" {
		t.Fatalf("dismiss wrote ignore_dirs = %q", ignore)
	}
	// The next scan rebuilds the table from scratch; the mark has to carry over, or an
	// intentional second release starts being offered again every night.
	if _, err := s.RefreshDupDirs(ctx); err != nil {
		t.Fatal(err)
	}
	after, err := s.ListDupDirs(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	if after.Dismissed != 1 {
		t.Fatalf("dismissed after rebuild = %d, want 1: %+v", after.Dismissed, after.Groups[0].Members)
	}
	// A dismissed folder cannot be excluded any more, and cannot be dismissed twice.
	if _, err := s.ExcludeDupDirs(ctx, after.PreviewToken, items); !errors.Is(err, ErrDupDirsSelection) {
		t.Errorf("exclude dismissed: err = %v, want invalid selection", err)
	}
	if _, err := s.DismissDupDirs(ctx, after.PreviewToken, items, false); !errors.Is(err, ErrDupDirsSelection) {
		t.Errorf("dismiss twice: err = %v, want invalid selection", err)
	}
	restored, err := s.ListDupDirs(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	if changed, err := s.DismissDupDirs(ctx, restored.PreviewToken, items, true); err != nil || changed != 1 {
		t.Fatalf("undo = %d (%v), want 1", changed, err)
	}
	back, err := s.ListDupDirs(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	if back.Dismissed != 0 {
		t.Fatalf("dismissed after undo = %d, want 0", back.Dismissed)
	}
	// Undoing a mark that is not there changes nothing, and says so instead of lying.
	if changed, err := s.DismissDupDirs(ctx, back.PreviewToken, items, true); err != nil || changed != 0 {
		t.Fatalf("undo of a pending folder = %d (%v), want 0", changed, err)
	}
	if _, err := s.DismissDupDirs(ctx, back.PreviewToken, []DupDirSelection{{SourceID: cloud, Dir: "无/无"}}, false); !errors.Is(err, ErrDupDirsSelection) {
		t.Errorf("dismiss unknown: err = %v, want invalid selection", err)
	}
}

// TestRefreshDupDirsReopensClearedExclusion is the undo path the panel promises: editing
// 忽略目录 back to empty must bring the folder into the list again instead of reporting a
// decision that no longer exists.
func TestRefreshDupDirsReopensClearedExclusion(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	_, cloud := dupMirror(t, s)
	ctx := context.Background()
	if _, err := s.RefreshDupDirs(ctx); err != nil {
		t.Fatal(err)
	}
	review, err := s.ListDupDirs(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	dir := review.Groups[0].Members[1].Dir
	if _, err := s.ExcludeDupDirs(ctx, review.PreviewToken, []DupDirSelection{{SourceID: cloud, Dir: dir}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE mounts SET ignore_dirs='' WHERE id=?`, cloud); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RefreshDupDirs(ctx); err != nil {
		t.Fatal(err)
	}
	after, err := s.ListDupDirs(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, member := range after.Groups[0].Members {
		if member.SourceID == cloud && member.Status != dupDirPending {
			t.Fatalf("cleared exclusion still reported as %q", member.Status)
		}
	}
}

func TestExcludeDupDirsAppendsToExistingIgnoreDirs(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	_, cloud := dupMirror(t, s)
	ctx := context.Background()
	if _, err := s.db.Exec(`UPDATE mounts SET ignore_dirs=? WHERE id=?`, "Other/Stuff", cloud); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RefreshDupDirs(ctx); err != nil {
		t.Fatal(err)
	}
	review, err := s.ListDupDirs(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	dir := review.Groups[0].Members[1].Dir
	result, err := s.ExcludeDupDirs(ctx, review.PreviewToken, []DupDirSelection{{SourceID: cloud, Dir: dir}})
	if err != nil {
		t.Fatal(err)
	}
	if result.Sources[0].Added != 1 || result.Sources[0].Entries != 2 {
		t.Fatalf("report = %+v, want 1 added to a 2-entry list", result.Sources[0])
	}
	var ignore string
	if err := s.db.QueryRow(`SELECT ignore_dirs FROM mounts WHERE id=?`, cloud).Scan(&ignore); err != nil {
		t.Fatal(err)
	}
	if ignore != "Other/Stuff\n"+dir {
		t.Fatalf("ignore_dirs = %q, want the old entry kept first", ignore)
	}
	// Confirming the same folder again is refused: it is no longer a pending choice, and
	// the operator's list must not grow a duplicate line.
	after, err := s.ListDupDirs(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ExcludeDupDirs(ctx, after.PreviewToken, []DupDirSelection{{SourceID: cloud, Dir: dir}}); !errors.Is(err, ErrDupDirsSelection) {
		t.Errorf("repeat exclude: err = %v, want invalid selection", err)
	}
}

func TestMatchDupDirsUsesTheStoredView(t *testing.T) {
	// Both copies still indexed, one of them already ignored by hand.
	view := DupDirReview{Groups: []DupDirGroup{{
		ID: 1,
		Members: []DupDirMember{
			{SourceID: "nas", Dir: "A/One", Status: dupDirPending, Keep: true},
			{SourceID: "cloud", Dir: "B/One", Status: dupDirPending},
			{SourceID: "cloud", Dir: "C/One", Status: dupDirExcluded},
		},
	}}}
	// Case and a trailing slash are the operator's typing, not part of the identity.
	bySource, err := matchDupDirs(view, []DupDirSelection{{SourceID: "cloud", Dir: "b/one/"}})
	if err != nil {
		t.Fatalf("match: %v", err)
	}
	if len(bySource) != 1 || len(bySource["cloud"]) != 1 || bySource["cloud"][0].Dir != "B/One" {
		t.Fatalf("match = %+v, want the stored member", bySource)
	}
	if _, err := matchDupDirs(view, []DupDirSelection{{SourceID: "cloud", Dir: "C/One"}}); !errors.Is(err, ErrDupDirsSelection) {
		t.Errorf("decided member: err = %v, want invalid selection", err)
	}
	// Excluding one of two live copies is the whole point of the review, so it must pass.
	if got, err := matchDupDirs(view, []DupDirSelection{{SourceID: "nas", Dir: "A/One"}}); err != nil || len(got["nas"]) != 1 {
		t.Fatalf("one of two copies = %+v (%v)", got, err)
	}
	// One pending folder left in the group: excluding it leaves nothing indexed at all.
	only := DupDirReview{Groups: []DupDirGroup{{
		ID: 2,
		Members: []DupDirMember{
			{SourceID: "nas", Dir: "A/Two", Status: dupDirPending, Keep: true},
			{SourceID: "cloud", Dir: "B/Two", Status: dupDirExcluded},
		},
	}}}
	if _, err := matchDupDirs(only, []DupDirSelection{{SourceID: "nas", Dir: "A/Two"}}); !errors.Is(err, ErrDupDirsSelection) {
		t.Errorf("last pending copy: err = %v, want invalid selection", err)
	}
	// A dismissed folder counts as kept, so the remaining pending copy may go.
	dismissed := DupDirReview{Groups: []DupDirGroup{{
		ID: 3,
		Members: []DupDirMember{
			{SourceID: "nas", Dir: "A/Three", Status: dupDirDismissed},
			{SourceID: "cloud", Dir: "B/Three", Status: dupDirPending},
		},
	}}}
	if got, err := matchDupDirs(dismissed, []DupDirSelection{{SourceID: "cloud", Dir: "B/Three"}}); err != nil || len(got["cloud"]) != 1 {
		t.Errorf("dismissed kept copy = %+v (%v), want the pick accepted", got, err)
	}
	// One batch may span sources; the write is grouped per source afterwards.
	across := DupDirReview{Groups: []DupDirGroup{
		{ID: 4, Members: []DupDirMember{
			{SourceID: "nas", Dir: "A/Four", Status: dupDirPending, Keep: true},
			{SourceID: "cloud", Dir: "B/Four", Status: dupDirPending},
		}},
		{ID: 5, Members: []DupDirMember{
			{SourceID: "nas", Dir: "A/Five", Status: dupDirPending, Keep: true},
			{SourceID: "baidu", Dir: "B/Five", Status: dupDirPending},
		}},
	}}
	if got, err := matchDupDirs(across, []DupDirSelection{
		{SourceID: "cloud", Dir: "B/Four"}, {SourceID: "baidu", Dir: "B/Five"},
	}); err != nil || len(got) != 2 {
		t.Fatalf("two sources in one batch = %+v (%v), want both", got, err)
	}
}
