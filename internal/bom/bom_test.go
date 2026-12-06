package bom

import (
	"database/sql"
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
// TestDeleteVersionAndWholeBom covers the two removal shapes: one history entry,
// then the whole bom_id. Absent targets and a synthesized component manifest must
// report ErrNotFound instead of silently succeeding.
func TestDeleteVersionAndWholeBom(t *testing.T) {
	s, _ := newSvc(t)
	if err := s.DeleteAll("ghost"); !errors.Is(err, catalog.ErrNotFound) {
		t.Fatalf("delete unknown BOM = %v, want ErrNotFound", err)
	}
	if err := s.Delete("ghost", 1); !errors.Is(err, catalog.ErrNotFound) {
		t.Fatalf("delete unknown version = %v, want ErrNotFound", err)
	}
	seed(t, s, "two", 1, domain.BomDraft)
	seed(t, s, "two", 2, domain.BomDraft)
	seed(t, s, "keep", 1, domain.BomPublished)
	// A version is only stored by Create above, so a non-positive pin can never
	// match a row and must not be treated as "all versions".
	if err := s.Delete("two", 0); err == nil {
		t.Fatal("Delete with version 0 must be refused")
	}
	if err := s.Delete("two", 9); !errors.Is(err, catalog.ErrNotFound) {
		t.Fatalf("absent version = %v, want ErrNotFound", err)
	}
	if vs := mustVersions(t, s, "two"); len(vs) != 2 {
		t.Fatalf("refused deletes must change nothing: %+v", vs)
	}
	if err := s.Delete("two", 1); err != nil {
		t.Fatal(err)
	}
	vs := mustVersions(t, s, "two")
	if len(vs) != 1 || vs[0].Version != 2 {
		t.Fatalf("history after version delete = %+v", vs)
	}
	// The newest version is what Latest and the template lists report, so a whole
	// delete has to take every row with it.
	if err := s.DeleteAll("two"); err != nil {
		t.Fatal(err)
	}
	if vs := mustVersions(t, s, "two"); len(vs) != 0 {
		t.Fatalf("rows survived DeleteAll: %+v", vs)
	}
	if _, err := s.Latest("two"); !errors.Is(err, catalog.ErrNotFound) {
		t.Fatalf("latest after DeleteAll = %v, want ErrNotFound", err)
	}
	if err := s.DeleteAll("two"); !errors.Is(err, catalog.ErrNotFound) {
		t.Fatalf("second DeleteAll = %v, want ErrNotFound", err)
	}
	if vs := mustVersions(t, s, "keep"); len(vs) != 1 {
		t.Fatalf("unrelated template changed: %+v", vs)
	}
	// Synthesized component manifests own no rows, so they are simply not there to
	// remove in either shape.
	if err := s.DeleteAll(ComponentBomID("mpd", "1.0")); !errors.Is(err, catalog.ErrNotFound) {
		t.Fatalf("synthesized whole delete = %v, want ErrNotFound", err)
	}
	if err := s.Delete(ComponentBomID("mpd", "1.0"), 1); !errors.Is(err, catalog.ErrNotFound) {
		t.Fatalf("synthesized version delete = %v, want ErrNotFound", err)
	}
}

// TestBlockersTrackLiveReferences is the reason a delete can be refused: a bound
// terminal, an unfinished job and an open rollout each name themselves, while
// finished work and other BOMs stay out of the way.
func TestBlockersTrackLiveReferences(t *testing.T) {
	s, _ := newSvc(t)
	seed(t, s, "used", 1, domain.BomPublished)
	seed(t, s, "used", 2, domain.BomDraft)
	seed(t, s, "free", 1, domain.BomPublished)
	if got := mustBlockers(t, s, "used", AllVersions); len(got) != 0 {
		t.Fatalf("fresh BOM blockers = %v", got)
	}
	insert(t, s.db, `INSERT INTO nodes(node_id,bom_id,bom_version,registered_at) VALUES('n-pin','used',1,1)`)
	// A legacy binding with no recorded version follows the manifest, so it blocks
	// any specific version too.
	insert(t, s.db, `INSERT INTO nodes(node_id,bom_id,bom_version,registered_at) VALUES('n-loose','used',NULL,1)`)
	// jobs record bom_id only, so an unfinished one blocks every version.
	insert(t, s.db, `INSERT INTO jobs(id,node_id,bom_id,kind,state,created_at) VALUES('j-open','n-pin','used','upgrade','queued',1)`)
	// Terminal job states are history, not a reference.
	for _, state := range []string{domain.JobDone, domain.JobFailedRolledBack, domain.JobFailedUnrecovered, domain.JobSuspended} {
		insert(t, s.db, `INSERT INTO jobs(id,node_id,bom_id,kind,state,created_at) VALUES(?,?,?,'upgrade',?,1)`,
			"j-"+state, "n-pin", "used", state)
	}
	insert(t, s.db, `INSERT INTO rollouts(id,name,bom_id,bom_version,status,created_at,rings) VALUES('ro-run','canary','used',1,'running',1,'[]')`)
	insert(t, s.db, `INSERT INTO rollouts(id,name,bom_id,bom_version,status,created_at,rings) VALUES('ro-v2','next','used',2,'pending',1,'[]')`)
	insert(t, s.db, `INSERT INTO rollouts(id,name,bom_id,bom_version,status,created_at,rings) VALUES('ro-done','old','used',1,'done',1,'[]')`)

	wantAll := []string{"node:n-loose", "node:n-pin", "job:j-open", "rollout:ro-run", "rollout:ro-v2"}
	if got := mustBlockers(t, s, "used", AllVersions); !sameNames(got, wantAll) {
		t.Fatalf("whole-BOM blockers = %v, want %v", got, wantAll)
	}
	// v1 holds the terminal binding and the running rollout; the pending v2 rollout
	// and the loose binding still count for v1 because a job blocks every version.
	wantV1 := []string{"node:n-loose", "node:n-pin", "job:j-open", "rollout:ro-run"}
	if got := mustBlockers(t, s, "used", 1); !sameNames(got, wantV1) {
		t.Fatalf("v1 blockers = %v, want %v", got, wantV1)
	}
	// v2 has no terminal and no rollout that is still open on it; the queued job is
	// the only thing holding it, which is exactly what the console has to report.
	wantV2 := []string{"node:n-loose", "job:j-open", "rollout:ro-v2"}
	if got := mustBlockers(t, s, "used", 2); !sameNames(got, wantV2) {
		t.Fatalf("v2 blockers = %v, want %v", got, wantV2)
	}
	// Another BOM is never blocked by these references.
	if got := mustBlockers(t, s, "free", AllVersions); len(got) != 0 {
		t.Fatalf("unrelated BOM blockers = %v", got)
	}
}

func seed(t *testing.T, s *Service, bomID string, version int, status string) {
	t.Helper()
	insert(t, s.db, `INSERT INTO boms(bom_id,version,role,apps,status,created_at,updated_at) VALUES(?,?,?,?,?,?,?)`,
		bomID, version, "renderer", "[]", status, 1, 1)
}

func insert(t *testing.T, db *sql.DB, query string, args ...any) {
	t.Helper()
	if _, err := db.Exec(query, args...); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
}

func mustVersions(t *testing.T, s *Service, bomID string) []domain.Bom {
	t.Helper()
	out, err := s.Versions(bomID)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func mustBlockers(t *testing.T, s *Service, bomID string, version int) []string {
	t.Helper()
	got, err := s.Blockers(bomID, version)
	if err != nil {
		t.Fatal(err)
	}
	names := []string{}
	for _, b := range got {
		names = append(names, b.Kind+":"+b.ID)
	}
	return names
}

func sameNames(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	seen := map[string]int{}
	for _, g := range got {
		seen[g]++
	}
	for _, w := range want {
		seen[w]--
	}
	for _, n := range seen {
		if n != 0 {
			return false
		}
	}
	return true
}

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
