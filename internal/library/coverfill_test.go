package library

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"hifihub/server/internal/coverart"
)

// The fill worker is the part of the library that reaches outside it, so these tests hold it to
// the two promises the feature rests on: a picture the user already owns is never worth a
// network request, and a picture nobody can be shown to be right about is never worth writing.

const (
	testReleaseMBID = "a1b2c3d4-1111-2222-3333-444455556666"
	testGroupMBID   = "a1b2c3d4-aaaa-bbbb-cccc-444455556666"
)

// coverFixture is a library with one local source and a stand-in for both open databases that
// counts every request it receives. Routing is by exact path, because the archive's listing and
// its three image sizes differ only by suffix and a prefix match would answer an image request
// with JSON.
type coverFixture struct {
	t        *testing.T
	svc      *Service
	mount    Mount
	root     string
	albumDir string
	srv      *httptest.Server

	hitsMu sync.Mutex
	hits   []string
}

func newCoverFixture(t *testing.T) *coverFixture {
	t.Helper()
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	root := t.TempDir()
	// Normalize the root path to match what localDirectory/resolveLocalDir returns.
	// On Windows GitHub runners, t.TempDir() may return a short path (e.g., RUNNER~1)
	// that filepath.EvalSymlinks resolves to a long path, causing path comparisons to fail.
	if resolved, err := filepath.EvalSymlinks(filepath.Clean(root)); err == nil {
		root = resolved
	}
	fx := &coverFixture{t: t, svc: s, root: root, mount: insertMounted(t, s, root)}
	fx.albumDir = filepath.Join(root, "The Beatles", "Abbey Road")
	if err := os.MkdirAll(fx.albumDir, 0o755); err != nil {
		t.Fatal(err)
	}
	return fx
}

func (fx *coverFixture) serve(routes map[string]http.HandlerFunc) {
	fx.t.Helper()
	fx.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fx.hitsMu.Lock()
		fx.hits = append(fx.hits, r.URL.Path+"?"+r.URL.RawQuery)
		fx.hitsMu.Unlock()
		if h, ok := routes[r.URL.Path]; ok {
			h(w, r)
			return
		}
		http.NotFound(w, r)
	}))
	fx.t.Cleanup(fx.srv.Close)
}

func (fx *coverFixture) requests() []string {
	fx.hitsMu.Lock()
	defer fx.hitsMu.Unlock()
	return append([]string{}, fx.hits...)
}

// configure turns the worker on against the stand-ins. The gap floor each client imposes is real
// here, so a test that touches MusicBrainz twice pays about a second for it — the price of
// testing the pacing that protects the service.
func (fx *coverFixture) configure(o CoverOptions) {
	fx.t.Helper()
	o.Online = true
	o.AutoFill = true
	o.MBBase = fx.srv.URL
	o.CAABase = fx.srv.URL
	o.Batch = 50
	fx.svc.SetCoverOptions(o)
}

// addAlbum files a complete album's worth of tracks with no cover, the way a scan that found no
// art would have left them.
func (fx *coverFixture) addAlbum(album, artist string, tracks, year int) {
	fx.t.Helper()
	dir := filepath.Join(fx.root, artist, album)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		fx.t.Fatal(err)
	}
	for i := 1; i <= tracks; i++ {
		name := fmt.Sprintf("%02d track.flac", i)
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte("fake audio"), 0o644); err != nil {
			fx.t.Fatal(err)
		}
		// 18 columns, 18 values: id, mount, path, rel, title, artist, album, codec, container,
		// scanned_at, cover_hash, year, track, disc, album_artist, group_artist, group_kind,
		// compilation.
		_, err := fx.svc.db.Exec(`INSERT INTO tracks
			(id,source_id,path,rel_path,title,artist,album,codec,container,scanned_at,cover_hash,
			 year,track_number,disc_number,album_artist,album_group_artist,album_group_kind,compilation)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			"trk-"+artist+"-"+album+"-"+name, fx.mount.ID, path, filepath.Join(artist, album, name),
			fmt.Sprintf("Track %d", i), artist, album, "flac", "flac", 1, "", year, i, 1,
			artist, artist, AlbumGroupTag, 0)
		if err != nil {
			fx.t.Fatal(err)
		}
	}
}

func (fx *coverFixture) album() {
	fx.t.Helper()
	fx.addAlbum("Abbey Road", "The Beatles", 17, 1969)
}

// fillAlbumWithArt is what a scan that found a picture produces, and the case the queue must
// ignore.
func (fx *coverFixture) fillAlbumWithArt(album string) string {
	fx.t.Helper()
	sum := sha256.Sum256([]byte("art the library already had"))
	hash := hex.EncodeToString(sum[:])
	if err := fx.svc.art.PutOriginal(hash, []byte("art the library already had")); err != nil {
		fx.t.Fatal(err)
	}
	if _, err := fx.svc.db.Exec(`UPDATE tracks SET cover_hash=? WHERE album=?`, hash, album); err != nil {
		fx.t.Fatal(err)
	}
	return hash
}

func (fx *coverFixture) enqueue() int {
	fx.t.Helper()
	n, err := fx.svc.EnqueueCoverJobs(context.Background())
	if err != nil {
		t2(fx.t, err)
	}
	return n
}

func t2(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func (fx *coverFixture) enqueueAndPass() coverStats {
	fx.t.Helper()
	fx.enqueue()
	return fx.svc.runCoverPass(context.Background())
}

func (fx *coverFixture) setJobMBID(album, artist, mbid string) {
	fx.t.Helper()
	_, err := fx.svc.db.Exec(`UPDATE album_cover_jobs SET mbid=? WHERE album_key=?`,
		mbid, coverQueueKey(artist, album))
	t2(fx.t, err)
}

func (fx *coverFixture) job(album, artist string) (state, source, hash, lastErr string, score, attempts int) {
	fx.t.Helper()
	err := fx.svc.db.QueryRow(`SELECT state, source, cover_hash, last_error, score, attempts
		FROM album_cover_jobs WHERE album_key=?`, coverQueueKey(artist, album)).
		Scan(&state, &source, &hash, &lastErr, &score, &attempts)
	if err != nil {
		fx.t.Fatalf("no job for %q/%q: %v", artist, album, err)
	}
	return
}

func (fx *coverFixture) jobColumn(album, artist, column string) string {
	fx.t.Helper()
	var out string
	err := fx.svc.db.QueryRow(`SELECT `+column+` FROM album_cover_jobs WHERE album_key=?`,
		coverQueueKey(artist, album)).Scan(&out)
	if err != nil {
		fx.t.Fatalf("read %s: %v", column, err)
	}
	return out
}

func (fx *coverFixture) trackCoverHash(album string) string {
	fx.t.Helper()
	var hash string
	if err := fx.svc.db.QueryRow(`SELECT cover_hash FROM tracks WHERE album=? LIMIT 1`, album).Scan(&hash); err != nil {
		fx.t.Fatal(err)
	}
	return hash
}

func (fx *coverFixture) provenance(hash string) (source, sourceID, url string, width, height int) {
	fx.t.Helper()
	err := fx.svc.db.QueryRow(`SELECT source, source_id, source_url, width, height
		FROM cover_provenance WHERE hash=?`, hash).Scan(&source, &sourceID, &url, &width, &height)
	if err != nil {
		fx.t.Fatalf("no provenance for %s: %v", shortHash(hash), err)
	}
	return
}

func shortHash(hash string) string {
	if len(hash) > 8 {
		return hash[:8]
	}
	return hash
}

// coverImage draws a picture with real detail, so it is neither flat nor degenerate.
func coverImage(t *testing.T, width, height int, alpha bool) []byte {
	t.Helper()
	if alpha {
		img := image.NewNRGBA(image.Rect(0, 0, width, height))
		for y := 0; y < height; y++ {
			for x := 0; x < width; x++ {
				i := (y*width + x) * 4
				img.Pix[i] = byte(x)
				img.Pix[i+1] = byte(y)
				img.Pix[i+2] = byte(x ^ y)
				img.Pix[i+3] = byte(128 + (x+y)%128)
			}
		}
		var buf bytes.Buffer
		if err := png.Encode(&buf, img); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			i := (y*width + x) * 4
			img.Pix[i] = byte(x)
			img.Pix[i+1] = byte(y)
			img.Pix[i+2] = byte(x ^ y)
			img.Pix[i+3] = 255
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// uniformImage is one flat grey: the placeholder a tagger leaves behind, never a cover.
func uniformImage(t *testing.T, size int) []byte {
	t.Helper()
	img := image.NewGray(image.Rect(0, 0, size, size))
	for i := range img.Pix {
		img.Pix[i] = 128
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func imageHandler(data []byte, mime string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", mime)
		_, _ = w.Write(data)
	}
}

func notFound(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) }

func jsonHandler(v any) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
}

// releaseWith builds one MusicBrainz release document. Writing the payload rather than the
// struct keeps these tests reading like the service's own answers.
func releaseWith(fields map[string]any) map[string]any {
	out := map[string]any{
		"id":            testReleaseMBID,
		"title":         "Abbey Road",
		"date":          "1969-09-26",
		"track-count":   17,
		"status":        "Official",
		"artist-credit": []map[string]any{{"name": "The Beatles"}},
		"release-group": map[string]any{"id": testGroupMBID, "primary-type": "Album"},
	}
	for k, v := range fields {
		out[k] = v
	}
	return out
}

func releaseJSON(t *testing.T, fields map[string]any) coverart.Release {
	t.Helper()
	b, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	var rel coverart.Release
	if err := json.Unmarshal(b, &rel); err != nil {
		t.Fatal(err)
	}
	return rel
}

func mbSearchHandler(releases ...coverart.Release) http.HandlerFunc {
	return jsonHandler(map[string]any{"releases": releases, "count": len(releases)})
}

// caaRoutes describes one archive entry: its listing plus the three front sizes the cascade
// asks for, each of which the test decides exists or not.
func caaRoutes(base string, imageID int64, approved bool, sizes map[string][]byte) map[string]http.HandlerFunc {
	out := map[string]http.HandlerFunc{base: jsonHandler(map[string]any{
		"images": []map[string]any{{"id": imageID, "types": []string{"Front"}, "front": true, "approved": approved}},
	})}
	for size, data := range sizes {
		path := base + "/front"
		if size != "" {
			path += "-" + size
		}
		if data == nil {
			out[path] = http.HandlerFunc(notFound)
			continue
		}
		out[path] = imageHandler(data, http.DetectContentType(data))
	}
	return out
}

func mergeRoutes(sets ...map[string]http.HandlerFunc) map[string]http.HandlerFunc {
	out := map[string]http.HandlerFunc{}
	for _, set := range sets {
		for k, v := range set {
			out[k] = v
		}
	}
	return out
}

func TestCoverEnqueueOnlyAlbumsWithoutArt(t *testing.T) {
	fx := newCoverFixture(t)
	fx.serve(map[string]http.HandlerFunc{})
	fx.svc.SetCoverOptions(CoverOptions{AutoFill: true})
	fx.album()
	fx.addAlbum("1967-1970", "The Beatles", 2, 1973)
	fx.fillAlbumWithArt("1967-1970")
	// An album nobody can name is not an album a stranger can identify.
	fx.addAlbum(unidentifiedAlbumPrefix+"现场", "The Beatles", 1, 0)
	if n := fx.enqueue(); n != 1 {
		t.Fatalf("queued %d albums, want the one that has no art and a name", n)
	}
	// The key names the album, not the folder, so a retag or a rename must not re-ask.
	if coverQueueKey("The Beatles", "Abbey Road") != coverQueueKey("the beatles", "Abbey Road (1969 Remaster)") {
		t.Fatal("album key must ignore case and bracketed decoration")
	}
	if coverQueueKey("The Beatles", "Abbey Road") == coverQueueKey("The Beatles", "Rubber Soul") {
		t.Fatal("different albums must not share a key")
	}
}

func TestCoverEnqueueNeedsAutoFillOn(t *testing.T) {
	fx := newCoverFixture(t)
	fx.serve(map[string]http.HandlerFunc{})
	fx.album()
	fx.svc.SetCoverOptions(CoverOptions{AutoFill: false, Online: true})
	if n := fx.enqueue(); n != 0 {
		t.Fatalf("queued %d with auto-fill off, want none", n)
	}
}

func TestCoverFillSidecarAsksNobody(t *testing.T) {
	fx := newCoverFixture(t)
	fx.serve(map[string]http.HandlerFunc{})
	fx.configure(CoverOptions{})
	fx.album()
	sidecar := coverImage(t, 600, 600, false)
	if err := os.WriteFile(filepath.Join(fx.albumDir, "folder.jpg"), sidecar, 0o644); err != nil {
		t.Fatal(err)
	}
	stats := fx.enqueueAndPass()
	if stats.Resolved != 1 || stats.Local != 1 {
		t.Fatalf("stats %+v, want one local resolve", stats)
	}
	if got := fx.requests(); len(got) != 0 {
		t.Fatalf("an album with its own art sent %v", got)
	}
	hash := fx.trackCoverHash("Abbey Road")
	sum := sha256.Sum256(sidecar)
	if hash != hex.EncodeToString(sum[:]) {
		t.Fatalf("sidecar bytes must be filed unchanged: %s", hash)
	}
	source, _, _, w, h := fx.provenance(hash)
	if source != coverSourceSidecar || w != 600 || h != 600 {
		t.Fatalf("provenance %q %d×%d", source, w, h)
	}
	state, _, _, _, _, attempts := fx.job("Abbey Road", "The Beatles")
	if state != coverStateResolved || attempts != 1 {
		t.Fatalf("state %q attempts %d", state, attempts)
	}
}

func TestCoverFillPrefersEmbeddedPicture(t *testing.T) {
	fx := newCoverFixture(t)
	fx.serve(map[string]http.HandlerFunc{})
	fx.configure(CoverOptions{})
	fx.album()
	embeddedPath, art := buildCoveredFLAC(t, fx.albumDir, 700)
	if err := os.WriteFile(filepath.Join(fx.albumDir, "folder.jpg"), coverImage(t, 600, 600, false), 0o644); err != nil {
		t.Fatal(err)
	}
	// Point one track of the album at the file that carries the picture, as the row a scan would
	// have produced: the filler reads the album's representative file, which is the
	// lexicographically smallest path in the group.
	if _, err := fx.svc.db.Exec(`UPDATE tracks SET path=?, rel_path=?, cover_hash=''
		WHERE rowid = (SELECT MIN(rowid) FROM tracks WHERE album=?)`,
		embeddedPath, filepath.Join("The Beatles", "Abbey Road", filepath.Base(embeddedPath)), "Abbey Road"); err != nil {
		t.Fatal(err)
	}
	if stats := fx.enqueueAndPass(); stats.Resolved != 1 || stats.Local != 1 {
		t.Fatalf("stats %+v", stats)
	}
	hash := fx.trackCoverHash("Abbey Road")
	sum := sha256.Sum256(art)
	if hash != hex.EncodeToString(sum[:]) {
		t.Fatalf("embedded bytes must be filed unchanged: got %s want %s", shortHash(hash), shortHash(hex.EncodeToString(sum[:])))
	}
	source, _, _, w, h := fx.provenance(hash)
	if source != coverSourceTag {
		t.Fatalf("source %q, want %q", source, coverSourceTag)
	}
	if w != 700 || h != 700 {
		t.Fatalf("an embedded picture was recorded at %d×%d, want its own size", w, h)
	}
	if got := fx.requests(); len(got) != 0 {
		t.Fatalf("an embedded picture still sent %v", got)
	}
}

// buildCoveredFLAC writes a FLAC whose picture block carries album art, and returns the path with
// the picture's bytes. The file carries no MusicBrainz tag, which is the ordinary state of a
// library ripped by a tool that never looked one up.
func buildCoveredFLAC(t *testing.T, dir string, size int) (string, []byte) {
	t.Helper()
	art := coverImage(t, size, size, false)
	// The picture block is big-endian, unlike the Vorbis comment inside the same file: the
	// block's own header is 24-bit, its fields are 32-bit, and both count from the front.
	var picture []byte
	mime := []byte("image/jpeg")
	picture = putBE32(picture, 3) // a front cover
	picture = putBE32(picture, uint32(len(mime)))
	picture = append(picture, mime...)
	picture = putBE32(picture, 0) // no description
	picture = putBE32(picture, uint32(size))
	picture = putBE32(picture, uint32(size))
	picture = putBE32(picture, 24)
	picture = putBE32(picture, 0) // colour count
	picture = putBE32(picture, uint32(len(art)))
	picture = append(picture, art...)
	block := func(typ byte, last bool, body []byte) []byte {
		h := []byte{typ, byte(len(body) >> 16), byte(len(body) >> 8), byte(len(body))}
		if last {
			h[0] |= 0x80
		}
		return append(h, body...)
	}
	buf := []byte("fLaC")
	buf = append(buf, block(4, false, vorbisComment(t, map[string]string{
		"TITLE": "Maxwell's Silver Hammer",
	}))...)
	buf = append(buf, block(6, true, picture)...)
	path := filepath.Join(dir, "01 Maxwell.flac")
	if err := os.WriteFile(path, buf, 0o644); err != nil {
		t.Fatal(err)
	}
	return path, art
}

// buildTaggedFLAC writes a file that carries a tag and no picture. It is how an album the listener
// tagged with MusicBrainz arrives: the local levels find nothing to file, but the filler gets a
// release identifier from the file itself and can skip the name search entirely.
func buildTaggedFLAC(t *testing.T, dir string, fields map[string]string) string {
	t.Helper()
	body := vorbisComment(t, fields)
	head := []byte{4 | 0x80, byte(len(body) >> 16), byte(len(body) >> 8), byte(len(body))}
	buf := append([]byte("fLaC"), head...)
	buf = append(buf, body...)
	path := filepath.Join(dir, "01 Come Together.flac")
	if err := os.WriteFile(path, buf, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func put32(b []byte, v uint32) []byte {
	return append(b, byte(v), byte(v>>8), byte(v>>16), byte(v>>24))
}

func putBE32(b []byte, v uint32) []byte {
	return append(b, byte(v>>24), byte(v>>16), byte(v>>8), byte(v))
}

func vorbisComment(t *testing.T, fields map[string]string) []byte {
	t.Helper()
	keys := make([]string, 0, len(fields))
	for k := range fields {
		keys = append(keys, k)
	}
	// Sorted, so a rebuilt file stays byte-identical and its hash stable across runs.
	for i := 0; i < len(keys); i++ {
		for j := i + 1; j < len(keys); j++ {
			if keys[j] < keys[i] {
				keys[i], keys[j] = keys[j], keys[i]
			}
		}
	}
	body := []byte{}
	for _, k := range keys {
		entry := []byte(k + "=" + fields[k])
		body = put32(body, uint32(len(entry)))
		body = append(body, entry...)
	}
	return append(put32(put32([]byte{}, 0), uint32(len(keys))), body...)
}

func TestCoverFillOnlineUsesTaggedRelease(t *testing.T) {
	fx := newCoverFixture(t)
	fx.serve(mergeRoutes(
		map[string]http.HandlerFunc{
			"/ws/2/release/" + testReleaseMBID: jsonHandler(releaseWith(nil)),
			"/ws/2/release":                    mbSearchHandler(),
		},
		// The 500px frame is missing from this entry, so the cascade reaches the 1200 one and
		// the ingest has to bring it back inside the library ceiling.
		caaRoutes("/release/"+testReleaseMBID, 42, true, map[string][]byte{
			"500":  nil,
			"1200": coverImage(t, 1200, 1200, false),
		}),
	))
	fx.configure(CoverOptions{})
	fx.album()
	fx.enqueue()
	// The identifier came from the user's own tag, so the release is settled before the archive
	// is asked, and its answer needs no second opinion from a name search.
	fx.setJobMBID("Abbey Road", "The Beatles", testReleaseMBID)
	if stats := fx.svc.runCoverPass(context.Background()); stats.Resolved != 1 {
		t.Fatalf("stats %+v, requests %v", stats, fx.requests())
	}
	hash := fx.trackCoverHash("Abbey Road")
	source, sourceID, url, w, h := fx.provenance(hash)
	if source != coverSourceCAARelease || sourceID != testReleaseMBID {
		t.Fatalf("provenance %q/%q", source, sourceID)
	}
	if !strings.Contains(url, "/release/"+testReleaseMBID) {
		t.Fatalf("source url %q does not name the entry it came from", url)
	}
	if w != coverMaxEdge || h != coverMaxEdge {
		t.Fatalf("a 1200px picture was filed at %d×%d, want the %dpx ceiling", w, h, coverMaxEdge)
	}
	state, _, _, _, score, _ := fx.job("Abbey Road", "The Beatles")
	if state != coverStateResolved || score < coverDefaultMinScore {
		t.Fatalf("state %q score %d", state, score)
	}
	if fx.jobColumn("Abbey Road", "The Beatles", "rgmbid") != testGroupMBID {
		t.Fatal("the release group looked up along the way must be recorded")
	}
	seen := fx.requests()
	if !hasAnyPrefix(seen, "/ws/2/release/"+testReleaseMBID) {
		t.Fatalf("the tagged release was never looked up: %v", seen)
	}
	if hasRequestWith(seen, "/ws/2/release", "query=") {
		t.Fatalf("a tagged album must not fall back to a name search: %v", seen)
	}
}

func hasAnyPrefix(list []string, prefix string) bool {
	for _, v := range list {
		if strings.HasPrefix(v, prefix) {
			return true
		}
	}
	return false
}

// hasRequestWith finds a recorded call to one exact path whose query carries needle. The client
// serialises query parameters in canonical order, so a test must look for the parameter rather
// than assume a prefix of the query string.
func hasRequestWith(list []string, path, needle string) bool {
	for _, r := range list {
		p, q, _ := strings.Cut(r, "?")
		if p == path && strings.Contains(q, needle) {
			return true
		}
	}
	return false
}

func TestCoverFillSearchPathNeedsMetadataAgreement(t *testing.T) {
	fx := newCoverFixture(t)
	fx.serve(mergeRoutes(
		map[string]http.HandlerFunc{"/ws/2/release": mbSearchHandler(releaseJSON(t, releaseWith(map[string]any{"score": 100})))},
		caaRoutes("/release/"+testReleaseMBID, 7, true, map[string][]byte{"500": coverImage(t, 500, 500, false)}),
	))
	fx.configure(CoverOptions{})
	fx.album()
	if stats := fx.enqueueAndPass(); stats.Resolved != 1 {
		t.Fatalf("stats %+v, requests %v", stats, fx.requests())
	}
	hash := fx.trackCoverHash("Abbey Road")
	source, _, _, w, _ := fx.provenance(hash)
	if source != coverSourceCAARelease {
		t.Fatalf("source %q", source)
	}
	if w != 500 {
		t.Fatalf("a 500px picture must be filed at 500px, got %d", w)
	}
	got := map[string]int{}
	if err := json.Unmarshal([]byte(fx.jobColumn("Abbey Road", "The Beatles", "score_breakdown")), &got); err != nil {
		t.Fatalf("breakdown: %v", err)
	}
	if got["title"] != 40 || got["artist"] != 25 || got["year"] != 15 || got["tracks"] != 15 {
		t.Fatalf("score components %+v, want the metadata's agreement to be what carried it", got)
	}
	if got["authority"] != coverAuthorityCAA {
		t.Fatalf("authority %+v, want the search tier", got)
	}
	seen := fx.requests()
	if !hasRequestWith(seen, "/ws/2/release", "query=release") {
		t.Fatalf("an untagged album must be searched by name: %v", seen)
	}
	if !hasRequestWith(seen, "/ws/2/release", "artist") {
		t.Fatalf("the search must carry the artist the library holds, not the album alone: %v", seen)
	}
}

func TestCoverFillUsesReleaseGroupArtWhenReleaseHasNone(t *testing.T) {
	fx := newCoverFixture(t)
	fx.serve(mergeRoutes(
		map[string]http.HandlerFunc{
			"/ws/2/release/" + testReleaseMBID: jsonHandler(releaseWith(nil)),
		},
		// The release itself has no submitted art; the group's shared cover is what a listener
		// of any pressing should see.
		caaRoutes("/release/"+testReleaseMBID, 0, false, map[string][]byte{"500": nil, "1200": nil, "": nil}),
		caaRoutes("/release-group/"+testGroupMBID, 0, false, map[string][]byte{"500": coverImage(t, 600, 600, false)}),
	))
	fx.configure(CoverOptions{})
	fx.album()
	fx.enqueue()
	fx.setJobMBID("Abbey Road", "The Beatles", testReleaseMBID)
	if stats := fx.svc.runCoverPass(context.Background()); stats.Resolved != 1 {
		t.Fatalf("stats %+v, requests %v", stats, fx.requests())
	}
	hash := fx.trackCoverHash("Abbey Road")
	source, sourceID, _, _, _ := fx.provenance(hash)
	if source != coverSourceCAAGroup || sourceID != testGroupMBID {
		t.Fatalf("provenance %q/%q, want the release group", source, sourceID)
	}
}

func TestCoverFillGroupsMultiDiscRipsIntoOneJob(t *testing.T) {
	fx := newCoverFixture(t)
	fx.serve(map[string]http.HandlerFunc{})
	fx.configure(CoverOptions{})
	// A two-disc set filed one folder per disc, with the artwork kept at the album level: one
	// album, one job, and the scan's own track numbering rather than one folder's.
	fx.addDisc("Abbey Road (Disc 1)", "The Beatles", "Abbey Road", 1, 12, 1969)
	fx.addDisc("Abbey Road (Disc 2)", "The Beatles", "Abbey Road", 2, 11, 1969)
	if n := fx.enqueue(); n != 1 {
		t.Fatalf("queued %d jobs for one multi-disc album, want 1", n)
	}
	var tracks, counted int
	if err := fx.svc.db.QueryRow(`SELECT COUNT(*), COUNT(DISTINCT disc_number) FROM tracks WHERE album='Abbey Road'`).
		Scan(&tracks, &counted); err != nil {
		t.Fatal(err)
	}
	if tracks != 23 || counted != 2 {
		t.Fatalf("fixture rows %d over %d discs", tracks, counted)
	}
	sidecar := coverImage(t, 800, 800, false)
	if err := os.WriteFile(filepath.Join(fx.root, "The Beatles", "Abbey Road", "cover.png"), sidecar, 0o644); err != nil {
		t.Fatal(err)
	}
	if stats := fx.svc.runCoverPass(context.Background()); stats.Resolved != 1 || stats.Local != 1 {
		t.Fatalf("stats %+v, requests %v", stats, fx.requests())
	}
	sum := sha256.Sum256(sidecar)
	if got := fx.trackCoverHash("Abbey Road"); got != hex.EncodeToString(sum[:]) {
		t.Fatalf("the album-level sidecar was not filed: %s", shortHash(got))
	}
	// One hash for all 23 rows is what a browse card and every terminal then share.
	var distinct int
	if err := fx.svc.db.QueryRow(`SELECT COUNT(DISTINCT cover_hash) FROM tracks WHERE album='Abbey Road' AND cover_hash<>''`).Scan(&distinct); err != nil {
		t.Fatal(err)
	}
	if distinct != 1 {
		t.Fatalf("%d distinct covers for one album", distinct)
	}
}

// addDisc files one disc of a multi-disc set: a folder of its own inside the album directory,
// with the album and album artist shared across discs.
func (fx *coverFixture) addDisc(dirName, artist, album string, disc, tracks, year int) {
	fx.t.Helper()
	dir := filepath.Join(fx.root, artist, album, dirName)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		fx.t.Fatal(err)
	}
	for i := 1; i <= tracks; i++ {
		name := fmt.Sprintf("disc%d-%02d track.flac", disc, i)
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte("fake audio"), 0o644); err != nil {
			fx.t.Fatal(err)
		}
		_, err := fx.svc.db.Exec(`INSERT INTO tracks
			(id,source_id,path,rel_path,title,artist,album,codec,container,scanned_at,cover_hash,
			 year,track_number,disc_number,album_artist,album_group_artist,album_group_kind,compilation)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			"trk-"+artist+"-"+album+"-"+name, fx.mount.ID, path,
			filepath.Join(artist, album, dirName, name),
			fmt.Sprintf("Track %d", i), artist, album, "flac", "flac", 1, "", year, i, disc,
			artist, artist, AlbumGroupTag, 0)
		if err != nil {
			fx.t.Fatal(err)
		}
	}
}

func TestCoverFillRefusesWrongArtistWithoutAskingForArt(t *testing.T) {
	fx := newCoverFixture(t)
	routes := map[string]http.HandlerFunc{
		"/ws/2/release": mbSearchHandler(releaseJSON(t, releaseWith(map[string]any{
			"artist-credit": []map[string]any{{"name": "Hamma's Orchestra"}},
		}))),
	}
	for path, h := range caaRoutes("/release/"+testReleaseMBID, 9, true,
		map[string][]byte{"500": coverImage(t, 600, 600, false)}) {
		routes[path] = h
	}
	fx.serve(routes)
	fx.configure(CoverOptions{})
	fx.album()
	if stats := fx.enqueueAndPass(); stats.Manual != 1 {
		t.Fatalf("stats %+v, want manual", stats)
	}
	for _, r := range fx.requests() {
		if strings.HasPrefix(r, "/release/") {
			t.Fatalf("a release whose artist disagrees must not be fetched: %v", fx.requests())
		}
	}
	state, _, _, lastErr, score, _ := fx.job("Abbey Road", "The Beatles")
	if state != coverStateManual || score != 0 || lastErr == "" {
		t.Fatalf("state %q score %d err %q", state, score, lastErr)
	}
	if hash := fx.trackCoverHash("Abbey Road"); hash != "" {
		t.Fatalf("a wrong-artist cover was filed: %s", hash)
	}
	// "Nothing there" is a month of silence, not a retry every pass.
	if next := fx.jobColumn("Abbey Road", "The Beatles", "next_at"); next != "" {
		var at int64
		if _, err := fmt.Sscanf(next, "%d", &at); err == nil {
			if until := time.Until(time.Unix(at, 0)); until < 24*time.Hour {
				t.Fatalf("a miss is retried in %v, want roughly a month", until)
			}
		}
	}
}

func TestCoverFillRateLimitIsPendingNotAMiss(t *testing.T) {
	fx := newCoverFixture(t)
	fx.serve(map[string]http.HandlerFunc{
		"/ws/2/release": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Retry-After", "600")
			w.WriteHeader(http.StatusServiceUnavailable)
		},
	})
	fx.configure(CoverOptions{})
	fx.album()
	before := time.Now().Unix()
	if stats := fx.enqueueAndPass(); stats.Pending != 1 {
		t.Fatalf("stats %+v, want pending; requests %v", stats, fx.requests())
	}
	var state string
	var nextAt int64
	var reviewed int
	if err := fx.svc.db.QueryRow(`SELECT state, next_at, reviewed FROM album_cover_jobs`).
		Scan(&state, &nextAt, &reviewed); err != nil {
		t.Fatal(err)
	}
	if state != coverStatePending {
		t.Fatalf("state %q, want %q: a rate limit says nothing about the album", state, coverStatePending)
	}
	if nextAt <= before {
		t.Fatalf("next_at %d must sit after %d while the service is busy", nextAt, before)
	}
	if reviewed != 0 {
		t.Fatal("a rate limit is not a person's decision")
	}
	// A pass that runs before the wait expires must not ask again.
	fx.svc.WakeCoverFill()
	if again := fx.svc.runCoverPass(context.Background()); again.Processed != 0 {
		t.Fatalf("second pass processed %d albums while waiting out a rate limit", again.Processed)
	}
}

func TestCoverFillUnusableImagesAreNeverFiled(t *testing.T) {
	cases := []struct {
		name string
		mime string
		data []byte
	}{
		{"a flat placeholder", "image/jpeg", uniformImage(t, 600)},
		{"below the smallest edge", "image/jpeg", coverImage(t, 120, 120, false)},
		{"an error page served as if it were art", "text/html", []byte("<html><body>try again later</body></html>")},
		{"bytes that are not a picture", "image/jpeg", []byte("nope")},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fx := newCoverFixture(t)
			fx.serve(mergeRoutes(
				map[string]http.HandlerFunc{"/ws/2/release": mbSearchHandler(releaseJSON(t, releaseWith(nil)))},
				caaRoutes("/release/"+testReleaseMBID, 1, true, map[string][]byte{"500": c.data}),
			))
			fx.configure(CoverOptions{})
			fx.album()
			if stats := fx.enqueueAndPass(); stats.Resolved != 0 {
				t.Fatalf("filed an unusable picture: %+v", stats)
			}
			if hash := fx.trackCoverHash("Abbey Road"); hash != "" {
				t.Fatalf("picture filed: %s", hash)
			}
			var covers int
			if err := fx.svc.db.QueryRow(`SELECT COUNT(*) FROM covers`).Scan(&covers); err != nil {
				t.Fatal(err)
			}
			if covers != 0 {
				t.Fatalf("%d covers rows from a rejected picture", covers)
			}
		})
	}
}

func TestCoverIngestSizeAndFormatRules(t *testing.T) {
	for _, c := range []struct {
		name     string
		w, h     int
		alpha    bool
		wantEdge int
		wantMIME string
	}{
		{"a 700px scan is kept at 700", 700, 700, false, 700, "image/jpeg"},
		{"a 1400px scan is capped at the ceiling", 1400, 1400, false, coverMaxEdge, "image/jpeg"},
		{"a 500px thumbnail is never upscaled", 500, 500, false, 500, "image/jpeg"},
		{"transparency stays PNG", 640, 480, true, 640, "image/png"},
		{"a tall strip keeps its ratio", 400, 1200, false, coverMaxEdge, "image/jpeg"},
	} {
		t.Run(c.name, func(t *testing.T) {
			src := coverImage(t, c.w, c.h, c.alpha)
			mime := "image/jpeg"
			if c.alpha {
				mime = "image/png"
			}
			data, outMIME, w, h, err := ingestCoverImage(src, mime)
			if err != nil {
				t.Fatal(err)
			}
			if longEdge(w, h) != c.wantEdge {
				t.Fatalf("size %d×%d, want long edge %d", w, h, c.wantEdge)
			}
			if outMIME != c.wantMIME {
				t.Fatalf("mime %q, want %q", outMIME, c.wantMIME)
			}
			if len(data) == 0 {
				t.Fatal("no bytes came back")
			}
			if c.w == 1400 && len(data) >= len(src) {
				t.Fatal("capping a picture at the ceiling must not grow it")
			}
		})
	}
}

func TestCoverScoreBands(t *testing.T) {
	want := coverWant{album: "Abbey Road", artist: "The Beatles", year: 1969, tracks: 17, groupKind: AlbumGroupTag}
	// The review band the queue (P1) will surface: a title that only nearly matches AND an artist
	// that only partly agrees. Exact year and a track count three off cannot rescue it, because
	// three extra tracks sit in the neutral part of the count bands, not in the penalty.
	below := releaseJSON(t, releaseWith(map[string]any{
		"title": "Abbey Roads", "track-count": 20,
		"artist-credit": []map[string]any{{"name": "Beatles"}},
	}))
	score, breakdown, ok := coverScore(want, below, coverAuthorityCAA, true, true)
	if !ok || score >= coverDefaultMinScore {
		t.Fatalf("fuzzy title with a partial artist scored %d/%+v/%v, want below %d", score, breakdown, ok, coverDefaultMinScore)
	}
	if breakdown["tracks"] != 0 {
		t.Fatalf("3 extra tracks must be neutral rather than scored: %+v", breakdown)
	}
	// One step better on both axes crosses the bar: exact artist, and a count within the small
	// tolerance.
	above := releaseJSON(t, releaseWith(map[string]any{"title": "Abbey Roads", "track-count": 15}))
	score, breakdown, ok = coverScore(want, above, coverAuthorityCAA, true, true)
	if !ok || score < coverDefaultMinScore {
		t.Fatalf("fuzzy title with 2 extra tracks scored %d/%+v/%v, want at least %d", score, breakdown, ok, coverDefaultMinScore)
	}
	if breakdown["title"] != 25 {
		t.Fatalf("a near-miss title must not earn the exact-match points: %+v", breakdown)
	}
	if breakdown["tracks"] != 8 {
		t.Fatalf("2 extra tracks must earn the small tolerance: %+v", breakdown)
	}
	// A single's artwork is not an album's cover, however well the name matches.
	single := releaseJSON(t, releaseWith(map[string]any{
		"release-group": map[string]any{"id": testGroupMBID, "primary-type": "Single"}}))
	if _, _, ok := coverScore(want, single, coverAuthorityTagged, true, true); ok {
		t.Fatal("a Single must not pass the gates for a 17-track album")
	}
	// A release years apart is penalised, not silently accepted.
	distant := releaseJSON(t, releaseWith(map[string]any{"date": "1996-01-01"}))
	score, breakdown, _ = coverScore(want, distant, coverAuthorityTagged, true, true)
	if breakdown["year"] != -20 {
		t.Fatalf("a 27-year gap must cost the candidate: %+v", breakdown)
	}
	if score >= 100 {
		t.Fatalf("score %d ignores a metadata disagreement", score)
	}
	// A compilation's album artist is a label, not a performer, so it neither helps nor hurts.
	various := coverWant{album: "Now That's What I Call Music 40", artist: VariousArtists,
		year: 1997, tracks: 20, groupKind: AlbumGroupVarious}
	comp := releaseJSON(t, releaseWith(map[string]any{
		"title":         "Now, That's What I Call Music 40",
		"artist-credit": []map[string]any{{"name": "Now! Artists"}},
		"release-group": map[string]any{"id": testGroupMBID, "primary-type": "Compilation"},
		"track-count":   20,
		"date":          "1997-10-20",
	}))
	score, breakdown, ok = coverScore(various, comp, coverAuthorityCAA, false, true)
	if !ok || score < coverDefaultMinScore {
		t.Fatalf("a compilation scored %d/%+v/%v, want it accepted on title, year and count", score, breakdown, ok)
	}
	if _, has := breakdown["artist"]; has {
		t.Fatalf("a various-artists release must not earn artist points: %+v", breakdown)
	}
	// An empty name never agrees with anything, however confident the rest looks.
	blank := coverWant{album: "", artist: "The Beatles", tracks: 3}
	if _, _, ok := coverScore(blank, releaseJSON(t, releaseWith(nil)), coverAuthorityTagged, true, true); ok {
		t.Fatal("an unnamed album must not be matched by name")
	}
}

func TestCoverFillIdempotentAcrossPasses(t *testing.T) {
	fx := newCoverFixture(t)
	fx.serve(mergeRoutes(
		map[string]http.HandlerFunc{"/ws/2/release": mbSearchHandler(releaseJSON(t, releaseWith(nil)))},
		caaRoutes("/release/"+testReleaseMBID, 3, true, map[string][]byte{"500": coverImage(t, 600, 600, false)}),
	))
	fx.configure(CoverOptions{})
	fx.album()
	if first := fx.enqueueAndPass(); first.Resolved != 1 {
		t.Fatalf("first pass %+v", first)
	}
	hash := fx.trackCoverHash("Abbey Road")
	requests := len(fx.requests())
	// The next scan re-enumerates the library: an album that now has art is no longer missing,
	// and the resolved job must not be reset or re-asked.
	if n := fx.enqueue(); n != 0 {
		t.Fatalf("re-enqueue added %d rows, want none", n)
	}
	if again := fx.svc.runCoverPass(context.Background()); again.Processed != 0 {
		t.Fatalf("second pass processed %d albums", again.Processed)
	}
	if len(fx.requests()) != requests {
		t.Fatalf("a resolved album asked again: %v", fx.requests())
	}
	if got := fx.trackCoverHash("Abbey Road"); got != hash {
		t.Fatalf("the cover changed between passes: %s vs %s", shortHash(got), shortHash(hash))
	}
	var covers, provenance int
	if err := fx.svc.db.QueryRow(`SELECT COUNT(*) FROM covers`).Scan(&covers); err != nil {
		t.Fatal(err)
	}
	if err := fx.svc.db.QueryRow(`SELECT COUNT(*) FROM cover_provenance`).Scan(&provenance); err != nil {
		t.Fatal(err)
	}
	if covers != 1 || provenance != 1 {
		t.Fatalf("covers %d provenance %d, want one of each", covers, provenance)
	}
}

func TestCoverFillNeverOverwritesAReviewedAlbum(t *testing.T) {
	fx := newCoverFixture(t)
	fx.serve(mergeRoutes(
		map[string]http.HandlerFunc{"/ws/2/release": mbSearchHandler(releaseJSON(t, releaseWith(nil)))},
		caaRoutes("/release/"+testReleaseMBID, 3, true, map[string][]byte{"500": coverImage(t, 600, 600, false)}),
	))
	fx.configure(CoverOptions{})
	fx.album()
	fx.enqueue()
	// A person chose "no cover" for this album. The queue must remember that better than the
	// services remember their answer.
	if _, err := fx.svc.db.Exec(`UPDATE album_cover_jobs SET reviewed=1, state=?, next_at=0`,
		coverStateManual); err != nil {
		t.Fatal(err)
	}
	if stats := fx.svc.runCoverPass(context.Background()); stats.Processed != 0 {
		t.Fatalf("pass overrode a reviewed album: %+v", stats)
	}
	state, _, _, _, _, attempts := fx.job("Abbey Road", "The Beatles")
	if state != coverStateManual || attempts != 0 {
		t.Fatalf("state %q attempts %d, want the review left alone", state, attempts)
	}
	if len(fx.requests()) != 0 {
		t.Fatalf("a reviewed album was looked up: %v", fx.requests())
	}
}

func TestCoverFillOfflineStopsAtTheLocalLevels(t *testing.T) {
	fx := newCoverFixture(t)
	fx.serve(map[string]http.HandlerFunc{})
	fx.svc.SetCoverOptions(CoverOptions{AutoFill: true, Online: false})
	fx.album()
	if stats := fx.enqueueAndPass(); stats.Disabled != 1 {
		t.Fatalf("stats %+v, want the album parked as disabled", stats)
	}
	if got := len(fx.requests()); got != 0 {
		t.Fatalf("online filling off sent %d requests", got)
	}
	state, _, _, lastErr, _, _ := fx.job("Abbey Road", "The Beatles")
	if state != coverStateDisabled || !strings.Contains(lastErr, "在线") {
		t.Fatalf("state %q err %q", state, lastErr)
	}
	// Turning the online levels on revives the parked albums instead of waiting for a month.
	fx.svc.SetCoverOptions(CoverOptions{AutoFill: true, Online: true, MBBase: fx.srv.URL, CAABase: fx.srv.URL, Batch: 50})
	var revived string
	if err := fx.svc.db.QueryRow(`SELECT state FROM album_cover_jobs`).Scan(&revived); err != nil {
		t.Fatal(err)
	}
	if revived != coverStateQueued {
		t.Fatalf("state %q after going online, want queued", revived)
	}
}

func TestCoverProvenanceSweepsWithTheCover(t *testing.T) {
	fx := newCoverFixture(t)
	fx.serve(mergeRoutes(
		map[string]http.HandlerFunc{"/ws/2/release": mbSearchHandler(releaseJSON(t, releaseWith(nil)))},
		caaRoutes("/release/"+testReleaseMBID, 3, true, map[string][]byte{"500": coverImage(t, 600, 600, false)}),
	))
	fx.configure(CoverOptions{})
	fx.album()
	if stats := fx.enqueueAndPass(); stats.Resolved != 1 {
		t.Fatalf("stats %+v", stats)
	}
	hash := fx.trackCoverHash("Abbey Road")
	if hash == "" {
		t.Fatal("no cover was filed")
	}
	// An album whose art the listener replaces, or a source that disappears, leaves the picture
	// unreferenced; the sweep that removes it must remove its provenance too.
	if _, err := fx.svc.db.Exec(`UPDATE tracks SET cover_hash=''`); err != nil {
		t.Fatal(err)
	}
	fx.svc.pruneCovers()
	var covers, provenance int
	if err := fx.svc.db.QueryRow(`SELECT COUNT(*) FROM covers`).Scan(&covers); err != nil {
		t.Fatal(err)
	}
	if err := fx.svc.db.QueryRow(`SELECT COUNT(*) FROM cover_provenance`).Scan(&provenance); err != nil {
		t.Fatal(err)
	}
	if covers != 0 || provenance != 0 {
		t.Fatalf("covers %d provenance %d after the sweep", covers, provenance)
	}
	if fx.svc.art.Exists(hash) {
		t.Fatal("artwork file left behind")
	}
}

// TestCoverFillOnALegacyDatabaseKeepsTheBlobMirror checks the one interaction the cover offload
// migration cannot afford to miss: while an older database still has covers.data, a cover the
// fill adds must be mirrored there, or reverting the migration loses artwork the user now has.
func TestCoverFillOnALegacyDatabaseKeepsTheBlobMirror(t *testing.T) {
	fx := newCoverFixture(t)
	if _, err := fx.svc.db.Exec(`ALTER TABLE covers ADD COLUMN data BLOB`); err != nil {
		t.Fatal(err)
	}
	fx.svc.keepCoverBlob = true
	fx.serve(mergeRoutes(
		map[string]http.HandlerFunc{"/ws/2/release": mbSearchHandler(releaseJSON(t, releaseWith(nil)))},
		caaRoutes("/release/"+testReleaseMBID, 3, true, map[string][]byte{"500": coverImage(t, 600, 600, false)}),
	))
	fx.configure(CoverOptions{})
	fx.album()
	if stats := fx.enqueueAndPass(); stats.Resolved != 1 {
		t.Fatalf("stats %+v", stats)
	}
	hash := fx.trackCoverHash("Abbey Road")
	var blob int
	if err := fx.svc.db.QueryRow(`SELECT COALESCE(length(data),0) FROM covers WHERE hash=?`, hash).Scan(&blob); err != nil {
		t.Fatal(err)
	}
	if blob == 0 {
		t.Fatal("a legacy database got a covers row without the bytes")
	}
	// The order an old instance actually hits: the fill runs before the offload. The rebuild
	// that drops the legacy column moves only hash/mime/created_at, so the provenance row and
	// the queue's verdict have to survive it untouched.
	if err := MigrateCovers(context.Background(), fx.svc.db, fx.svc.art.root); err != nil {
		t.Fatalf("migrate after a fill: %v", err)
	}
	if _, data, err := fx.svc.GetCover(hash); err != nil || len(data) == 0 {
		t.Fatalf("the filled cover was lost across the migration: %v", err)
	}
	source, sourceID, _, _, _ := fx.provenance(hash)
	if source != coverSourceCAARelease || sourceID != testReleaseMBID {
		t.Fatalf("provenance %q/%q after the rebuild", source, sourceID)
	}
	state, _, stored, _, score, _ := fx.job("Abbey Road", "The Beatles")
	if state != coverStateResolved || stored != hash || score < coverDefaultMinScore {
		t.Fatalf("job state %q hash %s score %d after the rebuild", state, shortHash(stored), score)
	}
}

func TestCoverBackoffGrowsAndCaps(t *testing.T) {
	if d := coverBackoff(1); d != coverBackoffUnit {
		t.Fatalf("first retry waits %v, want %v", d, coverBackoffUnit)
	}
	if d := coverBackoff(3); d != 4*coverBackoffUnit {
		t.Fatalf("third retry waits %v, want %v", d, 4*coverBackoffUnit)
	}
	if d := coverBackoff(40); d != coverBackoffMax {
		t.Fatalf("backoff %v escaped its cap %v", d, coverBackoffMax)
	}
}

func TestCoverPassDelayIsNeverMetronomic(t *testing.T) {
	fx := newCoverFixture(t)
	fx.serve(map[string]http.HandlerFunc{})
	fx.svc.SetCoverOptions(CoverOptions{PassInterval: time.Minute})
	seen := map[time.Duration]bool{}
	for i := 0; i < 12; i++ {
		seen[fx.svc.coverPassDelay()] = true
	}
	if len(seen) < 2 {
		t.Fatalf("the pass delay never varied: %v", seen)
	}
	for d := range seen {
		if d < time.Minute || d > 2*time.Minute {
			t.Fatalf("pass delay %v sits outside the configured interval", d)
		}
	}
}

func TestCoverDeezerStaysOffAndUnimplemented(t *testing.T) {
	// The option exists so that switching an unverified source on is a decision, and nothing in
	// the fill may quietly depend on it: an album the implemented levels cannot answer for is
	// reported as manual, with no request beyond the two open databases.
	if (CoverOptions{}).Deezer {
		t.Fatal("Deezer must default to off")
	}
	fx := newCoverFixture(t)
	fx.serve(map[string]http.HandlerFunc{"/ws/2/release": mbSearchHandler()})
	fx.configure(CoverOptions{Deezer: true})
	fx.album()
	if stats := fx.enqueueAndPass(); stats.Manual != 1 {
		t.Fatalf("stats %+v, want manual", stats)
	}
	for _, r := range fx.requests() {
		if strings.Contains(strings.ToLower(r), "deezer") {
			t.Fatalf("Deezer was contacted: %v", fx.requests())
		}
	}
}

func TestCoverFillTakesTheIdentifierFromTheTrackTag(t *testing.T) {
	// The queue row is filed with nothing but names; the release identifier lives in the listener's
	// own file. Reading it there is what turns a guess scored from a name into a lookup by key, so
	// the archive must be asked about the tagged release and the name search must never run.
	fx := newCoverFixture(t)
	fx.serve(mergeRoutes(
		map[string]http.HandlerFunc{
			"/ws/2/release/" + testReleaseMBID: jsonHandler(releaseWith(nil)),
			"/ws/2/release":                    mbSearchHandler(),
		},
		caaRoutes("/release/"+testReleaseMBID, 7, true, map[string][]byte{
			"500": coverImage(t, 500, 500, false),
		}),
	))
	fx.configure(CoverOptions{})
	fx.album()
	tagged := buildTaggedFLAC(t, fx.albumDir, map[string]string{
		"ARTIST": "The Beatles", "ALBUM": "Abbey Road", "TITLE": "Come Together",
		"MUSICBRAINZ_ALBUMID": testReleaseMBID,
	})
	if _, err := fx.svc.db.Exec(`UPDATE tracks SET path=?, rel_path=?
		WHERE rowid = (SELECT MIN(rowid) FROM tracks WHERE album=?)`,
		tagged, filepath.Join("The Beatles", "Abbey Road", filepath.Base(tagged)), "Abbey Road"); err != nil {
		t.Fatal(err)
	}
	if stats := fx.enqueueAndPass(); stats.Resolved != 1 {
		t.Fatalf("stats %+v, requests %v", stats, fx.requests())
	}
	hash := fx.trackCoverHash("Abbey Road")
	source, sourceID, _, w, h := fx.provenance(hash)
	if source != coverSourceCAARelease || sourceID != testReleaseMBID {
		t.Fatalf("provenance %q/%q, want the release the tag names", source, sourceID)
	}
	if w != 500 || h != 500 {
		t.Fatalf("a 500px picture was filed at %d×%d, and may not be enlarged", w, h)
	}
	if got := fx.jobColumn("Abbey Road", "The Beatles", "mbid"); got != testReleaseMBID {
		t.Fatalf("job mbid = %q, want the identifier read from the file", got)
	}
	if hasRequestWith(fx.requests(), "/ws/2/release", "query=") {
		t.Fatalf("a tagged album must not be searched by name: %v", fx.requests())
	}
}

func TestCoverFillWithNothingLocalToReadGoesStraightOnline(t *testing.T) {
	// A WebDAV album is filed with a path this server cannot open. The local levels have to miss
	// quietly instead of failing the job: the cover is still worth fetching, and no local credit
	// may be recorded for bytes nobody read.
	fx := newCoverFixture(t)
	fx.serve(mergeRoutes(
		map[string]http.HandlerFunc{"/ws/2/release/" + testReleaseMBID: jsonHandler(releaseWith(nil))},
		caaRoutes("/release/"+testReleaseMBID, 3, true, map[string][]byte{
			"500": coverImage(t, 600, 600, false),
		}),
	))
	fx.configure(CoverOptions{})
	fx.album()
	// Every row keeps its own rel_path, so only the directory the filler would look in moves to a
	// place that does not exist.
	missing := filepath.Join(fx.root, "not-cached") + string(filepath.Separator)
	if _, err := fx.svc.db.Exec(`UPDATE tracks SET path=? || rel_path WHERE album=?`,
		missing, "Abbey Road"); err != nil {
		t.Fatal(err)
	}
	fx.enqueue()
	fx.setJobMBID("Abbey Road", "The Beatles", testReleaseMBID)
	stats := fx.svc.runCoverPass(context.Background())
	if stats.Resolved != 1 || stats.Local != 0 {
		t.Fatalf("stats %+v, want one online resolution and no local credit: %v", stats, fx.requests())
	}
	source, sourceID, _, w, h := fx.provenance(fx.trackCoverHash("Abbey Road"))
	if source != coverSourceCAARelease || sourceID != testReleaseMBID {
		t.Fatalf("provenance %q/%q, want the archive entry", source, sourceID)
	}
	if w != 600 || h != 600 {
		t.Fatalf("filed at %d×%d, want the fetched size", w, h)
	}
}
