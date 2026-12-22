package airplay

import (
	"errors"
	"strings"
	"testing"

	"hifihub/server/internal/localaudio"
	"hifihub/zat"
)

func drivableSpeaker() Speaker {
	return Speaker{
		ID: "airplay:00:11:32:0a:1b:2c", Name: "客厅 HomePod",
		Address: "192.168.0.31", Port: 7000, Model: "AudioAccessory5,1",
		AirPlay2: true, Text: []string{"deviceid=00:11:32:0a:1b:22", "features=0,0"},
		RAOP:    RAOPFields{ET: "raw,rsa", MD: "0,1", AM: "HomePod", PW: "1", CN: "0,1"},
		MaxRate: 44100, Formats: []string{"pcm_s16le"},
	}
}

func testIdentity() Identity {
	return DeriveIdentity("hifihub-test-seed", "Zephyr HiFi Kit")
}

func TestDeriveIdentityIsStableAndShaped(t *testing.T) {
	a, b := DeriveIdentity("seed-1", "Player"), DeriveIdentity("seed-1", "Player")
	if a != b {
		t.Fatalf("the same seed derived two senders: %+v / %+v", a, b)
	}
	if other := DeriveIdentity("seed-2", "Player"); other.DACP == a.DACP || other.UDN == a.UDN {
		t.Fatal("two servers derived the same sender identity")
	}
	if len(a.DACP) != 16 || strings.ContainsAny(a.DACP, "-:") {
		t.Fatalf("DACP id = %q, want 16 hex characters", a.DACP)
	}
	// A receiver that validates the shape of a UDN rejects a bare digest, and the version and
	// variant nibbles are the two places a hand-built uuid gets that wrong.
	if !strings.HasPrefix(a.UDN, "uuid:") {
		t.Fatalf("UDN = %q", a.UDN)
	}
	body := strings.TrimPrefix(a.UDN, "uuid:")
	parts := strings.Split(body, "-")
	if len(parts) != 5 || len(parts[0]) != 8 || len(parts[1]) != 4 || len(parts[4]) != 12 {
		t.Fatalf("UDN is not uuid-shaped: %q", a.UDN)
	}
	if parts[2][0] != '4' {
		t.Fatalf("UDN version nibble = %q", parts[2][0])
	}
	if !strings.ContainsRune("89ab", rune(parts[3][0])) {
		t.Fatalf("UDN variant nibble = %q", parts[3][0])
	}
}

func TestDeriveIdentityDefaultsClientName(t *testing.T) {
	if got := DeriveIdentity("seed", "   "); got.ClientName != "Zephyr HiFi Kit" {
		t.Fatalf("client name = %q", got.ClientName)
	}
	if got := DeriveIdentity("seed", strings.Repeat("长", 40)); len(got.ClientName) > 64 {
		t.Fatalf("client name is unbounded: %d bytes", len(got.ClientName))
	}
}

func TestSpecRejectsWhatCannotPlay(t *testing.T) {
	id := testIdentity()
	if _, err := Spec(Speaker{}, "cliairplay", Options{Identity: id}); !errors.Is(err, localaudio.ErrRemoteInvalid) {
		t.Fatalf("empty id err = %v", err)
	}
	broken := drivableSpeaker()
	broken.Reason = ReasonNoStream
	if _, err := Spec(broken, "cliairplay", Options{Identity: id}); err == nil {
		t.Fatal("an undrivable sighting produced a spec")
	}
	if _, err := Spec(drivableSpeaker(), "", Options{Identity: id}); !errors.Is(err, ErrSidecarUnavailable) {
		t.Fatalf("missing binary err = %v", err)
	}
	if _, err := Spec(drivableSpeaker(), "cliairplay", Options{}); err == nil {
		t.Fatal("a spec without a sender identity was accepted")
	}
}

func TestSpecCarriesTheDeviceRowShape(t *testing.T) {
	sp := drivableSpeaker()
	spec, err := Spec(sp, "/usr/bin/cliairplay", Options{Identity: testIdentity(), Volume: 40})
	if err != nil {
		t.Fatal(err)
	}
	if spec.ID != sp.ID || spec.Transport != Transport || spec.Name != sp.Name {
		t.Fatalf("spec = %+v", spec)
	}
	// The rate is the ceiling the play path negotiates against, and this path only ever emits
	// 16-bit PCM, so a row restored without a rate must still not reach for 192 kHz.
	if spec.Rate != DefaultRate {
		t.Fatalf("rate = %d", spec.Rate)
	}
	noRate := drivableSpeaker()
	noRate.MaxRate = 0
	bare, err := Spec(noRate, "cliairplay", Options{Identity: testIdentity()})
	if err != nil {
		t.Fatal(err)
	}
	if bare.Rate != DefaultRate {
		t.Fatalf("an empty ceiling became %d", bare.Rate)
	}
	if strings.Join(spec.StartCmd, "|") != "START_UNIX_MS=0|ACTION=START" {
		t.Fatalf("start = %v", spec.StartCmd)
	}
	if strings.Join(spec.FlushCmd, "|") != "ACTION=FLUSH|START_UNIX_MS=0|ACTION=START" {
		t.Fatalf("a seek must flush in place, got %v", spec.FlushCmd)
	}
	if strings.Join(spec.StopCmd, "|") != "ACTION=STOP" {
		t.Fatalf("stop = %v", spec.StopCmd)
	}
	if got := spec.VolumeCmd(140); got != "VOLUME=100" {
		t.Fatalf("volume = %q, want the sidecar's range clamped here too", got)
	}
}

func TestSpecArgsShape(t *testing.T) {
	sp := drivableSpeaker()
	id := testIdentity()
	spec, err := Spec(sp, "/usr/bin/cliairplay", Options{Identity: id, Volume: 65, Debug: 2})
	if err != nil {
		t.Fatal(err)
	}
	args := spec.Args("/run/hifihub/cmd.fifo", 44100, 2)
	joined := strings.Join(args, " ")
	for _, want := range []string{
		"--cmdpipe /run/hifihub/cmd.fifo", "--port 7000", "--samplerate 44100", "--bitdepth 16",
		"--channels 2", "--protocol auto", "--timing ntp", "--volume 65", "--debug 2",
		"--client-name " + id.ClientName, "--dacp " + id.DACP, "--udn " + id.UDN,
		"--et raw,rsa", "--md 0,1", "--am HomePod", "--pw 1", "--cn 0,1",
		"--txt deviceid=00:11:32:0a:1b:22",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("args missing %q in %q", want, joined)
		}
	}
	// The address is positional and last: a getopt parser stops at the first non-option, so an
	// address placed earlier would silently drop every flag after it.
	if args[len(args)-1] != sp.Address {
		t.Fatalf("address is not the trailing positional argument: %v", args)
	}
	if !strings.Contains(joined, "--txt features=0,0") {
		t.Error("the AirPlay 2 feature record must reach the sidecar for route auto-selection")
	}
}

// TestSpecCompatMode is the FiiO SR11 answer: some third-party receivers refuse an ANNOUNCE
// unless the sender presents an encrypted AirPlay 1 handshake with an Apple challenge, and
// libraop only emits that header when --encrypt and --am AirPort both stand. The operator's
// switch rewrites exactly those two arguments and nothing else.
func TestSpecCompatMode(t *testing.T) {
	id := testIdentity()
	off, err := Spec(drivableSpeaker(), "cliairplay", Options{Identity: id})
	if err != nil {
		t.Fatal(err)
	}
	if joined := strings.Join(off.Args("fifo", 44100, 2), " "); strings.Contains(joined, "--encrypt") || strings.Contains(joined, "--am AirPort") {
		t.Fatalf("the default shape grew compatibility flags: %q", joined)
	}
	on := drivableSpeaker()
	on.Compat = true
	spec, err := Spec(on, "cliairplay", Options{Identity: id})
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(spec.Args("fifo", 44100, 2), " ")
	if !strings.Contains(joined, "--encrypt") {
		t.Errorf("compatibility mode did not request the encrypted handshake: %q", joined)
	}
	if !strings.Contains(joined, "--am AirPort") || strings.Contains(joined, "--am HomePod") {
		t.Errorf("the advertised model was not overridden: %q", joined)
	}
	if strings.Count(joined, "--am ") != 1 {
		t.Errorf("two --am values reached one command line: %q", joined)
	}
	// et/md/pk/pw/cn stay the device's own; the override is the model class alone.
	if !strings.Contains(joined, "--et raw,rsa") || !strings.Contains(joined, "--md 0,1") {
		t.Errorf("device-advertised fields were dropped: %q", joined)
	}
	// A receiver that advertised no am at all still needs the class the challenge keys off.
	bare := on
	bare.RAOP = RAOPFields{ET: "0,1"}
	bareSpec, err := Spec(bare, "cliairplay", Options{Identity: id})
	if err != nil {
		t.Fatal(err)
	}
	if joined := strings.Join(bareSpec.Args("fifo", 44100, 2), " "); !strings.Contains(joined, "--am AirPort") {
		t.Errorf("a receiver with no advertised am lost the compatibility class: %q", joined)
	}
	// An AirPlay 2 pairing does not read this part of the command line; the switch must not
	// leak into the session it is not for.
	authSpec, err := Spec(on, "cliairplay", Options{Identity: id, Credential: Credential{Kind: CredentialAuth, Value: "aa"}})
	if err != nil {
		t.Fatal(err)
	}
	if joined := strings.Join(authSpec.Args("fifo", 44100, 2), " "); strings.Contains(joined, "--encrypt") || strings.Contains(joined, "--am AirPort") {
		t.Errorf("compatibility mode reached an AirPlay 2 session: %q", joined)
	}
}

func TestSpecArgsOmitAbsentOptions(t *testing.T) {
	sp := drivableSpeaker()
	sp.Text = nil
	sp.RAOP = RAOPFields{}
	spec, err := Spec(sp, "cliairplay", Options{Identity: Identity{DACP: "0123456789abcdef", ClientName: "P"}})
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(spec.Args("fifo", 0, 0), " ")
	for _, unwanted := range []string{"--debug", "--udn", "--if", "--publish-ip", "--txt", "--et", "--pw", "--encrypt"} {
		if strings.Contains(joined, unwanted) {
			t.Errorf("%s appeared with no value to carry: %q", unwanted, joined)
		}
	}
	// A zero rate or channel count is a caller bug, not a licence to build a broken command line.
	if !strings.Contains(joined, "--samplerate 44100") || !strings.Contains(joined, "--channels 2") {
		t.Fatalf("defaults missing: %q", joined)
	}
}

func TestSpecPairingMaterialPrecedence(t *testing.T) {
	// A receiver we have paired with does not need its passcode on the command line, and passing
	// both lets the sidecar pick whichever route matches first.
	sp := drivableSpeaker()
	id := testIdentity()
	cases := []struct {
		name string
		opts Options
		want string
	}{
		{"homekit", Options{Identity: id, Credential: Credential{Kind: CredentialAuth, Value: "aa"}, Password: "pw"}, "--auth aa"},
		{"legacy", Options{Identity: id, Credential: Credential{Kind: CredentialSecret, Value: "bb"}, Password: "pw"}, "--secret bb"},
		{"password only", Options{Identity: id, Password: "pw"}, "--password pw"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			spec, err := Spec(sp, "cliairplay", tc.opts)
			if err != nil {
				t.Fatal(err)
			}
			joined := strings.Join(spec.Args("fifo", 44100, 2), " ")
			if !strings.Contains(joined, tc.want) {
				t.Fatalf("args = %q, want %q", joined, tc.want)
			}
			if tc.name != "password only" && strings.Contains(joined, "--password") {
				t.Fatalf("a paired session still sent the passcode: %q", joined)
			}
		})
	}
	// An unknown kind is not a credential: feeding garbage to --auth would fail at the receiver
	// and read as a speaker fault.
	spec, err := Spec(sp, "cliairplay", Options{Identity: id, Credential: Credential{Kind: "other", Value: "zz"}})
	if err != nil {
		t.Fatal(err)
	}
	if joined := strings.Join(spec.Args("fifo", 44100, 2), " "); strings.Contains(joined, "--auth") || strings.Contains(joined, "--secret") {
		t.Fatalf("unknown credential kind reached the command line: %q", joined)
	}
}

func TestSpecPrepareReResolvesTheBinary(t *testing.T) {
	// A spec can sit in the output table for hours, and an install can be removed in that time.
	sp := drivableSpeaker()
	reason := ""
	spec, err := Spec(sp, "cliairplay", Options{
		Identity: testIdentity(),
		Sidecar:  func() (string, string) { return "", reason },
	})
	if err != nil {
		t.Fatal(err)
	}
	if spec.Prepare == nil {
		t.Fatal("no Prepare gate was installed")
	}
	if err := spec.Prepare(); err != nil {
		t.Fatalf("a usable sidecar refused: %v", err)
	}
	reason = ReasonNotFound
	if err := spec.Prepare(); !errors.Is(err, ErrSidecarUnavailable) {
		t.Fatalf("err = %v, want the play to refuse with the sidecar reason", err)
	}
	// No locator means no gate, not a gate that always fails: a hand-built spec still plays.
	bare, err := Spec(sp, "cliairplay", Options{Identity: testIdentity()})
	if err != nil {
		t.Fatal(err)
	}
	if bare.Prepare != nil {
		t.Fatal("a spec with no locator gained a Prepare gate")
	}
}

func TestMetaCmd(t *testing.T) {
	spec, err := Spec(drivableSpeaker(), "cliairplay", Options{Identity: testIdentity()})
	if err != nil {
		t.Fatal(err)
	}
	got := spec.MetaCmd(zat.TrackMeta{Title: "航向", Artist: "某人", Album: "某碟", DurationMS: 213_500, TrackID: "tr-9"})
	joined := strings.Join(got, "|")
	for _, want := range []string{"TITLE=航向", "ARTIST=某人", "ALBUM=某碟", "DURATION=213", "ITEMID=tr-9", "ACTION=SENDMETA"} {
		if !strings.Contains(joined, want) {
			t.Errorf("metadata missing %q: %q", want, joined)
		}
	}
	// SENDMETA after a partial set is what stops half a card reaching the receiver's screen, and
	// an empty set must send nothing at all.
	if len(spec.MetaCmd(zat.TrackMeta{})) != 0 {
		t.Fatal("an empty metadata update was sent")
	}
	if partial := spec.MetaCmd(zat.TrackMeta{Title: "x"}); partial[len(partial)-1] != "ACTION=SENDMETA" {
		t.Fatalf("partial = %v", partial)
	}
}

func TestSessionEndRecognisesOnlyDeadSessions(t *testing.T) {
	fatal := []string{
		"[STATUS] idle_timeout",
		"[STATUS] standby_timeout",
		"[STATUS] receiver_closed",
		"[ERROR] code=connect_failed",
		"[STATUS] error code=pairing_required",
		"[ERROR] code=auth_failed",
		"[ERROR] anything at all",
	}
	for _, line := range fatal {
		if err := sessionEnd(line); err == nil {
			t.Errorf("%q did not end the session", line)
		} else if strings.Contains(err.Error(), "exited") {
			t.Errorf("%q reported a process exit instead of an actionable sentence: %v", line, err)
		}
	}
	// Acks and routine reports must not stop working playback: eof is our own stdin ending, and a
	// clock line arrives many times a second.
	for _, line := range []string{
		"[STATUS] started", "[STATUS] flushed", "[STATUS] eof", "[STATUS] playing",
		"[META] title=x", "clock 12345", "",
	} {
		if err := sessionEnd(line); err != nil {
			t.Errorf("%q ended a live session: %v", line, err)
		}
	}
}
