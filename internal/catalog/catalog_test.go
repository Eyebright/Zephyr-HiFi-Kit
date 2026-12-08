package catalog

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"hifihub/server/internal/domain"
	"hifihub/server/internal/store"
)

func newSvc(t *testing.T) *Service {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return New(st)
}

func TestSeedAptApps(t *testing.T) {
	s := newSvc(t)
	if err := s.SeedAptApps(); err != nil {
		t.Fatal(err)
	}
	if err := s.SeedAptApps(); err != nil {
		t.Fatal(err)
	}
	apps, err := s.ListAptApps()
	if err != nil {
		t.Fatal(err)
	}
	if len(apps) != 3 {
		t.Fatalf("seeded apt apps: %d", len(apps))
	}
	byID := map[string]AptApp{}
	for _, a := range apps {
		byID[a.App.AppID] = a
	}
	up, ok := byID["upmpdcli"]
	if !ok || up.Version.AptPackage != "upmpdcli" {
		t.Fatalf("upmpdcli entry: %+v", up)
	}
	if len(up.Version.DepsPkgs) != 1 || up.Version.DepsPkgs[0] != "mpd" {
		t.Fatalf("upmpdcli deps: %+v", up.Version.DepsPkgs)
	}
	// The arch-independent apt version resolves for any node arch.
	v, err := s.ResolveVersion("mpd", "apt", "arm64")
	if err != nil || v.AptPackage != "mpd" {
		t.Fatalf("resolve arm64: %v %+v", err, v)
	}
	if _, err := s.ResolveVersion("mpd", "9.9", "arm64"); err == nil {
		t.Fatal("missing version must not resolve")
	}
	if up.App.Origin != "distro" {
		t.Fatalf("apt seed origin = %q, want distro", up.App.Origin)
	}
	// SPDX strings follow the upstream COPYING files.
	if mp, err := s.GetApp("mpd"); err != nil || mp.License != "GPL-2.0-or-later" {
		t.Fatalf("mpd license = %q %v", mp.License, err)
	}
	if up.App.License != "GPL-2.0-or-later" {
		t.Fatalf("upmpdcli license = %q", up.App.License)
	}
	// A catalog seeded before the correction converges once the v1 marker is
	// absent: the v2 seed refreshes license on existing rows.
	if _, err := s.db.Exec(`UPDATE apps SET license='GPL-2.0' WHERE app_id='mpd'`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`DELETE FROM server_state WHERE key='seed_apt_apps_v2'`); err != nil {
		t.Fatal(err)
	}
	if err := s.SeedAptApps(); err != nil {
		t.Fatal(err)
	}
	if mp, _ := s.GetApp("mpd"); mp.License != "GPL-2.0-or-later" {
		t.Fatalf("license refresh: %q", mp.License)
	}
}

func TestAppOriginSeedAndReclassify(t *testing.T) {
	s := newSvc(t)
	if err := s.SeedAptApps(); err != nil {
		t.Fatal(err)
	}
	if err := s.SeedCommercialApps(); err != nil {
		t.Fatal(err)
	}
	// Backfill simulates an upgraded catalog where origins default to self.
	if _, err := s.db.Exec(`UPDATE apps SET origin='self'`); err != nil {
		t.Fatal(err)
	}
	if err := s.SeedAppOrigins(); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"upmpdcli": "distro", "networkaudiod": "vendor", "roonbridge": "self"}
	for id, origin := range want {
		app, err := s.GetApp(id)
		if err != nil {
			t.Fatalf("get %s: %v", id, err)
		}
		if string(app.Origin) != origin {
			t.Fatalf("%s origin = %q, want %q", id, app.Origin, origin)
		}
	}
	// The one-time marker must not override later admin changes.
	if _, err := s.SetAppOrigin("roonbridge", "vendor"); err != nil {
		t.Fatal(err)
	}
	if err := s.SeedAppOrigins(); err != nil {
		t.Fatal(err)
	}
	if app, _ := s.GetApp("roonbridge"); app.Origin != "vendor" {
		t.Fatalf("reclassification overwritten: %q", app.Origin)
	}
	if _, err := s.SetAppOrigin("roonbridge", "bogus"); err == nil {
		t.Fatal("invalid origin accepted")
	}
	// New apps default to self when the caller omits an origin.
	app, err := s.CreateApp(domain.App{AppID: "custom", Name: "Custom"})
	if err != nil || app.Origin != domain.OriginSelf {
		t.Fatalf("default origin: %+v %v", app, err)
	}
}

func TestSeedComponentLibrary(t *testing.T) {
	s := newSvc(t)
	if err := s.SeedComponentLibrary(); err != nil {
		t.Fatal(err)
	}
	ids := []string{"roonbridge", "networkaudiod", "shairport-sync", "nqptp", "gmediarender", "librespot", "squeezelite", "snapclient", "qbzd"}
	for _, id := range ids {
		a, err := s.GetApp(id)
		if err != nil {
			t.Fatalf("%s: %v", id, err)
		}
		if a.Role == "" || a.Archs == "" || a.Notes == "" {
			t.Fatalf("%s: missing component metadata %+v", id, a)
		}
	}
	for _, id := range []string{"squeezelite", "snapclient", "librespot", "nqptp"} {
		if _, err := s.GetVersion(id, "apt", "all"); err != nil {
			t.Fatalf("%s apt version: %v", id, err)
		}
	}
	// AirPlay 2 needs nqptp in the catalog, not only in the BOM validator.
	nq, err := s.GetApp("nqptp")
	if err != nil {
		t.Fatalf("nqptp: %v", err)
	}
	if nq.Category != domain.CategoryDependency || nq.License != "GPL-2.0" {
		t.Fatalf("nqptp metadata: %+v", nq)
	}
	if v, err := s.ResolveVersion("nqptp", "apt", "arm64"); err != nil || v.AptPackage != "nqptp" {
		t.Fatalf("nqptp apt resolve: %v %+v", err, v)
	}
	if sq, _ := s.GetApp("squeezelite"); sq.License != "GPL-3.0-or-later" {
		t.Fatalf("squeezelite license = %q", sq.License)
	}
	gm, err := s.GetApp("gmediarender")
	if err != nil {
		t.Fatalf("gmediarender: %v", err)
	}
	if gm.License != "GPL-2.0" || !strings.Contains(gm.Notes, "源码提供义务") {
		t.Fatalf("gmediarender metadata: %+v", gm)
	}
	if !gm.SelfBuildRequired {
		t.Fatal("gmediarender should require self-supplied build")
	}
	// Re-seed (v2 marker cleared) refreshes metadata but preserves origin.
	if _, err := s.db.Exec(`UPDATE apps SET license='GPL-3.0' WHERE app_id='squeezelite'`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`DELETE FROM server_state WHERE key='seed_component_lib_v2'`); err != nil {
		t.Fatal(err)
	}
	// Admin reclassification happens before the re-run.
	if _, err := s.SetAppOrigin("qbzd", domain.OriginVendor); err != nil {
		t.Fatal(err)
	}
	if err := s.SeedComponentLibrary(); err != nil {
		t.Fatal(err)
	}
	if a, _ := s.GetApp("qbzd"); a.Origin != domain.OriginVendor {
		t.Fatal("re-seed must preserve origin reclassification")
	}
	if sq, _ := s.GetApp("squeezelite"); sq.License != "GPL-3.0-or-later" {
		t.Fatalf("re-seed must refresh license: %q", sq.License)
	}
}

// TestListInstallables pins the read the install wizard is built on: every live
// version with its app attached (so origin can split public from self-supplied),
// signed artifacts included, banned and revoked builds gone.
func TestListInstallables(t *testing.T) {
	s := newSvc(t)
	for _, a := range []domain.App{{AppID: "pub", Name: "Public"}, {AppID: "mine", Name: "Mine"}} {
		if _, err := s.CreateApp(a); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.SetAppOrigin("pub", domain.OriginDistro); err != nil {
		t.Fatal(err)
	}
	for _, v := range []domain.AppVersion{
		{AppID: "pub", Version: "apt", Arch: "all", Format: "apt", AptPackage: "pub"},
		{AppID: "pub", Version: "1.0", Arch: "arm64", Format: "deb", Signed: true},
		{AppID: "pub", Version: "0.9", Arch: "arm64", Format: "deb", Banned: true},
		{AppID: "mine", Version: "2.0", Arch: "arm64", Format: "tar.bz2", Lifecycle: domain.LifecycleRevoked},
		{AppID: "mine", Version: "2.1", Arch: "arm64", Format: "tar.bz2"},
		{AppID: "mine", Version: "2.2", Arch: "arm64", Format: "exe"},
	} {
		if _, err := s.AddVersion(v); err != nil {
			t.Fatal(err)
		}
	}
	in, err := s.ListInstallables()
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, i := range in {
		if i.App.AppID == "" || i.Version.AppID != i.App.AppID {
			t.Fatalf("installable must pair app and version: %+v", i)
		}
		got = append(got, i.App.AppID+"@"+i.Version.Version+"/"+i.Version.Format)
	}
	// Ordered by app_id, version. Retired builds are out; the wizard decides which
	// formats it can deliver, so everything still registered is listed.
	want := []string{"mine@2.1/tar.bz2", "mine@2.2/exe", "pub@1.0/deb", "pub@apt/apt"}
	if len(got) != len(want) {
		t.Fatalf("installables = %v, want %v", got, want)
	}
	for i, w := range want {
		if got[i] != w {
			t.Fatalf("installables = %v, want %v", got, want)
		}
	}
	for _, i := range in {
		if i.App.AppID == "pub" && i.App.Origin != domain.OriginDistro {
			t.Fatalf("public app origin = %q, want distro", i.App.Origin)
		}
		if i.App.AppID == "mine" && i.App.Origin != domain.OriginSelf {
			t.Fatalf("self app origin = %q, want self", i.App.Origin)
		}
	}
	// The APT channel keeps its narrower contract: apt rows only.
	apt, err := s.ListAptApps()
	if err != nil {
		t.Fatal(err)
	}
	if len(apt) != 1 || apt[0].App.AppID != "pub" || apt[0].Version.Format != "apt" {
		t.Fatalf("apt apps = %+v", apt)
	}
}

func TestVersionBlockersAndDelete(t *testing.T) {
	s := newSvc(t)
	if _, err := s.CreateApp(domain.App{AppID: "delme", Name: "Del Me", Category: domain.CategoryRenderer}); err != nil {
		t.Fatal(err)
	}
	v, err := s.AddVersion(domain.AppVersion{AppID: "delme", Version: "1.0", Arch: "arm64", Format: "tar.bz2"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddVersion(domain.AppVersion{AppID: "delme", Version: "2.0", Arch: "arm64", Format: "tar.bz2"}); err != nil {
		t.Fatal(err)
	}
	// Nothing points at 1.0 yet.
	if blockers, err := s.VersionBlockers("delme", "1.0"); err != nil || len(blockers) != 0 {
		t.Fatalf("clean version blockers = %+v (%v)", blockers, err)
	}
	// A published BOM that pins the version blocks it; a draft and a channel
	// reference must not, because neither resolves to this concrete artifact.
	insertBom := func(status, bomID, apps string) {
		t.Helper()
		if _, err := s.db.Exec(`INSERT INTO boms(bom_id,version,role,apps,status,created_at,updated_at)
			VALUES(?,?,?,?,?,?,?)`, bomID, 1, "airplay", apps, status, 1, 1); err != nil {
			t.Fatal(err)
		}
	}
	insertBom("draft", "draft-bom", `[{"app_id":"delme","version":"1.0"}]`)
	insertBom("published", "loose-bom", `[{"app_id":"delme","channel":"stable"}]`)
	if blockers, err := s.VersionBlockers("delme", "1.0"); err != nil || len(blockers) != 0 {
		t.Fatalf("draft/loose references must not block: %+v (%v)", blockers, err)
	}
	insertBom("published", "pin-bom", `[{"app_id":"other"},{"app_id":"delme","version":"1.0"}]`)
	blockers, err := s.VersionBlockers("delme", "1.0")
	if err != nil {
		t.Fatal(err)
	}
	if len(blockers) != 1 || blockers[0].Kind != "bom" || blockers[0].ID != "pin-bom" {
		t.Fatalf("published pin blockers = %+v", blockers)
	}
	// A terminal that reports the version installed blocks it too.
	if _, err := s.db.Exec(`INSERT INTO installed_apps(node_id,app_id,version) VALUES('n-1','delme','1.0')`); err != nil {
		t.Fatal(err)
	}
	if blockers, err := s.VersionBlockers("delme", "1.0"); err != nil || len(blockers) != 2 {
		t.Fatalf("bom + node blockers = %+v (%v)", blockers, err)
	}
	// The other version is untouched by these references.
	if blockers, err := s.VersionBlockers("delme", "2.0"); err != nil || len(blockers) != 0 {
		t.Fatalf("2.0 blockers = %+v (%v)", blockers, err)
	}
	if err := s.DeleteVersion(v.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetVersion("delme", "1.0", "arm64"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("version survived delete: %v", err)
	}
	if err := s.DeleteVersion(v.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second delete = %v, want ErrNotFound", err)
	}
	if vs, err := s.ListVersions("delme"); err != nil || len(vs) != 1 {
		t.Fatalf("versions after delete = %+v (%v)", vs, err)
	}
}
