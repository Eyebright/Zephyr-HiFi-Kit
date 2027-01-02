package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"hifihub/server/internal/store"
	"hifihub/server/internal/zatserver"
)

// The radio endpoints are thin, so these exercise what is easy to break from the queue
// side: that a running radio keeps the tail fed through the ordinary step paths, that a
// radio that was never started costs nothing, and that the tier stays play.

// seedRadioLibrary registers a mount with n playable tracks across four artists.
func seedRadioLibrary(t *testing.T, dir string, n int) {
	t.Helper()
	seedRadioLibraryBy(t, dir, n, 4)
}

// radioSeedArtists names the artists a seeded library spreads its rows over.
var radioSeedArtists = []string{"Aurora", "Beacon", "Cinder", "Drift", "Ember", "Fathom", "Glow", "Hallow", "Ivory", "Juniper"}

// seedRadioLibraryBy spreads n playable rows over the first `by` artists. The artist count
// is a test input because every anti-cluster rule is relative to it: a four-pick spacing
// window cannot be honoured at all by a pool of four names, so a seed that thin stops
// testing variety and starts testing the relaxation ladder.
func seedRadioLibraryBy(t *testing.T, dir string, n, by int) {
	t.Helper()
	st, err := store.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := st.DB.Exec(`INSERT INTO mounts(id,host,share,target,created_at,kind,status) VALUES('rsrc','localhost','Radio','/radio',1,'local','mounted')`); err != nil {
		t.Fatal(err)
	}
	artists := radioSeedArtists[:by]
	for i := 0; i < n; i++ {
		id := radioTrackID(i)
		artist := artists[i%len(artists)]
		album := artist + " Vol" + string(rune('1'+(i/len(artists))%3))
		if _, err := st.DB.Exec(`INSERT INTO tracks(id,source_id,path,rel_path,title,artist,album_artist,album,genre,duration_ms,year,scanned_at,decodable)
			VALUES(?,'rsrc',?,?,?,?,?,?,?,210000,2000,1,1)`,
			id, "/radio/"+id+".flac", id+".flac", "Track "+id, artist, artist, album, "Electronic;Ambient"); err != nil {
			t.Fatal(err)
		}
	}
}

func radioTrackID(i int) string {
	return "rt" + string(rune('a'+i%26)) + string(rune('0'+i/26))
}

// servedArtists reads back which rows radio queued, grouped by artist.
func servedArtists(t *testing.T, dir string) map[string]int {
	t.Helper()
	st, err := store.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	rows, err := st.DB.Query(`SELECT artist, COUNT(*) FROM tracks WHERE last_radio_pick_at>0 GROUP BY artist`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var artist string
		var n int
		if err := rows.Scan(&artist, &n); err != nil {
			t.Fatal(err)
		}
		out[artist] = n
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// stepQueue moves the cursor one entry. A test host has no connected terminal, so the
// play call always fails; the queue write it follows has already landed, which is all
// these assertions read.
func stepQueue(t *testing.T, a *API, nodeID string) error {
	t.Helper()
	_, err := a.zat.QueueNextDevice(context.Background(), nodeID, "")
	if err != nil && !errors.Is(err, zatserver.ErrNotConnected) && !errors.Is(err, zatserver.ErrQueueEnd) {
		t.Fatalf("queue step: %v", err)
	}
	return err
}

func queueIDs(t *testing.T, a *API, nodeID string) []string {
	t.Helper()
	q, err := a.zat.QueueDevice(nodeID, "")
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]string, 0, len(q.Tracks))
	for _, tr := range q.Tracks {
		ids = append(ids, tr.TrackID)
	}
	return ids
}

// putQueue installs a queue of already-seeded tracks; seedQueueAPI would insert them a
// second time, which the library would correctly refuse.
func putQueue(t *testing.T, base, nodeID string, ids []string, position int) {
	t.Helper()
	if s, b := doJSON(t, "PUT", base+"/nodes/"+nodeID+"/queue", map[string]any{"track_ids": ids, "position": position}); s != http.StatusOK {
		t.Fatalf("seed queue: %d %s", s, b)
	}
}

func TestRadioStartFeedsQueueThroughTheStepPath(t *testing.T) {
	base, _, dir, a := setupFullAPI(t, "dev")
	nodeID := registerNode(t, base, "radio-feed")
	seedRadioLibraryBy(t, dir, 40, 10)

	sess, q, err := a.zat.RadioStart(context.Background(), nodeID, "", "", zatserver.RadioScope{}, 5, 0)
	if err != nil {
		t.Fatalf("radio start: %v", err)
	}
	if sess.Served != 5 || len(q.Tracks) != 5 {
		t.Fatalf("start seeded %d served / queue %d, want 5/5", sess.Served, len(q.Tracks))
	}
	seen := map[string]bool{}
	for _, id := range queueIDs(t, a, nodeID) {
		seen[id] = true
	}
	// Twelve steps over a five-entry runway: the tail must never run dry and a track
	// already in the queue must never appear again.
	for i := 0; i < 12; i++ {
		if err := stepQueue(t, a, nodeID); errors.Is(err, zatserver.ErrQueueEnd) {
			t.Fatalf("step %d reached the queue end while radio was on", i+1)
		}
		ids := queueIDs(t, a, nodeID)
		if len(ids) < 5 {
			t.Fatalf("after %d steps the queue shrank to %d entries", i+1, len(ids))
		}
		// No entry may appear twice in the queue at any moment, which is the promise a
		// listener can actually see.
		at := map[string]bool{}
		for _, id := range ids {
			if at[id] {
				t.Fatalf("step %d queued %s twice at once", i+1, id)
			}
			at[id] = true
			seen[id] = true
		}
	}
	if len(seen) != 17 {
		t.Fatalf("radio served %d distinct tracks across 17 entries", len(seen))
	}
	// Ten artists, a per-batch quota of ceil(batch×0.4) and a four-pick spacing window: the
	// spacing keeps any artist at least four picks apart, so even the artist the ranking
	// favours most can only hold about a third of a seventeen-track run. No artist may own
	// half of it — that is the clustering a listener names, and the reason the seed needs
	// more artists than the window is wide.
	counts := servedArtists(t, dir)
	total, widest := 0, 0
	for _, n := range counts {
		total += n
		if n > widest {
			widest = n
		}
	}
	if total < 17 {
		t.Fatalf("pick markers cover %d rows, want at least 17", total)
	}
	if widest*2 > total {
		t.Fatalf("one artist took %d of %d picks", widest, total)
	}
}

func TestRadioInactiveLeavesQueueAlone(t *testing.T) {
	base, _, dir, a := setupFullAPI(t, "dev")
	nodeID := registerNode(t, base, "radio-off")
	seedRadioLibrary(t, dir, 30)

	// Without a session the hook must not touch the queue at all: this is the assertion
	// that keeps ordinary playback free of library traffic.
	putQueue(t, base, nodeID, []string{radioTrackID(0), radioTrackID(1), radioTrackID(2), radioTrackID(3), radioTrackID(4)}, 4)
	before := queueIDs(t, a, nodeID)
	for i := 0; i < 6; i++ {
		stepQueue(t, a, nodeID)
	}
	if after := queueIDs(t, a, nodeID); len(after) != len(before) {
		t.Fatalf("queue grew without a radio session: %v -> %v", before, after)
	}

	// With a session the same steps keep the runway fed.
	if _, _, err := a.zat.RadioStart(context.Background(), nodeID, "", "", zatserver.RadioScope{}, 5, 0); err != nil {
		t.Fatalf("radio start: %v", err)
	}
	for i := 0; i < 4; i++ {
		stepQueue(t, a, nodeID)
	}
	grown := len(queueIDs(t, a, nodeID))
	if grown <= len(before) {
		t.Fatalf("radio added nothing: %d entries", grown)
	}
	stopped, err := a.zat.RadioStop(nodeID, "")
	if err != nil || !stopped {
		t.Fatalf("radio stop: %v %v", stopped, err)
	}
	if st, err := a.zat.RadioStatus(nodeID, ""); err != nil || st.Active {
		t.Fatalf("status after stop: %+v %v", st, err)
	}
	// Entries already served stay, and the queue then behaves like any sequence queue:
	// walking past its tail reports the end instead of filling again.
	for i := 0; i < 30; i++ {
		if err := stepQueue(t, a, nodeID); errors.Is(err, zatserver.ErrQueueEnd) {
			if after := len(queueIDs(t, a, nodeID)); after != grown {
				t.Fatalf("queue grew after the session ended: %d -> %d", grown, after)
			}
			return
		}
	}
	t.Fatal("a stopped radio never reached the end of its queue")
}

func TestRadioScopeNarrowsThePool(t *testing.T) {
	base, _, dir, a := setupFullAPI(t, "dev")
	nodeID := registerNode(t, base, "radio-scope")
	seedRadioLibrary(t, dir, 40)

	sess, _, err := a.zat.RadioStart(context.Background(), nodeID, "", "", zatserver.RadioScope{Artist: "Cinder"}, 5, 0)
	if err != nil {
		t.Fatalf("scoped start: %v", err)
	}
	if sess.Served == 0 {
		t.Fatal("a scoped session served nothing")
	}
	st, err := a.zat.RadioStatus(nodeID, "")
	if err != nil || !st.Active || st.Session == nil {
		t.Fatalf("status: %+v %v", st, err)
	}
	if st.Session.Scope.Artist != "Cinder" {
		t.Fatalf("session lost its scope: %+v", st.Session)
	}
	if st.QueueLen != st.Session.Served || st.Tail != st.QueueLen-1 {
		t.Fatalf("status counts: %+v", st)
	}
	for i := 0; i < 10; i++ {
		stepQueue(t, a, nodeID)
	}
	counts := servedArtists(t, dir)
	if counts["Cinder"] == 0 {
		t.Fatalf("the scoped pool served nothing: %v", counts)
	}
	for artist, n := range counts {
		if artist != "Cinder" && n > 0 {
			t.Fatalf("scope leaked: %s served %d times", artist, n)
		}
	}
}

// A stored preference names an axis, not values: the console holds the seed's track id and
// nothing else, so the server has to read the narrowing off the anchor before the first batch
// is picked — otherwise the listener's first few tracks come from the wide face they asked out of.
func TestRadioNarrowAxisResolvesAgainstTheSeed(t *testing.T) {
	base, _, dir, a := setupFullAPI(t, "dev")
	nodeID := registerNode(t, base, "radio-narrow")
	seedRadioLibrary(t, dir, 40)

	s, body := doJSON(t, "POST", base+"/nodes/"+nodeID+"/radio/start", map[string]any{"track_id": radioTrackID(0), "narrow": "album"})
	if s != http.StatusOK {
		t.Fatalf("narrow start: %d %s", s, body)
	}
	var reply struct {
		Radio struct {
			Scope  zatserver.RadioScope `json:"scope"`
			Served int                  `json:"served"`
		} `json:"radio"`
	}
	if err := json.Unmarshal(body, &reply); err != nil {
		t.Fatal(err)
	}
	if reply.Radio.Scope.Album != "Aurora Vol1" || reply.Radio.Scope.Artist != "" {
		t.Fatalf("axis resolved wrong: %+v", reply.Radio.Scope)
	}
	if reply.Radio.Served == 0 {
		t.Fatal("an axis-narrowed start served nothing")
	}
	if strings.Contains(string(body), "narrow") {
		t.Fatalf("the axis leaked into the session reply: %s", body)
	}
	for i := 0; i < 10; i++ {
		stepQueue(t, a, nodeID)
	}
	for artist, n := range servedArtists(t, dir) {
		if artist != "Aurora" && n > 0 {
			t.Fatalf("the seed's album leaked to %s: %d picks", artist, n)
		}
	}

	// The same axis vocabulary retunes a live session, and replacing the narrowing wholesale
	// means the album field has to go, not sit alongside the new genre.
	s, body = doJSON(t, "POST", base+"/nodes/"+nodeID+"/radio/settings", map[string]any{"narrow": "genre"})
	if s != http.StatusOK {
		t.Fatalf("narrow retune: %d %s", s, body)
	}
	// Decoded into a fresh value: the scope fields are omitempty, so reusing the buffer above
	// would leave the album sitting next to the new genre.
	var retuned struct {
		Radio struct {
			Scope zatserver.RadioScope `json:"scope"`
		} `json:"radio"`
	}
	if err := json.Unmarshal(body, &retuned); err != nil {
		t.Fatal(err)
	}
	if retuned.Radio.Scope != (zatserver.RadioScope{Genre: "Electronic"}) {
		t.Fatalf("retuned scope: %+v", retuned.Radio.Scope)
	}
}

func TestRadioStartWithoutCandidates(t *testing.T) {
	base, _, dir, a := setupFullAPI(t, "dev")
	nodeID := registerNode(t, base, "radio-empty")
	seedRadioLibrary(t, dir, 10)

	_, _, err := a.zat.RadioStart(context.Background(), nodeID, "", "", zatserver.RadioScope{Artist: "NoSuchBand"}, 5, 0)
	if !errors.Is(err, zatserver.ErrRadioEmpty) {
		t.Fatalf("unmatched scope: %v", err)
	}
	if q, err := a.zat.QueueDevice(nodeID, ""); err != nil || len(q.Tracks) != 0 {
		t.Fatalf("a failed start left a queue: %v %v", q.Tracks, err)
	}
	// The HTTP surface answers with the dictionary code, not a bare 500.
	s, b := doJSON(t, "POST", base+"/nodes/"+nodeID+"/radio/start", map[string]any{"artist": "NoSuchBand"})
	if s != http.StatusConflict || !strings.Contains(string(b), "radio_no_candidate") {
		t.Fatalf("empty pool reply: %d %s", s, b)
	}
}

func TestRadioEndpointPayloads(t *testing.T) {
	base, _, dir, _ := setupFullAPI(t, "dev")
	nodeID := registerNode(t, base, "radio-http")
	seedRadioLibrary(t, dir, 20)

	s, b := doJSON(t, "POST", base+"/nodes/"+nodeID+"/radio/start", map[string]any{"novelty": 8})
	if s != http.StatusOK {
		t.Fatalf("start: %d %s", s, b)
	}
	var start struct {
		Radio *struct {
			Novelty int    `json:"novelty"`
			Served  int    `json:"served"`
			Seed    string `json:"seed"`
		} `json:"radio"`
		Queue json.RawMessage `json:"queue"`
	}
	if err := json.Unmarshal(b, &start); err != nil {
		t.Fatal(err)
	}
	if start.Radio == nil || start.Radio.Served == 0 || start.Radio.Novelty != 8 || start.Radio.Seed == "" {
		t.Fatalf("start payload: %s", b)
	}
	if len(start.Queue) == 0 || string(start.Queue) == "null" {
		t.Fatalf("start payload lost the queue: %s", b)
	}
	s, b = doJSON(t, "GET", base+"/nodes/"+nodeID+"/radio/status", nil)
	if s != http.StatusOK || !strings.Contains(string(b), `"active":true`) {
		t.Fatalf("status: %d %s", s, b)
	}
	s, b = doJSON(t, "POST", base+"/nodes/"+nodeID+"/radio/stop", map[string]any{})
	if s != http.StatusOK || !strings.Contains(string(b), `"stopped":true`) {
		t.Fatalf("stop: %d %s", s, b)
	}
	// A second stop reports that nothing was running rather than failing.
	if s, b = doJSON(t, "POST", base+"/nodes/"+nodeID+"/radio/stop", nil); s != http.StatusOK || !strings.Contains(string(b), `"stopped":false`) {
		t.Fatalf("repeat stop: %d %s", s, b)
	}
}

// TestRadioEndpointsPlayScope pins the tier: radio starts and stops playback, so it
// belongs to the play scope, never to the terminal-facing public surface.
func TestRadioEndpointsPlayScope(t *testing.T) {
	base, _, _, a := setupFullAPI(t, "dev")
	nodeID := registerNode(t, base, "radio-tier")
	for _, call := range []struct{ method, path string }{
		{"POST", "/nodes/" + nodeID + "/radio/start"},
		{"POST", "/nodes/" + nodeID + "/radio/draft"},
		{"POST", "/nodes/" + nodeID + "/radio/commit"},
		{"POST", "/nodes/" + nodeID + "/radio/block"},
		{"GET", "/nodes/" + nodeID + "/radio/status"},
		{"POST", "/nodes/" + nodeID + "/radio/settings"},
		{"POST", "/nodes/" + nodeID + "/radio/stop"},
	} {
		if code := remoteGateCall(t, a, call.method, call.path, `{}`); code != http.StatusUnauthorized && code != http.StatusForbidden {
			t.Fatalf("%s %s as a stranger: %d, want a play-tier refusal", call.method, call.path, code)
		}
	}
	// A build with ZAT disabled answers before touching the store.
	noZat := adminTestAPI(t)
	for _, h := range []struct {
		name string
		h    http.HandlerFunc
	}{
		{"start", noZat.startRadio},
		{"draft", noZat.draftRadio},
		{"commit", noZat.commitRadio},
		{"status", noZat.radioStatus},
		{"settings", noZat.setRadioPrefs},
		{"stop", noZat.stopRadio},
	} {
		r := httptest.NewRequest("POST", "http://localhost/api/v1/nodes/n1/radio/"+h.name, strings.NewReader(`{}`))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.h(w, r)
		if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "zat_unavailable") {
			t.Fatalf("zat disabled %s: %d %s", h.name, w.Code, w.Body.String())
		}
	}
}

// TestRadioQueueViewCarriesReasons pins the disclosure path: the console learns the radio's
// state and each served row's reason from the queue poll it already runs, and nothing else
// reading the same queue sees either.
func TestRadioQueueViewCarriesReasons(t *testing.T) {
	base, _, dir, a := setupFullAPI(t, "dev")
	nodeID := registerNode(t, base, "radio-view")
	seedRadioLibrary(t, dir, 20)

	if s, b := doJSON(t, "POST", base+"/nodes/"+nodeID+"/radio/start", map[string]any{}); s != http.StatusOK {
		t.Fatalf("start: %d %s", s, b)
	}
	s, b := doJSON(t, "GET", base+"/nodes/"+nodeID+"/queue", nil)
	if s != http.StatusOK {
		t.Fatalf("queue: %d %s", s, b)
	}
	var view struct {
		Tracks []struct {
			TrackID string `json:"track_id"`
			Reason  string `json:"reason"`
		} `json:"tracks"`
		Radio *struct {
			Active  bool `json:"active"`
			Session *struct {
				Served  int      `json:"served"`
				Reasons []string `json:"reasons"`
			} `json:"session"`
			Tail int `json:"tail"`
		} `json:"radio"`
	}
	if err := json.Unmarshal(b, &view); err != nil {
		t.Fatal(err)
	}
	if view.Radio == nil || !view.Radio.Active || view.Radio.Session == nil || view.Radio.Session.Served == 0 {
		t.Fatalf("queue view lost the radio: %s", b)
	}
	// The reason log belongs to the rows, not to the status payload: repeating forty entries
	// on every poll buys nothing.
	if view.Radio.Session.Reasons != nil {
		t.Fatalf("the snapshot leaked the reason log: %v", view.Radio.Session.Reasons)
	}
	allowed := map[string]bool{"genre": true, "genre2": true, "unheard": true, "artist": true,
		"loved": true, "fav": true, "away": true, "pace": true, "cooling": true, "loose": true}
	labelled := 0
	for _, tr := range view.Tracks {
		if tr.Reason == "" {
			continue
		}
		labelled++
		for _, tok := range strings.Split(tr.Reason, "|") {
			if !allowed[tok] {
				t.Fatalf("row %s claimed an unknown token %q", tr.TrackID, tok)
			}
		}
	}
	// Every row of a history-free library earns the unheard credit, so none may come bare.
	if labelled != len(view.Tracks) {
		t.Fatalf("only %d of %d radio entries carry a reason: %s", labelled, len(view.Tracks), b)
	}
	if s, b = doJSON(t, "POST", base+"/nodes/"+nodeID+"/radio/stop", nil); s != http.StatusOK {
		t.Fatalf("stop: %d %s", s, b)
	}
	if _, b = doJSON(t, "GET", base+"/nodes/"+nodeID+"/queue", nil); strings.Contains(string(b), `"radio"`) || strings.Contains(string(b), `"reason"`) {
		t.Fatalf("a stopped radio still decorates the queue: %s", b)
	}
	// The service layer's own answer stays plain, which is what keeps the terminal traffic free
	// of radio semantics.
	q, err := a.zat.QueueDevice(nodeID, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, tr := range q.Tracks {
		if tr.Reason != "" {
			t.Fatalf("the service queue carries a reason for %s", tr.TrackID)
		}
	}
}

// TestRadioSettingsRetuneInPlace pins the retune contract: narrowing the pool or moving the
// novelty dial edits the live session instead of replacing it, so the served count and every
// row's disclosure survive, and a device with no armed radio is refused rather than quietly
// handed a session it never asked for.
func TestRadioSettingsRetuneInPlace(t *testing.T) {
	base, _, dir, _ := setupFullAPI(t, "dev")
	nodeID := registerNode(t, base, "radio-retune")
	seedRadioLibrary(t, dir, 20)
	type session struct {
		Served  int `json:"served"`
		Novelty int `json:"novelty"`
		Scope   struct {
			Artist string `json:"artist"`
			Genre  string `json:"genre"`
		} `json:"scope"`
	}
	read := func() (session, []string, int) {
		t.Helper()
		s, b := doJSON(t, "GET", base+"/nodes/"+nodeID+"/queue", nil)
		if s != http.StatusOK {
			t.Fatalf("queue: %d %s", s, b)
		}
		var view struct {
			Tracks []struct {
				TrackID string `json:"track_id"`
				Reason  string `json:"reason"`
			} `json:"tracks"`
			Radio *struct {
				Session session `json:"session"`
			} `json:"radio"`
		}
		if err := json.Unmarshal(b, &view); err != nil {
			t.Fatal(err)
		}
		if view.Radio == nil {
			t.Fatalf("no radio block on the queue view: %s", b)
		}
		ids := []string{}
		labelled := 0
		for _, tr := range view.Tracks {
			ids = append(ids, tr.TrackID)
			if tr.Reason != "" {
				labelled++
			}
		}
		return view.Radio.Session, ids, labelled
	}
	if s, b := doJSON(t, "POST", base+"/nodes/"+nodeID+"/radio/start", map[string]any{"novelty": 2}); s != http.StatusOK {
		t.Fatalf("start: %d %s", s, b)
	}
	before, idsBefore, labelledBefore := read()
	if before.Served < 1 || labelledBefore != len(idsBefore) {
		t.Fatalf("start served %d rows but only %d carry a disclosure", before.Served, labelledBefore)
	}
	if before.Novelty != 2 {
		t.Fatalf("start novelty: %d", before.Novelty)
	}
	s, b := doJSON(t, "POST", base+"/nodes/"+nodeID+"/radio/settings", map[string]any{"novelty": 9, "artist": "Aurora"})
	if s != http.StatusOK {
		t.Fatalf("settings: %d %s", s, b)
	}
	if strings.Contains(string(b), `"reasons"`) {
		t.Fatalf("the settings answer leaked the reason table: %s", b)
	}
	after, idsAfter, labelledAfter := read()
	if after.Novelty != 9 || after.Scope.Artist != "Aurora" {
		t.Fatalf("the retune did not stick: %+v", after)
	}
	if after.Served != before.Served {
		t.Fatalf("the retune reset the served count: %d -> %d", before.Served, after.Served)
	}
	// A long runway means the retune is metadata only: no row appended, no row reordered.
	if strings.Join(idsBefore, ",") != strings.Join(idsAfter, ",") {
		t.Fatalf("the retune rewrote the queue: %v -> %v", idsBefore, idsAfter)
	}
	if labelledAfter != labelledBefore {
		t.Fatalf("the retune dropped disclosures: %d -> %d", labelledBefore, labelledAfter)
	}
	// The scope fields are a whole replacement, not a patch: a body that only moves the dial
	// reads as "narrowing dropped". The console therefore sends the axis name on every retune,
	// and pinning the verb's behaviour is what keeps that contract from drifting silently.
	if s, b = doJSON(t, "POST", base+"/nodes/"+nodeID+"/radio/settings", map[string]any{"novelty": 3}); s != http.StatusOK {
		t.Fatalf("dial-only retune: %d %s", s, b)
	}
	dialOnly, _, _ := read()
	if dialOnly.Novelty != 3 || dialOnly.Scope.Artist != "" {
		t.Fatalf("a dial-only body left the scope standing: %+v", dialOnly)
	}
	if dialOnly.Served != before.Served {
		t.Fatalf("the dial-only retune reset the served count: %d -> %d", before.Served, dialOnly.Served)
	}
	if s, b = doJSON(t, "POST", base+"/nodes/"+nodeID+"/radio/stop", nil); s != http.StatusOK {
		t.Fatalf("stop: %d %s", s, b)
	}
	if s, b = doJSON(t, "POST", base+"/nodes/"+nodeID+"/radio/settings", map[string]any{"novelty": 4}); s != http.StatusConflict {
		t.Fatalf("retune with no session armed: %d %s", s, b)
	}
	if s, b = doJSON(t, "GET", base+"/nodes/"+nodeID+"/queue", nil); s != http.StatusOK || strings.Contains(string(b), `"radio"`) {
		t.Fatalf("a refused retune still touched the queue view: %d %s", s, b)
	}
}

// TestRadioAdoptedAnchorCarriesSource pins the seed the console narrows from: a radio
// started without a named track adopts the first entry it served, and that anchor has to
// carry its source too — otherwise "only this music source" is offerable for a listener-chosen
// seed but silently missing for a seed the radio picked itself.
func TestRadioAdoptedAnchorCarriesSource(t *testing.T) {
	base, _, dir, _ := setupFullAPI(t, "dev")
	nodeID := registerNode(t, base, "radio-anchor")
	seedRadioLibrary(t, dir, 12)
	if s, b := doJSON(t, "POST", base+"/nodes/"+nodeID+"/radio/start", map[string]any{}); s != http.StatusOK {
		t.Fatalf("start: %d %s", s, b)
	}
	s, b := doJSON(t, "GET", base+"/nodes/"+nodeID+"/queue", nil)
	if s != http.StatusOK {
		t.Fatalf("queue: %d %s", s, b)
	}
	var view struct {
		Radio *struct {
			Active  bool `json:"active"`
			Session *struct {
				AnchorID string `json:"anchor_id"`
				Anchor   struct {
					SourceID string `json:"source_id"`
					Artist   string `json:"artist"`
					Genres   string `json:"genres"`
				} `json:"anchor"`
			} `json:"session"`
		} `json:"radio"`
	}
	if err := json.Unmarshal(b, &view); err != nil {
		t.Fatal(err)
	}
	if view.Radio == nil || view.Radio.Session == nil {
		t.Fatalf("no session on the queue view: %s", b)
	}
	sess := view.Radio.Session
	if sess.AnchorID == "" || sess.Anchor.Artist == "" {
		t.Fatalf("the radio never adopted a seed: %+v", sess)
	}
	if sess.Anchor.SourceID != "rsrc" {
		t.Fatalf("the adopted anchor lost its source: %+v", sess.Anchor)
	}
}

// The home card lets the listener look at a batch before agreeing to hear it: preview it, swap it
// if it is not to their taste, confirm it. Pinned here is what makes that honest over HTTP — the
// preview queues nothing, it rides the queue poll the console already runs so a reload shows the
// same rows, a swap repeats nothing the listener already refused, and the confirm serves exactly
// the batch that was shown.
func TestRadioDraftPreviewThenCommit(t *testing.T) {
	base, _, dir, _ := setupFullAPI(t, "dev")
	nodeID := registerNode(t, base, "radio-draft")
	seedRadioLibrary(t, dir, 40)

	readDraft := func(step string) []zatserver.QueueTrack {
		t.Helper()
		s, b := doJSON(t, "POST", base+"/nodes/"+nodeID+"/radio/draft", map[string]any{"track_id": radioTrackID(0)})
		if s != http.StatusOK {
			t.Fatalf("%s draft: %d %s", step, s, b)
		}
		var reply struct {
			Draft []zatserver.QueueTrack `json:"draft"`
		}
		if err := json.Unmarshal(b, &reply); err != nil {
			t.Fatal(err)
		}
		if len(reply.Draft) != 5 {
			t.Fatalf("%s drafted %d rows, want a batch of 5: %s", step, len(reply.Draft), b)
		}
		for _, row := range reply.Draft {
			if row.TrackID == "" || row.Title == "" {
				t.Fatalf("%s drafted an unnamed row: %+v", step, row)
			}
		}
		return reply.Draft
	}

	first := readDraft("first")
	if s, b := doJSON(t, "GET", base+"/nodes/"+nodeID+"/queue", nil); s != http.StatusOK {
		t.Fatalf("queue after draft: %d %s", s, b)
	} else {
		var view struct {
			Tracks []zatserver.QueueTrack `json:"tracks"`
			Radio  *zatserver.RadioStatus `json:"radio"`
		}
		if err := json.Unmarshal(b, &view); err != nil {
			t.Fatal(err)
		}
		// Nothing was queued, yet the poll carries the preview: the panel reads its state from
		// this response and must not need a request of its own.
		if len(view.Tracks) != 0 {
			t.Fatalf("a draft queued %d rows: %s", len(view.Tracks), b)
		}
		if view.Radio == nil || view.Radio.Active || len(view.Radio.Draft) != len(first) {
			t.Fatalf("the queue poll lost the preview: %s", b)
		}
	}

	second := readDraft("swapped")
	seen := map[string]bool{}
	for _, row := range first {
		seen[row.TrackID] = true
	}
	for _, row := range second {
		if seen[row.TrackID] {
			t.Fatalf("the swapped batch repeated %s", row.TrackID)
		}
	}

	s, b := doJSON(t, "POST", base+"/nodes/"+nodeID+"/radio/commit", map[string]any{})
	if s != http.StatusOK {
		t.Fatalf("commit: %d %s", s, b)
	}
	var committed struct {
		Radio struct {
			Served int `json:"served"`
		} `json:"radio"`
		Queue struct {
			Tracks []zatserver.QueueTrack `json:"tracks"`
		} `json:"queue"`
	}
	if err := json.Unmarshal(b, &committed); err != nil {
		t.Fatal(err)
	}
	if committed.Radio.Served != len(second) {
		t.Fatalf("commit served %d rows, want the %d that were shown", committed.Radio.Served, len(second))
	}
	queued := map[string]bool{}
	for _, row := range committed.Queue.Tracks {
		queued[row.TrackID] = true
	}
	for _, row := range second {
		if !queued[row.TrackID] {
			t.Fatalf("confirmed row %s never reached the queue", row.TrackID)
		}
	}

	// The batch is spent: a second confirm has nothing left to serve and answers with its own
	// dictionary code rather than a silent no-op.
	if s, b = doJSON(t, "POST", base+"/nodes/"+nodeID+"/radio/commit", map[string]any{}); s != http.StatusConflict ||
		!strings.Contains(string(b), "radio_no_draft") {
		t.Fatalf("repeat commit: %d %s", s, b)
	}
	// A live session no longer refuses the preview: the panel keeps swapping lists while radio
	// runs, and the confirm behind a session queues to the tail of the one already filling it.
	if s, b = doJSON(t, "POST", base+"/nodes/"+nodeID+"/radio/draft", map[string]any{}); s != http.StatusOK ||
		strings.Contains(string(b), "radio_already_on") {
		t.Fatalf("draft while on: %d %s", s, b)
	}
	var onPreview struct {
		Draft []zatserver.QueueTrack `json:"draft"`
	}
	if err := json.Unmarshal(b, &onPreview); err != nil {
		t.Fatal(err)
	}
	if len(onPreview.Draft) != 5 {
		t.Fatalf("draft while on served %d rows, want a fresh batch of 5: %s", len(onPreview.Draft), b)
	}
	if s, b = doJSON(t, "POST", base+"/nodes/"+nodeID+"/radio/commit", map[string]any{}); s != http.StatusOK {
		t.Fatalf("tail commit: %d %s", s, b)
	}
	var tailPushed struct {
		Radio struct {
			Served int `json:"served"`
		} `json:"radio"`
		Queue struct {
			Tracks []zatserver.QueueTrack `json:"tracks"`
		} `json:"queue"`
	}
	if err := json.Unmarshal(b, &tailPushed); err != nil {
		t.Fatal(err)
	}
	if tailPushed.Radio.Served != 10 {
		t.Fatalf("tail push left served at %d, want the session's 5 plus the pushed 5: %s", tailPushed.Radio.Served, b)
	}
	if len(tailPushed.Queue.Tracks) != 10 {
		t.Fatalf("tail push queued %d rows, want 5 confirmed + 5 pushed: %s", len(tailPushed.Queue.Tracks), b)
	}
	if s, b = doJSON(t, "POST", base+"/nodes/"+nodeID+"/radio/stop", map[string]any{}); s != http.StatusOK {
		t.Fatalf("stop: %d %s", s, b)
	}
	// Stopping leaves the served rows in the queue but clears the radio field entirely, which is
	// what every other reader of this endpoint has always seen.
	if s, b = doJSON(t, "GET", base+"/nodes/"+nodeID+"/queue", nil); s != http.StatusOK ||
		strings.Contains(string(b), `"radio"`) {
		t.Fatalf("queue after stop: %d %s", s, b)
	}
}

// TestSetQueueEchoCarriesRadioAndClearStopsIt pins both halves of the clear-all promise: the
// whole-table overwrite answers in the same shape the poll uses, because the console writes the
// reply straight into its cache and a reply without the radio block silently erases it for a
// beat; and an empty overwrite stops the session behind it, so the fill cannot refill what the
// listener just threw away.
func TestSetQueueEchoCarriesRadioAndClearStopsIt(t *testing.T) {
	base, _, dir, _ := setupFullAPI(t, "dev")
	nodeID := registerNode(t, base, "queue-echo")
	seedRadioLibrary(t, dir, 20)
	if s, b := doJSON(t, "POST", base+"/nodes/"+nodeID+"/radio/start", map[string]any{}); s != http.StatusOK {
		t.Fatalf("start: %d %s", s, b)
	}
	queue := func(method string, body any) (active bool, ids []string) {
		t.Helper()
		s, b := doJSON(t, method, base+"/nodes/"+nodeID+"/queue", body)
		if s != http.StatusOK {
			t.Fatalf("%s queue: %d %s", method, s, b)
		}
		var view struct {
			Tracks []struct {
				TrackID string `json:"track_id"`
			} `json:"tracks"`
			Radio *struct {
				Active bool `json:"active"`
			} `json:"radio"`
		}
		if err := json.Unmarshal(b, &view); err != nil {
			t.Fatal(err)
		}
		for _, tr := range view.Tracks {
			ids = append(ids, tr.TrackID)
		}
		return view.Radio != nil && view.Radio.Active, ids
	}

	on, ids := queue("GET", nil)
	if !on || len(ids) == 0 {
		t.Fatalf("radio start left active=%v with %d rows", on, len(ids))
	}
	// 拖排与删行走的是同一条 PUT：非空覆盖不是「不想听了」，台得留着，回执也得带着它。
	on, again := queue("PUT", map[string]any{"track_ids": ids, "position": 0})
	if !on {
		t.Fatal("a non-empty queue overwrite stopped radio or dropped it from the reply")
	}
	if strings.Join(again, ",") != strings.Join(ids, ",") {
		t.Fatalf("the overwrite rewrote the rows: %v -> %v", ids, again)
	}

	// 抽屉里的单项动词必须回同一张带电台块的队列：删一行、拖一下、批量或单曲入队，
	// 回执缺了 radio 就等于把控制台缓存里的电台态抹掉一次（「随意听没了」的旧坑）。
	echo := func(label, method, route string, body any) {
		t.Helper()
		s, b := doJSON(t, method, base+"/nodes/"+nodeID+"/queue/"+route, body)
		if s != http.StatusOK {
			t.Fatalf("%s: %d %s", label, s, b)
		}
		var wrap struct {
			Queue struct {
				Radio *struct {
					Active bool `json:"active"`
				} `json:"radio"`
			} `json:"queue"`
		}
		if err := json.Unmarshal(b, &wrap); err != nil {
			t.Fatalf("%s: %v", label, err)
		}
		if wrap.Queue.Radio == nil || !wrap.Queue.Radio.Active {
			t.Fatalf("%s reply dropped the radio block: %s", label, b)
		}
	}
	echo("remove", "POST", "remove", map[string]any{"index": 0})
	echo("move", "POST", "move", map[string]any{"from": 0, "to": 2})
	echo("batch", "POST", "batch", map[string]any{"track_ids": []string{radioTrackID(15)}, "next": false})
	echo("enqueue", "POST", "enqueue", map[string]any{"track_id": radioTrackID(16)})

	on, cleared := queue("PUT", map[string]any{"track_ids": []string{}, "position": 0})
	if on {
		t.Fatal("the clear-all reply still reports an active session")
	}
	if len(cleared) != 0 {
		t.Fatalf("clear-all left %d rows: %v", len(cleared), cleared)
	}
	if on, _ = queue("GET", nil); on {
		t.Fatal("only the reply lost the session; the store still has it")
	}
}

// The 猜你喜欢 tab can also preview the batch album-granular: a card stands for one
// record and a confirm queues the whole record, not the slice the pool happened to hold.
// Pinned here is that contract over HTTP, in both the POST reply and the queue poll.
func TestRadioDraftAlbumsOverHTTP(t *testing.T) {
	base, _, dir, _ := setupFullAPI(t, "dev")
	nodeID := registerNode(t, base, "radio-album")
	seedRadioLibrary(t, dir, 40)

	s, b := doJSON(t, "POST", base+"/nodes/"+nodeID+"/radio/draft", map[string]any{"unit": "album"})
	if s != http.StatusOK {
		t.Fatalf("album draft: %d %s", s, b)
	}
	var reply struct {
		Draft       []zatserver.QueueTrack `json:"draft"`
		DraftUnit   string                 `json:"draft_unit"`
		DraftAlbums []zatserver.DraftAlbum `json:"draft_albums"`
	}
	if err := json.Unmarshal(b, &reply); err != nil {
		t.Fatal(err)
	}
	if reply.DraftUnit != "album" || len(reply.Draft) != 0 {
		t.Fatalf("the reply did not come album-granular: %s", b)
	}
	if len(reply.DraftAlbums) == 0 || len(reply.DraftAlbums) > 5 {
		t.Fatalf("album batch of %d, want 1..5: %s", len(reply.DraftAlbums), b)
	}
	artists := map[string]bool{}
	total := 0
	for _, al := range reply.DraftAlbums {
		if al.Artist == "" || al.Album == "" || al.TrackCount != len(al.TrackIDs) || al.TrackCount == 0 || al.DurationMS <= 0 {
			t.Fatalf("an album card is not whole: %+v", al)
		}
		if artists[al.Artist] {
			t.Fatalf("the album batch repeated artist %s", al.Artist)
		}
		artists[al.Artist] = true
		total += al.TrackCount
	}
	if total <= len(reply.DraftAlbums) {
		t.Fatalf("the cards carry %d ids over %d albums, want whole records", total, len(reply.DraftAlbums))
	}

	if s, b = doJSON(t, "GET", base+"/nodes/"+nodeID+"/queue", nil); s != http.StatusOK {
		t.Fatalf("queue after album draft: %d %s", s, b)
	}
	var view struct {
		Radio *zatserver.RadioStatus `json:"radio"`
	}
	if err := json.Unmarshal(b, &view); err != nil {
		t.Fatal(err)
	}
	if view.Radio == nil || view.Radio.DraftUnit != "album" || len(view.Radio.DraftAlbums) != len(reply.DraftAlbums) {
		t.Fatalf("the queue poll lost the album batch: %s", b)
	}

	if s, b = doJSON(t, "POST", base+"/nodes/"+nodeID+"/radio/commit", map[string]any{}); s != http.StatusOK {
		t.Fatalf("album commit: %d %s", s, b)
	}
	var committed struct {
		Radio struct {
			Served int `json:"served"`
		} `json:"radio"`
		Queue struct {
			Tracks []zatserver.QueueTrack `json:"tracks"`
		} `json:"queue"`
	}
	if err := json.Unmarshal(b, &committed); err != nil {
		t.Fatal(err)
	}
	if committed.Radio.Served != total || len(committed.Queue.Tracks) != total {
		t.Fatalf("album commit served %d/%d rows, want the whole %d: %s",
			committed.Radio.Served, len(committed.Queue.Tracks), total, b)
	}
}

// The row-level 「不再推荐」 over HTTP: the vetoed row leaves the preview, the batch comes back
// topped up, and the reply carries the radio/draft shape so the panel stores one shape whichever
// way the batch moved. The queue poll — the panel's other source — agrees.
func TestRadioDraftBlockVetoOverHTTP(t *testing.T) {
	base, _, dir, _ := setupFullAPI(t, "dev")
	nodeID := registerNode(t, base, "radio-block")
	seedRadioLibrary(t, dir, 40)
	s, b := doJSON(t, "POST", base+"/nodes/"+nodeID+"/radio/draft", map[string]any{"track_id": radioTrackID(0)})
	if s != http.StatusOK {
		t.Fatalf("draft: %d %s", s, b)
	}
	var drafted, vetoed struct {
		Draft []zatserver.QueueTrack `json:"draft"`
	}
	if err := json.Unmarshal(b, &drafted); err != nil || len(drafted.Draft) != 5 {
		t.Fatalf("draft reply: %d %s", s, b)
	}
	refused := drafted.Draft[0].TrackID

	s, b = doJSON(t, "POST", base+"/nodes/"+nodeID+"/radio/block", map[string]any{"track_ids": []string{refused}})
	if s != http.StatusOK {
		t.Fatalf("block: %d %s", s, b)
	}
	if err := json.Unmarshal(b, &vetoed); err != nil || len(vetoed.Draft) != 5 {
		t.Fatalf("veto reply: %d %s", s, b)
	}
	for _, row := range vetoed.Draft {
		if row.TrackID == refused {
			t.Fatalf("the vetoed row is still on the board: %s", b)
		}
	}
	if s, b = doJSON(t, "GET", base+"/nodes/"+nodeID+"/queue", nil); s != http.StatusOK {
		t.Fatalf("queue after veto: %d %s", s, b)
	}
	var view struct {
		Radio *zatserver.RadioStatus `json:"radio"`
	}
	if err := json.Unmarshal(b, &view); err != nil || view.Radio == nil || len(view.Radio.Draft) != 5 {
		t.Fatalf("the queue poll lost the vetoed batch: %s", b)
	}
	for _, row := range view.Radio.Draft {
		if row.TrackID == refused {
			t.Fatalf("the poll re-served the vetoed row: %s", b)
		}
	}
	// An empty id list is a caller bug, not a silent no-op.
	if s, _ = doJSON(t, "POST", base+"/nodes/"+nodeID+"/radio/block", map[string]any{"track_ids": []string{}}); s != http.StatusBadRequest {
		t.Fatalf("empty veto: %d, want 400", s)
	}
}
