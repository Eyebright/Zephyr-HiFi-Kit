// Package airplay finds AirPlay speakers on the LAN and describes how this server can
// drive one of them.
//
// It is the discovery half of an output path that mirrors DLNA: SSDP finds renderers,
// this browses mDNS. The playback half is deliberately not a new mechanism either — a
// speaker becomes one more output of the machine running the server, fed through
// internal/localaudio by a sidecar process (cliairplay) that speaks AirPlay and reads raw
// PCM on its standard input. That is why this package produces a localaudio.RemoteSpec and
// nothing that touches a ZAT session: the pacing, the buffer ceiling and the position clock
// already exist and already work for a sound card.
//
// Nothing here decides whether a speaker may be played through. Discovery registers what it
// sees as switched off, exactly like a USB DAC that was just plugged in, and the operator's
// 播放设备管理 switch is the only thing that makes one pushable.
package airplay

import (
	"net"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Transport is the value stored on the device row, and the badge the console shows. It
// names how the server reaches the output, not what the box is called.
const Transport = "airplay"

// idPrefix keeps AirPlay device ids out of the ALSA name space. A device id ends up in
// command lines and in stored device keys, so it is namespaced rather than taken from
// anything the LAN advertises freely.
const idPrefix = "airplay:"

// IsSpeakerID reports whether a device id belongs to the AirPlay name space. The prefix is
// what keeps a speaker's id from ever colliding with an ALSA card name in the shared device
// table, and callers use it to tell a network speaker apart from one of the host's own
// sound cards.
func IsSpeakerID(id string) bool { return strings.HasPrefix(id, idPrefix) }

// DefaultRate is the one sample rate this release feeds a speaker. RAOP negotiates its
// format in the ANNOUNCE request and 44100/16/stereo is the profile every receiver in the
// field accepts; it is also cliairplay's own default. Anything richer is a per-device
// capability question this release does not open, and naming one rate here is what lets
// the play path resample to it instead of discovering the ceiling at the speaker.
const DefaultRate = 44100

// DefaultChannels, for the same reason.
const DefaultChannels = 2

// Reasons a found speaker cannot be driven. They are what the console shows in place of a
// switch, so each has to name a fix rather than a failure.
const (
	// ReasonNoStream says the advertisement never resolved to a port this server could
	// feed audio to — no address, no stream service, or a service that only names a
	// device that is no longer there.
	ReasonNoStream = "no_stream"
)

// macPattern is what a RAOP instance label puts before the '@': six hex bytes, usually
// upper case, with no separators.
var macPattern = regexp.MustCompile(`^[0-9A-Fa-f]{12}$`)

// RAOPFields are the _raop._txt fields cliairplay asks for by name. They are kept apart
// from the generic TXT list because a legacy receiver's route decision is made from these
// six alone, and a value that arrives split over several character strings is already
// rejoined by the parser.
type RAOPFields struct {
	// ET lists the encryption types the receiver accepts, CN the codecs, PW the password
	// flag. AM and MD name the device model, PK carries its public key.
	ET string
	MD string
	AM string
	PK string
	PW string
	CN string
}

// ToFields is the reverse of Pairs: a stored RAOP record becomes the struct the sidecar
// arguments are built from. Unknown keys are ignored rather than kept, because the only
// reader of this column asks for these six by name.
func (r RAOPFields) ToPairs() []string {
	out := make([]string, 0, 6)
	for _, f := range []struct{ key, value string }{
		{"et", r.ET}, {"md", r.MD}, {"am", r.AM}, {"pk", r.PK}, {"pw", r.PW}, {"cn", r.CN},
	} {
		if f.value != "" {
			out = append(out, f.key+"="+f.value)
		}
	}
	return out
}

// RAOPFromPairs reads back what ToFields wrote, and the same shape a live TXT record has, so
// one decoder serves both the registry and a browse answer.
func RAOPFromPairs(pairs []string) RAOPFields {
	var out RAOPFields
	for _, f := range PairValues(pairs) {
		switch f.Key {
		case "et":
			out.ET = f.Value
		case "md":
			out.MD = f.Value
		case "am":
			out.AM = f.Value
		case "pk":
			out.PK = f.Value
		case "pw":
			out.PW = f.Value
		case "cn":
			out.CN = f.Value
		}
	}
	return out
}

// pairSeparator joins stored "k=v" pairs. A newline cannot appear inside a stored value —
// cleanText strips control characters off anything the LAN advertises — so this needs no
// escaping, which is the whole reason the column is one text field rather than JSON.
const pairSeparator = "\n"

// EncodePairs renders a pair list for a TEXT column; an empty list stores as empty.
func EncodePairs(pairs []string) string { return strings.Join(pairs, pairSeparator) }

// DecodePairs reverses EncodePairs.
func DecodePairs(stored string) []string {
	if strings.TrimSpace(stored) == "" {
		return nil
	}
	out := make([]string, 0, strings.Count(stored, pairSeparator)+1)
	for _, line := range strings.Split(stored, pairSeparator) {
		if line = strings.TrimSpace(line); line != "" {
			out = append(out, line)
		}
	}
	return out
}

// PairValues splits a stored or advertised pair list into lowercase keys with their values,
// skipping anything that is not a pair.
func PairValues(pairs []string) []struct{ Key, Value string } {
	out := make([]struct{ Key, Value string }, 0, len(pairs))
	for _, p := range pairs {
		key, value, ok := strings.Cut(p, "=")
		if !ok {
			continue
		}
		key = strings.ToLower(strings.TrimSpace(key))
		if key == "" {
			continue
		}
		out = append(out, struct{ Key, Value string }{key, strings.TrimSpace(value)})
	}
	return out
}

// Speaker is one AirPlay output this server has seen, in the shape both the registry and
// the sidecar need.
type Speaker struct {
	// ID is the stable device id, "airplay:<mac>". It is the hw value of the device row,
	// so a speaker's queue, volume and activation survive a reboot and an address change.
	ID string `json:"id"`
	// Name is what the receiver advertises itself as.
	Name string `json:"name"`
	// Address and Port are what the sidecar dials. Both are sightings: a DHCP lease moves,
	// and the next browse pass rewrites them.
	Address string `json:"address"`
	Port    int    `json:"port"`
	Host    string `json:"host,omitempty"`
	// Model is the advertised hardware string, shown in the console and the clue a device
	// problem is usually resolved with.
	Model string `json:"model,omitempty"`
	// AirPlay2 records that the speaker also advertised _airplay._tcp. It changes nothing
	// about how audio is fed — the sidecar picks the route — but it is what the console can
	// honestly say about the device.
	AirPlay2 bool `json:"airplay2,omitempty"`
	// Text is the _airplay._tcp key/value list, handed to the sidecar so its route
	// auto-selection has the receiver's own features to read.
	Text []string `json:"-"`
	// RAOP carries the legacy stream fields.
	RAOP RAOPFields `json:"-"`
	// Compat is the operator's RAOP compatibility-mode switch, carried in from the stored
	// row by SpecSpeaker. It is not something a LAN advertisement can say, so it is never
	// read off the wire — json:"-" keeps it out of any listing that serialises a sighting —
	// and only the legacy RAOP arguments of the command line consult it.
	Compat bool `json:"-"`
	// MaxRate is the ceiling the play path negotiates against. It is DefaultRate today
	// because that is the only rate this release feeds.
	MaxRate int `json:"max_rate,omitempty"`
	// Formats is what the device row advertises, and the reason a 24-bit or DSD track goes
	// through the decoder rather than being refused: this path only ever emits S16LE PCM.
	Formats []string `json:"formats,omitempty"`
	// Reason is empty when the speaker can be driven, and one of the Reason* values
	// otherwise.
	Reason string `json:"reason,omitempty"`
	// Secured records that the receiver asked for a passcode (RAOP "pw=1"). It is a flag
	// rather than a reason because a passcode is something the operator can supply: refusing
	// to list the speaker would leave them with no place to type it, and a session that fails
	// on the first ANNOUNCE is a worse answer than a listed device asking for its password.
	Secured bool `json:"secured,omitempty"`
	// DiscoveredAt and ExpiresAt bound the candidate list. A speaker that stops answering
	// leaves that list rather than losing its registered row.
	DiscoveredAt int64 `json:"discovered_at"`
	ExpiresAt    int64 `json:"expires_at"`
}

// Playable reports whether this sighting can become an output. A speaker that cannot is
// still worth listing, because "found, but it cannot be driven" is an answer; registering
// it would offer an output that refuses to open.
func (s Speaker) Playable() bool { return s.Reason == "" && s.Address != "" && s.Port > 0 }

// DeviceKey is the queue and DSP key of a speaker hosted by this server. The host node owns
// the row because the sidecar runs there, so the key is the host node's plus the speaker id
// — which is what survives a reboot.
func (s Speaker) DeviceKey(nodeID string) string { return nodeID + "::" + s.ID }

// advertisement is one mDNS answer about one service type, flattened.
type advertisement struct {
	id   string // the DNS instance label
	name string
	host string
	ip   net.IP
	port int
	text map[string]string
}

// entryView is the browse answer this package reads. Naming the fields instead of taking an
// mdns.Entry keeps the parsers testable without building a DNS packet.
type entryView struct {
	Instance string
	Host     string
	Addr     net.IP
	Port     int
	Text     []string
}

// parseEntry flattens one browse answer. A RAOP instance label carries both the device
// identity and the display name ("<MAC>@<name>"); an AirPlay 2 instance label is just the
// name, so the two service types are read differently here rather than by the caller.
func parseEntry(serviceType string, e entryView) advertisement {
	ad := advertisement{
		id:   strings.TrimSpace(e.Instance),
		host: strings.ToLower(strings.TrimSpace(e.Host)),
		ip:   e.Addr,
		port: e.Port,
		text: parseTXT(e.Text),
	}
	ad.name = ad.id
	if serviceType == ServiceRAOP {
		if before, after, ok := strings.Cut(ad.id, "@"); ok && macPattern.MatchString(before) {
			ad.name = strings.TrimSpace(after)
		}
	}
	if ad.name == "" {
		ad.name = ad.host
	}
	return ad
}

// speaker builds the value the registry stores out of the sightings this pass produced for
// one device. Either half may be missing: a legacy receiver advertises only _raop._tcp and
// a recent Apple or third-party device advertises both, and the same box is often seen
// twice in one pass because the two services answer with different addresses.
func speaker(raop, ap *advertisement) Speaker {
	out := Speaker{MaxRate: DefaultRate, Formats: []string{"pcm_s16le"}, AirPlay2: ap != nil}
	if id, _ := identity(raop, ap); id != "" {
		// The id doubles as the device row's hw value; the MAC it usually carries is already
		// readable from it, and where no MAC was advertised the host label is what stayed
		// stable across the address change that matters.
		out.ID = id
	}
	name, model := "", ""
	if raop != nil {
		name = raop.name
		model = firstNonEmpty(raop.text["am"], raop.text["md"])
		out.RAOP = RAOPFields{
			ET: raop.text["et"], MD: raop.text["md"], AM: raop.text["am"],
			PK: raop.text["pk"], PW: raop.text["pw"], CN: raop.text["cn"],
		}
		out.Host = qualify(raop.host)
		if ip := raop.ip; ip != nil {
			out.Address = ip.String()
		}
		// The legacy port is the RAOP RTSP port. A receiver that defaults it leaves the SRV
		// answer as the only place the number exists.
		if raop.port > 0 {
			out.Port = raop.port
		}
	}
	if ap != nil {
		if name == "" {
			name = ap.name
		}
		if model == "" {
			model = ap.text["model"]
		}
		out.Host = firstNonEmpty(qualify(ap.host), out.Host)
		if out.Address == "" && ap.ip != nil {
			out.Address = ap.ip.String()
		}
		// An AirPlay 2 service is dialled on its own port, and cliairplay's route
		// auto-selection then decides between the native flow and the RAOP-compatible one.
		// Preferring it over the RAOP port is what gives a modern receiver its real route.
		if ap.port > 0 {
			out.Port = ap.port
		}
		out.Text = txtPairs(ap.text)
	}
	out.Name = cleanText(firstNonEmpty(name, model, out.Host, out.ID), 64)
	out.Model = cleanText(model, 48)
	// Only the legacy record states the password requirement, and "1" is the value receivers
	// use; anything else — including a receiver that omits pw — is treated as open, because
	// the attempt either works or reports a passcode error the console can then explain.
	out.Secured = raop != nil && strings.TrimSpace(raop.text["pw"]) == "1"
	out.Reason = undrivable(raop, ap, out)
	return out
}

// undrivable is the one judgement this package makes about a device: whether feeding it
// PCM could work at all. It refuses on what the receiver itself said (a port nobody resolved)
// and on nothing else — encryption type, codec list, feature bits and a demanded passcode are
// the sidecar's and the operator's to handle, and a discovery loop that guessed about them
// would hide speakers that in fact play.
func undrivable(raop, ap *advertisement, s Speaker) string {
	switch {
	case s.Address == "" || s.Port <= 0:
		return ReasonNoStream
	case ap == nil && raop == nil:
		return ReasonNoStream
	}
	return ""
}

// qualify puts the .local suffix back on a host label the browser stripped.
func qualify(host string) string {
	if host == "" || strings.HasSuffix(host, ".local") {
		return host
	}
	return host + ".local"
}

// firstNonEmpty picks the first usable value.
func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// parseTXT flattens raw TXT character-strings into keys.
//
// A value longer than 255 bytes is legally split over more than one character string, and
// a public key is exactly that long, so a string with no '=' continues the previous pair
// instead of being dropped. Anything that is not a key/value pair is ignored: a receiver
// may pad its record, and guessing at the padding only invents capabilities.
func parseTXT(texts []string) map[string]string {
	out := map[string]string{}
	last := ""
	for _, raw := range texts {
		s := strings.TrimSpace(raw)
		if s == "" {
			continue
		}
		if key, value, ok := strings.Cut(s, "="); ok && isTXTKey(key) {
			last = strings.ToLower(strings.TrimSpace(key))
			out[last] = strings.TrimSpace(value)
			continue
		}
		if last != "" {
			out[last] += strings.TrimSpace(raw)
		}
	}
	return out
}

// isTXTKey rejects anything that is not a plausible DNS-SD key. Requiring the short
// alphanumeric-plus-dash form is what keeps a continuation chunk that happens to contain an
// '=' from being read as a new key.
func isTXTKey(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" || len(s) > 32 {
		return false
	}
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-' {
			continue
		}
		return false
	}
	return true
}

// txtPairs renders a parsed TXT map back to the "k=v" list cliairplay takes, sorted by key
// so two passes that saw the same device produce the same command line.
func txtPairs(text map[string]string) []string {
	if len(text) == 0 {
		return nil
	}
	keys := make([]string, 0, len(text))
	for k := range text {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		v := cleanText(text[k], 256)
		if v == "" {
			continue
		}
		out = append(out, k+"="+v)
	}
	return out
}

// identity picks the stable id out of a sighting.
//
// A RAOP instance label is required to begin with the device's MAC in hex, which is the
// only identifier on the wire that survives a reboot, a DHCP lease, and a firmware update.
// An AirPlay 2-only device need not advertise that label, so its `deviceid` TXT field is
// used, then the mDNS host label when it has the "<mm><MAC>.local" shape Apple uses. A
// device that names none of those is identified by its host: not perfect (a renamed host
// reads as a new device) but stable across the address change that matters, and never an
// arbitrary string from the LAN.
func identity(raop, ap *advertisement) (id, mac string) {
	if raop != nil {
		if before, _, ok := strings.Cut(raop.id, "@"); ok && macPattern.MatchString(before) {
			mac = normalizeMAC(before)
			return idPrefix + mac, mac
		}
	}
	for _, ad := range []*advertisement{ap, raop} {
		if ad == nil {
			continue
		}
		if m := macFromAny(ad.text["deviceid"]); m != "" {
			return idPrefix + m, m
		}
	}
	for _, ad := range []*advertisement{ap, raop} {
		if ad == nil {
			continue
		}
		if m := macFromHost(ad.host); m != "" {
			return idPrefix + m, m
		}
	}
	host := ""
	if ap != nil {
		host = ap.host
	} else if raop != nil {
		host = raop.host
	}
	if host == "" {
		return "", ""
	}
	return idPrefix + sanitizeLabel(host), host
}

// normalizeMAC turns "000ABC123456" into "00:0a:bc:12:34:56".
func normalizeMAC(hex string) string {
	hex = strings.ToLower(strings.TrimSpace(hex))
	if len(hex) != 12 {
		return ""
	}
	parts := make([]string, 6)
	for i := range parts {
		parts[i] = hex[i*2 : i*2+2]
	}
	return strings.Join(parts, ":")
}

// macFromAny accepts either separator style a receiver may use in a TXT field.
func macFromAny(v string) string {
	v = strings.TrimSpace(v)
	if strings.Contains(v, ":") {
		return normalizeMAC(strings.ReplaceAll(v, ":", ""))
	}
	if macPattern.MatchString(v) {
		return normalizeMAC(v)
	}
	return ""
}

// macFromHost reads the MAC out of an Apple-style mDNS host label ("mm000abc123456").
func macFromHost(host string) string {
	label := strings.ToLower(strings.TrimSpace(strings.TrimSuffix(host, ".local")))
	if !strings.HasPrefix(label, "mm") {
		return ""
	}
	tail := strings.TrimPrefix(label, "mm")
	if !macPattern.MatchString(tail) {
		return ""
	}
	return normalizeMAC(tail)
}

// sanitizeLabel keeps a host label inside the device-id character set. It is only reached
// for a device with no MAC anywhere, and it is what stops a LAN name from becoming a
// database key with separators in it.
func sanitizeLabel(host string) string {
	label := strings.ToLower(strings.TrimSpace(strings.TrimSuffix(host, ".local")))
	var b strings.Builder
	for _, r := range label {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == '-' || r == '_' || r == '.':
			b.WriteRune('_')
		}
		if b.Len() >= 48 {
			break
		}
	}
	return b.String()
}

// cleanText bounds a string a receiver advertised before it reaches a display, a command
// line, or a database column. Control characters go because the sidecar's control pipe is
// newline-framed, and the length is capped because a speaker may advertise anything.
//
// The cap is in bytes and it is exact: cutting mid-rune would send a Chinese speaker name to a
// receiver as mojibake, and a truncated tail byte is what the operator ends up reading.
func cleanText(s string, max int) string {
	s = strings.TrimSpace(s)
	if max <= 0 {
		return ""
	}
	var b strings.Builder
	for _, r := range s {
		if unicode.IsControl(r) {
			continue
		}
		b.WriteRune(r)
		if b.Len() >= max {
			break
		}
	}
	out := b.String()
	if len(out) > max {
		out = out[:max]
		// Drop whatever incomplete sequence the byte cut left behind, newest byte first.
		for len(out) > 0 {
			if r, size := utf8.DecodeLastRuneInString(out); r == utf8.RuneError && size <= 1 {
				out = out[:len(out)-1]
				continue
			}
			break
		}
	}
	return out
}
