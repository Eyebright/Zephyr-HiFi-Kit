package library

import (
	"bytes"
	"context"
	"errors"
	"path"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"hifihub/server/internal/catalog"
)

// liveIndexFake is an in-memory Baidu-shaped client: directory listings come
// from dirs (paginated with maxWindow so the walk has to follow hasMore),
// file bodies from bodies, and per-path failures from failOpen/dirErr.
type liveIndexFake struct {
	dirs      map[string][]RemoteEntry
	dirErr    map[string]error
	bodies    map[string][]byte
	failOpen  map[string]error
	stats     map[string]RemoteEntry
	maxWindow int
	listCalls []struct {
		dir           string
		offset, limit int
	}
	opens      []string
	statCalled []string
	closes     int
}

func (f *liveIndexFake) List(ctx context.Context, dir string) ([]RemoteEntry, error) {
	if err := f.dirErr[dir]; err != nil {
		return nil, err
	}
	return f.dirs[dir], nil
}

func (f *liveIndexFake) ListPage(ctx context.Context, dir string, offset, limit int) ([]RemoteEntry, bool, error) {
	f.listCalls = append(f.listCalls, struct {
		dir           string
		offset, limit int
	}{dir, offset, limit})
	if err := f.dirErr[dir]; err != nil {
		return nil, false, err
	}
	all := f.dirs[dir]
	if f.maxWindow > 0 && limit > f.maxWindow {
		limit = f.maxWindow
	}
	if offset > len(all) {
		offset = len(all)
	}
	end := offset + limit
	if end > len(all) {
		end = len(all)
	}
	return all[offset:end], end < len(all), nil
}

func (f *liveIndexFake) ListTree(ctx context.Context, fn func(RemoteEntry) error) (int, error) {
	return 0, errors.New("ListTree not used by live indexing")
}

func (f *liveIndexFake) Open(ctx context.Context, p string) (RemoteObject, error) {
	f.opens = append(f.opens, p)
	if err := f.failOpen[p]; err != nil {
		return nil, err
	}
	body, ok := f.bodies[p]
	if !ok {
		return nil, errors.New("文件不存在")
	}
	return &fakeObject{Reader: bytes.NewReader(body), size: int64(len(body))}, nil
}

func (f *liveIndexFake) Stat(ctx context.Context, p string) (RemoteEntry, error) {
	f.statCalled = append(f.statCalled, p)
	if e, ok := f.stats[p]; ok {
		return e, nil
	}
	if err := f.failOpen[p]; err != nil {
		return RemoteEntry{}, err
	}
	return RemoteEntry{Path: p, Name: path.Base(p), Size: int64(len(f.bodies[p]))}, nil
}

func (f *liveIndexFake) Incomplete() bool { return false }
func (f *liveIndexFake) Close()           { f.closes++ }

func liEntry(p string, dir bool, size int64, mtime time.Time) RemoteEntry {
	return RemoteEntry{Path: p, Name: path.Base(p), IsDir: dir, Size: size, Mtime: mtime}
}

func taggedFLAC(t *testing.T) []byte {
	t.Helper()
	base := rsFLAC(t)
	base[4] &^= 0x80 // STREAMINFO is no longer the last metadata block
	body := vorbisComment(t, map[string]string{
		"TITLE": "标签标题", "ARTIST": "标签歌手", "ALBUM": "标签专辑",
		"ALBUMARTIST": "专辑艺人", "TRACKNUMBER": "3", "DATE": "2020",
		"GENRE": "民谣", "COMPOSER": "作曲",
	})
	head := []byte{4 | 0x80, byte(len(body) >> 16), byte(len(body) >> 8), byte(len(body))}
	return append(append(base, head...), body...)
}

func liveIndexFixture(t *testing.T, s *Service, client RemoteClient, remotePath string) Mount {
	t.Helper()
	m := addMountedLocalSource(t, s, t.TempDir())
	if _, err := s.db.Exec(`UPDATE mounts SET kind=?, remote_path=? WHERE id=?`, kindBaidu, remotePath, m.ID); err != nil {
		t.Fatal(err)
	}
	m, err := s.GetMount(m.ID)
	if err != nil {
		t.Fatal(err)
	}
	orig := remoteClientFor
	t.Cleanup(func() { remoteClientFor = orig })
	remoteClientFor = func(*Service, Mount) (RemoteClient, error) { return client, nil }
	return m
}

func TestLiveIndexWritesProbesReusesRowsAndInvalidatesBrowse(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	flac := taggedFLAC(t)
	mtime := time.Unix(1700000123, 0)
	fake := &liveIndexFake{
		dirs: map[string][]RemoteEntry{
			"MUSIC/sub": {
				liEntry("MUSIC/sub/a.flac", false, int64(len(flac)), mtime),
				liEntry("MUSIC/sub/b.flac", false, 2048, mtime),
			},
		},
		bodies: map[string][]byte{"MUSIC/sub/a.flac": flac, "MUSIC/sub/b.flac": flac},
		stats: map[string]RemoteEntry{
			"MUSIC/sub/a.flac": liEntry("MUSIC/sub/a.flac", false, int64(len(flac)), mtime),
		},
	}
	m := liveIndexFixture(t, s, fake, "MUSIC")
	existingID := insertIndexedTrack(t, s, m.ID, "MUSIC/sub/b.flac", "旧标题")
	if _, err := s.db.Exec(`INSERT INTO track_identities(id,source_id,rel_path,added_at) VALUES(?,?,?,?)`,
		"trk-kept", m.ID, "MUSIC/sub/a.flac", int64(123)); err != nil {
		t.Fatal(err)
	}

	// Prime the live directory cache and observe the generation before indexing.
	if _, err := s.LiveBrowse(context.Background(), m.ID, "sub", 0, 100, false); err != nil {
		t.Fatalf("prime live browse: %v", err)
	}
	if len(s.liveCache) == 0 {
		t.Fatal("live cache was not populated before indexing")
	}
	genBefore := s.LibraryGeneration()
	listBefore := len(fake.listCalls)

	reply, err := s.IndexLiveTracks(context.Background(), m.ID,
		[]string{"sub/a.flac", "sub/b.flac", "sub/a.flac"}, nil)
	if err != nil {
		t.Fatalf("IndexLiveTracks: %v", err)
	}
	if reply.SourceID != m.ID || reply.Failed != 0 || reply.Truncated {
		t.Fatalf("reply envelope: %+v", reply)
	}
	if len(reply.Items) != 2 || len(reply.TrackIDs) != 2 {
		t.Fatalf("reply items: %+v", reply)
	}
	if reply.TrackIDs[0] != "trk-kept" || reply.TrackIDs[1] != existingID {
		t.Fatalf("track ids = %v, want kept identity and reused existing row", reply.TrackIDs)
	}
	for i, want := range []string{"sub/a.flac", "sub/b.flac"} {
		if reply.Items[i].Value != want || reply.Items[i].TrackID != reply.TrackIDs[i] || reply.Items[i].Track == nil || reply.Items[i].Error != "" {
			t.Fatalf("item %d: %+v", i, reply.Items[i])
		}
	}
	if len(fake.opens) != 1 || fake.opens[0] != "MUSIC/sub/a.flac" {
		t.Fatalf("opens = %v, want only the unindexed file probed", fake.opens)
	}

	stored, err := s.GetTrack("trk-kept")
	if err != nil {
		t.Fatalf("GetTrack: %v", err)
	}
	if stored.RelPath != "MUSIC/sub/a.flac" || stored.SourceID != m.ID || stored.AddedAt != 123 {
		t.Fatalf("identity fields: %+v", stored)
	}
	if stored.Path != filepath.Join(s.remoteDir(m.ID), filepath.FromSlash("MUSIC/sub/a.flac")) {
		t.Fatalf("path = %q", stored.Path)
	}
	if stored.Title != "标签标题" || stored.Artist != "标签歌手" || stored.Album != "标签专辑" ||
		stored.AlbumArtist != "专辑艺人" || stored.TrackNumber != 3 {
		t.Fatalf("tag fields: %+v", stored)
	}
	if stored.Genre != "民谣" || stored.Composer != "作曲" || stored.Year != 2020 {
		t.Fatalf("tag fields: %+v", stored)
	}
	if !stored.Decodable || stored.Codec != "flac" || stored.Size != int64(len(flac)) || stored.MtimeNS != mtime.UnixNano() || stored.DurationMS == 0 {
		t.Fatalf("probe fields: %+v", stored)
	}
	if _, err := s.GetTrack(existingID); err != nil {
		t.Fatalf("existing row disappeared: %v", err)
	}
	if got := s.LibraryGeneration(); got <= genBefore {
		t.Fatalf("library generation did not advance: %d -> %d", genBefore, got)
	}
	if len(s.liveCache) != 0 {
		t.Fatalf("live cache not invalidated: %d entries", len(s.liveCache))
	}

	// The next live browse must recompute and join the newly indexed row.
	page, err := s.LiveBrowse(context.Background(), m.ID, "sub", 0, 100, false)
	if err != nil {
		t.Fatalf("live browse after index: %v", err)
	}
	if len(fake.listCalls) <= listBefore {
		t.Fatal("live browse served stale cached page after indexing")
	}
	kinds := map[string]string{}
	for _, it := range page.Items {
		if it.Kind != "track" || it.Track == nil {
			t.Fatalf("live page item: %+v", it)
		}
		kinds[it.Track.RelPath] = it.Kind
		if it.SourceKind != kindBaidu {
			t.Fatalf("source kind: %+v", it)
		}
	}
	if kinds["MUSIC/sub/a.flac"] != "track" || kinds["MUSIC/sub/b.flac"] != "track" {
		t.Fatalf("live page after index: %+v", page.Items)
	}
	if page.SourceKind != kindBaidu {
		t.Fatalf("page source kind = %q", page.SourceKind)
	}
	// Identity persisted for the new track.
	var ident int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM track_identities WHERE source_id=? AND rel_path=? AND id=?`,
		m.ID, "MUSIC/sub/a.flac", "trk-kept").Scan(&ident); err != nil || ident != 1 {
		t.Fatalf("identity row: %d %v", ident, err)
	}
}

func TestLiveIndexWalksFoldersRecursivelyWithPagingAndPartialFailures(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	flac := rsFLAC(t)
	mtime := time.Unix(1700000000, 0)
	subEntries := []RemoteEntry{
		liEntry("MUSIC/sub/notes.txt", false, 10, mtime),
		liEntry("MUSIC/sub/b.flac", false, int64(len(flac)), mtime),
		liEntry("MUSIC/sub/deep", true, 0, mtime),
		liEntry("MUSIC/sub/.hidden.flac", false, 11, mtime),
		liEntry("MUSIC/sub/a.flac", false, int64(len(flac)), mtime),
		liEntry("MUSIC/sub/broken.flac", false, 12, mtime),
		liEntry("MUSIC/sub/.hidden-dir", true, 0, mtime),
	}
	fake := &liveIndexFake{
		dirs: map[string][]RemoteEntry{
			"MUSIC/sub":         subEntries,
			"MUSIC/sub/deep":    {liEntry("MUSIC/sub/deep/c.flac", false, int64(len(flac)), mtime)},
			"MUSIC/other":       {liEntry("MUSIC/other/d.flac", false, int64(len(flac)), mtime), liEntry("MUSIC/other/empty", true, 0, mtime)},
			"MUSIC/other/empty": {},
		},
		dirErr:    map[string]error{"MUSIC/missing": errors.New("403 列目录失败")},
		bodies:    map[string][]byte{"MUSIC/sub/a.flac": flac, "MUSIC/sub/b.flac": flac, "MUSIC/sub/deep/c.flac": flac, "MUSIC/other/d.flac": flac},
		failOpen:  map[string]error{"MUSIC/sub/broken.flac": errors.New("403 文件不可读")},
		maxWindow: 2,
	}
	m := liveIndexFixture(t, s, fake, "MUSIC")
	reply, err := s.IndexLiveTracks(context.Background(), m.ID, nil, []string{"sub", "other", "missing"})
	if err != nil {
		t.Fatalf("IndexLiveTracks: %v", err)
	}
	if reply.Failed != 2 || reply.Truncated {
		t.Fatalf("reply: %+v", reply)
	}
	if len(reply.TrackIDs) != 4 {
		t.Fatalf("track ids = %v, want 4 indexed tracks", reply.TrackIDs)
	}
	var trackValues, errorsSeen []string
	seenIDs := map[string]bool{}
	for _, it := range reply.Items {
		if it.Error != "" {
			errorsSeen = append(errorsSeen, it.Value)
			continue
		}
		trackValues = append(trackValues, it.Value)
		if seenIDs[it.TrackID] {
			t.Fatalf("duplicate track id %q", it.TrackID)
		}
		seenIDs[it.TrackID] = true
	}
	wantValues := []string{"sub/a.flac", "sub/b.flac", "other/d.flac", "sub/deep/c.flac"}
	if strings.Join(trackValues, ",") != strings.Join(wantValues, ",") {
		t.Fatalf("track order = %v, want %v", trackValues, wantValues)
	}
	if strings.Join(errorsSeen, ",") != "missing,sub/broken.flac" {
		t.Fatalf("error items = %v", errorsSeen)
	}
	for _, it := range reply.Items {
		if it.Value == "sub/broken.flac" && (!strings.Contains(it.Error, "不可读")) {
			t.Fatalf("broken error detail: %+v", it)
		}
		if it.Value == "missing" && !strings.Contains(it.Error, "列目录失败") {
			t.Fatalf("directory error detail: %+v", it)
		}
	}
	// Pagination: all five raw sub entries (including skipped ones) must be
	// walked through maxWindow=2 windows rather than stopping at the first page.
	windows := 0
	for _, c := range fake.listCalls {
		if c.dir == "MUSIC/sub" {
			windows++
		}
	}
	if windows != 4 {
		t.Fatalf("MUSIC/sub windows = %d, want 4 past the first window: %+v", windows, fake.listCalls)
	}
	if len(fake.opens) != 5 {
		t.Fatalf("opens = %v, want four readable files plus one failing", fake.opens)
	}
	tracks, err := s.ListTracks(m.ID)
	if err != nil || len(tracks) != 4 {
		t.Fatalf("stored tracks = %d %v", len(tracks), err)
	}
	for _, tr := range tracks {
		if tr.RelPath[:6] != "MUSIC/" {
			t.Fatalf("stored rel path not account-relative: %+v", tr)
		}
		if strings.HasPrefix(tr.Title, "标签") {
			t.Fatalf("unexpected tag title: %+v", tr)
		}
	}
}

func TestLiveIndexDepthCapMarksTruncated(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	dirs := map[string][]RemoteEntry{}
	cur := "MUSIC/d"
	mtime := time.Unix(1700000000, 0)
	for depth := 0; depth <= liveIndexMaxDepth; depth++ {
		child := cur + "/d"
		dirs[cur] = []RemoteEntry{liEntry(child, true, 0, mtime)}
		cur = child
	}
	fake := &liveIndexFake{dirs: dirs, bodies: map[string][]byte{}, stats: map[string]RemoteEntry{}}
	m := liveIndexFixture(t, s, fake, "MUSIC")
	reply, err := s.IndexLiveTracks(context.Background(), m.ID, nil, []string{"d"})
	if err != nil {
		t.Fatalf("IndexLiveTracks: %v", err)
	}
	if !reply.Truncated || len(reply.TrackIDs) != 0 || reply.Failed != 0 {
		t.Fatalf("depth cap reply: %+v", reply)
	}
	if len(fake.listCalls) != liveIndexMaxDepth+1 {
		t.Fatalf("directories listed = %d, want %d", len(fake.listCalls), liveIndexMaxDepth+1)
	}
}

func TestLiveIndexRejectsUnsupportedKindsAndInvalidInput(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	flac := rsFLAC(t)
	client := &liveIndexFake{bodies: map[string][]byte{"MUSIC/a.flac": flac}, stats: map[string]RemoteEntry{}}
	orig := remoteClientFor
	t.Cleanup(func() { remoteClientFor = orig })
	builds := 0
	remoteClientFor = func(*Service, Mount) (RemoteClient, error) { builds++; return client, nil }

	local := addMountedLocalSource(t, s, t.TempDir())
	if _, err := s.IndexLiveTracks(context.Background(), local.ID, []string{"a.flac"}, nil); !errors.Is(err, ErrLiveIndexUnsupported) {
		t.Fatalf("local source: %v", err)
	}
	webdav := addMountedLocalSource(t, s, t.TempDir())
	if _, err := s.db.Exec(`UPDATE mounts SET kind=? WHERE id=?`, kindWebDAV, webdav.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.IndexLiveTracks(context.Background(), webdav.ID, []string{"a.flac"}, nil); !errors.Is(err, ErrLiveIndexUnsupported) {
		t.Fatalf("webdav source: %v", err)
	}
	if _, err := s.IndexLiveTracks(context.Background(), "missing", []string{"a.flac"}, nil); !errors.Is(err, catalog.ErrNotFound) {
		t.Fatalf("missing source: %v", err)
	}
	if builds != 0 {
		t.Fatalf("unsupported sources opened a remote client: %d", builds)
	}

	m := liveIndexFixture(t, s, client, "MUSIC")
	badCases := []struct {
		name  string
		paths []string
		dirs  []string
	}{
		{"empty selection", nil, nil},
		{"traversal", []string{"../secret.flac"}, nil},
		{"nested traversal", []string{"sub/../../secret.flac"}, nil},
		{"hidden file", []string{".hidden.flac"}, nil},
		{"not audio", []string{"sub/notes.txt"}, nil},
		{"cue sheet", []string{"sub/a.cue"}, nil},
		{"empty directory", nil, []string{""}},
		{"empty path", []string{"  "}, nil},
	}
	for _, tc := range badCases {
		if _, err := s.IndexLiveTracks(context.Background(), m.ID, tc.paths, tc.dirs); !IsRemoteConfigError(err) {
			t.Fatalf("%s: err = %v, want remote config error", tc.name, err)
		}
	}
	manyPaths := make([]string, liveIndexMaxPaths+1)
	for i := range manyPaths {
		manyPaths[i] = "a.flac"
	}
	if _, err := s.IndexLiveTracks(context.Background(), m.ID, manyPaths, nil); !IsRemoteConfigError(err) {
		t.Fatalf("too many paths: %v", err)
	}
	manyDirs := make([]string, liveIndexMaxFolders+1)
	for i := range manyDirs {
		manyDirs[i] = "sub"
	}
	if _, err := s.IndexLiveTracks(context.Background(), m.ID, nil, manyDirs); !IsRemoteConfigError(err) {
		t.Fatalf("too many directories: %v", err)
	}
	if len(client.listCalls) != 0 || len(client.statCalled) != 0 || len(client.opens) != 0 {
		t.Fatalf("invalid input reached the remote: lists=%d stats=%d opens=%d", len(client.listCalls), len(client.statCalled), len(client.opens))
	}

	// A running scan holds the per-source slot; on-demand indexing must refuse
	// instead of racing the scan walk with a second identity snapshot.
	if !s.scheduler.lockSource(m.ID) {
		t.Fatal("could not claim scheduler slot")
	}
	if _, err := s.IndexLiveTracks(context.Background(), m.ID, []string{"a.flac"}, nil); !errors.Is(err, ErrLibraryBusy) {
		t.Fatalf("busy source: %v", err)
	}
	s.scheduler.unlockSource(m.ID)
	if len(client.opens) != 0 {
		t.Fatalf("busy call reached the remote: %v", client.opens)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.IndexLiveTracks(ctx, m.ID, []string{"a.flac"}, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled context: %v", err)
	}
	if len(client.opens) != 0 {
		t.Fatalf("cancelled call reached the remote: %v", client.opens)
	}
}
