package zatserver

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"hifihub/server/internal/store"
	"hifihub/zat"
)

func listeningStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "listening.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	_, err = st.DB.Exec(`INSERT INTO play_history(id,node_id,track_id,started_at,measured) VALUES('h','n','t',0,1)`)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func listeningTotal(t *testing.T, st *store.Store) int64 {
	t.Helper()
	var ms int64
	if err := st.DB.QueryRow(`SELECT COALESCE(SUM(listen_ms),0) FROM listen_daily`).Scan(&ms); err != nil {
		t.Fatal(err)
	}
	return ms
}

func TestListeningClockGatesAndDiscontinuities(t *testing.T) {
	st := listeningStore(t)
	start := time.Date(2026, 11, 18, 12, 0, 0, 0, time.Local)
	var clock listeningClock
	clock.start("h", 1000, start)
	report := func(second int, pts uint64, state string, want int64) {
		t.Helper()
		if err := clock.observe(st.DB, zat.Status{PTS: pts, State: state}, start.Add(time.Duration(second)*time.Second)); err != nil {
			t.Fatal(err)
		}
		if got := listeningTotal(t, st); got != want {
			t.Fatalf("at %ds: listening=%d want %d", second, got, want)
		}
	}
	report(1, 1000, "playing", 1000)
	report(2, 1000, "playing", 1000)
	report(3, 2000, "playing", 2000)
	clock.gate(false)
	report(4, 3000, "playing", 2000)
	report(5, 3000, "paused", 2000)
	clock.gate(true)
	report(6, 3000, "playing", 2000)
	report(7, 4000, "playing", 3000)
	clock.gate(false)
	report(8, 90000, "playing", 3000)
	clock.gate(true)
	report(9, 90000, "playing", 3000)
	report(10, 91000, "playing", 4000)
	report(11, 1000, "playing", 4000)
	report(12, 2000, "playing", 5000)
	report(13, 80000, "playing", 5000)
	report(20, 87000, "playing", 5000)
	report(21, 88000, "playing", 6000)
	report(22, 89000, "stopped", 7000)
	report(23, 90000, "stopped", 7000)
	clock.gate(false)
	report(24, 91000, "playing", 7000)
}

func TestListeningChunkedProgress(t *testing.T) {
	st := listeningStore(t)
	start := time.Now()
	var clock listeningClock
	clock.start("h", 1000, start)
	for i, pts := range []uint64{371, 1113, 1484, 1855, 2597, 2968} {
		if err := clock.observe(st.DB, zat.Status{PTS: pts, State: "playing"}, start.Add(time.Duration(i+1)*500*time.Millisecond)); err != nil {
			t.Fatal(err)
		}
	}
	if got := listeningTotal(t, st); got != 2968 {
		t.Fatalf("chunked reports lost rendered time: %d", got)
	}
}

func TestListeningMidnightAndPersistence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "listening.db")
	st, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec(`INSERT INTO play_history(id,node_id,track_id,started_at,measured) VALUES('h','n','t',0,1)`); err != nil {
		t.Fatal(err)
	}
	zone := time.FixedZone("UTC+8", 8*3600)
	start := time.Date(2026, 11, 17, 23, 59, 59, 500000000, zone)
	var clock listeningClock
	clock.start("h", 44100, start)
	if err := clock.observe(st.DB, zat.Status{PTS: 44100, State: "playing"}, start.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st, err = store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	rows, err := st.DB.Query(`SELECT day,listen_ms FROM listen_daily ORDER BY day`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var n int
	for rows.Next() {
		var day, ms int64
		if err := rows.Scan(&day, &ms); err != nil {
			t.Fatal(err)
		}
		wantDay := time.Date(2026, 11, 17+n, 0, 0, 0, 0, zone).Unix()
		if ms != 500 || day != wantDay {
			t.Fatalf("bucket %d: day=%d ms=%d", n, day, ms)
		}
		n++
	}
	if rows.Err() != nil || n != 2 {
		t.Fatalf("buckets=%d err=%v", n, rows.Err())
	}
}

func TestStatusCapabilitiesRefresh(t *testing.T) {
	h := setup(t)
	nodeID, _ := h.register(t, "ep-caps", true)
	e := &endpoint{nodeID: nodeID, srv: h.srv, caps: zat.Caps{
		Rates: []int{44100}, ALSADevices: []string{"default"},
	}}
	usbInfo := zat.ALSADevice{HW: "usb:test", Name: "USB DAC"}
	e.acceptStatus(zat.Status{Caps: &zat.Caps{
		Formats: []zat.Format{zat.S24LE, zat.S32LE}, Rates: []int{192000, 768000},
		MaxChannels: 8, MQA: true, DoP: true,
		ALSADevices: []string{"default", "usb:test"}, ALSADeviceInfo: []zat.ALSADevice{usbInfo},
	}}, time.Now())
	if !e.caps.MQA || !e.caps.DoP || e.caps.MaxChannels != 8 ||
		len(e.caps.Rates) != 2 || e.caps.Rates[1] != 768000 ||
		len(e.caps.Formats) != 2 || !sameStrings(e.caps.ALSADevices, []string{"default", "usb:test"}) ||
		len(e.caps.ALSADeviceInfo) != 1 || e.caps.ALSADeviceInfo[0] != usbInfo {
		t.Fatalf("dynamic caps not applied: %+v", e.caps)
	}
	devices, err := h.nodes.Devices(nodeID)
	if err != nil || len(devices) != 2 || devices[1].HW != "usb:test" || devices[1].ReportedName != "USB DAC" {
		t.Fatalf("hotplugged USB DAC not synchronized: %+v err=%v", devices, err)
	}

	e.acceptStatus(zat.Status{ALSADevices: []string{"default"},
		ALSADeviceInfo: []zat.ALSADevice{{HW: "default", Name: "Internal output"}}}, time.Now())
	if !e.caps.DoP || e.caps.MaxChannels != 8 || e.caps.Rates[1] != 768000 ||
		!sameStrings(e.caps.ALSADevices, []string{"default"}) ||
		len(e.caps.ALSADeviceInfo) != 1 || e.caps.ALSADeviceInfo[0].Name != "Internal output" {
		t.Fatalf("legacy status handling regressed: %+v", e.caps)
	}
}

func TestStatusInventoryRevisions(t *testing.T) {
	h := setup(t)
	nodeID, _ := h.register(t, "status-revisions", true)
	e := &endpoint{nodeID: nodeID, srv: h.srv}
	caps := zat.Caps{
		Rates: []int{44100}, ALSADevices: []string{"hw:0,0"},
		ALSADeviceInfo: []zat.ALSADevice{{HW: "hw:0,0", Name: "Old name"}},
	}
	report := func(st zat.Status, changed bool) {
		t.Helper()
		assertInventoryRevision(t, h.nodes, changed, func() { e.acceptStatus(st, time.Now()) })
	}
	report(zat.Status{Caps: &caps}, true)
	report(zat.Status{Caps: &caps, PTS: 123, BufferMS: 200, Underruns: 1}, false)
	report(zat.Status{PTS: 456, BufferMS: 300, Underruns: 2}, false)

	caps.ALSADeviceInfo = []zat.ALSADevice{{HW: "hw:0,0", Name: "HDA Intel PCH · ALC3253 Analog"}}
	report(zat.Status{Caps: &caps}, true)
	report(zat.Status{Caps: &caps}, false)
	rows, err := h.nodes.Devices(nodeID)
	if err != nil || len(rows) != 2 || rows[1].HW != "hw:0,0" || rows[1].ReportedName != caps.ALSADeviceInfo[0].Name {
		t.Fatalf("name-only caps not persisted: %+v, %v", rows, err)
	}

	legacy := zat.Status{ALSADeviceInfo: []zat.ALSADevice{{HW: "hw:0,0", Name: "Legacy renamed DAC"}}}
	report(legacy, true)
	report(legacy, false)
	rows, err = h.nodes.Devices(nodeID)
	if err != nil || len(rows) != 2 || rows[1].ReportedName != "Legacy renamed DAC" || !sameStrings(e.caps.ALSADevices, caps.ALSADevices) {
		t.Fatalf("name-only legacy status not merged: %+v caps=%+v err=%v", rows, e.caps, err)
	}

	// SyncDevices intentionally keeps unplugged configuration rows. Both report
	// shapes must invalidate the live inventory even when no database row changes.
	report(zat.Status{ALSADevices: []string{}, ALSADeviceInfo: []zat.ALSADevice{}}, true)
	report(zat.Status{ALSADevices: []string{}, ALSADeviceInfo: []zat.ALSADevice{}}, false)
	report(zat.Status{Caps: &caps}, true)
	caps.ALSADevices, caps.ALSADeviceInfo = nil, nil
	report(zat.Status{Caps: &caps}, true)
	report(zat.Status{Caps: &caps}, false)
	rows, err = h.nodes.Devices(nodeID)
	if err != nil || len(rows) != 2 {
		t.Fatalf("removal discarded the configured output: %+v, %v", rows, err)
	}
}

func TestStatusCapabilityOnlyRevisions(t *testing.T) {
	h := setup(t)
	nodeID, _ := h.register(t, "capability-revisions", true)
	e := &endpoint{nodeID: nodeID, srv: h.srv}
	for _, tt := range []struct {
		name string
		caps zat.Caps
	}{
		{"codecs", zat.Caps{Codecs: []string{"pcm_s16le"}}},
		{"formats", zat.Caps{Formats: []zat.Format{zat.S24LE}}},
		{"rates", zat.Caps{Rates: []int{192000}}},
		{"channels", zat.Caps{MaxChannels: 8}},
		{"MQA", zat.Caps{MQA: true}},
		{"DoP", zat.Caps{DoP: true}},
		{"TLS", zat.Caps{TLS: true}},
		{"power", zat.Caps{Power: []string{"reboot"}}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			e.caps = zat.Caps{}
			assertInventoryRevision(t, h.nodes, true, func() {
				e.acceptStatus(zat.Status{Caps: &tt.caps}, time.Now())
			})
			assertInventoryRevision(t, h.nodes, false, func() {
				e.acceptStatus(zat.Status{Caps: &tt.caps, PTS: 999, BufferMS: 100}, time.Now())
			})
		})
	}
	if !sameCaps(zat.Caps{}, zat.Caps{Codecs: []string{}, Formats: []zat.Format{}, Rates: []int{},
		ALSADevices: []string{}, ALSADeviceInfo: []zat.ALSADevice{}, Power: []string{}}) {
		t.Fatal("empty and omitted capability lists must compare equal")
	}
}

func TestListeningIgnoresStaleSessionAndDisconnectedStatus(t *testing.T) {
	st := listeningStore(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ps := &playState{ctx: ctx, sessionID: "current"}
	start := time.Now()
	ps.listening.start("h", 1000, start)
	e := &endpoint{srv: &Server{db: st.DB}, play: ps, state: zat.StatePlaying}
	e.acceptStatus(zat.Status{SessionID: "stale", State: "stopped", PTS: 1000}, start.Add(time.Second))
	if e.state != zat.StatePlaying || e.pts != 0 || listeningTotal(t, st) != 0 {
		t.Fatal("stale session changed playback or duration")
	}
	e.acceptStatus(zat.Status{SessionID: "current", State: "playing", PTS: 1000}, start.Add(time.Second))
	if listeningTotal(t, st) != 1000 {
		t.Fatal("active session was not counted")
	}
	cancel()
	e.acceptStatus(zat.Status{SessionID: "current", State: "playing", PTS: 2000}, start.Add(2*time.Second))
	if listeningTotal(t, st) != 1000 {
		t.Fatal("disconnected session counted")
	}
}
