package library

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// fakeBaidu serves just enough of xpan/file to observe which "dir" the client
// asks for and to answer with absolute 网盘 paths like the real API.
func fakeBaidu(t *testing.T, dirs map[string][]map[string]any) (*baiduClient, *[]string) {
	t.Helper()
	var asked []string
	mux := http.NewServeMux()
	mux.HandleFunc("/rest/2.0/xpan/file", func(w http.ResponseWriter, r *http.Request) {
		dir := r.URL.Query().Get("dir")
		asked = append(asked, dir)
		if r.URL.Query().Get("method") == "metas" {
			var fsids []string
			_ = json.Unmarshal([]byte(r.URL.Query().Get("fsids")), &fsids)
			info := map[string]any{}
			for _, p := range fsids {
				info[p] = map[string]any{"fs_id": 7, "size": 10, "dlink": "https://dlink.example/song.flac"}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"errno": 0, "info": info})
			return
		}
		entries := dirs[dir]
		if entries == nil {
			entries = []map[string]any{}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"errno": 0, "list": entries, "has_more": 0})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	c := &baiduClient{
		token: oauthToken{AccessToken: "a", RefreshToken: "r", ExpiresAt: 1 << 40},
		http:  &http.Client{Transport: &rewriteTransport{target: srv.URL}},
		root:  "Music",
	}
	return c, &asked
}

type rewriteTransport struct{ target string }

func (rt *rewriteTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	req := r.Clone(r.Context())
	u, err := req.URL.Parse(rt.target + req.URL.Path + "?" + req.URL.RawQuery)
	if err != nil {
		return nil, err
	}
	req.URL = u
	req.Host = ""
	return http.DefaultTransport.RoundTrip(req)
}

func TestBaiduClientScopedToFolder(t *testing.T) {
	c, asked := fakeBaidu(t, map[string][]map[string]any{
		"/Music": {
			{"path": "/Music/Album", "server_filename": "Album", "isdir": 1, "size": 0, "server_mtime": 100},
			{"path": "/Outside.mp3", "server_filename": "Outside.mp3", "isdir": 0, "size": 9, "server_mtime": 100},
		},
		"/": {
			{"path": "/Music", "server_filename": "Music", "isdir": 1, "size": 0, "server_mtime": 100},
		},
		"/Music/Album": {
			{"path": "/Music/Album/song.flac", "server_filename": "song.flac", "isdir": 0, "size": 10, "server_mtime": 200},
		},
	})
	var paths []string
	seen, err := c.ListTree(context.Background(), func(e RemoteEntry) error {
		paths = append(paths, e.Path)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if seen != 1 || len(paths) != 1 || paths[0] != "Album/song.flac" {
		t.Fatalf("walk files=%d paths=%v, want one entry Album/song.flac", seen, paths)
	}
	if !c.Incomplete() {
		t.Fatal("an entry outside the folder must mark the listing incomplete, not be indexed")
	}
	if (*asked)[0] != "/Music" {
		t.Fatalf("first listing dir=%q, want /Music", (*asked)[0])
	}
	for _, d := range *asked {
		if d != "/Music" && d != "/Music/Album" {
			t.Fatalf("walk left the folder: %q", d)
		}
	}
	// Listing the mounted folder answers in mount-relative coordinates.
	entries, err := c.List(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Path != "Album" || !entries[0].IsDir {
		t.Fatalf("scoped listing=%+v, want only the Album directory relative to /Music", entries)
	}
	// Open speaks mount-relative paths and asks upstream for the absolute one.
	if _, err := c.Open(context.Background(), "Album/song.flac"); err != nil {
		t.Fatal(err)
	}
	// Stat("") is how mounting probes the folder itself: it must list the folder's
	// parent (the only sanctioned read above the scope) and find it there.
	if _, err := c.Stat(context.Background(), ""); err != nil {
		t.Fatalf("scoped Stat of the mounted folder: %v", err)
	}
}

func TestBaiduClientUnscopedKeepsRootWalk(t *testing.T) {
	c, asked := fakeBaidu(t, map[string][]map[string]any{
		"/": {
			{"path": "/track.mp3", "server_filename": "track.mp3", "isdir": 0, "size": 3, "server_mtime": 1},
		},
	})
	c.root = ""
	entries, err := c.List(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Path != "track.mp3" {
		t.Fatalf("unscoped listing=%+v, want track.mp3 at the netdisk root", entries)
	}
	if (*asked)[0] != "/" {
		t.Fatalf("unscoped listing dir=%q, want /", (*asked)[0])
	}
}
