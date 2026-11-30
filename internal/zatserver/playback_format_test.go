package zatserver

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"hifihub/server/internal/decode"
	"hifihub/server/internal/library"
	"hifihub/zat"
)

func TestNegotiatePCM(t *testing.T) {
	cases := []struct {
		name string
		in   decode.PCMFormat
		caps zat.Caps
		want decode.PCMFormat
	}{
		{
			name: "native high rate is preserved",
			in:   decode.PCMFormat{Format: zat.S24LE, Rate: 384000, Channels: 2},
			caps: zat.Caps{Formats: []zat.Format{zat.S24LE}, Rates: []int{384000}, MaxChannels: 2},
			want: decode.PCMFormat{Format: zat.S24LE, Rate: 384000, Channels: 2},
		},
		{
			name: "unsupported high rate uses highest lower rate",
			in:   decode.PCMFormat{Format: zat.S16LE, Rate: 192000, Channels: 2},
			caps: zat.Caps{Formats: []zat.Format{zat.S24LE}, Rates: []int{44100, 96000}, MaxChannels: 2},
			want: decode.PCMFormat{Format: zat.S24LE, Rate: 96000, Channels: 2},
		},
		{
			name: "multichannel is reduced to terminal maximum",
			in:   decode.PCMFormat{Format: zat.S24LE, Rate: 96000, Channels: 6},
			caps: zat.Caps{Formats: []zat.Format{zat.S24LE}, Rates: []int{96000}, MaxChannels: 2},
			want: decode.PCMFormat{Format: zat.S24LE, Rate: 96000, Channels: 2},
		},
		{
			name: "empty caps retain legacy unrestricted behavior",
			in:   decode.PCMFormat{Format: zat.S32LE, Rate: 768000, Channels: 2},
			want: decode.PCMFormat{Format: zat.S32LE, Rate: 768000, Channels: 2},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := negotiatePCM(tc.in, tc.caps); got != tc.want {
				t.Fatalf("negotiatePCM = %+v want %+v", got, tc.want)
			}
		})
	}
}

func TestNextLowerRate(t *testing.T) {
	caps := zat.Caps{Rates: []int{44100, 96000, 192000}}
	if rate, ok := nextLowerRate(caps, 192000); !ok || rate != 96000 {
		t.Fatalf("nextLowerRate = %d, %v", rate, ok)
	}
	if _, ok := nextLowerRate(caps, 44100); ok {
		t.Fatal("lowest advertised rate must not be upsampled as a fallback")
	}
}

func (h *harness) addHighRateWAVTrack(t *testing.T, rate int) string {
	t.Helper()
	m, err := h.lib.AddMount(library.AddMountRequest{Host: "nas", Share: "high-rate"})
	if err != nil {
		t.Fatal(err)
	}
	target := t.TempDir()
	if _, err := h.st.DB.Exec(`UPDATE mounts SET target=?,status='mounted' WHERE id=?`, target, m.ID); err != nil {
		t.Fatal(err)
	}
	album := filepath.Join(target, "Artist", "Album")
	if err := os.MkdirAll(album, 0o755); err != nil {
		t.Fatal(err)
	}
	writeWAV(t, filepath.Join(album, "high.wav"), rate, 2, 16, rampPCM(rate/20, 2, 2))
	if _, err := h.lib.Scan(context.Background(), m.ID); err != nil {
		t.Fatal(err)
	}
	tracks, err := h.lib.ListTracks(m.ID)
	if err != nil || len(tracks) != 1 {
		t.Fatalf("scan: %v len=%d", err, len(tracks))
	}
	return tracks[0].ID
}

func TestHighRatePCMUsesTerminalCapabilities(t *testing.T) {
	h := setup(t)
	nodeID, secret := h.register(t, "ep-high-rate", true)
	trackID := h.addHighRateWAVTrack(t, 192000)
	old := openFallbackPCM
	defer func() { openFallbackPCM = old }()
	var convertedRate int
	openFallbackPCM = func(path string, rate, channels, durationMS int) (decode.Decoder, error) {
		convertedRate = rate
		return &fakePCMDecoder{format: decode.PCMFormat{Format: zat.S24LE, Rate: rate, Channels: channels}, total: uint64(durationMS) * uint64(rate) / 1000}, nil
	}
	ready := make(chan struct{}, 1)
	events := make(chan ctrlEvent, 64)
	go runCtrlEndpointOpts(t, h.srv.Addr(), nodeID, secret, ctrlOpts{
		caps: zat.Caps{Formats: []zat.Format{zat.S24LE}, Rates: []int{44100, 96000}, MaxChannels: 2},
	}, ready, events)
	<-ready
	if _, err := h.srv.StartPlay(context.Background(), nodeID, trackID); err != nil {
		t.Fatal(err)
	}
	su := waitEvent(t, events, zat.TypeSetup, 3*time.Second)
	if su.setup.Rate != 96000 || su.setup.Format != zat.S24LE || convertedRate != 96000 {
		t.Fatalf("setup=%+v convertedRate=%d", su.setup, convertedRate)
	}
	st, err := h.srv.Status(nodeID)
	if err != nil || !st.Converted || st.Rate != 96000 {
		t.Fatalf("status=%+v err=%v", st, err)
	}
	if err := h.srv.Stop(nodeID); err != nil {
		t.Fatal(err)
	}
}

func TestPlaybackStatusSeparatesSourceAndOutputRates(t *testing.T) {
	h := setup(t)
	nodeID, secret := h.register(t, "ep-source-metadata", true)
	trackID := h.addHighRateWAVTrack(t, 192000)
	old := openFallbackPCM
	defer func() { openFallbackPCM = old }()
	openFallbackPCM = func(path string, rate, channels, durationMS int) (decode.Decoder, error) {
		return &fakePCMDecoder{format: decode.PCMFormat{Format: zat.S24LE, Rate: rate, Channels: channels}, total: uint64(durationMS) * uint64(rate) / 1000}, nil
	}
	ready := make(chan struct{}, 1)
	events := make(chan ctrlEvent, 64)
	go runCtrlEndpointOpts(t, h.srv.Addr(), nodeID, secret, ctrlOpts{
		caps:       zat.Caps{Formats: []zat.Format{zat.S24LE}, Rates: []int{44100, 96000}, MaxChannels: 2},
		openedRate: 768000,
		outputRate: 768000,
	}, ready, events)
	<-ready
	if _, err := h.srv.StartPlay(context.Background(), nodeID, trackID); err != nil {
		t.Fatal(err)
	}
	setupEvent := waitEvent(t, events, zat.TypeSetup, 3*time.Second)
	if setupEvent.setup.Rate != 96000 {
		t.Fatalf("negotiated rate = %d, want 96000", setupEvent.setup.Rate)
	}
	metaEvent := waitEvent(t, events, zat.TypeTrackMeta, 3*time.Second)
	meta := metaEvent.meta
	if meta.Rate != 96000 || meta.SourceRate != 192000 || meta.SourceBits != 16 || meta.BitRate != 6144000 {
		t.Fatalf("track metadata mixed source/output fields: %+v", meta)
	}
	st, err := h.srv.Status(nodeID)
	if err != nil {
		t.Fatal(err)
	}
	if st.Rate != 96000 || st.OutputRate != 768000 || st.SourceRate != 192000 || st.SourceBits != 16 || st.BitRate != 6144000 {
		t.Fatalf("status mixed source/output fields: %+v", st)
	}
	if err := h.srv.Stop(nodeID); err != nil {
		t.Fatal(err)
	}
}

func TestPCMSetupRejectionFallsBackToLowerRate(t *testing.T) {
	h := setup(t)
	nodeID, secret := h.register(t, "ep-rate-reject", true)
	trackID := h.addHighRateWAVTrack(t, 192000)
	old := openFallbackPCM
	defer func() { openFallbackPCM = old }()
	var conversions []int
	openFallbackPCM = func(path string, rate, channels, durationMS int) (decode.Decoder, error) {
		conversions = append(conversions, rate)
		return &fakePCMDecoder{format: decode.PCMFormat{Format: zat.S24LE, Rate: rate, Channels: channels}, total: uint64(durationMS) * uint64(rate) / 1000}, nil
	}
	ready := make(chan struct{}, 1)
	events := make(chan ctrlEvent, 64)
	go runCtrlEndpointOpts(t, h.srv.Addr(), nodeID, secret, ctrlOpts{
		caps:        zat.Caps{Formats: []zat.Format{zat.S24LE}, Rates: []int{48000, 96000, 192000}, MaxChannels: 2},
		rejectRates: map[int]bool{192000: true},
	}, ready, events)
	<-ready
	if _, err := h.srv.StartPlay(context.Background(), nodeID, trackID); err != nil {
		t.Fatal(err)
	}
	first := waitEvent(t, events, zat.TypeSetup, 3*time.Second)
	second := waitEvent(t, events, zat.TypeSetup, 3*time.Second)
	if first.setup.Rate != 192000 || second.setup.Rate != 96000 {
		t.Fatalf("setup rates = %d, %d", first.setup.Rate, second.setup.Rate)
	}
	if len(conversions) != 2 || conversions[0] != 192000 || conversions[1] != 96000 {
		t.Fatalf("conversions = %v", conversions)
	}
	if err := h.srv.Stop(nodeID); err != nil {
		t.Fatal(err)
	}
}
