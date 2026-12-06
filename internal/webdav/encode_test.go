package webdav

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

// gbk is "融入" in GBK: raw octets that are not valid UTF-8. Legacy NAS shares are
// full of these, and a client that forces them through UTF-8 mangles the name.
var gbk = "\xbd\xca\xc8\xeb.mp3"

func TestEncodePath(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"", ""},
		{"/", "/"},
		{"album/track.flac", "album/track.flac"},
		{"a b/c d.flac", "a%20b/c%20d.flac"},
		{"音乐/周杰伦/夜曲.flac", "%E9%9F%B3%E4%B9%90/%E5%91%A8%E6%9D%B0%E4%BC%A6/%E5%A4%9C%E6%9B%B2.flac"},
		// Characters that would otherwise change the meaning of the request target.
		{"100% Sure (Live).mp3", "100%25%20Sure%20%28Live%29.mp3"},
		{"a#b?c&d=1.mp3", "a%23b%3Fc%26d%3D1.mp3"},
		{"tab\there.flac", "tab%09here.flac"},
		{"back\\slash.flac", "back%5Cslash.flac"},
		{"keep-._~unreserved.flac", "keep-._~unreserved.flac"},
		{"emoji \xf0\x9f\x8e\xb5.mp3", "emoji%20%F0%9F%8E%B5.mp3"},
		{gbk, "%BD%CA%C8%EB.mp3"},
		{"a/b/c", "a/b/c"},
		{"dir/", "dir/"},
	}
	for _, tc := range cases {
		if got := EncodePath(tc.in); got != tc.want {
			t.Errorf("EncodePath(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestEncodePathRoundTrips(t *testing.T) {
	for _, name := range []string{
		"音乐/周杰伦/夜曲.flac", "a b/(live)+100%.mp3", gbk, "emoji \xf0\x9f\x8e\xb5.flac",
		"#fragment?.flac", "100%", "a\x00b.flac",
	} {
		enc := EncodePath(name)
		dec, err := url.PathUnescape(enc)
		if err != nil {
			t.Errorf("PathUnescape(%q): %v", enc, err)
			continue
		}
		if dec != name {
			t.Errorf("round trip of %q failed: %q -> %q", name, enc, dec)
		}
		// Uppercase escapes are what net/http treats as canonical: if we emitted
		// lowercase, Go would re-encode the RawPath and a name whose bytes are not
		// valid UTF-8 would be mangled before it left the process.
		for i := 0; i+2 < len(enc); i++ {
			if enc[i] != '%' {
				continue
			}
			for _, c := range enc[i+1 : i+3] {
				if c >= 'a' && c <= 'f' {
					t.Errorf("escape %q in %q is not uppercase", enc[i:i+3], enc)
				}
			}
		}
	}
}

// TestEncodedNamesSurviveTheWire is the end-to-end version: the escape has to be
// what actually lands on the socket, and the server's answer has to come back as the
// same bytes we sent.
func TestEncodedNamesSurviveTheWire(t *testing.T) {
	name := "周杰伦 夜曲 (Live).flac"
	encoded := EncodePath(name)
	dir, dirEnc := "音乐", EncodePath("音乐")

	f := newFake(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case "PROPFIND":
			// Answer with the href in its escaped form, as a server does.
			serve207(dirRow("/music/"+dirEnc+"/"),
				fileRow("/music/"+dirEnc+"/"+encoded, "12", "Mon, 02 Jan 2006 15:04:05 GMT", "et"))(w, r)
			return
		case http.MethodHead:
			// The server-side view is the decoded path: it proves nothing was
			// double-escaped on the way out.
			if r.URL.Path != "/music/"+dir+"/"+name {
				t.Errorf("server decoded path = %q", r.URL.Path)
			}
			w.Header().Set("Content-Length", "12")
			return
		}
		http.NotFound(w, r)
	})
	c, _ := newTestClient(t, Config{BaseURL: f.base() + "/music", Username: testUser, Password: testPassword})
	defer c.Close()

	entries, err := c.List(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	// The listing describes the escaped folder and the escaped file inside it.
	if len(entries) != 2 {
		t.Fatalf("entries = %+v", entries)
	}
	if entries[0].Path != dir || !entries[0].IsDir {
		t.Fatalf("directory entry = %+v, want %q", entries[0], dir)
	}
	rel := entries[1].Path
	if want := dir + "/" + name; rel != want {
		t.Fatalf("entry path = %q, want %q", rel, want)
	}
	if _, err := c.Stat(context.Background(), dir); err != nil {
		t.Fatalf("Stat of the escaped folder: %v", err)
	}
	if _, err := c.Open(context.Background(), rel); err != nil {
		t.Fatalf("Open of the round-tripped name: %v", err)
	}
	// The wire form must be the escaped one: a raw space or a literal "#"/"+" would
	// have changed the request target.
	var targets []string
	for _, req := range f.all() {
		targets = append(targets, req.target)
	}
	joined := strings.Join(targets, " ")
	if !strings.Contains(joined, "%20") {
		t.Errorf("spaces were not escaped on the wire: %v", targets)
	}
	if !strings.Contains(joined, "%28Live%29") {
		t.Errorf("parentheses were not escaped on the wire: %v", targets)
	}
	// Checked per target: the assertion is about the request line itself, and
	// joining them with a space would put a space in every answer.
	for _, target := range targets {
		if strings.ContainsAny(target, " ()") || strings.Contains(target, "%2520") {
			t.Errorf("request target is not the single-escaped form: %q", target)
		}
	}
}

func TestGBKNameSurvivesTheWire(t *testing.T) {
	encoded := EncodePath(gbk)
	f := newFake(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead {
			if r.URL.Path != "/share/"+gbk {
				t.Errorf("server saw path %q", r.URL.Path)
			}
			w.Header().Set("Content-Length", "1")
			return
		}
		http.NotFound(w, r)
	})
	c, _ := newTestClient(t, Config{BaseURL: f.base() + "/share"})
	defer c.Close()
	if _, err := c.Open(context.Background(), gbk); err != nil {
		t.Fatal(err)
	}
	if got := f.all()[0].target; got != "/share/"+encoded {
		t.Errorf("wire target = %q, want %q", got, "/share/"+encoded)
	}
}

func TestCleanRel(t *testing.T) {
	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"", "", true},
		{"/", "", true},
		{"a/b", "a/b", true},
		{"/a/b/", "a/b", true},
		{"a/./b", "a/b", true},
		{"a//b", "a/b", true},
		{`\a\b`, "a/b", true},
		{".", "", true},
		{"..", "", false},
		{"../x", "", false},
		{"a/../b", "", false}, // refused rather than silently flattened
		{"a/..", "", false},
	}
	for _, tc := range cases {
		got, ok := cleanRel(tc.in)
		if ok != tc.ok || got != tc.want {
			t.Errorf("cleanRel(%q) = %q, %v; want %q, %v", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}

func TestStripPathPrefix(t *testing.T) {
	cases := []struct {
		s, prefix, want string
		ok              bool
	}{
		{"/dav/music/a.flac", "/dav/music", "a.flac", true},
		{"/dav/music", "/dav/music", "", true},
		{"/dav/musicbox/a.flac", "/dav/music", "", false}, // segment boundary matters
		{"/anything", "/", "anything", true},
		{"/a", "", "a", true},
	}
	for _, tc := range cases {
		got, ok := stripPathPrefix(tc.s, tc.prefix)
		if ok != tc.ok || got != tc.want {
			t.Errorf("stripPathPrefix(%q, %q) = %q, %v; want %q, %v", tc.s, tc.prefix, got, ok, tc.want, tc.ok)
		}
	}
}

func TestStatusOf(t *testing.T) {
	cases := []struct {
		in   string
		want int
		ok   bool
	}{
		{"HTTP/1.1 200 OK", 200, true},
		{"HTTP/1.0 424 Failed Dependency", 424, true},
		{"404", 404, true},
		{"", 0, false},
		{"OK", 0, false},
	}
	for _, tc := range cases {
		got, ok := statusOf(tc.in)
		if ok != tc.ok || got != tc.want {
			t.Errorf("statusOf(%q) = %d, %v", tc.in, got, ok)
		}
	}
}

func TestNormalizeETag(t *testing.T) {
	for in, want := range map[string]string{
		`"abc"`:    "abc",
		`W/"abc"`:  "abc",
		`  "abc" `: "abc",
		"abc":      "abc",
		"":         "",
	} {
		if got := normalizeETag(in); got != want {
			t.Errorf("normalizeETag(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRangeMatches(t *testing.T) {
	cases := []struct {
		v              string
		from, to, size int64
		want           bool
	}{
		{"bytes 0-9/100", 0, 9, 100, true},
		{"bytes 10-19/100", 0, 9, 100, false},
		{"bytes 0-9/*", 0, 9, 100, true},
		{"bytes 0-9/999", 0, 9, 100, false}, // the file changed under us
		{"items 0-9/100", 0, 9, 100, false},
		{"garbage", 0, 9, 100, false},
	}
	for _, tc := range cases {
		if got := rangeMatches(tc.v, tc.from, tc.to, tc.size); got != tc.want {
			t.Errorf("rangeMatches(%q) = %v, want %v", tc.v, got, tc.want)
		}
	}
}

func TestJoinAbs(t *testing.T) {
	cases := []struct{ base, extra, want string }{
		{"", "/", "/"},
		{"/dav", "", "/dav"},
		{"/dav", "/音乐", "/dav/音乐"},
		{"/dav/", "/音乐/", "/dav/音乐"},
		{"/", "/a/b", "/a/b"},
	}
	for _, tc := range cases {
		if got := joinAbs(tc.base, tc.extra); got != tc.want {
			t.Errorf("joinAbs(%q, %q) = %q, want %q", tc.base, tc.extra, got, tc.want)
		}
	}
}

func TestBackoffIsBounded(t *testing.T) {
	// min(500ms*2^n, 8s) plus 25% jitter: the ceiling is what keeps a retry storm
	// from turning a scan into an hour-long stall.
	for n := 0; n < 8; n++ {
		d := backoff(n, nil)
		if d > time.Duration(float64(maxBackoff)*1.25) {
			t.Errorf("backoff(%d) = %v, exceeds the capped ceiling", n, d)
		}
		if d < initialBackoff/2 {
			t.Errorf("backoff(%d) = %v, suspiciously short", n, d)
		}
	}
	if got := backoff(0, &Error{RetryAfter: 4 * time.Second}); got != 4*time.Second {
		t.Errorf("Retry-After must win over the schedule, got %v", got)
	}
}

func TestTimeFormatUsedByServers(t *testing.T) {
	// The repo-facing shape: a second-resolution RFC1123 stamp parses exactly.
	got := parseHTTPDate("Sun, 06 Nov 1994 08:49:21 GMT")
	if got != time.Date(1994, 11, 6, 8, 49, 21, 0, time.UTC) {
		t.Errorf("parsed %v", got)
	}
	if !parseHTTPDate("").IsZero() {
		// A zero time means "unknown", not "epoch": callers guard with IsZero, so a
		// 1970 default would make every file look older than the library.
		t.Error("empty mtime must be the zero time")
	}
	if !parseHTTPDate("not a date").IsZero() {
		t.Error("unparseable mtime must be the zero time")
	}
	if got := parseHTTPDate("2021-03-04T05:06:07+02:00"); got != time.Date(2021, 3, 4, 3, 6, 7, 0, time.UTC) {
		t.Errorf("ISO 8601 with an offset parsed as %v, want UTC", got)
	}
}
