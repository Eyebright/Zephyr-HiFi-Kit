package zatserver

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"hifihub/server/internal/airplay"
	"hifihub/server/internal/localaudio"
	"hifihub/server/internal/node"
)

// AirPlayConfig is what EnableAirPlay needs, assembled by the process that owns the configuration so
// this package does not import it.
type AirPlayConfig struct {
	// Interval is the browse period; zero takes airplay.DefaultInterval.
	Interval time.Duration
	// IgnorePath is where dismissed speakers are persisted, beside the database, so a speaker an
	// operator hid on the LAN does not come back on the next restart.
	IgnorePath string
	// Sidecar is an explicit binary path or name (HIFIHUB_CLIAIRPLAY); empty means search.
	Sidecar string
	// SidecarDir is searched before PATH — the directory holding the server executable, because a
	// release bundle ships the two together.
	SidecarDir string
	// IdentitySeed is the per-instance id the sender's DACP and UDN are derived from. A receiver
	// pairs with a sender, not with a process, so these two have to come back identical after a
	// restart or every reboot asks for a new pairing.
	IdentitySeed string
	// ClientName is what the receiver displays as the sender.
	ClientName string
	// IfaceIP and PublishIP pin the sidecar to one interface, for a host whose route to its
	// speakers is not the one a lookup would guess.
	IfaceIP   string
	PublishIP string
	// Debug raises the sidecar's verbosity for a session being watched.
	Debug int
}

// EnableAirPlay wires the DNS-SD browse loop to the device registry and publishes the speakers the
// operator has switched on as outputs of this machine.
//
// AirPlay support is Linux-only, and that is a property of the sidecar rather than a choice: cliairplay
// publishes Linux binaries. On any other platform this call reports the reason and starts nothing, which
// is what lets the console say "仅 Linux 支持" instead of showing a switch that cannot do anything.
func (s *Server) EnableAirPlay(cfg AirPlayConfig) (*airplay.Service, error) {
	if !localaudio.RemoteSupported {
		// The reason the console shows, not "binary not found": there is no binary for this platform
		// to find, and an operator who reads the second one installs a package that does not exist.
		probe := airplay.NewSidecar("", "").Resolve(context.Background())
		return nil, fmt.Errorf("%w：%s", airplay.ErrSidecarUnavailable, probe.Detail)
	}
	seed := strings.TrimSpace(cfg.IdentitySeed)
	if seed == "" {
		// An instance without a persisted id still needs a sender identity that survives a restart,
		// and the host node's row is the only other stable per-installation value there is.
		if host, err := s.nodes.Host(); err == nil && host.NodeID != "" {
			seed = host.NodeID
		}
	}
	sidecar := airplay.NewSidecar(cfg.Sidecar, cfg.SidecarDir)
	identity := airplay.DeriveIdentity(seed, cfg.ClientName)
	identity.IfaceIP = strings.TrimSpace(cfg.IfaceIP)
	identity.PublishIP = strings.TrimSpace(cfg.PublishIP)
	svc, err := airplay.New(cfg.Interval, cfg.IgnorePath, airplayRegistry{srv: s})
	if err != nil {
		return nil, err
	}
	svc.SetOnChange(s.nodes.NotifyChanges)
	svc.SetSidecar(func() (string, string) {
		p := sidecar.Resolve(context.Background())
		if p.Usable() {
			return p.Path, ""
		}
		return "", p.Reason
	})
	pairer := airplay.NewPairer(sidecar, func() airplay.Identity { return identity })
	pairer.SetCredentialStore(s.saveAirPlayCredential)
	s.airplayMu.Lock()
	s.airplaySvc = svc
	s.airplaySidecar = sidecar
	s.airplayPairer = pairer
	s.airplayIdentity = identity
	s.airplayDebug = cfg.Debug
	if s.airplaySpecs == nil {
		s.airplaySpecs = map[string]string{}
	}
	s.airplayMu.Unlock()
	// A host with no sound card player never registered the in-process endpoint, and every AirPlay
	// session is fed through it. Without this, an AirPlay-only machine — a Raspberry Pi with no
	// local output at all — would register speakers that can never be selected.
	if !s.LocalAudioAvailable() {
		s.registerLocalAudio(localaudio.New)
	}
	s.SyncAirPlaySpeakers()
	return svc, nil
}

// AirPlay returns the browse loop, or nil when the feature is off or unsupported.
func (s *Server) AirPlay() *airplay.Service {
	s.airplayMu.Lock()
	defer s.airplayMu.Unlock()
	return s.airplaySvc
}

// AirPlayPairer returns the pairing runner, nil when AirPlay is off.
func (s *Server) AirPlayPairer() *airplay.Pairer {
	s.airplayMu.Lock()
	defer s.airplayMu.Unlock()
	return s.airplayPairer
}

// AirPlayProbe answers "could this machine drive a speaker right now", with the code the console maps
// to its own wording and the sentence a log line carries.
//
// The platform is answered before the configuration: a Windows server has no sidecar to find whatever
// the switch says, and "AirPlay 未启用" would send an operator looking for a setting that cannot help
// them. An unconfigured Sidecar answers that without touching the filesystem.
func (s *Server) AirPlayProbe() airplay.Probe {
	s.airplayMu.Lock()
	sidecar, enabled := s.airplaySidecar, s.airplaySvc != nil
	s.airplayMu.Unlock()
	if !localaudio.RemoteSupported {
		return airplay.NewSidecar("", "").Resolve(context.Background())
	}
	if !enabled || sidecar == nil {
		return airplay.Probe{Reason: airplay.ReasonDisabled, Detail: "服务端未启用 AirPlay 输出"}
	}
	return sidecar.Resolve(context.Background())
}

// AirPlayIdentity is the sender identity every session of this server uses.
func (s *Server) AirPlayIdentity() airplay.Identity {
	s.airplayMu.Lock()
	defer s.airplayMu.Unlock()
	return s.airplayIdentity
}

// saveAirPlayCredential is the pairing loop's write-back. A credential that arrives for a speaker the
// operator removed in the meantime is not an error worth failing the job over — the pairing printed it,
// and the row it belonged to is gone.
func (s *Server) saveAirPlayCredential(id, kind, credential string) error {
	err := s.nodes.SetAirPlayCredential(id, kind, credential)
	if errors.Is(err, node.ErrNotAirPlay) {
		slog.Info("airplay pairing discarded", "speaker", id)
		return nil
	}
	if err != nil {
		return err
	}
	// The credential is part of the command line a session is built from, so a speaker that was already
	// switched on has to be re-derived here: without this the pairing changes nothing until the next
	// browse pass or the next toggle, and the first play after a pairing keeps failing on auth.
	if sp, ok := s.nodes.FindAirPlay(id); ok {
		s.SyncAirPlay(sp)
	}
	return nil
}

// airplayRegistry is the browse loop's view of the device registry, the same shape the DLNA loop uses.
type airplayRegistry struct {
	srv *Server
}

func (a airplayRegistry) Registered(id string) bool {
	return a.srv.nodes.AirPlayRegistered(id)
}

// Register puts one discovered speaker in the registry as a switched-off output. It does not make the
// device playable: that is the operator's switch in 播放设备管理, and every push path checks it. Discovery
// may therefore browse on its own without this server having decided anything about a neighbour's
// speaker.
func (a airplayRegistry) Register(sp airplay.Speaker) error {
	return a.srv.nodes.RegisterAirPlay(sp)
}

// Remove deletes a dismissed speaker's rows and its output. A speaker this server never registered is
// not an error: the console dismisses candidates from the browse list too.
func (a airplayRegistry) Remove(id string) error {
	err := a.srv.nodes.RemoveAirPlay(id)
	if err != nil && !errors.Is(err, node.ErrNotAirPlay) {
		return err
	}
	a.srv.ForgetAirPlay(id)
	return nil
}

// Presence records that a registered speaker answered, and re-publishes it: a speaker that moved is the
// same device at a new address, and the command line a session gets has to name the address the receiver
// is answering on now.
func (a airplayRegistry) Presence(sp airplay.Speaker) error {
	if err := a.srv.nodes.AirPlayPresence(sp); err != nil {
		return err
	}
	fresh, ok := a.srv.nodes.FindAirPlay(sp.ID)
	if !ok {
		return nil
	}
	a.srv.SyncAirPlay(fresh)
	return nil
}

// syncHostOutputs re-reads what the server's own machine can play through, which is the step that turns
// a remote output the audio layer just gained or lost into a device the host node lists. The hotplug
// watch reaches the same state on its own within a tick, but an operator who has just moved a switch
// should not watch the picker answer with a device that is not there yet — and a play request arriving
// in that window is refused with "this machine does not report that output", which sends them looking
// for a speaker that is already switched on.
func (s *Server) syncHostOutputs() {
	if e := s.endpoint(node.LocalNodeID); e != nil && e.local != nil {
		s.syncLocalDevices(e)
	}
}

// SyncAirPlaySpeakers re-derives the host's AirPlay outputs from the registry, which is what applies a
// switch the operator just moved and what publishes speakers registered before this process started.
func (s *Server) SyncAirPlaySpeakers() {
	list, err := s.nodes.ListAirPlay()
	if err != nil {
		slog.Warn("airplay load speakers", "err", err)
		return
	}
	changed := false
	for _, sp := range list {
		if s.syncAirPlay(sp) {
			changed = true
		}
	}
	// A speaker that left the registry — forgotten from the console, or removed with its whole
	// library — has no row left to sync, so the output table is trimmed by what is still registered
	// rather than by what the loop remembered.
	keep := make(map[string]bool, len(list))
	for _, sp := range list {
		keep[sp.HW] = true
	}
	s.airplayMu.Lock()
	for hw := range s.airplaySpecs {
		if !keep[hw] {
			localaudio.UnregisterRemote(hw)
			delete(s.airplaySpecs, hw)
			changed = true
		}
	}
	s.airplayMu.Unlock()
	if changed {
		s.syncHostOutputs()
		s.nodes.NotifyChanges()
	}
}

// SyncAirPlay makes one speaker playable while it is switched on, without disturbing what it is doing:
// a speaker that changed address mid-play keeps its session, because the process already running holds
// the address it was dialled at. A speaker switched off loses its output immediately — see syncAirPlay.
func (s *Server) SyncAirPlay(sp node.AirPlaySpeaker) {
	if s.syncAirPlay(sp) {
		s.syncHostOutputs()
		s.nodes.NotifyChanges()
	}
}

func (s *Server) syncAirPlay(sp node.AirPlaySpeaker) bool {
	s.airplayMu.Lock()
	defer s.airplayMu.Unlock()
	if s.airplaySpecs == nil {
		s.airplaySpecs = map[string]string{}
	}
	if !sp.Enabled || !sp.Playable() {
		// The 播放设备管理 switch is the only thing that makes an output pushable, and the registered
		// spec is what makes a speaker selectable at all. Discovery registers speakers nobody asked
		// about, so an unswitched device keeps its rows and gets no output; one switched off mid-play
		// loses it too, because a speaker that keeps singing after its switch went down is the bug the
		// whole gate exists to prevent.
		if _, ok := s.airplaySpecs[sp.HW]; !ok {
			return false
		}
		localaudio.UnregisterRemote(sp.HW)
		delete(s.airplaySpecs, sp.HW)
		return true
	}
	probe := airplay.Probe{}
	if s.airplaySidecar != nil {
		probe = s.airplaySidecar.Resolve(context.Background())
	}
	if !probe.Usable() {
		// No binary, or one this build will not run. The speaker stays registered and listed with the
		// reason the console already has; offering it as an output would turn a missing install into a
		// play request that fails somewhere the operator cannot see.
		if _, ok := s.airplaySpecs[sp.HW]; !ok {
			return false
		}
		localaudio.UnregisterRemote(sp.HW)
		delete(s.airplaySpecs, sp.HW)
		return true
	}
	credential, password, err := s.nodes.AirPlaySecrets(sp.HW)
	if err != nil {
		// An unreadable credential is the operator's to fix, and the play path is where they find out:
		// the output stays registered, and starting a session reports the reason instead of this
		// silently dropping a speaker they switched on.
		slog.Warn("airplay credential", "speaker", sp.HW, "err", err)
		credential, password = airplay.Credential{}, ""
	}
	sidecar := s.airplaySidecar
	spec, err := airplay.Spec(sp.SpecSpeaker(), probe.Path, airplay.Options{
		Identity:   s.airplayIdentity,
		Credential: credential,
		Password:   password,
		Volume:     s.deviceVolume(node.LocalNodeID, sp.HW),
		Debug:      s.airplayDebug,
		Sidecar: func() (string, string) {
			p := sidecar.Resolve(context.Background())
			if p.Usable() {
				return p.Path, ""
			}
			return "", p.Reason
		},
	})
	if err != nil {
		slog.Warn("airplay spec", "speaker", sp.HW, "err", err)
		return false
	}
	// The display name is the device row's: the operator's label when they typed one, the advertised
	// name otherwise, which is what the registry read already resolves. A picker that showed the
	// advertised name after a rename would look like the rename had not saved.
	spec.Name = sp.Name
	if spec.Name == "" {
		spec.Name = sp.HW
	}
	// The fingerprint is what decides whether the output table has to move: an address that changed
	// while nothing was playing rewrites the command line, and a browse pass that saw the same device
	// the same way does not touch a live session.
	print := airPlayFingerprint(sp, spec, credential, password)
	if old, ok := s.airplaySpecs[sp.HW]; ok && old == print {
		return false
	}
	if err := localaudio.RegisterRemote(spec); err != nil {
		slog.Warn("airplay register", "speaker", sp.HW, "err", err)
		return false
	}
	s.airplaySpecs[sp.HW] = print
	return true
}

// airPlayFingerprint describes a registered output by everything its command line is built from: where
// the speaker was last seen, what it advertised, the binary and rate the session would use, whether
// pairing material exists, and where the compatibility switch stands. It never includes a credential
// value, so a fingerprint is safe to compare and to print. Without the address in it, a speaker that
// roamed to a new lease would look unchanged and keep being dialled at the old one; without compat,
// flipping the switch would leave the old command line registered.
func airPlayFingerprint(sp node.AirPlaySpeaker, spec localaudio.RemoteSpec, credential airplay.Credential, password string) string {
	return strings.Join([]string{
		sp.Address, strconv.Itoa(sp.Port), airplay.EncodePairs(sp.Text), airplay.EncodePairs(sp.RAOP.ToPairs()),
		spec.Name, spec.Bin, strconv.Itoa(spec.Rate), strconv.FormatBool(sp.Compat),
		credential.Kind, strconv.FormatBool(credential.Value != ""), strconv.FormatBool(password != ""),
	}, "|")
}

// ForgetAirPlay drops a speaker's output registration after its rows were deleted.
func (s *Server) ForgetAirPlay(hw string) {
	s.airplayMu.Lock()
	if hw == "" {
		s.airplayMu.Unlock()
		return
	}
	_, known := s.airplaySpecs[hw]
	localaudio.UnregisterRemote(hw)
	delete(s.airplaySpecs, hw)
	s.airplayMu.Unlock()
	if known {
		s.syncHostOutputs()
		s.nodes.NotifyChanges()
	}
}

// StopAirPlaySessions ends everything playing through one speaker and releases its sidecar. It is the
// removal half of the 播放设备管理 switch: a process that outlives the output it belongs to is a speaker
// still holding a receiver's session after the operator said it should not.
func (s *Server) StopAirPlaySessions(hw string) {
	if hw == "" {
		return
	}
	key := node.LocalNodeID + "::" + hw
	if err := s.StopDevice(node.LocalNodeID, key); err != nil &&
		!errors.Is(err, ErrNotConnected) && !errors.Is(err, ErrInvalidDeviceKey) {
		slog.Warn("airplay stop", "device", key, "err", err)
	}
}

// AirPlaySpeakers lists the registered speakers, for the console's device management page. A build with
// the feature off returns the list anyway: the rows outlive the loop, and an operator who switched
// AirPlay off still needs to see what was registered and remove it.
func (s *Server) AirPlaySpeakers() ([]node.AirPlaySpeaker, error) {
	return s.nodes.ListAirPlay()
}

// AirPlayCandidate resolves one speaker this server can drive, preferring what a browse pass just saw
// over the row it was registered from. Pairing needs the live port and TXT records, and a row restored
// from an older database may have neither.
func (s *Server) AirPlayCandidate(hw string) (airplay.Speaker, error) {
	stored, ok := s.nodes.FindAirPlay(hw)
	if !ok {
		return airplay.Speaker{}, node.ErrNotAirPlay
	}
	sp := stored.SpecSpeaker()
	if svc := s.AirPlay(); svc != nil {
		if live, ok := svc.Resolve(hw); ok && live.Address != "" {
			sp = live
		}
	}
	if !sp.Playable() {
		return airplay.Speaker{}, airplay.ErrNotFound
	}
	return sp, nil
}

// AirPlaySupported is the platform answer on its own, without the configuration in the way. The
// console needs the two apart: "this system has no AirPlay" is a reason to hide the whole section,
// while "it is switched off" is a reason to show a switch.
func (s *Server) AirPlaySupported() bool {
	return localaudio.RemoteSupported
}

// AirPlayReady reports whether this server can drive a speaker at all right now: the feature is on, the
// sidecar is usable, and there is an output table to register one in. The API reads it before it accepts
// an enable request so a user is not told a speaker is available on a machine that cannot play through it.
func (s *Server) AirPlayReady() bool {
	s.airplayMu.Lock()
	enabled := s.airplaySvc != nil
	s.airplayMu.Unlock()
	if !enabled {
		return false
	}
	return s.AirPlayProbe().Usable()
}

// AirPlayDebug is the verbosity new sessions start with. It is set from the console's log-control rather
// than from the environment so a session an operator is watching can be made loud without a restart.
func (s *Server) AirPlayDebug() int {
	s.airplayMu.Lock()
	defer s.airplayMu.Unlock()
	return s.airplayDebug
}

// SetAirPlayDebug applies to the sessions that start from here; a speaker already playing keeps the
// verbosity its own process was launched with.
func (s *Server) SetAirPlayDebug(level int) {
	s.airplayMu.Lock()
	s.airplayDebug = level
	s.airplayMu.Unlock()
}
