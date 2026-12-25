package library

import "testing"

// liveScopedPath must accept both dialects callers historically hand it: the
// mount-relative path the live view walks itself, and the account-absolute rel_path
// prefix the album page passes. Re-prefixing the second one produced a directory
// that does not exist, which is why opening an album folder jumped to a blank view.
func TestLiveScopedPathAcceptsBothPathDialects(t *testing.T) {
	const root = "music/albums"
	for _, tc := range []struct {
		prefix, dir, want string
		wantErr           bool
	}{
		{root, "Artist/Best", root + "/Artist/Best", false},
		{root, "music/albums/Artist/Best", root + "/Artist/Best", false},
		{root, "/music/albums/Artist/Best/", root + "/Artist/Best", false},
		{root, `\music\albums\Artist\Best`, root + "/Artist/Best", false},
		{root, "", root, false},
		{root, root, root, false},
		{"", "whatever/dir", "whatever/dir", false},
		{root, "../etc", "", true},
		{root, "elsewhere/x", root + "/elsewhere/x", false},
	} {
		got, err := liveScopedPath(tc.prefix, tc.dir)
		if tc.wantErr {
			if err == nil {
					t.Fatalf("prefix %q dir %q accepted as %q", tc.prefix, tc.dir, got)
			}
			continue
		}
		if err != nil {
			t.Fatalf("prefix %q dir %q: %v", tc.prefix, tc.dir, err)
		}
		if got != tc.want {
			t.Fatalf("prefix %q dir %q = %q, want %q", tc.prefix, tc.dir, got, tc.want)
		}
	}
}
