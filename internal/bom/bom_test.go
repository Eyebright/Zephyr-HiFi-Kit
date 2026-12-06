package bom

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"hifihub/server/internal/catalog"
	"hifihub/server/internal/domain"
	"hifihub/server/internal/store"
)

func newSvc(t *testing.T) (*Service, *catalog.Service) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	cat := catalog.New(st)
	return New(st, cat), cat
}

func TestComponentBomIDRoundTrip(t *testing.T) {
	id := ComponentBomID("roonbridge", "1.0")
	if id != "component:roonbridge@1.0" {
		t.Fatalf("component id = %q", id)
	}
	if !IsComponentBomID(id) {
		t.Fatal("component id must be recognised")
	}
	pin, ok := SplitComponentBomID(id)
	if !ok || pin.AppID != "roonbridge" || pin.Version != "1.0" {
		t.Fatalf("round trip = %+v (%v)", pin, ok)
	}
	// Ordinary ids and half-written pins must never synthesize a manifest: an
	// empty app or version would otherwise reach a terminal as an installable
	// target.
	for _, bad := range []string{"audio", "", ComponentBomPrefix + "roonbridge",
		ComponentBomPrefix + "@1.0", ComponentBomPrefix + "roonbridge@",
		ComponentBomPrefix + "a@1@2", ComponentBomPrefix} {
		if _, ok := SplitComponentBomID(bad); ok {
			t.Fatalf("%q must not split into a component pin", bad)
		}
	}
	if IsComponentBomID("component") || IsComponentBomID("audio") {
		t.Fatal("plain ids are not component ids")
	}
	// A pin with an extra separator is not encodable, so it must not synthesize a
	// manifest the terminal could never resolve. The install API refuses the same
	// pin before a job is created.
	if _, ok := SplitComponentBomID(ComponentBomID("app", "1.0+build@2")); ok {
		t.Fatal("a version holding @ must not round trip")
	}
}

// TestLatestSynthesizesComponentManifest covers the contract the install path
// relies on: a component manifest resolves as published, holds exactly the
// pinned app, and never appears in the operator's template lists.
func TestLatestSynthesizesComponentManifest(t *testing.T) {
	s, _ := newSvc(t)
	id := ComponentBomID("mpd", "0.23.13")
	b, err := s.Latest(id)
	if err != nil {
		t.Fatal(err)
	}
	if b.BomID != id || b.Version != 1 || b.Status != domain.BomPublished || b.Role != "component" {
		t.Fatalf("synthesized bom = %+v", b)
	}
	if len(b.Apps) != 1 || b.Apps[0].AppID != "mpd" || b.Apps[0].Version != "0.23.13" {
		t.Fatalf("synthesized pins = %+v", b.Apps)
	}
	// The agent reads these as containers, so they must be present-but-empty
	// rather than null.
	if b.Variables == nil || b.ConfigTemplates == nil || b.DepClosure == nil || b.UnitsEnabled == nil || b.AuxActions == nil {
		t.Fatalf("synthesized bom has null collections: %+v", b)
	}
	if b.CreatedAt == 0 || b.UpdatedAt == 0 {
		t.Fatalf("synthesized bom timestamps = %+v", b)
	}

	// Nothing was written: the same id is invisible to a versioned read and to
	// every list an operator browses.
	if _, err := s.Get(id, 1); !errors.Is(err, catalog.ErrNotFound) {
		t.Fatalf("Get of a synthesized id = %v, want ErrNotFound", err)
	}
	if vs, err := s.Versions(id); err != nil || len(vs) != 0 {
		t.Fatalf("Versions of a synthesized id = %+v (%v)", vs, err)
	}
	for name, list := range map[string][]domain.Bom{"List": mustList(t, s.List), "ListPublished": mustList(t, s.ListPublished)} {
		if len(list) != 0 {
			t.Fatalf("%s must not contain synthesized manifests: %+v", name, list)
		}
	}
	// A real template still wins over the prefix-free lookup path, and an
	// unknown ordinary id stays a plain 404.
	if _, err := s.Latest("audio"); !errors.Is(err, catalog.ErrNotFound) {
		t.Fatalf("unknown template = %v, want ErrNotFound", err)
	}
}

func mustList(t *testing.T, f func() ([]domain.Bom, error)) []domain.Bom {
	t.Helper()
	out, err := f()
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// TestCreateRejectsReservedIDs keeps the synthesized namespace exclusive to the
// server, so an operator-authored template can never shadow a component install.
func TestCreateRejectsReservedIDs(t *testing.T) {
	s, _ := newSvc(t)
	if _, err := s.Create(domain.Bom{BomID: ComponentBomID("mpd", "1.0"), Apps: []domain.BomApp{{AppID: "mpd", Version: "1.0"}}}); !errors.Is(err, ErrReservedBomID) {
		t.Fatalf("create with reserved id = %v, want ErrReservedBomID", err)
	}
	if _, err := s.Create(domain.Bom{BomID: ComponentBomPrefix}); !errors.Is(err, ErrReservedBomID) {
		t.Fatalf("bare prefix create = %v, want ErrReservedBomID", err)
	}
	if _, err := s.Import(domain.Bom{BomID: "component:mpd@1.0"}); !errors.Is(err, ErrReservedBomID) {
		t.Fatalf("import with reserved id = %v, want ErrReservedBomID", err)
	}
	b, err := s.Create(domain.Bom{BomID: "living", Apps: []domain.BomApp{{AppID: "mpd", Version: "1.0"}}})
	if err != nil || b.Version != 1 || b.Status != domain.BomDraft {
		t.Fatalf("ordinary create = %+v (%v)", b, err)
	}
	list := mustList(t, s.List)
	if len(list) != 1 || list[0].BomID != "living" {
		t.Fatalf("templates after refused create = %+v", list)
	}
}

// TestComponentManifestRunsTheGates is the reason no separate component path
// exists: the synthesized BOM goes through Validate, so NFR-R7 (artifact must
// exist for the node arch) and NFR-S2 (it must be signed) still apply.
func TestComponentManifestRunsTheGates(t *testing.T) {
	s, cat := newSvc(t)
	if _, err := cat.CreateApp(domain.App{AppID: "roonbridge", Name: "Roon Bridge", Category: domain.CategoryRenderer}); err != nil {
		t.Fatal(err)
	}
	b, err := s.Latest(ComponentBomID("roonbridge", "1.0"))
	if err != nil {
		t.Fatal(err)
	}
	if r := s.Validate(b, "arm64"); r.OK() || !strings.Contains(r.Errors[0], "NFR-R7") {
		t.Fatalf("missing artifact must fail NFR-R7: %+v", r)
	}
	v, err := cat.AddVersion(domain.AppVersion{AppID: "roonbridge", Version: "1.0", Arch: "arm64", Format: "deb", Signed: true, DepsPkgs: []string{"libasound2"}})
	if err != nil {
		t.Fatal(err)
	}
	if r := s.Validate(b, "arm64"); !r.OK() {
		t.Fatalf("signed artifact should pass: %+v", r.Errors)
	}
	// The same pin for an architecture with no artifact stays blocked.
	if r := s.Validate(b, "amd64"); r.OK() || !strings.Contains(strings.Join(r.Errors, ";"), "NFR-R7") {
		t.Fatalf("other arch must fail NFR-R7: %+v", r)
	}
	// An unsigned build of the same version is refused by the signature gate.
	if _, err := cat.CreateApp(domain.App{AppID: "gmediarender", Name: "GM", Category: domain.CategoryRenderer}); err != nil {
		t.Fatal(err)
	}
	if _, err := cat.AddVersion(domain.AppVersion{AppID: "gmediarender", Version: "1.0", Arch: "arm64", Format: "deb"}); err != nil {
		t.Fatal(err)
	}
	unsigned, err := s.Latest(ComponentBomID("gmediarender", "1.0"))
	if err != nil {
		t.Fatal(err)
	}
	if r := s.Validate(unsigned, "arm64"); r.OK() || !strings.Contains(strings.Join(r.Errors, ";"), "NFR-S2") {
		t.Fatalf("unsigned artifact must fail NFR-S2: %+v", r)
	}
	// A banned version is refused too, even though the id synthesizes fine.
	if err := cat.SetBanned(v.ID, true); err != nil {
		t.Fatal(err)
	}
	if r := s.Validate(b, "arm64"); r.OK() || !strings.Contains(strings.Join(r.Errors, ";"), "is banned") {
		t.Fatalf("banned artifact must block the install: %+v", r)
	}
}
