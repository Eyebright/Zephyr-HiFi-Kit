package airplay

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"hifihub/zat/mdns"
)

// recStore is the registry the loop is allowed to talk to, recorded rather than assumed: whether
// a sighting became a row, a heartbeat, or nothing at all is the whole behaviour under test.
type recStore struct {
	registered map[string]bool
	events     []string
	last       map[string]Speaker
	failOn     string
}

func newRecStore(registered ...string) *recStore {
	set := map[string]bool{}
	for _, id := range registered {
		set[id] = true
	}
	return &recStore{registered: set, events: []string{}, last: map[string]Speaker{}}
}

func (s *recStore) Registered(id string) bool { return s.registered[id] }

func (s *recStore) Register(sp Speaker) error {
	if s.failOn == "register" {
		return errors.New("db locked")
	}
	s.events = append(s.events, "register:"+sp.ID)
	s.registered[sp.ID] = true
	s.last[sp.ID] = sp
	return nil
}

func (s *recStore) Remove(id string) error {
	s.events = append(s.events, "remove:"+id)
	delete(s.registered, id)
	return nil
}

func (s *recStore) Presence(sp Speaker) error {
	if s.failOn == "presence" {
		return errors.New("db locked")
	}
	s.events = append(s.events, "presence:"+sp.ID)
	s.last[sp.ID] = sp
	return nil
}

// discoveryHarness drives the browse seam instead of the network. The second return moves the
// loop's clock, because expiry is what several of these tests are about.
func discoveryHarness(t *testing.T, store Store, entries map[string][]mdns.Entry) (*Service, func(time.Time)) {
	t.Helper()
	s, err := New(time.Minute, "", store)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)
	s.SetClock(func() time.Time { return now })
	s.browseType = func(_ context.Context, _ time.Duration, serviceType string) ([]mdns.Entry, error) {
		return entries[serviceType], nil
	}
	s.SetSidecar(func() (string, string) { return "/usr/bin/cliairplay", "" })
	return s, func(ts time.Time) { now = ts }
}

func raopEntry(instance string, ip string, port int, text ...string) mdns.Entry {
	return mdns.Entry{Instance: instance, Host: "mm" + firstTwelve(instance),
		Addr: net.ParseIP(ip), ZATPort: port, Text: text}
}

// firstTwelve reads a MAC back out of the test's own instance label so a helper call stays short.
func firstTwelve(instance string) string {
	before, _, _ := strings.Cut(instance, "@")
	return before
}

func TestDiscoveryRegistersADrivableSpeaker(t *testing.T) {
	store := newRecStore()
	s, _ := discoveryHarness(t, store, map[string][]mdns.Entry{
		ServiceRAOP: {raopEntry("0011320A1B2C@客厅", "192.168.0.31", 7000, "am=HomePod", "pw=0")},
	})
	s.Search(context.Background())

	want := "airplay:00:11:32:0a:1b:2c"
	if !reflect.DeepEqual(store.events, []string{"register:" + want, "presence:" + want}) {
		t.Fatalf("events = %v", store.events)
	}
	// Being found is not being chosen: registration is all the loop does, and the console's
	// switch is what makes the speaker playable.
	if got := store.last[want]; got.Address != "192.168.0.31" || got.Port != 7000 || got.Name != "客厅" {
		t.Fatalf("registered speaker = %+v", got)
	}
	if len(s.List()) != 0 {
		t.Fatalf("a registered speaker stayed on the candidate list: %+v", s.List())
	}
	if s.LastPass() == 0 {
		t.Fatal("a completed browse did not record its pass time")
	}
}

func TestDiscoveryListsAnUnresolvedSightingAsACandidate(t *testing.T) {
	store := newRecStore()
	s, _ := discoveryHarness(t, store, map[string][]mdns.Entry{
		// Host name but no A record: a real browse outcome on a network with a flaky resolver.
		ServiceAirPlay: {{Instance: "书房", Host: "apple-tv", ZATPort: 7000, Text: []string{"model=AppleTV3,1"}}},
	})
	s.Search(context.Background())
	if len(store.events) != 0 {
		t.Fatalf("an undrivable device was written to the registry: %v", store.events)
	}
	list := s.List()
	if len(list) != 1 {
		t.Fatalf("list = %+v", list)
	}
	sp := list[0]
	if sp.Reason != ReasonNoStream || sp.Playable() {
		t.Fatalf("candidate = %+v", sp)
	}
	if sp.DiscoveredAt == 0 || sp.ExpiresAt <= sp.DiscoveredAt {
		t.Fatalf("candidate has no bounded lifetime: %+v", sp)
	}
}

func TestDiscoveryRenewsARegisteredSpeakerWithoutReRegistering(t *testing.T) {
	id := "airplay:00:11:32:0a:1b:2c"
	store := newRecStore(id)
	s, _ := discoveryHarness(t, store, map[string][]mdns.Entry{
		ServiceRAOP: {raopEntry("0011320A1B2C@客厅", "192.168.0.99", 7000, "am=HomePod")},
	})
	s.Search(context.Background())
	if !reflect.DeepEqual(store.events, []string{"presence:" + id}) {
		t.Fatalf("events = %v, want a heartbeat only", store.events)
	}
	// The address moved with a DHCP lease. Recording it is what lets playback dial the speaker at
	// all, and it must not read as a new device.
	if got := store.last[id]; got.Address != "192.168.0.99" {
		t.Fatalf("presence lost the new address: %+v", got)
	}
}

func TestDiscoveryMergesBothServicesIntoOneDevice(t *testing.T) {
	store := newRecStore()
	s, _ := discoveryHarness(t, store, map[string][]mdns.Entry{
		ServiceRAOP:    {raopEntry("0011320A1B2C@Kitchen", "", 7000, "am=HomePod")},
		ServiceAirPlay: {{Instance: "Kitchen", Host: "mm0011320a1b2c", Addr: net.ParseIP("192.168.0.7"), ZATPort: 7001, Text: []string{"deviceid=00:11:32:0a:1b:2c"}}},
	})
	s.Search(context.Background())
	if got := store.events; len(got) != 2 || got[0] != "register:airplay:00:11:32:0a:1b:2c" {
		t.Fatalf("events = %v, want one device registered once", got)
	}
	sp := store.last["airplay:00:11:32:0a:1b:2c"]
	if sp.Address != "192.168.0.7" || sp.Port != 7001 || !sp.AirPlay2 {
		t.Fatalf("speaker = %+v", sp)
	}
}

func TestDiscoveryIgnoresASpeakerForADay(t *testing.T) {
	path := filepath.Join(t.TempDir(), "airplay-ignored.json")
	store := newRecStore()
	s, err := New(time.Minute, path, store)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)
	s.SetClock(func() time.Time { return now })
	entries := map[string][]mdns.Entry{
		ServiceRAOP: {raopEntry("0011320A1B2C@客厅", "192.168.0.31", 7000, "am=HomePod")},
	}
	s.browseType = func(_ context.Context, _ time.Duration, t string) ([]mdns.Entry, error) { return entries[t], nil }
	id := "airplay:00:11:32:0a:1b:2c"

	s.Search(context.Background())
	if err := s.Ignore(id); err != nil {
		t.Fatal(err)
	}
	// Dismissing a device has to delete what an earlier pass wrote, or the console keeps offering
	// a speaker the operator just said no to.
	if !reflect.DeepEqual(store.events[len(store.events)-1:], []string{"remove:" + id}) {
		t.Fatalf("events = %v", store.events)
	}
	store.events = nil
	s.Search(context.Background())
	if len(store.events) != 0 || len(s.List()) != 0 {
		t.Fatalf("an ignored speaker came back: events=%v list=%+v", store.events, s.List())
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var persisted map[string]int64
	if err := json.Unmarshal(raw, &persisted); err != nil {
		t.Fatal(err)
	}
	if until, ok := persisted[id]; !ok || until <= now.Unix() {
		t.Fatalf("persisted dismissal = %v", persisted)
	}

	// A restart reads the file back, and the dismissal expires on its own.
	restarted, err := New(time.Minute, path, store)
	if err != nil {
		t.Fatal(err)
	}
	restarted.SetClock(func() time.Time { return now })
	restarted.browseType = s.browseType
	restarted.Search(context.Background())
	if len(restarted.List()) != 0 {
		t.Fatal("the dismissal did not survive a restart")
	}
	// Once the day is up the dismissal is dropped, and the next sighting registers the speaker
	// again: "ignored for 24 hours" is a pause, not a deletion, and a receiver the operator bought
	// back should not need a restart to appear.
	now = now.Add(25 * time.Hour)
	restarted.Search(context.Background())
	if len(restarted.List()) != 0 {
		t.Fatalf("an expired dismissal left the speaker on the candidate list: %+v", restarted.List())
	}
	if !reflect.DeepEqual(store.events, []string{"register:" + id, "presence:" + id}) {
		t.Fatalf("events = %v, want the expired dismissal to register the speaker once", store.events)
	}
}

func TestCandidateLeavesTheListWhenItStopsAnswering(t *testing.T) {
	store := newRecStore()
	s, setClock := discoveryHarness(t, store, map[string][]mdns.Entry{
		ServiceAirPlay: {{Instance: "书房", Host: "apple-tv", ZATPort: 7000}},
	})
	first := time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)
	s.Search(context.Background())
	if len(s.List()) != 1 {
		t.Fatalf("list = %+v", s.List())
	}
	// The candidate ages out; the registered row never does, because a speaker that is switched
	// off simply stops answering and that is not a deletion.
	setClock(first.Add(PendingTTL + time.Minute))
	if got := s.List(); len(got) != 0 {
		t.Fatalf("stale candidates survived: %+v", got)
	}
	if len(store.events) != 0 {
		t.Fatalf("aging out wrote to the registry: %v", store.events)
	}
}

func TestDiscoverySurvivesABrokenBrowse(t *testing.T) {
	// No multicast route is normal for a server in a container: the loop reports nothing rather
	// than failing, and a second pass must still work.
	s, err := New(time.Minute, "", newRecStore())
	if err != nil {
		t.Fatal(err)
	}
	s.browseType = func(context.Context, time.Duration, string) ([]mdns.Entry, error) {
		return nil, errors.New("no route to host")
	}
	s.Search(context.Background())
	if len(s.List()) != 0 {
		t.Fatalf("a failed browse produced devices: %+v", s.List())
	}
	if s.LastPass() == 0 {
		t.Fatal("a failed browse did not record that it ran, and the console cannot say so")
	}
}

func TestDiscoveryOrdersCandidatesByFirstSighting(t *testing.T) {
	first := time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)
	entries := map[string][]mdns.Entry{
		ServiceAirPlay: {{Instance: "后来者", Host: "new-tv", ZATPort: 7000}},
	}
	s, setClock := discoveryHarness(t, newRecStore(), entries)
	s.Search(context.Background())
	seen := s.List()[0].DiscoveredAt
	setClock(first.Add(time.Minute))
	entries[ServiceAirPlay] = append(entries[ServiceAirPlay], mdns.Entry{Instance: "更早者", Host: "older-tv", ZATPort: 7000})
	// The newcomer is filed with the sighting time it gets now, so the console's rows do not
	// shuffle under a cursor between refreshes.
	s.Search(context.Background())
	list := s.List()
	if len(list) != 2 {
		t.Fatalf("list = %+v", list)
	}
	if list[0].DiscoveredAt != seen {
		t.Fatalf("the first speaker moved: %+v", list)
	}
	if list[0].Name == list[1].Name {
		t.Fatalf("both rows have one name: %+v", list)
	}
}

func TestOnChangeFiresOnlyForRealChanges(t *testing.T) {
	// The callback refreshes the console's device list, so a browse that changed nothing must not
	// cause a reload the operator did not ask for.
	s, _ := discoveryHarness(t, newRecStore(), map[string][]mdns.Entry{
		ServiceAirPlay: {{Instance: "书房", Host: "apple-tv", ZATPort: 7000}},
	})
	fired := 0
	s.SetOnChange(func() { fired++ })
	s.Search(context.Background())
	if fired != 1 {
		t.Fatalf("fired %d times for one new speaker", fired)
	}
	s.Search(context.Background())
	if fired != 1 {
		t.Fatalf("an unchanged browse fired %d more times", fired-1)
	}
	if !s.Available() {
		t.Fatal("a configured sidecar path did not make the loop available")
	}
}

func TestServiceSidecarUnknownIsNotAvailable(t *testing.T) {
	s, err := New(time.Minute, "", newRecStore())
	if err != nil {
		t.Fatal(err)
	}
	if path, reason := s.Sidecar(); path != "" || reason != "" {
		t.Fatalf("an unwired loop answered %q/%q", path, reason)
	}
	if s.Available() {
		t.Fatal("a loop with no locator claimed it could drive a speaker")
	}
	s.SetSidecar(func() (string, string) { return "", ReasonNotFound })
	if s.Available() {
		t.Fatal("a missing binary read as available")
	}
}
