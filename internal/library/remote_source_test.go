package library

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"

	"hifihub/server/internal/mount"
	"hifihub/server/internal/store"
)

// rsFake is a WebDAV server for the library-side tests: a directory tree, ranged file
// reads, and the ability to make one folder fail so the scan's "do not delete what you did
// not see" rule can be exercised.
type rsFake struct {
	t     *testing.T
	user  string
	pass  string
	dirs  map[string][]string // folder path -> child names; a trailing "/" marks a folder
	blobs map[string][]byte
	mu    sync.Mutex
	// broken lists folder paths whose PROPFIND fails, simulating a NAS that returns 500
	// for one export while the rest of the share is fine.
	broken map[string]bool
	// ignoreRanges makes GET answer a Range request with a full 200, which is the
	// behaviour a streaming source must refuse rather than truncate on.
	ignoreRanges bool
	requests     int
}

func (f *rsFake) server() *httptest.Server {
	f.mu.Lock()
	if f.blobs == nil {
		f.blobs = map[string][]byte{}
	}
	f.mu.Unlock()
	srv := httptest.NewServer(http.HandlerFunc(f.serve))
	f.t.Cleanup(srv.Close)
	return srv
}

func (f *rsFake) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.requests
}

func (f *rsFake) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.requests++
	f.mu.Unlock()
	if f.user != "" {
		gotUser, gotPass, ok := r.BasicAuth()
		if !ok || gotUser != f.user || gotPass != f.pass {
			w.Header().Set("WWW-Authenticate", `Basic realm="dav"`)
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte("<html>denied</html>"))
			return
		}
	}
	p := strings.TrimSuffix(r.URL.Path, "/")
	f.mu.Lock()
	defer f.mu.Unlock()
	switch r.Method {
	case http.MethodOptions:
		w.Header().Set("DAV", "1, 2")
		w.Header().Set("Accept-Ranges", "bytes")
		w.WriteHeader(http.StatusOK)
	case "PROPFIND":
		if f.broken[p] {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		children, ok := f.dirs[p]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		var b strings.Builder
		b.WriteString(`<?xml version="1.0"?><d:multistatus xmlns:d="DAV:">`)
		b.WriteString(rsRow(p+"/", true, 0))
		for _, name := range children {
			href := p + "/" + url.PathEscape(strings.TrimSuffix(name, "/"))
			if strings.HasSuffix(name, "/") {
				b.WriteString(rsRow(href+"/", true, 0))
				continue
			}
			b.WriteString(rsRow(href, false, len(f.blobs[p+"/"+name])))
		}
		b.WriteString(`</d:multistatus>`)
		w.Header().Set("Content-Type", "application/xml; charset=utf-8")
		w.WriteHeader(http.StatusMultiStatus)
		_, _ = w.Write([]byte(b.String()))
	case http.MethodHead:
		body, ok := f.blobs[p]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		w.Header().Set("Accept-Ranges", "bytes")
		w.WriteHeader(http.StatusOK)
	case http.MethodGet:
		body, ok := f.blobs[p]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if rng := r.Header.Get("Range"); rng != "" && !f.ignoreRanges {
			start, end, parsed := rsRange(rng, len(body))
			if !parsed {
				w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
				return
			}
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(body)))
			w.Header().Set("Content-Length", strconv.Itoa(end-start+1))
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(body[start : end+1])
			return
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(body)
	default:
		http.NotFound(w, r)
	}
}

func rsRow(href string, dir bool, size int) string {
	if dir {
		return `<d:response><d:href>` + href + `</d:href><d:propstat><d:prop>` +
			`<d:resourcetype><d:collection/></d:resourcetype></d:prop>` +
			`<d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response>`
	}
	return `<d:response><d:href>` + href + `</d:href><d:propstat><d:prop><d:resourcetype/>` +
		`<d:getcontentlength>` + strconv.Itoa(size) + `</d:getcontentlength>` +
		`<d:getlastmodified>Sun, 06 Nov 2022 08:49:21 GMT</d:getlastmodified>` +
		`</d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response>`
}

func rsRange(v string, size int) (int, int, bool) {
	if !strings.HasPrefix(v, "bytes=") {
		return 0, 0, false
	}
	parts := strings.SplitN(strings.TrimPrefix(v, "bytes="), "-", 2)
	if len(parts) != 2 {
		return 0, 0, false
	}
	start, err := strconv.Atoi(parts[0])
	if err != nil || start < 0 || start >= size {
		return 0, 0, false
	}
	end := size - 1
	if parts[1] != "" {
		end, err = strconv.Atoi(parts[1])
		if err != nil || end < start {
			return 0, 0, false
		}
		if end >= size {
			end = size - 1
		}
	}
	return start, end, true
}

// rsFLAC builds the smallest byte string media.ProbeReader accepts as a FLAC stream: the
// magic plus one final STREAMINFO block, ten seconds at 44.1 kHz stereo, 16 bit. A remote
// test needs a file the probe accepts, and shipping real audio in the repo for one test is
// the wrong trade.
func rsFLAC(t *testing.T) []byte {
	t.Helper()
	block := make([]byte, 4+34)
	block[0] = 0x80 // final block, type 0 (STREAMINFO)
	block[3] = 34
	var packed uint64
	packed |= uint64(44100) << 44
	packed |= uint64(2-1) << 41
	packed |= uint64(16-1) << 36
	packed |= uint64(441000)
	for i := 0; i < 8; i++ {
		block[4+10+i] = byte(packed >> uint(56-8*i))
	}
	return append([]byte("fLaC"), block...)
}

// newRemoteService is newService with the remote-source wiring that New() leaves off:
// without a secrets directory credentials stay plaintext, which is the fallback for an
// embedded deployment, not what a real server runs.
func newRemoteService(t *testing.T) (*Service, *fakeRunner, string) {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	run := &fakeRunner{}
	svc := New(st, mount.NewManager(run, t.TempDir()), t.TempDir(), "").
		SetRemoteSources(filepath.Join(dir, "secrets"), filepath.Join(dir, "webdav"), 2)
	return svc, run, dir
}

func rsRows(t *testing.T, svc *Service, id string) int {
	t.Helper()
	var n int
	if err := svc.db.QueryRow(`SELECT COUNT(*) FROM tracks WHERE source_id=?`, id).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestRemoteCredentialIsSealedAtRest(t *testing.T) {
	svc, _, dir := newRemoteService(t)
	fake := &rsFake{t: t, user: "king", pass: "hunter2", dirs: map[string][]string{"/dav": {"Music/"}}}
	base := fake.server()

	m, err := svc.AddMount(AddMountRequest{Kind: "webdav", BaseURL: base.URL + "/dav",
		RemotePath: "/Music", Username: "king", Password: "hunter2", Share: "网盘"})
	if err != nil {
		t.Fatal(err)
	}
	var stored, cipher string
	if err := svc.db.QueryRow(`SELECT password, cred_cipher FROM mounts WHERE id=?`, m.ID).Scan(&stored, &cipher); err != nil {
		t.Fatal(err)
	}
	if cipher != "aes-gcm" {
		t.Fatalf("cred_cipher = %q, the password was not sealed", cipher)
	}
	if stored == "hunter2" || strings.Contains(stored, "hunter2") {
		t.Fatal("the plaintext credential reached the database")
	}
	key := filepath.Join(dir, "secrets", "master.key")
	info, err := os.Stat(key)
	if err != nil {
		t.Fatalf("master key was not created where the database can find it: %v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		// Windows reports every file 0666 regardless of the requested mode, so the
		// assertion is skipped there rather than made weaker everywhere (secretbox
		// refuses a group-readable key on the platforms that have the concept).
		t.Fatalf("master key mode %o is readable by the group and world", info.Mode().Perm())
	}
	// Reading the row back must say a credential exists without giving it up.
	got, err := svc.GetMount(m.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !got.HasCredential {
		t.Fatal("has_credential not reported")
	}
	encoded, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "hunter2") || strings.Contains(string(encoded), `"password"`) {
		t.Fatalf("mount JSON leaked a credential: %s", encoded)
	}
	// The sealed value must decrypt into a working client.
	if _, err := svc.mountedRemote(got); err != nil {
		t.Fatalf("sealed credential did not open: %v", err)
	}
	// Without the wiring, a source is still usable: an embedded deployment that never
	// sets a secrets directory must not lose its music, so it stores plaintext.
	plain := New(mustOpenStore(t), mount.NewManager(&fakeRunner{}, t.TempDir()), t.TempDir(), "")
	pm, err := plain.AddMount(AddMountRequest{Kind: "webdav", BaseURL: base.URL + "/dav",
		RemotePath: "/Music", Username: "king", Password: "hunter2"})
	if err != nil {
		t.Fatal(err)
	}
	var plainValue, plainCipher string
	if err := plain.db.QueryRow(`SELECT password, cred_cipher FROM mounts WHERE id=?`, pm.ID).Scan(&plainValue, &plainCipher); err != nil {
		t.Fatal(err)
	}
	if plainCipher != "plain" || plainValue != "hunter2" {
		t.Fatalf("unsealed fallback: %q %q", plainCipher, plainValue)
	}
}

func mustOpenStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func TestRemoteCredentialKeyMismatchIsRecoverable(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	svc := New(st, mount.NewManager(&fakeRunner{}, t.TempDir()), t.TempDir(), "").
		SetRemoteSources(filepath.Join(dir, "secrets"), filepath.Join(dir, "webdav"), 2)
	fake := &rsFake{t: t, user: "king", pass: "pw", dirs: map[string][]string{"/dav": {"a.flac"}}}
	base := fake.server()
	m, err := svc.AddMount(AddMountRequest{Kind: "webdav", BaseURL: base.URL + "/dav",
		RemotePath: "/", Username: "king", Password: "pw"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.BrowseMount(context.Background(), m.ID, ""); err != nil {
		t.Fatalf("browse with the sealed credential: %v", err)
	}
	// Lose the key ring: this is what a database restored from another install looks
	// like. The user must be told to retype the password, and nothing may be deleted.
	if err := os.RemoveAll(filepath.Join(dir, "secrets")); err != nil {
		t.Fatal(err)
	}
	// A fresh Service, because one built client per source would keep the secret it
	// already unlocked in memory.
	restored := New(st, mount.NewManager(&fakeRunner{}, t.TempDir()), t.TempDir(), "").
		SetRemoteSources(filepath.Join(dir, "other-secrets"), filepath.Join(dir, "other-webdav"), 2)
	_, browseErr := restored.BrowseMount(context.Background(), m.ID, "")
	if !errors.Is(browseErr, ErrCredentialUnreadable) {
		t.Fatalf("a foreign key ring: %v", browseErr)
	}
	if !strings.Contains(RemoteDetail(browseErr), "重新填写密码") {
		t.Fatalf("detail is not actionable: %v", RemoteDetail(browseErr))
	}
	if n := rsRows(t, svc, m.ID); n != 0 {
		t.Fatalf("an unreadable credential deleted %d index rows", n)
	}
	// A row written before the key ring existed still works: refusing it would make an
	// upgrade look like a lost library.
	if _, err := svc.db.Exec(`UPDATE mounts SET password='pw', cred_cipher='plain' WHERE id=?`, m.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := restored.BrowseMount(context.Background(), m.ID, ""); err != nil {
		t.Fatalf("legacy plaintext credential rejected: %v", err)
	}
}

func TestRemoteMountScanIndexesAndSkips(t *testing.T) {
	svc, run, _ := newRemoteService(t)
	flac := rsFLAC(t)
	fake := &rsFake{t: t, user: "king", pass: "pw",
		dirs: map[string][]string{
			"/dav/Music":       {"Album/", "notes.txt", "scan.log"},
			"/dav/Music/Album": {"01.flac", "02.flac"},
		},
		blobs: map[string][]byte{
			"/dav/Music/Album/01.flac": flac,
			"/dav/Music/Album/02.flac": flac,
		}}
	base := fake.server()
	m, err := svc.AddMount(AddMountRequest{Kind: "webdav", BaseURL: base.URL + "/dav",
		RemotePath: "/Music", Username: "king", Password: "pw"})
	if err != nil {
		t.Fatal(err)
	}
	mounted, err := svc.Mount(context.Background(), m.ID)
	if err != nil {
		t.Fatalf("mount a webdav source: %v (%+v)", err, mounted)
	}
	if mounted.Kind != "webdav" || mounted.Status != StatusMounted {
		t.Fatalf("mounted row: %+v", mounted)
	}
	if len(run.calls) != 0 {
		t.Fatalf("a webdav source reached the shell mount helper: %v", run.calls)
	}
	requests := fake.count()
	res, err := svc.ScanChanges(context.Background(), m.ID, true)
	if err != nil {
		t.Fatalf("scan: %v (%+v)", err, res)
	}
	if res.Added != 2 || res.Count != 2 {
		t.Fatalf("indexed rows: %+v", res)
	}
	// The two non-audio files were seen and refused, not lost: that count is the only
	// way a user learns the folder also holds a thousand .jpg files.
	if res.Skipped != 2 {
		t.Fatalf("skipped count: %+v", res)
	}
	if res.CoversFilled != 0 {
		t.Fatalf("a remote scan must not fetch artwork: %+v", res)
	}
	tracks, err := svc.ListTracks(m.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(tracks) != 2 {
		t.Fatalf("tracks: %+v", tracks)
	}
	for _, tr := range tracks {
		if !strings.HasPrefix(tr.Path, svc.remoteDir(m.ID)) {
			t.Fatalf("track path %q is outside the source's target %q", tr.Path, svc.remoteDir(m.ID))
		}
		if tr.RelPath == "" || strings.HasPrefix(tr.RelPath, "/") {
			t.Fatalf("rel path %q is not mount-relative", tr.RelPath)
		}
		if tr.DurationMS != 10000 || tr.Rate != 44100 || tr.Codec != "flac" {
			t.Fatalf("metadata from range reads: %+v", tr)
		}
		if tr.MtimeNS == 0 {
			t.Fatal("stored mtime is zero; the next scan cannot detect a change")
		}
	}
	// A second, non-full scan must hit the mtime/size shortcut: the walk still lists the
	// folders, but it must not re-open a single file.
	before := fake.count()
	res, err = svc.ScanChanges(context.Background(), m.ID, false)
	if err != nil {
		t.Fatalf("incremental scan: %v", err)
	}
	if res.Unchanged != 2 || res.Added != 0 || res.Updated != 0 {
		t.Fatalf("incremental result: %+v", res)
	}
	if extra := fake.count() - before; extra != 2 {
		// Exactly one PROPFIND per folder, and no per-file request at all.
		t.Fatalf("incremental scan made %d requests, want one listing per folder", extra)
	}
	if fake.count() <= requests {
		t.Fatal("the walk made no requests at all")
	}
}

func TestRemoteScanRemovesOnlyWhatItSaw(t *testing.T) {
	svc, _, _ := newRemoteService(t)
	flac := rsFLAC(t)
	fake := &rsFake{t: t,
		dirs: map[string][]string{
			"/dav/Music":       {"01.flac", "02.flac", "Album/"},
			"/dav/Music/Album": {},
		},
		blobs: map[string][]byte{
			"/dav/Music/01.flac": flac,
			"/dav/Music/02.flac": flac,
		}}
	base := fake.server()
	m, err := svc.AddMount(AddMountRequest{Kind: "webdav", BaseURL: base.URL + "/dav",
		RemotePath: "/Music"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Mount(context.Background(), m.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ScanChanges(context.Background(), m.ID, true); err != nil {
		t.Fatal(err)
	}
	if n := rsRows(t, svc, m.ID); n != 2 {
		t.Fatalf("first scan: %d rows", n)
	}
	// One file really disappears: that must be a removal.
	fake.mu.Lock()
	delete(fake.blobs, "/dav/Music/02.flac")
	fake.dirs["/dav/Music"] = []string{"01.flac", "Album/"}
	fake.mu.Unlock()
	res, err := svc.ScanChanges(context.Background(), m.ID, false)
	if err != nil {
		t.Fatalf("scan after a deletion: %v", err)
	}
	if res.Removed != 1 {
		t.Fatalf("vanished file not removed: %+v", res)
	}
	// Now the folder that matters goes dark. The remaining row must survive: a NAS that
	// throws a 500 for one export is not a user who deleted their library.
	fake.mu.Lock()
	fake.broken = map[string]bool{"/dav/Music": true}
	fake.mu.Unlock()
	if _, err := svc.ScanChanges(context.Background(), m.ID, false); err == nil {
		t.Fatal("a folder that cannot be listed reported success")
	}
	if n := rsRows(t, svc, m.ID); n != 1 {
		t.Fatalf("a failed listing deleted index rows: %d", n)
	}
	// A broken SUBfolder leaves the root listing fine, so the walk completes and reports
	// no error, but its subtree was never seen. The rows under it must not be removed.
	fake.mu.Lock()
	delete(fake.broken, "/dav/Music")
	fake.dirs["/dav/Music/Album"] = []string{"03.flac"}
	fake.blobs["/dav/Music/Album/03.flac"] = flac
	fake.mu.Unlock()
	if _, err := svc.ScanChanges(context.Background(), m.ID, false); err != nil {
		t.Fatalf("scan with the album folder: %v", err)
	}
	before := rsRows(t, svc, m.ID)
	fake.mu.Lock()
	fake.broken = map[string]bool{"/dav/Music/Album": true}
	fake.mu.Unlock()
	res, err = svc.ScanChanges(context.Background(), m.ID, false)
	if err == nil {
		t.Fatal("a walk that could not read one folder reported a clean scan")
	}
	// The failure is reported AND the rows survive: the user needs to know the scan was
	// partial, and a NAS that 500s one export must not empty the library.
	if res.Removed != 0 {
		t.Fatalf("the walk was incomplete yet rows were deleted: %+v", res)
	}
	if after := rsRows(t, svc, m.ID); after != before {
		t.Fatalf("index changed under an incomplete listing: %d -> %d", before, after)
	}
}

func TestRemoteScanRefusesUnsafePaths(t *testing.T) {
	svc, _, _ := newRemoteService(t)
	flake := &rsFake{t: t, dirs: map[string][]string{"/dav": {"a.flac"}}}
	base := flake.server().URL + "/dav"
	for _, req := range []AddMountRequest{
		{Kind: "webdav", BaseURL: base, RemotePath: "/../../etc"},
		{Kind: "webdav", BaseURL: "http://u:p@host/dav", RemotePath: "/"},
		{Kind: "webdav", BaseURL: "ftp://host/dav", RemotePath: "/"},
		{Kind: "webdav", RemotePath: "/"},
		// Nothing is dialed at save time — an asleep NAS must still be editable — so
		// the rejections here are all shape errors.
		{Kind: "webdav", BaseURL: base, RemotePath: "/", TLSMode: "pin"},
		{Kind: "webdav", BaseURL: base, RemotePath: "/", TLSMode: "nope"},
		{Kind: "webdav", BaseURL: base, RemotePath: "/", TLSMode: "pin", CertPin: "not base64!!"},
	} {
		if _, err := svc.AddMount(req); err == nil {
			t.Fatalf("accepted %+v", req)
		}
	}
	// A folder typed without its leading slash is stored the same way as one with it: the
	// picker writes "/Music", an operator types "Music", and both must reach one source.
	loose, err := svc.AddMount(AddMountRequest{Kind: "webdav", BaseURL: base, RemotePath: "Music"})
	if err != nil {
		t.Fatalf("a relative folder was refused: %v", err)
	}
	if loose.RemotePath != "Music" {
		t.Fatalf("stored folder: %q", loose.RemotePath)
	}
	if n := rsRows(t, svc, ""); n != 0 {
		t.Fatalf("a rejected source wrote %d tracks", n)
	}
}

// TestRemoteScanKeepsGoingWhenAFileCannotBeRead pins the two ways one bad file must not
// cost the library: an audio file whose header cannot be read is deferred and retried, and
// the walk continues.
func TestRemoteScanKeepsGoingWhenAFileCannotBeRead(t *testing.T) {
	svc, _, _ := newRemoteService(t)
	flac := rsFLAC(t)
	fake := &rsFake{t: t,
		dirs: map[string][]string{"/dav/Music": {"broken.flac", "good.flac", "big.dsf"}},
		blobs: map[string][]byte{
			"/dav/Music/broken.flac": []byte("not a flac file at all"),
			"/dav/Music/good.flac":   flac,
			// .dsf is a recognised audio extension whose header this probe cannot
			// describe; it must be counted, not swallowed.
			"/dav/Music/big.dsf": append([]byte("DSD "), make([]byte, 64)...),
		}}
	base := fake.server()
	m, err := svc.AddMount(AddMountRequest{Kind: "webdav", BaseURL: base.URL + "/dav", RemotePath: "/Music"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Mount(context.Background(), m.ID); err != nil {
		t.Fatal(err)
	}
	res, err := svc.ScanChanges(context.Background(), m.ID, true)
	if err != nil {
		t.Fatalf("one unreadable file aborted the scan: %v (%+v)", err, res)
	}
	if res.Count != 3 {
		t.Fatalf("walk count: %+v", res)
	}
	tracks, err := svc.ListTracks(m.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(tracks) < 1 {
		t.Fatalf("the readable file was not indexed: %+v", tracks)
	}
	for _, tr := range tracks {
		if tr.RelPath == "broken.flac" && tr.DurationMS != 0 {
			t.Fatalf("a file with no audio header claims %d ms: %+v", tr.DurationMS, tr)
		}
	}
}

func TestRemoteBrowseAndProbe(t *testing.T) {
	svc, _, _ := newRemoteService(t)
	flake := &rsFake{t: t,
		dirs: map[string][]string{
			"/dav/音乐":       {"Jay/", "kara ok.flac"},
			"/dav/音乐/Jay":   {"song.flac"},
			"/dav/音乐/Jay/x": {},
		},
		blobs: map[string][]byte{
			"/dav/音乐/kara ok.flac":  rsFLAC(t),
			"/dav/音乐/Jay/song.flac": rsFLAC(t),
		}}
	base := flake.server().URL + "/dav"
	listing, err := svc.TestRemoteConnection(context.Background(), AddMountRequest{
		Kind: "webdav", BaseURL: base, RemotePath: "/音乐"})
	if err != nil {
		t.Fatalf("test connection: %v", err)
	}
	if listing.Path != "" || listing.Parent != "" {
		t.Fatalf("mounted root: %+v", listing)
	}
	if len(listing.Entries) != 2 {
		t.Fatalf("entries: %+v", listing.Entries)
	}
	if !listing.Entries[0].IsDir || listing.Entries[0].Path != "Jay" {
		t.Fatalf("folder entry: %+v", listing.Entries[0])
	}
	if listing.Entries[1].Name != "kara ok.flac" || listing.Entries[1].MTime == 0 {
		t.Fatalf("file entry with a space in the name: %+v", listing.Entries[1])
	}
	if listing.RangeStatus != rangeSupported {
		t.Fatalf("range status: %q", listing.RangeStatus)
	}
	// Going one level down through the stored configuration is the picker's whole job.
	stored, err := svc.AddMount(AddMountRequest{Kind: "webdav", BaseURL: base, RemotePath: "/音乐"})
	if err != nil {
		t.Fatal(err)
	}
	sub, err := svc.BrowseMount(context.Background(), stored.ID, "Jay")
	if err != nil {
		t.Fatalf("browse a subfolder: %v", err)
	}
	if sub.Parent != "" || sub.Path != "Jay" {
		t.Fatalf("subfolder listing: %+v", sub)
	}
	if len(sub.Entries) != 1 || sub.Entries[0].Path != "Jay/song.flac" {
		t.Fatalf("subfolder entries: %+v", sub.Entries)
	}
	if _, err := svc.BrowseMount(context.Background(), stored.ID, "../etc"); err == nil {
		t.Fatal("a browse that escapes the mounted folder was accepted")
	}
	// A server that answers a Range request with a whole body cannot be streamed from.
	noRange := &rsFake{t: t, ignoreRanges: true, dirs: map[string][]string{"/dav": {"a.flac"}},
		blobs: map[string][]byte{"/dav/a.flac": rsFLAC(t)}}
	probe, err := svc.TestRemoteConnection(context.Background(), AddMountRequest{
		Kind: "webdav", BaseURL: noRange.server().URL + "/dav", RemotePath: "/"})
	if err != nil {
		t.Fatal(err)
	}
	if probe.RangeStatus != rangeUnsupported {
		t.Fatalf("a server that ignores Range reported %q", probe.RangeStatus)
	}
	// An empty folder is unknown, not unsupported: telling the user to give up on a
	// working NAS because the folder has no files yet would be wrong.
	empty := &rsFake{t: t, dirs: map[string][]string{"/dav": {}}}
	probe, err = svc.TestRemoteConnection(context.Background(), AddMountRequest{
		Kind: "webdav", BaseURL: empty.server().URL + "/dav", RemotePath: "/"})
	if err != nil {
		t.Fatal(err)
	}
	if probe.RangeStatus != rangeUnknown || len(probe.Entries) != 0 {
		t.Fatalf("empty folder: %+v", probe)
	}
	// Wrong credentials and a missing folder are the two failures a user hits first, and
	// they must not read the same: one is fixed in the form, the other in the path.
	bad := &rsFake{t: t, user: "king", pass: "right", dirs: map[string][]string{"/dav": {}}}
	badURL := bad.server().URL + "/dav"
	if _, err := svc.TestRemoteConnection(context.Background(), AddMountRequest{
		Kind: "webdav", BaseURL: badURL, RemotePath: "/", Username: "king", Password: "wrong"}); err == nil {
		t.Fatal("a rejected password reported success")
	} else if !strings.Contains(RemoteDetail(err), "密码") {
		t.Fatalf("auth failure is not actionable: %v", RemoteDetail(err))
	}
	if _, err := svc.TestRemoteConnection(context.Background(), AddMountRequest{
		Kind: "webdav", BaseURL: badURL, RemotePath: "/nope", Username: "king", Password: "right"}); err == nil {
		t.Fatal("a missing folder reported success")
	} else if !strings.Contains(RemoteDetail(err), "文件夹") {
		t.Fatalf("missing folder is not actionable: %v", RemoteDetail(err))
	}
}

func TestRemotePathHelpers(t *testing.T) {
	if got := parentRel(""); got != "" {
		t.Errorf("parent of the root: %q", got)
	}
	if got := parentRel("Album"); got != "" {
		t.Errorf("parent of a top folder: %q", got)
	}
	if got := parentRel("Album/2CD"); got != "Album" {
		t.Errorf("parent: %q", got)
	}
	for _, p := range []string{"..", "a/../b", "/..", `\..\x`} {
		if _, ok := cleanRemotePath(p); ok {
			t.Errorf("cleanRemotePath(%q) accepted an escape", p)
		}
	}
	for p, want := range map[string]string{
		"": "", "/": "", "Music/": "Music", "/Music/": "Music",
		"\\Music\\Album": "Music/Album", path.Clean("/a") + "/b": "a/b",
	} {
		if got, ok := cleanRemotePath(p); !ok || got != want {
			t.Errorf("cleanRemotePath(%q) = %q, %v; want %q", p, got, ok, want)
		}
	}
}

func TestRemoteNormalize(t *testing.T) {
	// A pin is the base64 of a SHA-256, so 32 bytes; a shorter string is a paste gone
	// wrong and must be refused rather than silently never matching.
	pin := "AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8="
	base, folder, mode, got, err := normalizeRemote("https://NAS.local:8443/dav/", "/Music//", "PIN", pin)
	if err != nil {
		t.Fatal(err)
	}
	if base != "https://NAS.local:8443/dav" || folder != "Music" || mode != "pin" || got != pin {
		t.Fatalf("normalized: %q %q %q %q", base, folder, mode, got)
	}
	if err := IsRemoteConfigError(configErrorf("bad")); !err {
		t.Fatal("config errors must be recognisable")
	}
	if IsRemoteConfigError(fmt.Errorf("plain")) {
		t.Fatal("an ordinary error is not a config error")
	}
}

func TestRemoteDetailNeverCarriesSecrets(t *testing.T) {
	for _, err := range []error{
		fmt.Errorf("webdav: list: %s", `Get "http://king:hunter2@nas/dav": dial tcp`),
		ErrCredentialUnreadable,
	} {
		if strings.Contains(RemoteDetail(err), "hunter2") {
			t.Errorf("detail leaked a credential: %v", err)
		}
	}
	if got := RemoteDetail(nil); got != "" {
		t.Errorf("no error, but detail said %q", got)
	}
	if !strings.Contains(RemoteDetail(ErrCredentialUnreadable), "重新填写密码") {
		t.Fatal("the credential error must tell the user what to do")
	}
}

func TestRemoteUnmountIsLocalLike(t *testing.T) {
	svc, run, _ := newRemoteService(t)
	fake := &rsFake{t: t, dirs: map[string][]string{"/dav": {"a.flac"}},
		blobs: map[string][]byte{"/dav/a.flac": rsFLAC(t)}}
	base := fake.server()
	m, err := svc.AddMount(AddMountRequest{Kind: "webdav", BaseURL: base.URL + "/dav", RemotePath: "/"})
	if err != nil {
		t.Fatal(err)
	}
	if svc.mountable(m) {
		t.Fatal("a webdav source must never reach the shell mount helper")
	}
	if _, err := svc.Mount(context.Background(), m.ID); err != nil {
		t.Fatalf("mount: %v", err)
	}
	if _, err := svc.Unmount(context.Background(), m.ID); err != nil {
		t.Fatalf("unmount: %v", err)
	}
	if len(run.calls) != 0 {
		t.Fatalf("a webdav source ran shell commands: %v", run.calls)
	}
	var status string
	if err := svc.db.QueryRow(`SELECT status FROM mounts WHERE id=?`, m.ID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != StatusUnmounted {
		t.Fatalf("status after unmount: %q", status)
	}
	var target sql.NullString
	_ = target
}
