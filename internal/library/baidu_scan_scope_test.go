package library

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

// A Baidu mount names one collection inside the account, and the scan is supposed to
// index that collection. Walking from the account root instead indexed whatever else
// the account held — in the 2026-12 incident, 3200 English-course rows (新概念英语
// among them) beside the four music tracks the user had actually mounted. These tests
// pin the walk to the mount folder while leaving the account-relative path口径 that
// live browse, on-demand indexing and the stored rel_path all depend on.

// baiduTreeStub serves xpan/file listings for an account whose music and courses are
// siblings of the root, and records every folder the client asked to list.
func baiduTreeStub(t *testing.T) *[]string {
	t.Helper()
	asked := []string{}
	fs := int64(1000)
	entry := func(p string, isDir int) string {
		fs++
		name := p[strings.LastIndex(p, "/")+1:]
		return fmt.Sprintf(`{"fs_id":%d,"path":"%s","server_filename":"%s","isdir":%d,"size":%d,"server_mtime":1700000000}`, fs, p, name, isDir, 4096+fs)
	}
	folder := func(children ...string) string {
		out := make([]string, len(children))
		for i, c := range children {
			out[i] = entry(c, 1)
		}
		return `{"errno":0,"has_more":0,"list":[` + strings.Join(out, ",") + `]}`
	}
	files := func(children ...string) string {
		out := make([]string, len(children))
		for i, c := range children {
			out[i] = entry(c, 0)
		}
		return `{"errno":0,"has_more":0,"list":[` + strings.Join(out, ",") + `]}`
	}
	tree := map[string]string{
		"/":       folder("/音乐", "/课程"),
		"/音乐/精选": files("/音乐/精选/b.wav"),
		"/课程":     files("/课程/新概念英语.mp3"),
	}
	// The music folder holds a subfolder as well as its own file, so the walk has to
	// descend one level to prove it stays inside the root it was given.
	tree["/音乐"] = `{"errno":0,"has_more":0,"list":[` + entry("/音乐/精选", 1) + "," + entry("/音乐/a.flac", 0) + `]}`
	old := http.DefaultTransport
	http.DefaultTransport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case strings.Contains(req.URL.Path, "/oauth/2.0/token"):
			t.Errorf("a fresh token must not refresh: %s", req.URL)
			return okJSON(`{"errno":-1}`), nil
		case strings.Contains(req.URL.Path, "xpan/file"):
			dir := req.URL.Query().Get("dir")
			asked = append(asked, dir)
			body, ok := tree[dir]
			if !ok {
				return nil, fmt.Errorf("unexpected list request for %q", dir)
			}
			return okJSON(body), nil
		default:
			return nil, fmt.Errorf("unexpected request %s", req.URL)
		}
	})
	t.Cleanup(func() { http.DefaultTransport = old })
	return &asked
}

func walked(t *testing.T, rc RemoteClient) []string {
	t.Helper()
	var seen []string
	if _, err := rc.ListTree(context.Background(), func(e RemoteEntry) error {
		seen = append(seen, e.Path)
		return nil
	}); err != nil {
		t.Fatalf("ListTree: %v", err)
	}
	return seen
}

func TestBaiduListTreeWalksTheMountFolderOnly(t *testing.T) {
	asked := baiduTreeStub(t)
	tok := oauthToken{AccessToken: "walk-access", RefreshToken: "walk-refresh", ExpiresAt: time.Now().Add(time.Hour).Unix()}

	rc, err := baiduNewClientRooted(tok, "音乐")
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()
	seen := walked(t, rc)
	// Paths stay account-relative and absolute-from-root: rewriting them would move
	// every indexed row to a new rel_path and with it its track identity.
	if strings.Join(seen, ",") != "音乐/a.flac,音乐/精选/b.wav" {
		t.Fatalf("rooted walk saw %v", seen)
	}
	if strings.Join(*asked, ",") != "/音乐,/音乐/精选" {
		t.Fatalf("rooted walk listed %v, want only the mount subtree", *asked)
	}
	// Live browse resolves from the account root and joins the mount prefix itself, so
	// rooting the walk must not touch what an explicit List of "" answers.
	if _, err := rc.List(context.Background(), ""); err != nil {
		t.Fatalf("List(\"\"): %v", err)
	}
	if (*asked)[len(*asked)-1] != "/" {
		t.Fatalf("List(\"\") must still ask for the account root, asked=%v", *asked)
	}
}

func TestBaiduUnrootedClientStillWalksTheWholeAccount(t *testing.T) {
	asked := baiduTreeStub(t)
	tok := oauthToken{AccessToken: "walk-access", RefreshToken: "walk-refresh", ExpiresAt: time.Now().Add(time.Hour).Unix()}
	rc, err := baiduNewClient(tok)
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()
	seen := walked(t, rc)
	if !strings.Contains(strings.Join(seen, ","), "课程/新概念英语.mp3") || !strings.Contains(strings.Join(seen, ","), "音乐/a.flac") {
		t.Fatalf("an unrooted client (live view, probe) must see the whole account, saw %v", seen)
	}
	if (*asked)[0] != "/" {
		t.Fatalf("unrooted walk must start at the account root, asked=%v", *asked)
	}
}

func TestBaiduWalkRootNormalization(t *testing.T) {
	cases := []struct {
		in, want string
		why      string
	}{
		{"", "", "an empty mount means the whole account, as before"},
		{"/音乐/", "音乐", "surrounding slashes are dropped"},
		{"\\音乐\\精选", "音乐/精选", "a Windows-style row still names one folder"},
		{" 音乐 ", "音乐", "padded values are trimmed"},
		{"../音乐", "", "an escape cannot root a walk"},
		{"/apps/../etc", "", "a traversal inside the value degrades to the account root"},
		{"apps/HibyMusic/MUSIC/★★母带 【7T-7.5万】★★", "apps/HibyMusic/MUSIC/★★母带 【7T-7.5万】★★", "the real incident mount"},
	}
	for _, tc := range cases {
		if got := baiduWalkRoot(tc.in); got != tc.want {
			t.Errorf("baiduWalkRoot(%q)=%q want %q (%s)", tc.in, got, tc.want, tc.why)
		}
	}
}

func TestMountedBaiduRootsAtTheMountRemotePath(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	s.SetRemoteSources(t.TempDir(), "", 0)
	add := func(remotePath, share string) Mount {
		t.Helper()
		m, err := s.AddMount(AddMountRequest{
			Kind: kindBaidu, Host: "acct", RemotePath: remotePath, Share: share,
			Password: `{"access_token":"a","refresh_token":"r","expires_at":9999999999}`,
		})
		if err != nil {
			t.Fatal(err)
		}
		return m
	}

	m := add("音乐/精选", "MUSIC")
	rc, err := s.mountedBaidu(m)
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()
	bc, ok := rc.(*baiduClient)
	if !ok {
		t.Fatalf("mountedBaidu returned %T", rc)
	}
	if bc.walkRoot != "音乐/精选" {
		t.Fatalf("scan client rooted at %q, want the mount remote_path", bc.walkRoot)
	}

	// A source mounted on the account root keeps the account-wide walk: scoping must
	// not silently narrow what the user asked to index.
	if whole := add("", "ALL"); whole.ID == m.ID {
		t.Fatal("a mount on a different folder must not reuse the row")
	} else {
		rc2, err := s.mountedBaidu(whole)
		if err != nil {
			t.Fatal(err)
		}
		defer rc2.Close()
		if got := rc2.(*baiduClient).walkRoot; got != "" {
			t.Fatalf("an empty remote_path rooted at %q, want the account root", got)
		}
	}
}
