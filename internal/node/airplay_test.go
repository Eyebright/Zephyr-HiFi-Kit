package node

import (
	"database/sql"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"hifihub/server/internal/airplay"
	"hifihub/server/internal/store"
)

// airPlayHarness keeps the raw handle because the assertions that matter most — what is actually
// in the credential columns, and which rows a removal cascaded over — are ones the service
// deliberately cannot answer.
type airPlayHarness struct {
	svc *Service
	db  *sql.DB
}

func newAirPlayHarness(t *testing.T, secretsSubdir string) *airPlayHarness {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	svc := New(st, 45*time.Second)
	if secretsSubdir != "" {
		svc.SetAirPlaySecretsDir(filepath.Join(t.TempDir(), secretsSubdir))
	}
	return &airPlayHarness{svc: svc, db: st.DB}
}

// sightedSpeaker is one browse answer the loop would file: an address, a port, and the legacy
// fields the sidecar needs in order to pick a route.
func sightedSpeaker() airplay.Speaker {
	return airplay.Speaker{
		ID: "airplay:00:11:32:0a:1b:2c", Name: "客厅 HomePod", Address: "192.168.0.31", Port: 7000,
		Host: "mm0011320a1b2c.local", Model: "AudioAccessory5,1", AirPlay2: true,
		Text:    []string{"deviceid=00:11:32:0a:1b:2c", "features=0,4"},
		RAOP:    airplay.RAOPFields{ET: "raw,rsa", MD: "0,1", AM: "AudioAccessory5,1", CN: "0,1"},
		MaxRate: 44100, Formats: []string{"pcm_s16le"},
	}
}

func TestRegisterAirPlayAddsASwitchedOffOutput(t *testing.T) {
	h := newAirPlayHarness(t, "secrets")
	sp := sightedSpeaker()
	if err := h.svc.RegisterAirPlay(sp); err != nil {
		t.Fatal(err)
	}
	list, err := h.svc.ListAirPlay()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 {
		t.Fatalf("list = %+v", list)
	}
	got := list[0]
	// Being found is not being chosen: the row exists so the switch has something to act on, and
	// nothing more. This is the product constraint the whole output path rests on.
	if got.Enabled {
		t.Fatal("a discovered speaker registered itself as playable")
	}
	if got.DeviceKey != "local::"+sp.ID || got.HW != sp.ID {
		t.Fatalf("identity = %+v", got)
	}
	if !got.Online || !got.Playable() {
		t.Fatalf("state = %+v", got)
	}
	if got.Name != "客厅 HomePod" || got.ReportedName != "客厅 HomePod" || got.Model != "AudioAccessory5,1" {
		t.Fatalf("names = %+v", got)
	}
	if !got.AirPlay2 {
		t.Fatalf("the second service type was forgotten: %+v", got)
	}
	if got.Secured {
		t.Fatalf("a receiver with no pw field was marked passcode-protected: %+v", got)
	}
	if !reflect.DeepEqual(got.Text, sp.Text) || got.RAOP.AM != "AudioAccessory5,1" {
		t.Fatalf("advertised fields did not survive the row: %+v / %+v", got.Text, got.RAOP)
	}
	if !reflect.DeepEqual(got.Formats, []string{"pcm_s16le"}) || got.MaxRate != 44100 {
		t.Fatalf("capabilities = %+v", got)
	}
	var transport string
	var enabled int
	if err := h.db.QueryRow(`SELECT transport,enabled FROM node_devices WHERE node_id='local' AND hw=?`, sp.ID).
		Scan(&transport, &enabled); err != nil {
		t.Fatalf("no output row for a registered speaker: %v", err)
	}
	if transport != airplay.Transport || enabled != 0 {
		t.Fatalf("device row = %s/%d", transport, enabled)
	}
}

func TestRegisterAirPlayTwiceKeepsOperatorChoices(t *testing.T) {
	h := newAirPlayHarness(t, "secrets")
	sp := sightedSpeaker()
	if err := h.svc.RegisterAirPlay(sp); err != nil {
		t.Fatal(err)
	}
	if _, err := h.db.Exec(`UPDATE node_devices SET enabled=1,enabled_set=1,name=?,volume=42
		WHERE node_id='local' AND hw=?`, "我的音箱", sp.ID); err != nil {
		t.Fatal(err)
	}
	// A roaming receiver, a firmware update that renames it, a DHCP lease: all of these arrive as
	// another browse pass, and none of them is allowed to touch a decision the operator made.
	moved := sightedSpeaker()
	moved.Address = "192.168.0.77"
	moved.Name = "HomePod mini"
	if err := h.svc.RegisterAirPlay(moved); err != nil {
		t.Fatal(err)
	}
	got, err := h.svc.GetAirPlay(sp.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Enabled || got.Name != "我的音箱" || got.ReportedName != "HomePod mini" {
		t.Fatalf("operator state was overwritten: %+v", got)
	}
	if got.Address != "192.168.0.77" {
		t.Fatalf("the new address did not reach the row: %+v", got)
	}
	var volume int
	if err := h.db.QueryRow(`SELECT volume FROM node_devices WHERE node_id='local' AND hw=?`, sp.ID).Scan(&volume); err != nil {
		t.Fatal(err)
	}
	if volume != 42 {
		t.Fatalf("volume = %d, a sighting must not reset it", volume)
	}
	list, err := h.svc.ListAirPlay()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 {
		t.Fatalf("re-registering made a second speaker: %+v", list)
	}
}

func TestAirPlayPresenceDoesNotWriteAnEmptySightingOverAGoodOne(t *testing.T) {
	h := newAirPlayHarness(t, "secrets")
	sp := sightedSpeaker()
	if err := h.svc.RegisterAirPlay(sp); err != nil {
		t.Fatal(err)
	}
	// A browse answer with no A record is routine. It must not delete the address that playback
	// dials, and it must still count as a heartbeat.
	thin := airplay.Speaker{ID: sp.ID, Name: sp.Name}
	if err := h.svc.AirPlayPresence(thin); err != nil {
		t.Fatal(err)
	}
	got, err := h.svc.GetAirPlay(sp.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Address != sp.Address || got.Port != sp.Port {
		t.Fatalf("an empty sighting erased how to reach the speaker: %+v", got)
	}
	if !got.Online {
		t.Fatal("presence did not renew the online window")
	}
}

func TestAirPlayPresenceSkipsARemovedSpeaker(t *testing.T) {
	h := newAirPlayHarness(t, "secrets")
	sp := sightedSpeaker()
	if err := h.svc.RegisterAirPlay(sp); err != nil {
		t.Fatal(err)
	}
	if err := h.svc.RemoveAirPlay(sp.ID); err != nil {
		t.Fatal(err)
	}
	// The device keeps advertising for as long as it is powered. A heartbeat must not be able to
	// put an output row back for a speaker the operator deleted.
	if err := h.svc.AirPlayPresence(sp); err != nil {
		t.Fatal(err)
	}
	var devices int
	if err := h.db.QueryRow(`SELECT COUNT(*) FROM node_devices WHERE hw=?`, sp.ID).Scan(&devices); err != nil {
		t.Fatal(err)
	}
	if devices != 0 {
		t.Fatalf("presence resurrected %d output rows", devices)
	}
	if h.svc.AirPlayRegistered(sp.ID) {
		t.Fatal("presence resurrected the speaker row")
	}
	if _, err := h.svc.GetAirPlay(sp.ID); !errors.Is(err, ErrNotAirPlay) {
		t.Fatalf("err = %v", err)
	}
}

func TestSetAirPlayOffline(t *testing.T) {
	h := newAirPlayHarness(t, "secrets")
	sp := sightedSpeaker()
	if err := h.svc.RegisterAirPlay(sp); err != nil {
		t.Fatal(err)
	}
	// The operator's switch, set the way 播放设备管理 sets it: going offline must not undo it, or a
	// speaker that wakes from standby would come back unplayable for a reason nobody can see.
	if _, err := h.db.Exec(`UPDATE node_devices SET enabled=1,enabled_set=1 WHERE node_id='local' AND hw=?`, sp.ID); err != nil {
		t.Fatal(err)
	}
	if err := h.svc.SetAirPlayOffline(sp.ID); err != nil {
		t.Fatal(err)
	}
	got, err := h.svc.GetAirPlay(sp.ID)
	if err != nil {
		t.Fatal(err)
	}
	// The row stays — the speaker is offline, not gone — but nothing may dial it.
	if got.Online || got.LastSeen != 0 {
		t.Fatalf("offline state = %+v", got)
	}
	if !got.Enabled || got.Address != sp.Address {
		t.Fatalf("going offline took the operator's choices with it: %+v", got)
	}
	// A second call has nothing to do, and that is not an error worth reporting.
	if err := h.svc.SetAirPlayOffline(sp.ID); err != nil {
		t.Fatal(err)
	}
	if err := h.svc.SetAirPlayOffline(""); !errors.Is(err, ErrNotAirPlay) {
		t.Fatalf("err = %v", err)
	}
}

// TestSetAirPlayCompat pins the operator half of compatibility mode: the switch flips a stored
// choice that every later sighting must survive, it reaches the spec-shaped speaker, and an
// unknown device id is refused rather than invented.
func TestSetAirPlayCompat(t *testing.T) {
	h := newAirPlayHarness(t, "secrets")
	sp := sightedSpeaker()
	if err := h.svc.RegisterAirPlay(sp); err != nil {
		t.Fatal(err)
	}
	if got, err := h.svc.GetAirPlay(sp.ID); err != nil || got.Compat {
		t.Fatalf("a fresh row is not in compatibility mode: %+v (%v)", got, err)
	}
	if err := h.svc.SetAirPlayCompat(sp.ID, true); err != nil {
		t.Fatal(err)
	}
	got, err := h.svc.GetAirPlay(sp.ID)
	if err != nil || !got.Compat {
		t.Fatalf("switch did not land: %+v (%v)", got, err)
	}
	// The command-line builder reads it off the spec-shaped speaker, which is the whole
	// point of storing it.
	if !got.SpecSpeaker().Compat {
		t.Fatalf("compat was dropped on the way to the sidecar: %+v", got.SpecSpeaker())
	}
	// Browse passes rewrite sightings and must never reach this column, whichever way they
	// come in.
	moved := sightedSpeaker()
	moved.Address = "192.168.0.99"
	if err := h.svc.RegisterAirPlay(moved); err != nil {
		t.Fatal(err)
	}
	if err := h.svc.AirPlayPresence(moved); err != nil {
		t.Fatal(err)
	}
	if got, err = h.svc.GetAirPlay(sp.ID); err != nil || !got.Compat {
		t.Fatalf("a sighting reset the operator's switch: %+v (%v)", got, err)
	}
	if err := h.svc.SetAirPlayCompat(sp.ID, false); err != nil {
		t.Fatal(err)
	}
	if got, err = h.svc.GetAirPlay(sp.ID); err != nil || got.Compat {
		t.Fatalf("switching off did not stick: %+v (%v)", got, err)
	}
	if err := h.svc.SetAirPlayCompat("airplay:00:00:00:00:00:00", true); !errors.Is(err, ErrNotAirPlay) {
		t.Fatalf("err = %v, want no invented row", err)
	}
	if err := h.svc.SetAirPlayCompat("", true); !errors.Is(err, ErrNotAirPlay) {
		t.Fatalf("empty id err = %v", err)
	}
}

func TestRemoveAirPlayCascadesAndKeepsHistory(t *testing.T) {
	h := newAirPlayHarness(t, "secrets")
	sp := sightedSpeaker()
	if err := h.svc.RegisterAirPlay(sp); err != nil {
		t.Fatal(err)
	}
	key := "local::" + sp.ID
	for _, stmt := range []string{
		`INSERT INTO playback_queue(device_key,track_ids,position) VALUES(?,'["tr-1"]',0)`,
		`INSERT INTO playback_device_dsp(device_key,enabled,preset) VALUES(?,1,'loud')`,
		`INSERT INTO playback_sleep_timer(device_key,stop_at) VALUES(?,9999999999)`,
		`INSERT INTO play_history(id,node_id,track_id,started_at) VALUES('h-1','local','tr-1',1700000000)`,
	} {
		if _, err := h.db.Exec(stmt, key); err != nil {
			t.Fatal(err)
		}
	}
	if err := h.svc.RemoveAirPlay(sp.ID); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ query, what string }{
		{"SELECT COUNT(*) FROM airplay_speakers WHERE hw='" + sp.ID + "'", "speaker row"},
		{"SELECT COUNT(*) FROM node_devices WHERE hw='" + sp.ID + "'", "output row"},
		{"SELECT COUNT(*) FROM playback_queue WHERE device_key='" + key + "'", "queue"},
		{"SELECT COUNT(*) FROM playback_device_dsp WHERE device_key='" + key + "'", "dsp"},
		{"SELECT COUNT(*) FROM playback_sleep_timer WHERE device_key='" + key + "'", "sleep timer"},
	} {
		var n int
		if err := h.db.QueryRow(tc.query).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 0 {
			t.Fatalf("%s survived the removal", tc.what)
		}
	}
	// What was played is a fact about the library, not a setting on an output.
	var kept int
	if err := h.db.QueryRow(`SELECT COUNT(*) FROM play_history`).Scan(&kept); err != nil {
		t.Fatal(err)
	}
	if kept != 1 {
		t.Fatalf("play history rows = %d", kept)
	}
	if err := h.svc.RemoveAirPlay(""); !errors.Is(err, ErrNotAirPlay) {
		t.Fatalf("err = %v", err)
	}
}

func TestAirPlayCredentialSealingRoundTrip(t *testing.T) {
	h := newAirPlayHarness(t, "secrets")
	sp := sightedSpeaker()
	if err := h.svc.RegisterAirPlay(sp); err != nil {
		t.Fatal(err)
	}
	blob := strings.Repeat("ab", 96)
	if err := h.svc.SetAirPlayCredential(sp.ID, airplay.CredentialAuth, strings.ToUpper(blob)); err != nil {
		t.Fatal(err)
	}
	// The listing may say a pairing exists and nothing more: a console response that carried the
	// blob would put a pairing on every proxy access log between here and the browser.
	row, err := h.svc.GetAirPlay(sp.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !row.HasCredential || row.CredentialKind != airplay.CredentialAuth || !row.Playable() {
		t.Fatalf("row = %+v", row)
	}
	stored, cipher, storedKind := readCredentialColumns(t, h.db, sp.ID)
	if stored == "" || strings.Contains(stored, "abab") {
		t.Fatalf("plaintext pairing material on disk: %q", stored)
	}
	if cipher != "aes-gcm" || storedKind != airplay.CredentialAuth {
		t.Fatalf("cipher/kind = %s/%s", cipher, storedKind)
	}
	cred, _, err := h.svc.AirPlaySecrets(sp.ID)
	if err != nil {
		t.Fatal(err)
	}
	if cred.Kind != airplay.CredentialAuth || cred.Value != blob {
		t.Fatalf("credential = %+v (lowercased on the way in)", cred)
	}
	if !h.svc.AirPlaySecretsEnabled() {
		t.Fatal("a configured secrets directory did not report sealing as available")
	}
	// Clearing is what "pair again" means, and it takes the kind with it.
	if err := h.svc.ClearAirPlayCredential(sp.ID); err != nil {
		t.Fatal(err)
	}
	if cred, _, err := h.svc.AirPlaySecrets(sp.ID); err != nil || cred.Kind != "" || cred.Value != "" {
		t.Fatalf("after clear = %+v (%v)", cred, err)
	}
	after, err := h.svc.GetAirPlay(sp.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.HasCredential {
		t.Fatalf("the badge would still say paired: %+v", after)
	}
}

func TestAirPlayPasswordSealingAndClearing(t *testing.T) {
	h := newAirPlayHarness(t, "secrets")
	sp := sightedSpeaker()
	if err := h.svc.RegisterAirPlay(sp); err != nil {
		t.Fatal(err)
	}
	if err := h.svc.SetAirPlayPassword(sp.ID, " 4821 "); err != nil {
		t.Fatal(err)
	}
	var stored string
	if err := h.db.QueryRow(`SELECT password FROM airplay_speakers WHERE hw=?`, sp.ID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(stored, "4821") {
		t.Fatalf("plaintext passcode on disk: %q", stored)
	}
	_, pass, err := h.svc.AirPlaySecrets(sp.ID)
	if err != nil {
		t.Fatal(err)
	}
	if pass != "4821" {
		t.Fatalf("passcode = %q, want the surrounding spaces trimmed", pass)
	}
	row, err := h.svc.GetAirPlay(sp.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !row.HasPassword {
		t.Fatalf("the console cannot offer the stored-password badge: %+v", row)
	}
	// An empty value clears rather than stores an empty secret, so the badge and the play path
	// agree about what the row means.
	if err := h.svc.SetAirPlayPassword(sp.ID, ""); err != nil {
		t.Fatal(err)
	}
	if row, err = h.svc.GetAirPlay(sp.ID); err != nil || row.HasPassword {
		t.Fatalf("row = %+v (%v)", row, err)
	}
}

func TestAirPlaySecretsRejectWhatIsNotASpeaker(t *testing.T) {
	h := newAirPlayHarness(t, "secrets")
	if err := h.svc.SetAirPlayCredential("airplay:00:00:00:00:00:00", airplay.CredentialAuth, strings.Repeat("cd", 96)); !errors.Is(err, ErrNotAirPlay) {
		t.Fatalf("credential err = %v, want no invented row", err)
	}
	if err := h.svc.SetAirPlayPassword("airplay:00:00:00:00:00:00", "1234"); !errors.Is(err, ErrNotAirPlay) {
		t.Fatalf("password err = %v", err)
	}
	if _, _, err := h.svc.AirPlaySecrets(""); !errors.Is(err, ErrNotAirPlay) {
		t.Fatalf("empty id err = %v", err)
	}
}

func TestAirPlayCredentialValidatesKindAndMaterial(t *testing.T) {
	h := newAirPlayHarness(t, "secrets")
	sp := sightedSpeaker()
	if err := h.svc.RegisterAirPlay(sp); err != nil {
		t.Fatal(err)
	}
	// The two kinds go on different flags and a receiver refuses the wrong one, so a kind this
	// server does not know must not reach the row at all.
	if err := h.svc.SetAirPlayCredential(sp.ID, "hap", strings.Repeat("ab", 96)); err == nil {
		t.Fatal("an unknown credential kind was stored")
	}
	for _, bad := range []string{"too-short", strings.Repeat("zz", 40), "含中文"} {
		if err := h.svc.SetAirPlayCredential(sp.ID, airplay.CredentialSecret, bad); err == nil {
			t.Errorf("non-hex material %q was stored", bad)
		}
	}
	if err := h.svc.SetAirPlayPassword(sp.ID, "line\nACTION=STOP"); err == nil {
		t.Fatal("a control character reached a value that goes on a command line")
	}
	if err := h.svc.SetAirPlayPassword(sp.ID, strings.Repeat("长", 60)); err == nil {
		t.Fatal("an over-long passcode was accepted")
	}
}

func TestAirPlaySecretsUnreadableWhenTheKeyChanges(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	first := New(st, 45*time.Second).SetAirPlaySecretsDir(filepath.Join(dir, "secrets-a"))
	sp := sightedSpeaker()
	if err := first.RegisterAirPlay(sp); err != nil {
		t.Fatal(err)
	}
	if err := first.SetAirPlayCredential(sp.ID, airplay.CredentialAuth, strings.Repeat("ef", 96)); err != nil {
		t.Fatal(err)
	}
	// Restoring an old database beside a new key, or copying hifihub.db without its secrets
	// directory, is the case an operator hits. "Pairing failed" would send them to the speaker.
	second := New(st, 45*time.Second).SetAirPlaySecretsDir(filepath.Join(dir, "secrets-b"))
	if _, _, err := second.AirPlaySecrets(sp.ID); !errors.Is(err, ErrAirPlaySecretUnreadable) {
		t.Fatalf("err = %v", err)
	}
	// A passcode typed after that is stored with the new key and reads back: the fix the error
	// message promises is available without re-pairing, but only once the broken credential is
	// gone, because preparing a session reads both halves together.
	if err := second.SetAirPlayPassword(sp.ID, "1234"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := second.AirPlaySecrets(sp.ID); !errors.Is(err, ErrAirPlaySecretUnreadable) {
		t.Fatalf("a session was prepared on an unreadable pairing: %v", err)
	}
	if err := second.ClearAirPlayCredential(sp.ID); err != nil {
		t.Fatal(err)
	}
	if _, pass, err := second.AirPlaySecrets(sp.ID); err != nil || pass != "1234" {
		t.Fatalf("passcode = %q (%v)", pass, err)
	}
}

func TestAirPlaySecretsWrittenWithoutAKeyStayReadable(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	// A minimal install has no secrets directory and stores the material as it came.
	open := New(st, 45*time.Second)
	sp := sightedSpeaker()
	if err := open.RegisterAirPlay(sp); err != nil {
		t.Fatal(err)
	}
	blob := strings.Repeat("0f", 96)
	if err := open.SetAirPlayCredential(sp.ID, airplay.CredentialAuth, blob); err != nil {
		t.Fatal(err)
	}
	if open.AirPlaySecretsEnabled() {
		t.Fatal("a server with no secrets directory claimed it could seal")
	}
	cred, _, err := open.AirPlaySecrets(sp.ID)
	if err != nil || cred.Value != blob {
		t.Fatalf("credential = %+v (%v)", cred, err)
	}
	// The same row, read by a server that has since grown a key. Sealed blobs are base64 and this
	// material is hex, so shape alone cannot tell the two apart and the credential must not be
	// reported as unreadable.
	later := New(st, 45*time.Second).SetAirPlaySecretsDir(filepath.Join(dir, "secrets"))
	if cred, _, err := later.AirPlaySecrets(sp.ID); err != nil || cred.Value != blob {
		t.Fatalf("credential after a key appeared = %+v (%v)", cred, err)
	}
	var cipher string
	if err := st.DB.QueryRow(`SELECT cred_cipher FROM airplay_speakers WHERE hw=?`, sp.ID).Scan(&cipher); err != nil {
		t.Fatal(err)
	}
	if cipher != "plain" {
		t.Fatalf("cipher = %q, a plaintext row is not relabelled by reading it", cipher)
	}
	// Re-saving is what upgrades it.
	if err := later.SetAirPlayCredential(sp.ID, airplay.CredentialSecret, strings.Repeat("9e", 24)); err != nil {
		t.Fatal(err)
	}
	stored, cipher, _ := readCredentialColumns(t, st.DB, sp.ID)
	if cipher != "aes-gcm" || strings.Contains(stored, "9e9e") {
		t.Fatalf("re-saved row = %q/%s", stored, cipher)
	}
}

func readCredentialColumns(t *testing.T, db *sql.DB, hw string) (credential, cipher, kind string) {
	t.Helper()
	if err := db.QueryRow(`SELECT credential,cred_cipher,cred_kind FROM airplay_speakers WHERE hw=?`, hw).
		Scan(&credential, &cipher, &kind); err != nil {
		t.Fatal(err)
	}
	return credential, cipher, kind
}

func TestAirPlaySecretsDoesNotExposeKindWithoutValue(t *testing.T) {
	h := newAirPlayHarness(t, "secrets")
	sp := sightedSpeaker()
	if err := h.svc.RegisterAirPlay(sp); err != nil {
		t.Fatal(err)
	}
	// A row that carries a kind but no material is what a half-finished clear leaves behind. The
	// builder must fall through to the password rather than hand the sidecar an empty --auth.
	if _, err := h.db.Exec(`UPDATE airplay_speakers SET credential='',cred_kind=? WHERE hw=?`,
		airplay.CredentialAuth, sp.ID); err != nil {
		t.Fatal(err)
	}
	if err := h.svc.SetAirPlayPassword(sp.ID, "7788"); err != nil {
		t.Fatal(err)
	}
	cred, pass, err := h.svc.AirPlaySecrets(sp.ID)
	if err != nil {
		t.Fatal(err)
	}
	if cred.Value != "" || cred.Kind != "" {
		t.Fatalf("credential = %+v", cred)
	}
	if pass != "7788" {
		t.Fatalf("passcode = %q", pass)
	}
}

func TestSpecSpeakerCarriesWhatTheSidecarDials(t *testing.T) {
	h := newAirPlayHarness(t, "secrets")
	sp := sightedSpeaker()
	if err := h.svc.RegisterAirPlay(sp); err != nil {
		t.Fatal(err)
	}
	got, err := h.svc.GetAirPlay(sp.ID)
	if err != nil {
		t.Fatal(err)
	}
	spec := got.SpecSpeaker()
	if spec.ID != sp.ID || spec.Address != sp.Address || spec.Port != sp.Port || !spec.Playable() {
		t.Fatalf("spec speaker = %+v", spec)
	}
	// A row restored from an older database has no rate, and an empty ceiling would let the play
	// path pick 192 kHz for a speaker that cannot take it.
	if spec.MaxRate != airplay.DefaultRate {
		t.Fatalf("rate ceiling = %d", spec.MaxRate)
	}
	if bare := (AirPlaySpeaker{HW: sp.ID}).SpecSpeaker(); bare.MaxRate != airplay.DefaultRate {
		t.Fatalf("an empty ceiling became %d", bare.MaxRate)
	}
	if spec.Secured {
		t.Fatal("an open receiver was marked passcode-protected")
	}
	secured := sightedSpeaker()
	secured.ID = "airplay:00:11:32:00:00:01"
	secured.RAOP = airplay.RAOPFields{PW: "1"}
	if err := h.svc.RegisterAirPlay(secured); err != nil {
		t.Fatal(err)
	}
	row, err := h.svc.GetAirPlay(secured.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !row.Secured || !row.SpecSpeaker().Secured {
		t.Fatalf("pw=1 did not survive the row: %+v", row)
	}
}

// TestSweepAirPlayPresenceNotifiesExpiry pins the event side of the read-time online verdict. The
// window elapsing writes no row, so without this sweep an open device stream would never learn the
// picker lost a speaker. The going-offline direction is the only one that needs it — coming back
// online is itself a write, and writes notify — and the sweep must stay honest about what it
// touches: last_seen survives as the "was reachable at" stamp, and a speaker already known offline
// must not wake subscribers on every tick.
func TestSweepAirPlayPresenceNotifiesExpiry(t *testing.T) {
	h := newAirPlayHarness(t, "secrets")
	sp := sightedSpeaker()
	if err := h.svc.RegisterAirPlay(sp); err != nil {
		t.Fatal(err)
	}
	// The first sweep only records the baseline; it has seen nothing go dark just now.
	checkChange(t, h.svc, false, func() error { return h.svc.SweepAirPlayPresence() })
	stale := time.Now().Add(-AirPlayOnlineWindow - time.Minute).Unix()
	if _, err := h.db.Exec(`UPDATE airplay_speakers SET last_seen=? WHERE hw=?`, stale, sp.ID); err != nil {
		t.Fatal(err)
	}
	checkChange(t, h.svc, true, func() error { return h.svc.SweepAirPlayPresence() })
	checkChange(t, h.svc, false, func() error { return h.svc.SweepAirPlayPresence() })
	var seen int64
	if err := h.db.QueryRow(`SELECT last_seen FROM airplay_speakers WHERE hw=?`, sp.ID).Scan(&seen); err != nil {
		t.Fatal(err)
	}
	if seen != stale {
		t.Fatalf("the sweep overwrote the sighting stamp: %d != %d", seen, stale)
	}
	// A re-sighting wakes subscribers through its own write; the following sweep is quiet.
	if err := h.svc.AirPlayPresence(sp); err != nil {
		t.Fatal(err)
	}
	checkChange(t, h.svc, false, func() error { return h.svc.SweepAirPlayPresence() })
}
