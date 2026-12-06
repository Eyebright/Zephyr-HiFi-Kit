package webdav

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

// failedRow is a member row the server could not describe. Its href is still the
// only name we get for that child, which is what the degraded probing needs.
func failedRow(href, status string) string {
	return `<d:response><d:href>` + href + `</d:href><d:propstat><d:prop/><d:status>HTTP/1.1 ` +
		status + `</d:status></d:propstat><d:status>HTTP/1.1 ` + status + `</d:status></d:response>`
}

func listPaths(entries []Entry) string {
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Path)
	}
	return strings.Join(names, " ")
}

// TestListStripsTheMountPrefixFromHrefs covers the Nextcloud shape: the configured
// URL already carries "/remote.php/dav/files/user" and the server repeats it in every
// href. Assuming a root of "/" would turn every real path into a bogus escape, and
// trusting the href raw would hand the caller a server-absolute path.
func TestListStripsTheMountPrefixFromHrefs(t *testing.T) {
	f := newFake(t, func(w http.ResponseWriter, r *http.Request) {
		if got := strings.TrimSuffix(r.URL.Path, "/"); got != "/remote.php/dav/files/user/音乐" {
			t.Errorf("request path = %q", r.URL.Path)
		}
		serve207(
			dirRow("/remote.php/dav/files/user/%E9%9F%B3%E4%B9%90/"),
			dirRow("/remote.php/dav/files/user/音乐/周杰伦/"),
			fileRow("/remote.php/dav/files/user/音乐/夜曲.flac", "30210", "Mon, 02 Jan 2006 15:04:05 GMT", "abc123"),
		)(w, r)
	})
	c, _ := newTestClient(t, Config{
		BaseURL: f.base() + "/remote.php/dav/files/user", RemotePath: "/音乐",
		Username: testUser, Password: testPassword,
	})
	entries, err := c.List(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := listPaths(entries), "周杰伦 夜曲.flac"; got != want {
		t.Errorf("paths = %q, want %q", got, want)
	}
	if !entries[0].IsDir || entries[0].Name != "周杰伦" {
		t.Errorf("first entry = %+v", entries[0])
	}
	file := entries[1]
	if file.IsDir || file.Name != "夜曲.flac" || file.Size != 30210 || file.ETag != "abc123" {
		t.Errorf("file entry = %+v", file)
	}
	want := time.Date(2006, 1, 2, 15, 4, 5, 0, time.UTC)
	if !file.Mtime.Equal(want) {
		t.Errorf("mtime = %v, want %v", file.Mtime, want)
	}
}

// TestDirectoryDetectedByTrailingSlashOnly: some gateways omit resourcetype
// entirely, so the href's trailing slash has to be enough on its own.
func TestDirectoryDetectionSignals(t *testing.T) {
	cases := []struct {
		name string
		row  string
		dir  bool
	}{
		{"collection element", dirRow("/album/"), true},
		{"trailing slash only", `<d:response><d:href>/album/</d:href><d:propstat><d:prop>` +
			`<d:getcontentlength>1</d:getcontentlength></d:prop></d:propstat></d:response>`, true},
		{"unix-directory content type", `<d:response><d:href>/album</d:href><d:propstat><d:prop>` +
			`<d:getcontenttype>httpd/unix-directory</d:getcontenttype></d:prop></d:propstat></d:response>`, true},
		{"no signal at all", fileRow("/track.flac", "10", "", "e"), false},
		{"uppercase namespace", `<D:response xmlns:D="DAV:"><D:href>/album/</D:href></D:response>`, true},
	}
	for _, tc := range cases {
		f := newFake(t, serve207(dirRow("/"), tc.row))
		c, _ := newTestClient(t, f.config())
		entries, err := c.List(context.Background(), "")
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
			c.Close()
			continue
		}
		if len(entries) != 1 {
			t.Errorf("%s: entries = %+v, want 1", tc.name, entries)
			c.Close()
			continue
		}
		if entries[0].IsDir != tc.dir {
			t.Errorf("%s: IsDir = %v, want %v", tc.name, entries[0].IsDir, tc.dir)
		}
		// A directory never carries a size, whatever getcontentlength said.
		if entries[0].IsDir && entries[0].Size != 0 {
			t.Errorf("%s: directory size = %d, want 0", tc.name, entries[0].Size)
		}
		c.Close()
	}
}

// TestNon2xxMemberRowDropped: a row whose own status failed must not become an
// entry, and when the child re-probe also fails the folder is simply skipped.
func TestNon2xxMemberRowDropped(t *testing.T) {
	f := newFake(t, func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimSuffix(r.URL.Path, "/")
		switch {
		case strings.HasSuffix(p, ".flac"):
			w.Header().Set("Content-Type", "application/xml")
			w.WriteHeader(http.StatusMultiStatus)
			_, _ = io.WriteString(w, xmlBody(failedRow(r.URL.Path, "404 Not Found")))
		default:
			serve207(dirRow("/music/"), fileRow("/music/ok.flac", "9", "Mon, 02 Jan 2006 15:04:05 GMT", "a"),
				failedRow("/music/broken.flac", "500 Internal Server Error"))(w, r)
		}
	})
	c, _ := newTestClient(t, Config{BaseURL: f.base() + "/music", Username: testUser, Password: testPassword})
	entries, err := c.List(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := listPaths(entries), "ok.flac"; got != want {
		t.Errorf("paths = %q, want %q", got, want)
	}
	// One Depth:1, then the Stat that the degrade always starts with, then one probe
	// for the dropped child.
	if n := f.count(); n != 3 {
		t.Errorf("%d requests, want 3 (list, stat, child probe)", n)
	}
}

// TestDepthOneRefusedRecoversChildren covers the 424-with-body case: the server
// refuses to describe the children in bulk but the hrefs in its answer are good, so
// each child gets its own Depth:0 request.
func TestDepthOneRefusedRecoversChildren(t *testing.T) {
	f := newFake(t, func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimSuffix(r.URL.Path, "/")
		switch {
		case p == "/album" && r.Header.Get("Depth") == "1":
			w.Header().Set("Content-Type", "application/xml")
			w.WriteHeader(http.StatusFailedDependency)
			_, _ = io.WriteString(w, xmlBody(
				dirRow("/album/"),
				failedRow("/album/a.flac", "424 Failed Dependency"),
				failedRow("/album/b.flac", "424 Failed Dependency"),
			))
		case p == "/album":
			serve207(dirRow("/album/"))(w, r)
		case p == "/album/a.flac":
			serve207(fileRow("/album/a.flac", "11", "Mon, 02 Jan 2006 15:04:05 GMT", "ea"))(w, r)
		case p == "/album/b.flac":
			serve207(fileRow("/album/b.flac", "22", "Mon, 02 Jan 2006 15:04:05 GMT", "eb"))(w, r)
		default:
			http.NotFound(w, r)
		}
	})
	c, _ := newTestClient(t, Config{BaseURL: f.base() + "/album", Username: testUser, Password: testPassword})
	entries, err := c.List(context.Background(), "")
	if err != nil {
		t.Fatalf("depth refusal must not fail the folder: %v", err)
	}
	if got, want := listPaths(entries), "a.flac b.flac"; got != want {
		t.Errorf("paths = %q, want %q", got, want)
	}
	if entries[0].Size != 11 || entries[1].Size != 22 {
		t.Errorf("recovered entries lost their properties: %+v", entries)
	}
	var depths []string
	for _, r := range f.all() {
		depths = append(depths, r.depth)
	}
	if strings.Join(depths, ",") != "1,0,0,0" {
		t.Errorf("Depth sequence = %v, want 1 then one 0 per child plus the folder stat", depths)
	}
}

// TestDepthOneRefusedWithoutBody: an appliance that answers 403 with an HTML page
// gives us nothing to recover, so the folder reports the refusal instead of an
// empty-but-healthy listing.
func TestDepthOneRefusedWithoutBody(t *testing.T) {
	f := newFake(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.TrimSuffix(r.URL.Path, "/") == "/album" && r.Header.Get("Depth") == "1" {
			statusHandler(http.StatusForbidden, "<html>denied</html>")(w, r)
			return
		}
		serve207(dirRow("/album/"))(w, r)
	})
	c, _ := newTestClient(t, Config{BaseURL: f.base() + "/album", Username: testUser, Password: testPassword})
	_, err := c.List(context.Background(), "")
	if !errors.Is(err, ErrAuth) {
		t.Fatalf("err = %v, want the 403 to surface as ErrAuth", err)
	}
	assertNoPassword(t, err)
}

// TestPathEscapeFromHrefs is the cache-root guard: an href that resolves outside the
// mounted folder must never reach the caller's filepath.Join.
func TestPathEscapeFromHrefs(t *testing.T) {
	cases := []struct {
		name string
		href string
	}{
		{"sibling share", "/elsewhere/track.flac"},
		{"dotdot after mount", "/music/../secret/track.flac"},
		{"encoded dotdot", "/music/%2E%2E/secret/track.flac"},
		{"server root", "/track.flac"},
	}
	for _, tc := range cases {
		f := newFake(t, serve207(dirRow("/music/"), fileRow(tc.href, "10", "", "e")))
		c, _ := newTestClient(t, Config{BaseURL: f.base() + "/music", Username: testUser, Password: testPassword})
		_, err := c.List(context.Background(), "")
		if !errors.Is(err, ErrPathEscape) {
			t.Errorf("%s: err = %v (%s), want ErrPathEscape", tc.name, err, Kind(err))
		}
		assertNoPassword(t, err)
		// The walk keeps the rest of the tree instead of aborting on it.
		visited := 0
		_, werr := c.ListTree(context.Background(), func(Entry) error { visited++; return nil })
		if !c.Incomplete() {
			t.Errorf("%s: walk must report incomplete", tc.name)
		}
		if werr == nil {
			t.Errorf("%s: walk must report an error", tc.name)
		}
		c.Close()
	}
}

func TestListDropsSelfRowAndSorts(t *testing.T) {
	f := newFake(t, serve207(
		dirRow("/"),
		fileRow("/z.flac", "1", "", ""),
		fileRow("/a.flac", "1", "", ""),
		dirRow("/m/"),
	))
	c, _ := newTestClient(t, f.config())
	entries, err := c.List(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := listPaths(entries), "a.flac m/ z.flac"; !strings.HasPrefix(got, "a.flac") || len(entries) != 3 {
		t.Errorf("entries = %+v (paths %q), want a.flac, m, z.flac sorted and no self row", entries, want)
	}
	if entries[1].Path != "m" {
		t.Errorf("directory row path = %q, want m", entries[1].Path)
	}
}

func TestEmptyFolderIsNotAnError(t *testing.T) {
	f := newFake(t, serve207(dirRow("/album/")))
	c, _ := newTestClient(t, Config{BaseURL: f.base() + "/album"})
	entries, err := c.List(context.Background(), "")
	if err != nil {
		t.Fatalf("an empty folder must not be an error: %v", err)
	}
	if len(entries) != 0 {
		t.Errorf("entries = %+v", entries)
	}
}

func TestMissingFolderIsNotFound(t *testing.T) {
	for _, code := range []int{http.StatusNotFound, http.StatusConflict} {
		f := newFake(t, statusHandler(code, "gone"))
		c, _ := newTestClient(t, f.config())
		_, err := c.Stat(context.Background(), "nope.flac")
		if !errors.Is(err, ErrNotFound) {
			t.Errorf("status %d: err = %v, want ErrNotFound", code, err)
		}
		// One request per call: a missing path does not become present by asking
		// again, and a scan that walks a deleted tree must not multiply that.
		if code == http.StatusNotFound && f.count() != 1 {
			t.Errorf("status %d: %d requests after Stat, a 404 must not be retried", code, f.count())
		}
		_, err = c.List(context.Background(), "nope")
		if !errors.Is(err, ErrNotFound) {
			t.Errorf("status %d: list err = %v, want ErrNotFound", code, err)
		}
		if code == http.StatusNotFound && f.count() != 2 {
			t.Errorf("status %d: %d requests after List, want 2", code, f.count())
		}
	}
}

func TestStatAcceptsSingleAliasRow(t *testing.T) {
	// The request goes to /music/album, the server answers with the canonical
	// href under an alias of the same folder.
	f := newFake(t, serve207(dirRow("/dav2/album/")))
	c, _ := newTestClient(t, Config{BaseURL: f.base() + "/music"})
	e, err := c.Stat(context.Background(), "album")
	if err != nil {
		t.Fatal(err)
	}
	if e.Path != "album" || !e.IsDir {
		t.Errorf("entry = %+v, want the requested path back mount-relative", e)
	}
}

func TestStatNoRowsIsNotFound(t *testing.T) {
	f := newFake(t, serve207(failedRow("/missing.flac", "404 Not Found")))
	c, _ := newTestClient(t, f.config())
	_, err := c.Stat(context.Background(), "missing.flac")
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
}

func TestDatesNeverFailAListing(t *testing.T) {
	cases := []struct {
		value string
		ok    bool
	}{
		{"Mon, 02 Jan 2006 15:04:05 GMT", true},
		{"Mon, 2 Jan 2006 15:04:05 GMT", true},
		{"2024-05-06T07:08:09Z", true},
		{"2024-05-06T09:08:09+02:00", true},
		{"2024-05-06", true},
		{"", false},
		{"yesterday-ish", false},
		{"0", false},
	}
	for _, tc := range cases {
		row := `<d:response><d:href>/t.flac</d:href><d:propstat><d:prop>` +
			`<d:getlastmodified>` + tc.value + `</d:getlastmodified>` +
			`<d:getcontentlength>5</d:getcontentlength></d:prop></d:propstat></d:response>`
		f := newFake(t, serve207(row))
		c, _ := newTestClient(t, f.config())
		entries, err := c.List(context.Background(), "")
		if err != nil {
			t.Errorf("%q: listing failed over a date: %v", tc.value, err)
			c.Close()
			continue
		}
		got := entries[0].Mtime
		if got.IsZero() == tc.ok {
			t.Errorf("%q: mtime = %v, want parsed = %v", tc.value, got, tc.ok)
		}
		if !got.IsZero() && got.Location() != time.UTC {
			t.Errorf("%q: mtime not normalised to UTC", tc.value)
		}
		c.Close()
	}
}

func TestListingSizeLimits(t *testing.T) {
	// More rows than ListingMax is refused outright: a whole-disk share must not be
	// turned into a million-entry allocation.
	rows := make([]string, 0, 12)
	for i := 0; i < 12; i++ {
		rows = append(rows, fileRow("/f"+string(rune('a'+i))+".flac", "1", "", ""))
	}
	f := newFake(t, serve207(append([]string{dirRow("/")}, rows...)...))
	c, _ := newTestClient(t, Config{BaseURL: f.base(), ListingMax: 5})
	_, err := c.List(context.Background(), "")
	if !errors.Is(err, ErrListingTooLarge) {
		t.Fatalf("err = %v, want ErrListingTooLarge", err)
	}
	assertNoPassword(t, err)
}

func TestSingleResponseBodyOn200(t *testing.T) {
	// Not every server uses 207: a Depth:0 PROPFIND may come back as 200 with one
	// bare <response> document.
	f := newFake(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/xml; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `<d:response xmlns:d="DAV:"><d:href>/song.flac</d:href>`+
			`<d:propstat><d:prop><d:getcontentlength>42</d:getcontentlength></d:prop>`+
			`<d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response>`)
	})
	c, _ := newTestClient(t, f.config())
	e, err := c.Stat(context.Background(), "song.flac")
	if err != nil {
		t.Fatal(err)
	}
	if e.Size != 42 || e.Path != "song.flac" {
		t.Errorf("entry = %+v", e)
	}
}

func TestHTMLPageIsMalformedNotEmpty(t *testing.T) {
	f := newFake(t, statusHandler(http.StatusOK, `<!DOCTYPE html><html><body><a href="login">Sign in</a></body></html>`))
	c, _ := newTestClient(t, f.config())
	_, err := c.List(context.Background(), "")
	if !errors.Is(err, ErrMalformed) {
		t.Fatalf("err = %v (%s), want malformed", err, Kind(err))
	}
}

func TestRedirectIsExplained(t *testing.T) {
	f := newFake(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "/moved/")
		w.WriteHeader(http.StatusMovedPermanently)
	})
	c, _ := newTestClient(t, f.config())
	_, err := c.List(context.Background(), "")
	if err == nil {
		t.Fatal("a PROPFIND redirect must not be treated as an empty folder")
	}
	if Kind(err) != KindForbidden {
		t.Errorf("kind = %s, want forbidden", Kind(err))
	}
	if !strings.Contains(err.Error(), "redirected") {
		t.Errorf("message should point at the configured URL: %v", err)
	}
}

func TestListTreeWalksWholeTree(t *testing.T) {
	f := newFake(t, func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimSuffix(r.URL.Path, "/")
		switch p {
		case "":
			serve207(dirRow("/"), dirRow("/a/"), dirRow("/b/"), fileRow("/root.flac", "1", "", ""))(w, r)
		case "/a":
			serve207(dirRow("/a/"), fileRow("/a/one.flac", "2", "", ""), fileRow("/a/two.flac", "3", "", ""))(w, r)
		case "/b":
			serve207(dirRow("/b/"), dirRow("/b/deep/"))(w, r)
		case "/b/deep":
			serve207(dirRow("/b/deep/"), fileRow("/b/deep/three.flac", "4", "", ""))(w, r)
		default:
			http.NotFound(w, r)
		}
	})
	c, _ := newTestClient(t, f.config())
	var seen []string
	n, err := c.ListTree(context.Background(), func(e Entry) error {
		if e.IsDir {
			t.Errorf("the callback must only see files, got %+v", e)
		}
		seen = append(seen, e.Path)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if n != 4 || len(seen) != 4 {
		t.Fatalf("visited %d of %v", n, seen)
	}
	want := "a/one.flac a/two.flac b/deep/three.flac root.flac"
	if got := strings.Join(sortedCopy(seen), " "); got != want {
		t.Errorf("walk order = %q, want %q", got, want)
	}
	if c.Incomplete() {
		t.Error("a clean walk must not report incomplete")
	}
	// Four folders, four Depth:1 requests, and nothing else.
	if f.count() != 4 {
		t.Errorf("%d requests, want 4", f.count())
	}
}

func sortedCopy(s []string) []string {
	out := append([]string(nil), s...)
	for i := range out {
		for j := i + 1; j < len(out); j++ {
			if out[j] < out[i] {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	return out
}

// TestListTreePartialFailureIsNotFatal is the property the library scanner depends
// on: one unreadable folder must not cost the rest of the tree, and the caller must
// still learn that the result is partial.
func TestListTreePartialFailureIsNotFatal(t *testing.T) {
	var brokenHits int
	f := newFake(t, func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimSuffix(r.URL.Path, "/")
		switch p {
		case "":
			serve207(dirRow("/"), dirRow("/broken/"), dirRow("/good/"))(w, r)
		case "/broken":
			brokenHits++
			w.WriteHeader(http.StatusInternalServerError)
		case "/good":
			serve207(dirRow("/good/"), fileRow("/good/keep.flac", "7", "", "k"),
				fileRow("/good/second.flac", "8", "", "s"))(w, r)
		default:
			http.NotFound(w, r)
		}
	})
	c, _ := newTestClient(t, f.config())
	c.sleep = func(time.Duration) {}
	var seen []string
	n, err := c.ListTree(context.Background(), func(e Entry) error {
		seen = append(seen, e.Path)
		return nil
	})
	if n != 2 || strings.Join(seen, " ") != "good/keep.flac good/second.flac" {
		t.Errorf("siblings must survive: visited %d, saw %v", n, seen)
	}
	if !c.Incomplete() {
		t.Error("Incomplete must be true after a subtree failed")
	}
	if err == nil || !errors.Is(err, ErrUnreachable) {
		t.Errorf("err = %v (%s), want an unreachable-kind error", err, Kind(err))
	}
	if !strings.Contains(err.Error(), "incomplete") {
		t.Errorf("err = %v, want it to say the listing was incomplete", err)
	}
	// 500 is retried, but only inside the one folder that failed.
	if brokenHits != maxAttempts {
		t.Errorf("broken folder was probed %d times, want %d", brokenHits, maxAttempts)
	}
	// The flag is per walk, so a healthy second pass clears it.
	f2 := newFake(t, serve207(dirRow("/"), fileRow("/only.flac", "1", "", "")))
	c2, _ := newTestClient(t, f2.config())
	if _, err := c2.ListTree(context.Background(), func(Entry) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if c2.Incomplete() {
		t.Error("a clean walk must clear the previous incomplete flag")
	}
}

func TestListTreeCallbackErrorStopsWalk(t *testing.T) {
	f := newFake(t, serve207(dirRow("/"), fileRow("/a.flac", "1", "", ""), fileRow("/b.flac", "2", "", "")))
	c, _ := newTestClient(t, f.config())
	sentinel := errors.New("catalogue is full")
	n, err := c.ListTree(context.Background(), func(Entry) error { return sentinel })
	// The caller's error must survive unwrapped, or the API layer reports it as a
	// transport failure.
	if !errors.Is(err, sentinel) {
		t.Errorf("err = %v, want the callback error preserved", err)
	}
	if n != 1 {
		t.Errorf("visited = %d, want 1 (the walk stops at the first failure)", n)
	}
}

func TestListTreeIgnoresDirectoryCycles(t *testing.T) {
	// A share that exports a symlink can report itself as a child of a subfolder.
	// Without a visited set this walk never finishes.
	f := newFake(t, func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimSuffix(r.URL.Path, "/")
		if p == "" || p == "/loop" {
			serve207(dirRow("/"), dirRow("/loop/"), fileRow("/loop/x.flac", "1", "", ""))(w, r)
			return
		}
		http.NotFound(w, r)
	})
	c, _ := newTestClient(t, f.config())
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	n, err := c.ListTree(ctx, func(Entry) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	// The guard is about termination and about not re-listing a folder. The file
	// inside the loop is reported by both listings, so it is seen twice: those are
	// two real paths in the index, not a runaway walk.
	if n != 2 {
		t.Errorf("visited = %d, want 2 (the same file reported by both listings)", n)
	}
	if got := f.count(); got != 2 {
		t.Errorf("%d requests, want 2: each folder must be listed exactly once", got)
	}
}
