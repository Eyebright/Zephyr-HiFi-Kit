package config

import "testing"

// Relocating the library has to move every derived state path with it, including
// the terminal distribution set served at /dl/. DistDir was the one exception:
// it stayed pinned to the packaged default, so an instance that set
// HIFIHUB_DATA_DIR wrote terminal packages into its own tree while /dl/ served a
// different one — the fleet then reported missing audio bundles that were
// plainly on disk.
func TestDistDirFollowsDataDir(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HIFIHUB_DATA_DIR", dir)
	t.Setenv("HIFIHUB_DIST_DIR", "")
	if got := Load().DistDir; got != dir+"/dist" {
		t.Fatalf("DistDir = %q, want the data directory's own dist (%q)", got, dir+"/dist")
	}
	t.Setenv("HIFIHUB_DIST_DIR", "/srv/dl")
	if got := Load().DistDir; got != "/srv/dl" {
		t.Fatalf("explicit HIFIHUB_DIST_DIR was ignored: %q", got)
	}
}
