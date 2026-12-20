package zat

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestControlFrameRoundtrip(t *testing.T) {
	h := Hello{NodeID: "n-1", SecretSHA256: "abcd", AgentVersion: "0.3.0",
		Caps: Caps{Codecs: []string{"pcm"}, Formats: []Format{S16LE, S24LE}, Rates: []int{44100, 96000}, MaxChannels: 2, ALSADevices: []string{"hw:0,0"}}}
	f, err := ControlFrame(TypeHello, 3, h)
	if err != nil {
		t.Fatal(err)
	}
	if f.Type != TypeHello || f.Seq != 3 || f.PayloadLen != uint32(len(f.Payload)) {
		t.Fatalf("frame header mismatch: %+v", f.Header)
	}
	var got Hello
	if err := UnmarshalPayload(f.Payload, &got); err != nil {
		t.Fatal(err)
	}
	if got.NodeID != "n-1" || got.Caps.MaxChannels != 2 || got.Caps.Formats[1] != S24LE {
		t.Fatalf("hello roundtrip mismatch: %+v", got)
	}
}

func TestSetupJSONContract(t *testing.T) {
	s := Setup{SessionID: "s-1", TrackID: "t-1", Format: S24LE, Rate: 96000, Channels: 2, PrebufferMS: 250, ALSADevice: "hw:1,0", TotalSamples: 12345678}
	b, err := MarshalPayload(s)
	if err != nil {
		t.Fatal(err)
	}
	// Field names are part of the wire contract; assert a few explicitly.
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"session_id", "track_id", "format", "rate", "channels", "prebuffer_ms", "alsa_device", "total_samples"} {
		if _, ok := m[k]; !ok {
			t.Fatalf("missing wire field %q in %s", k, b)
		}
	}
	if m["format"] != "S24_LE" {
		t.Fatalf("format wire value = %v", m["format"])
	}
}

func TestStopAdvanceJSONContract(t *testing.T) {
	// The advance hint is optional: a plain stop must not put the field on the
	// wire, so sinks and relays predating gapless reuse see the old payload.
	b, err := MarshalPayload(Stop{SessionID: "s-1"})
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(b, []byte(`"advance"`)) {
		t.Fatalf("plain stop must omit advance: %s", b)
	}
	b, err = MarshalPayload(Stop{SessionID: "s-1", Advance: true})
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	if m["advance"] != true {
		t.Fatalf("advance hint missing: %s", b)
	}
	var got Stop
	if err := UnmarshalPayload(b, &got); err != nil {
		t.Fatal(err)
	}
	if got.SessionID != "s-1" || !got.Advance {
		t.Fatalf("stop roundtrip mismatch: %+v", got)
	}
	// An old source's payload without the field decodes as a plain stop.
	var legacy Stop
	if err := json.Unmarshal([]byte(`{"session_id":"s-2"}`), &legacy); err != nil {
		t.Fatal(err)
	}
	if legacy.Advance {
		t.Fatal("missing advance must decode false for old payloads")
	}
}

func TestTrackMetaJSONContract(t *testing.T) {
	meta := TrackMeta{TrackID: "t-1", Codec: "flac", Rate: 96000, Channels: 2, SourceRate: 192000, SourceBits: 24, BitRate: 6144000}
	b, err := MarshalPayload(meta)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"source_rate", "source_bits", "bit_rate"} {
		if _, ok := m[key]; !ok {
			t.Fatalf("missing wire field %q in %s", key, b)
		}
	}
	if m["source_rate"] != float64(192000) || m["source_bits"] != float64(24) || m["bit_rate"] != float64(6144000) {
		t.Fatalf("source metadata mismatch: %s", b)
	}
}

func TestStatusJSONContract(t *testing.T) {
	st := Status{SessionID: "s-1", State: "playing", PTS: 48000, BufferMS: 240, Underruns: 0, ALSADevice: "hw:1,0", OutputRate: 768000, DacHolderPID: 4242}
	f, err := ControlFrame(TypeStatus, 9, st)
	if err != nil {
		t.Fatal(err)
	}
	var got Status
	if err := UnmarshalPayload(f.Payload, &got); err != nil {
		t.Fatal(err)
	}
	if got.State != "playing" || got.PTS != 48000 || got.DacHolderPID != 4242 || got.OutputRate != 768000 {
		t.Fatalf("status roundtrip mismatch: %+v", got)
	}
	if bytes.Contains(f.Payload, []byte(`"alsa_devices"`)) {
		t.Fatalf("nil hotplug report must be omitted: %s", f.Payload)
	}
	st.ALSADevices = []string{}
	st.ALSADeviceInfo = []ALSADevice{}
	f, err = ControlFrame(TypeStatus, 10, st)
	if err != nil {
		t.Fatal(err)
	}
	if err := UnmarshalPayload(f.Payload, &got); err != nil {
		t.Fatal(err)
	}
	if got.ALSADevices == nil || len(got.ALSADevices) != 0 || got.ALSADeviceInfo == nil || len(got.ALSADeviceInfo) != 0 {
		t.Fatalf("empty hotplug report was lost: %s", f.Payload)
	}
}

func TestAudioFrameFlags(t *testing.T) {
	f := AudioFrame(5, AudioPayload{PTS: 0, TrackID: "t", PCM: []byte{0, 0}})
	if f.Type != TypeAudio || f.Flags&FlagAudio == 0 || f.Seq != 5 {
		t.Fatalf("audio frame flags mismatch: %+v", f.Header)
	}
	p, err := DecodeAudio(f.Payload)
	if err != nil {
		t.Fatal(err)
	}
	if p.TrackID != "t" {
		t.Fatalf("track id = %q", p.TrackID)
	}
}

func TestTypeStrings(t *testing.T) {
	if TypeAudio.String() != "AUDIO" || TypeHello.String() != "HELLO" {
		t.Fatal("type string mismatch")
	}
	if TypeHostAction.String() != "HOST_ACTION" {
		t.Fatalf("host action string = %q", TypeHostAction.String())
	}
	if Type(0xFF).String() != "UNKNOWN(0xff)" {
		t.Fatalf("unknown type string = %q", Type(0xFF).String())
	}
}

// Power is the one capability a sink may not have, so its absence has to stay
// invisible: an agent built before HOST_ACTION decodes the same Caps it always
// did, and the console reads a missing field as "no power buttons".
func TestHostActionJSONContract(t *testing.T) {
	f, err := ControlFrame(TypeHostAction, 9, HostAction{Action: PowerSuspend})
	if err != nil {
		t.Fatal(err)
	}
	var got HostAction
	if err := UnmarshalPayload(f.Payload, &got); err != nil || got.Action != PowerSuspend {
		t.Fatalf("host action roundtrip = %+v err %v", got, err)
	}
	off, err := MarshalPayload(Caps{Codecs: []string{"pcm"}})
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(off, []byte("power")) {
		t.Fatalf("caps without power leaked the field: %s", off)
	}
	on, err := MarshalPayload(Caps{Codecs: []string{"pcm"}, Power: []string{PowerReboot, PowerShutdown}})
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(on, &m); err != nil {
		t.Fatal(err)
	}
	list, ok := m["power"].([]any)
	if !ok || len(list) != 2 || list[0] != PowerReboot {
		t.Fatalf("power wire shape changed: %s", on)
	}
}

// TestStatusBufferStagesJSON pins the split water-level fields: the wire names
// the source reads to synthesize one end-to-end number, and their absence.
func TestStatusBufferStagesJSON(t *testing.T) {
	st := Status{SessionID: "s-1", State: "playing", BufferMS: 420, QueueMS: 300, HwMS: 120}
	f, err := ControlFrame(TypeStatus, 3, st)
	if err != nil {
		t.Fatal(err)
	}
	var wire map[string]any
	if err := json.Unmarshal(f.Payload, &wire); err != nil {
		t.Fatal(err)
	}
	if wire["queue_ms"] != float64(300) || wire["hw_ms"] != float64(120) {
		t.Fatalf("stage fields missing: %s", f.Payload)
	}
	if wire["buffer_ms"] != float64(420) {
		t.Fatalf("legacy total must stay on the wire: %s", f.Payload)
	}
	var got Status
	if err := UnmarshalPayload(f.Payload, &got); err != nil {
		t.Fatal(err)
	}
	if got.BufferTotalMS() != 420 {
		t.Fatalf("stage sum disagrees with the total: %d", got.BufferTotalMS())
	}

	// A sink that only measures one stage keeps publishing buffer_ms alone.
	legacy := Status{SessionID: "s-1", State: "playing", BufferMS: 240}
	f, err = ControlFrame(TypeStatus, 4, legacy)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(f.Payload, []byte(`"queue_ms"`)) || bytes.Contains(f.Payload, []byte(`"hw_ms"`)) {
		t.Fatalf("unmeasured stages must be omitted: %s", f.Payload)
	}
	var legacyGot Status
	if err := UnmarshalPayload(f.Payload, &legacyGot); err != nil {
		t.Fatal(err)
	}
	if legacyGot.BufferTotalMS() != 240 {
		t.Fatalf("legacy total not carried: %d", legacyGot.BufferTotalMS())
	}
}
