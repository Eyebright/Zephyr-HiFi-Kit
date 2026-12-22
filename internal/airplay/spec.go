package airplay

import (
	"crypto/md5"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"

	"hifihub/server/internal/localaudio"
	"hifihub/zat"
)

// Identity is how this server names itself as a sender.
//
// Both fields have to be stable across restarts for a different reason, and both are derived
// from one per-instance seed rather than stored: the DACP id is the identity an AirPlay 2 pairing
// is computed from, so a session that used a different one could not reuse a stored credential;
// the UDN is what a receiver shows in its own device list and logs. A seed that changed on
// upgrade would silently invalidate every pairing the operator completed.
type Identity struct {
	// DACP is the 16 hex character Digital Audio Control Protocol id.
	DACP string
	// UDN is the instance name the sender advertises, in uuid form.
	UDN string
	// ClientName is what the receiver displays as the playing app, at most 64 bytes.
	ClientName string
	// IfaceIP pins the sidecar's sockets to one local address (multi-homed host, Docker bridge).
	IfaceIP string
	// PublishIP is the address advertised to peers when it differs from the bind address.
	PublishIP string
}

// identitySalt keeps a derived id from ever colliding with a real device's own DACP id.
const identitySalt = "hifihub-airplay|"

// DeriveIdentity builds the sender identity from a stable per-instance seed, which the server
// takes from its discovery id. Nothing secret is in it: a DACP id identifies a sender, it does
// not authenticate one.
func DeriveIdentity(seed, clientName string) Identity {
	sum := md5.Sum([]byte(identitySalt + strings.TrimSpace(seed)))
	digest := hex.EncodeToString(sum[:])
	id := Identity{
		DACP:       digest[:16],
		UDN:        "uuid:" + uuidForm(digest),
		ClientName: cleanText(clientName, 64),
	}
	if id.ClientName == "" {
		id.ClientName = "Zephyr HiFi Kit"
	}
	return id
}

// uuidForm renders a 32-character hex digest as a uuid, with the version and variant nibbles set
// the way RFC 4122 requires. A receiver that validates the shape of a UDN is rare, but one that
// rejects it when the version nibble is not a hex digit it expects is not, and this costs three
// lines.
func uuidForm(digest string) string {
	if len(digest) < 32 {
		return ""
	}
	b := []byte(digest[:32])
	b[12] = '4' // version 4: derived from a hash, indistinguishable from random
	if n := hexNibble(b[16]); n >= 0 {
		b[16] = "89ab"[n&3] // variant 10xx
	}
	return string(b[0:8]) + "-" + string(b[8:12]) + "-" + string(b[12:16]) + "-" +
		string(b[16:20]) + "-" + string(b[20:32])
}

// hexNibble reads one hex character, returning -1 for anything else.
func hexNibble(c byte) int {
	switch {
	case c >= '0' && c <= '9':
		return int(c - '0')
	case c >= 'a' && c <= 'f':
		return int(c-'a') + 10
	case c >= 'A' && c <= 'F':
		return int(c-'A') + 10
	}
	return -1
}

// Credential is a stored pairing result.
type Credential struct {
	// Kind is "auth" (an AirPlay 2 HAP credential, passed as --auth) or "secret" (a legacy RAOP
	// pairing secret, passed as --secret).
	Kind string
	// Value is the hex material. It is a secret: it never goes to a client or a log.
	Value string
}

// Credential kinds. The two are not interchangeable — an AirPlay 2 pairing blob fed to --secret is an
// authentication failure, not a fallback — so the stored row carries which one it is rather than
// leaving the builder to guess from the length.
const (
	CredentialAuth   = "auth"
	CredentialSecret = "secret"
)

// Options are the per-speaker decisions a command line needs beyond the sighting.
type Options struct {
	// Identity names this sender.
	Identity Identity
	// Credential is the stored pairing result, if any.
	Credential Credential
	// Password is the receiver's AirPlay password, used for RAOP digest auth and as the
	// transient-pairing secret.
	Password string
	// Volume is the 0-100 level the session opens at; later changes go through the command pipe.
	Volume int
	// Debug raises the sidecar's verbosity for a session the operator is watching.
	Debug int
	// Sidecar re-resolves the binary and reports why it cannot be used, empty when the caller has
	// no locator to offer. It runs at session start rather than at registration because a spec can
	// sit in the output table for hours, and an install can be removed in that time.
	Sidecar func() (path, reason string)
}

// Spec builds the localaudio description of one speaker: the command line that starts it, the
// control lines that pause it, and what its reported status means.
//
// It returns an error rather than a half-built spec, because a registered spec is a device the
// console offers: an unusable one would show up as a speaker that refuses to play.
func Spec(sp Speaker, bin string, o Options) (localaudio.RemoteSpec, error) {
	if sp.ID == "" {
		return localaudio.RemoteSpec{}, localaudio.ErrRemoteInvalid
	}
	if !sp.Playable() {
		return localaudio.RemoteSpec{}, fmt.Errorf("airplay: 音箱 %s 当前无法驱动（%s）", sp.ID, sp.Reason)
	}
	if bin == "" {
		return localaudio.RemoteSpec{}, ErrSidecarUnavailable
	}
	id := o.Identity
	if id.DACP == "" && strings.TrimSpace(id.ClientName) == "" {
		return localaudio.RemoteSpec{}, fmt.Errorf("airplay: 缺少发送端标识")
	}
	address, port := sp.Address, sp.Port
	text, raop, compat := append([]string(nil), sp.Text...), sp.RAOP, sp.Compat
	credential, secret, password := Credential{}, "", ""
	switch o.Credential.Kind {
	case CredentialAuth:
		credential = o.Credential
	case CredentialSecret:
		secret = o.Credential.Value
	}
	password = cleanText(o.Password, 128)
	volume := clampVolume(o.Volume)
	debug := o.Debug

	spec := localaudio.RemoteSpec{
		ID:        sp.ID,
		Name:      sp.Name,
		Transport: Transport,
		Bin:       bin,
		Rate:      rateOr(sp.MaxRate),
		Args: func(fifo string, rate, channels int) []string {
			return streamArgs(streamRequest{
				fifo: fifo, address: address, port: port, rate: rate, channels: channels,
				volume: volume, debug: debug, identity: id, text: text, raop: raop, compat: compat,
				credential: credential, secret: secret, password: password,
			})
		},
		// One START at open, asked for immediately. The sink starts its process unpaused, so
		// this is also the resume-after-crash path: when the drain loop restarts a dead
		// sidecar it re-queues StartCmd, which is exactly the "reconnect and keep playing"
		// behaviour the play path otherwise has no way to ask for.
		StartCmd:  []string{"START_UNIX_MS=0", "ACTION=START"},
		PauseCmd:  []string{"ACTION=PAUSE"},
		ResumeCmd: []string{"ACTION=PLAY"},
		// A seek flushes in place and re-anchors the same live stream: no reconnect, and the
		// receiver does not have to tear its session down and build one again.
		FlushCmd: []string{"ACTION=FLUSH", "START_UNIX_MS=0", "ACTION=START"},
		// STOP is the terminal transport command and the sidecar exits 0 after it, which is what
		// lets a stopped speaker show "Not Playing" instead of dropping the session, and what
		// makes the sink's graceful close (write, then wait) finish in milliseconds.
		StopCmd: []string{"ACTION=STOP"},
		// The level belongs to the receiver: handing it over is why the sink stops scaling
		// samples, and the bit path stays intact on the way out.
		VolumeCmd: func(v int) string { return "VOLUME=" + strconv.Itoa(clampVolume(v)) },
		MetaCmd:   metaCmd,
		// A receiver that took over elsewhere, or whose idle park expired, ends the session by
		// itself and exits 0. Without this the pump would keep pacing audio into a dead pipe and
		// the console would say "playing" forever.
		// A receiver that took over elsewhere, or whose idle park expired, ends the session by
		// itself and exits 0. Without this the pump would keep pacing audio into a dead pipe and
		// the console would say "playing" forever.
		SessionEnd: sessionEnd,
	}
	// Prepare is the last gate before a process: the binary was found when this spec was built,
	// which may have been hours ago, and an install can be removed. Re-resolving here turns
	// "the sidecar is gone" into a play that refuses with the reason instead of an exec error the
	// operator reads as a speaker fault.
	locator := o.Sidecar
	if locator != nil {
		spec.Prepare = func() error {
			if _, reason := locator(); reason != "" {
				return ErrSidecarUnavailable
			}
			return nil
		}
	}
	return spec, nil
}

// rateOr is the sample-rate ceiling: the advertised one when there is one, the profile rate
// otherwise. A device row restored from an older database has no rate, and an empty ceiling
// would let the play path pick 192 kHz for a speaker that cannot take it.
func rateOr(maxRate int) int {
	if maxRate > 0 {
		return maxRate
	}
	return DefaultRate
}

// CompatModel is the sender class compatibility mode claims on the RAOP handshake. The
// literal matters: libraop keys its Apple-Challenge behaviour off this exact advertisement,
// and receivers that demand the challenge read the same word out of the ANNOUNCE.
const CompatModel = "AirPort"

// streamRequest is the resolved input of one command line, kept as a struct so the argument
// builder stays readable.
type streamRequest struct {
	fifo, address  string
	port           int
	rate, channels int
	volume         int
	debug          int
	identity       Identity
	text           []string
	raop           RAOPFields
	compat         bool
	credential     Credential
	secret         string
	password       string
}

// streamArgs assembles the cliairplay command line for one session.
//
// The shape is deliberate: everything this server knows from the browse is passed in, because
// the sidecar's route auto-selection reads the TXT records it is given and a route chosen from
// an empty record list is a guess. `--timing ntp` is the one place this release overrides the
// sidecar's own default: PTP needs the privileged UDP ports 319/320, which a service account
// does not have, and an NTP-timed route never selects the buffered stream, so the ceiling and
// the pacing stay the plain ones.
func streamArgs(r streamRequest) []string {
	rate := r.rate
	if rate <= 0 {
		rate = DefaultRate
	}
	channels := r.channels
	if channels <= 0 {
		channels = DefaultChannels
	}
	args := []string{
		"--cmdpipe", r.fifo,
		"--port", strconv.Itoa(r.port),
		"--samplerate", strconv.Itoa(rate),
		"--bitdepth", "16",
		"--channels", strconv.Itoa(channels),
		"--protocol", "auto",
		"--timing", "ntp",
		"--volume", strconv.Itoa(r.volume),
	}
	if name := cleanText(r.identity.ClientName, 64); name != "" {
		args = append(args, "--client-name", name)
	}
	if r.identity.DACP != "" {
		args = append(args, "--dacp", r.identity.DACP)
	}
	if r.identity.UDN != "" {
		args = append(args, "--udn", r.identity.UDN)
	}
	if ip := cleanText(r.identity.IfaceIP, 45); ip != "" {
		args = append(args, "--if", ip)
	}
	if ip := cleanText(r.identity.PublishIP, 45); ip != "" {
		args = append(args, "--publish-ip", ip)
	}
	if r.debug > 0 {
		args = append(args, "--debug", strconv.Itoa(r.debug))
	}
	// Pairing material outranks a password: a receiver we have paired with does not need one,
	// and passing both would let the session pick whichever route happens to match first.
	switch {
	case r.credential.Kind == CredentialAuth && r.credential.Value != "":
		args = append(args, "--auth", r.credential.Value)
	case r.secret != "":
		args = append(args, "--secret", r.secret)
	case r.password != "":
		args = append(args, "--password", r.password)
	}
	// The legacy fields go by name because they decide the RAOP handshake: the encryption types
	// and codec list the receiver actually accepted, and its public key.
	//
	// Compatibility mode rewrites two of them. libraop only puts an Apple-Challenge header on
	// the ANNOUNCE when the session is encrypted and the sender presents as an AirPort-class
	// device, and some third-party receivers refuse an ANNOUNCE without that header at all —
	// the switch is the operator's answer to that gate. The model string therefore overrides
	// whatever the receiver advertised, while et/md/pk/pw/cn stay the device's own. An AirPlay 2
	// credential never reads this part of the command line, so the flag stays inert there.
	compat := r.compat && r.credential.Kind != CredentialAuth
	for _, pair := range []struct{ flag, value string }{
		{"--et", r.raop.ET}, {"--md", r.raop.MD}, {"--am", r.raop.AM},
		{"--pk", r.raop.PK}, {"--pw", r.raop.PW}, {"--cn", r.raop.CN},
	} {
		if compat && pair.flag == "--am" {
			args = append(args, pair.flag, CompatModel)
			continue
		}
		if v := cleanText(pair.value, 512); v != "" {
			args = append(args, pair.flag, v)
		}
	}
	if compat {
		args = append(args, "--encrypt")
	}
	// The AirPlay 2 feature record is what `auto` reads. One --txt per pair keeps the command
	// line readable in a log and avoids depending on how the binary splits a single argument.
	for _, pair := range r.text {
		if v := cleanText(pair, 256); v != "" && strings.Contains(v, "=") {
			args = append(args, "--txt", v)
		}
	}
	// The address is positional and last: a getopt-style parser stops at the first non-option,
	// so putting it here keeps every flag above parseable whichever way the binary reads them.
	return append(args, r.address)
}

// metaCmd renders one now-playing update. cliairplay takes the fields and then a single
// SENDMETA, so a partial set never appears on the receiver's screen.
func metaCmd(meta zat.TrackMeta) []string {
	out := make([]string, 0, 6)
	add := func(key, value string) {
		if value = cleanText(value, 256); value != "" {
			out = append(out, key+"="+value)
		}
	}
	add("TITLE", meta.Title)
	add("ARTIST", meta.Artist)
	add("ALBUM", meta.Album)
	if meta.DurationMS > 0 {
		out = append(out, "DURATION="+strconv.Itoa(meta.DurationMS/1000))
	}
	// A stable per-track id is what lets a receiver keep its now-playing card instead of
	// redrawing it, and the library track id is the only stable one this server has.
	add("ITEMID", meta.TrackID)
	if len(out) == 0 {
		return nil
	}
	return append(out, "ACTION=SENDMETA")
}

// endSignals are the lines that mean the speaker is no longer playing us: an idle park that
// expired, a receiver that closed the session, a connection that never came up. Each maps to a
// sentence an operator can act on, because "the process exited" is not one.
var endSignals = []struct {
	needle string
	msg    string
}{
	{"[STATUS] idle_timeout", "音箱结束会话（空闲超时），请重新播放"},
	{"[STATUS] standby_timeout", "音箱从待机返回后未继续，请重新播放"},
	{"[STATUS] receiver_closed", "音箱关闭了本次会话，可能被其他设备接管"},
	{"code=connect_failed", "无法连接音箱，请确认它与服务端在同一网络"},
	{"code=pairing_required", "音箱要求配对，请在播放设备管理中完成配对"},
	{"code=auth_failed", "音箱拒绝了配对凭据，请重新配对"},
	{"[STATUS] error", "音箱返回错误，会话已结束"},
	{"[ERROR]", "音箱返回错误，会话已结束"},
}

// sessionEnd turns one reported line into a session-ending failure, or nil.
//
// It is deliberately narrow. `[STATUS] eof` means our own stdin ended, `[STATUS] started` and
// `flushed` are acks, and a metadata or clock line is routine: treating any of those as fatal
// would stop playback that is working.
func sessionEnd(line string) error {
	if !strings.HasPrefix(line, "[ERROR]") && !strings.Contains(line, "[STATUS]") {
		return nil
	}
	for _, sig := range endSignals {
		if strings.Contains(line, sig.needle) {
			return fmt.Errorf("%s", sig.msg)
		}
	}
	return nil
}

// clampVolume keeps a level inside the range the sidecar accepts. The play path clamps too, and
// a second clamp here is what makes a hand-built spec from a test or a restored row safe.
func clampVolume(v int) int {
	if v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}
