package library

import "testing"

// liveScopedPath must accept both dialects callers historically hand it: the
// mount-relative path the live view walks itself, and the account-absolute rel_path
// prefix the album page passes. Re-prefixing the second one produced a directory
// that does not exist, which is why opening an album folder jumped to a blank view.
func TestLiveScopedPathAcceptsBothPathDialects(t *testing.T) {
	const root = "music/albums"
	// 真实源根：含空格、星号与中文，正是线上那条网盘源。
	const panRoot = "apps/HibyMusic/MUSIC/★★母带 【7T-7.5万】★★"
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
		// 现场口径：百度网盘源的 remote_path 是账号里的深层目录，索引 rel_path 已带同一段。
		{panRoot, panRoot, panRoot, false},
		{panRoot, panRoot + "/母带3 640G/24bit R&B 雷鬼 Reggae", panRoot + "/母带3 640G/24bit R&B 雷鬼 Reggae", false},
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
