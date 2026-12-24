package node

import (
	"database/sql"
	"errors"
	"strings"
	"time"

	"hifihub/server/internal/airplay"
)

// ErrNotAirPlay means a device id is not a registered AirPlay speaker.
var ErrNotAirPlay = errors.New("node: not an airplay speaker")

// AirPlayOnlineWindow is how long a registered speaker counts as reachable on the strength of its
// last sighting. The browse pass that refreshes it runs every airplay.DefaultInterval, so this is a
// little over two passes: one missed pass is a device that took its time answering, three is a device
// that has left the room. The value has to be generous in one direction and no more, because an
// offline speaker stays in the device list, where the operator can see why it is greyed out, but
// leaves the target picker, where a device that cannot be dialled should not appear.
const AirPlayOnlineWindow = 2*airplay.DefaultInterval + 2*time.Minute

// AirPlaySpeaker is one registered AirPlay output: the sighting the sidecar needs in order to dial the
// device again, plus the state the console shows. It is a device of the host node rather than a node
// of its own — the process that feeds it runs on the machine running the server — so its identity is
// the speaker id in the device row's hw column, and its queue, volume and activation all hang off
// that key.
type AirPlaySpeaker struct {
	HW    string `json:"hw"`
	Name  string `json:"name"`
	Model string `json:"model,omitempty"`
	Host  string `json:"host,omitempty"`
	// ReportedName is the name the device advertises, which the operator's own label in Name
	// overrides. Both are listed because a console that offers "restore the device name" has to know
	// what that would restore to.
	ReportedName string `json:"reported_name,omitempty"`
	// Address and Port are the last sighting, not a promise. A speaker that moved is reached by the
	// next browse pass; the id, and everything bound to it, does not change.
	Address  string `json:"address,omitempty"`
	Port     int    `json:"port,omitempty"`
	AirPlay2 bool   `json:"airplay2,omitempty"`
	// Text and RAOP are the receiver's own advertised capabilities, in the shape the sidecar takes
	// them on its command line. They describe a device, not this server, so a listing may show them.
	Text []string           `json:"txt,omitempty"`
	RAOP airplay.RAOPFields `json:"raop,omitempty"`
	// Secured is the receiver's own "I want a passcode" flag, and the reason the console offers a
	// password field. It says nothing about whether one has been entered — that is HasPassword.
	Secured bool `json:"secured,omitempty"`
	// HasCredential and HasPassword report that a sealed value exists. The values themselves are
	// never read out of this type: a listing endpoint must not be able to return one by accident.
	HasCredential  bool   `json:"has_credential,omitempty"`
	CredentialKind string `json:"credential_kind,omitempty"`
	HasPassword    bool   `json:"has_password,omitempty"`
	// Compat is the operator's RAOP compatibility-mode switch: the sidecar argument shape
	// that sends the Apple-Challenge header some third-party receivers demand. It is a
	// stored choice, not a sighting — discovery never writes it — and it only reaches the
	// legacy RAOP route, so an AirPlay 2 pairing ignores it.
	Compat    bool     `json:"compat,omitempty"`
	Formats   []string `json:"formats,omitempty"`
	MaxRate   int      `json:"max_rate,omitempty"`
	Online    bool     `json:"online"`
	Enabled   bool     `json:"enabled"`
	AddedAt   int64    `json:"added_at"`
	LastSeen  int64    `json:"last_seen"`
	DeviceKey string   `json:"device_key"`
}

// Playable reports whether this sighting can be dialled at all. A registered speaker with no address
// is listed so the operator can see it exists, and is not handed to the output registry, because an
// output that cannot open is a session that fails with a device error instead of a device that is not
// offered.
func (a AirPlaySpeaker) Playable() bool {
	return a.Address != "" && a.Port > 0
}

// SpecSpeaker reshapes the stored row into the value internal/airplay builds a sidecar command from.
// The registry stores what discovery saw; the builder takes what discovery describes, and the two
// types are kept apart so a stored row cannot grow a field the command line silently picks up.
func (a AirPlaySpeaker) SpecSpeaker() airplay.Speaker {
	rate := a.MaxRate
	if rate <= 0 {
		rate = airplay.DefaultRate
	}
	return airplay.Speaker{
		ID:       a.HW,
		Name:     a.Name,
		Address:  a.Address,
		Port:     a.Port,
		Host:     a.Host,
		Model:    a.Model,
		AirPlay2: a.AirPlay2,
		Text:     a.Text,
		RAOP:     a.RAOP,
		MaxRate:  rate,
		Formats:  a.Formats,
		Secured:  a.Secured,
		Compat:   a.Compat,
	}
}

// airplaySelect reads a speaker, the switch state and label of its device row, and whether a credential
// exists, in one statement. The credential columns themselves stay out of it: every reader of this select
// is a listing, and a listing that happens to include a pairing blob is a leak with no code path to fix.
const airplaySelect = `SELECT s.hw,s.name,s.model,s.host,s.address,s.port,s.airplay2,s.txt,s.raop,s.max_rate,s.compat,
	s.added_at,s.last_seen,
	CASE WHEN COALESCE(s.credential,'')<>'' THEN COALESCE(s.cred_kind,'') ELSE '' END,
	CASE WHEN COALESCE(s.password,'')<>'' THEN 1 ELSE 0 END,
	COALESCE(v.enabled,0),COALESCE(v.formats,''),COALESCE(v.name,''),COALESCE(v.reported_name,'')
	FROM airplay_speakers s
	LEFT JOIN node_devices v ON v.node_id='` + LocalNodeID + `' AND v.hw=s.hw`

func scanAirPlayRow(scan func(dest ...any) error) (AirPlaySpeaker, error) {
	var (
		a        AirPlaySpeaker
		txt      string
		raop     string
		cred     string
		passed   int
		enabled  int
		formats  string
		label    string
		reported string
	)
	err := scan(&a.HW, &a.Name, &a.Model, &a.Host, &a.Address, &a.Port, &a.AirPlay2, &txt, &raop,
		&a.MaxRate, &a.Compat, &a.AddedAt, &a.LastSeen, &cred, &passed, &enabled, &formats, &label, &reported)
	a.DeviceKey = LocalNodeID + "::" + a.HW
	a.Text = airplay.DecodePairs(txt)
	a.RAOP = airplay.RAOPFromPairs(airplay.DecodePairs(raop))
	a.Secured = a.RAOP.PW == "1"
	a.CredentialKind = cred
	a.HasCredential = cred != ""
	a.HasPassword = passed != 0
	a.Enabled = enabled != 0
	// The advertised name is kept separate from the display name because a rename has to be undoable:
	// clearing the operator's label brings the device's own name back, which a single column cannot
	// promise once it has been overwritten.
	a.ReportedName = firstNonEmpty(reported, a.Name)
	if label != "" {
		a.Name = label
	}
	if formats != "" {
		a.Formats = strings.Split(formats, ",")
	} else {
		a.Formats = []string{"pcm_s16le"}
	}
	a.Online = a.LastSeen > 0 && time.Now().Unix()-a.LastSeen <= int64(AirPlayOnlineWindow/time.Second)
	return a, err
}

// firstNonEmpty picks the first value with something in it.
func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// AirPlayRegistered reports whether a device id already has a row. The browse loop uses it to tell a
// speaker it tracks from one it has to add; being registered says nothing about being switchable on,
// which is the device row's enabled column.
func (s *Service) AirPlayRegistered(hw string) bool {
	var ok bool
	if err := s.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM airplay_speakers WHERE hw=?)`, hw).Scan(&ok); err != nil {
		return false
	}
	return ok
}

// ListAirPlay returns every registered speaker, oldest registration first: the one the operator has
// been living with is the one they have already made choices about.
func (s *Service) ListAirPlay() ([]AirPlaySpeaker, error) {
	rows, err := s.db.Query(airplaySelect + ` ORDER BY s.added_at, s.name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AirPlaySpeaker
	for rows.Next() {
		a, err := scanAirPlayRow(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// GetAirPlay returns one speaker by device id.
func (s *Service) GetAirPlay(hw string) (AirPlaySpeaker, error) {
	a, err := scanAirPlayRow(s.db.QueryRow(airplaySelect+` WHERE s.hw=?`, hw).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return AirPlaySpeaker{}, ErrNotAirPlay
	}
	return a, err
}

// FindAirPlay returns one speaker, and whether it exists, for callers that only need to look it up.
func (s *Service) FindAirPlay(hw string) (AirPlaySpeaker, bool) {
	a, err := s.GetAirPlay(hw)
	if err != nil {
		return AirPlaySpeaker{}, false
	}
	return a, true
}

// RegisterAirPlay puts one discovered speaker in the registry with a switched-off output row.
//
// Registration is not permission, and this mirrors a registered DLNA renderer exactly: discovery writes
// these rows on its own, so a speaker that answered a browse has to be listed rather than trusted.
// What makes one pushable is the 播放设备管理 switch and nothing else — see upsertAirPlayDevice for the
// state a later sighting must not reach.
//
// Re-registering the same device id keeps added_at and every operator choice, so a speaker that moved,
// renamed itself, or came back after a firmware update is still the same output with the same queue
// rather than a new one with an empty history. The insert list carries no compat column and the update
// set never names it: the compatibility switch is the operator's, exactly like the device row's enabled
// flag, and a sighting must not be able to flip it.
func (s *Service) RegisterAirPlay(sp airplay.Speaker) error {
	if sp.ID == "" {
		return errors.New("node: speaker has no device id")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().Unix()
	res, err := tx.Exec(`INSERT INTO airplay_speakers
		(hw,name,address,port,host,model,airplay2,txt,raop,max_rate,added_at,last_seen)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(hw) DO UPDATE SET
			name=excluded.name,
			address=CASE WHEN excluded.address<>'' THEN excluded.address ELSE airplay_speakers.address END,
			port=CASE WHEN excluded.port>0 THEN excluded.port ELSE airplay_speakers.port END,
			host=CASE WHEN excluded.host<>'' THEN excluded.host ELSE airplay_speakers.host END,
			model=CASE WHEN excluded.model<>'' THEN excluded.model ELSE airplay_speakers.model END,
			airplay2=excluded.airplay2,
			txt=CASE WHEN excluded.txt<>'' THEN excluded.txt ELSE airplay_speakers.txt END,
			raop=CASE WHEN excluded.raop<>'' THEN excluded.raop ELSE airplay_speakers.raop END,
			max_rate=CASE WHEN excluded.max_rate>0 THEN excluded.max_rate ELSE airplay_speakers.max_rate END,
			last_seen=excluded.last_seen`,
		sp.ID, sp.Name, sp.Address, sp.Port, sp.Host, sp.Model, boolInt(sp.AirPlay2),
		airplay.EncodePairs(sp.Text), airplay.EncodePairs(sp.RAOP.ToPairs()), sp.MaxRate, now, now)
	if err != nil {
		return err
	}
	registered, err := res.RowsAffected()
	if err != nil {
		return err
	}
	deviceChanged, err := upsertAirPlayDevice(tx, sp)
	if err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if registered > 0 || deviceChanged {
		s.NotifyChanges()
	}
	return nil
}

// AirPlayPresence records that a registered speaker answered a browse pass, together with everything
// this pass says about how to reach it. Only an existing row is touched: a speaker the operator just
// removed must not come back because it is still advertising itself, and that is the one difference
// from RegisterAirPlay.
func (s *Service) AirPlayPresence(sp airplay.Speaker) error {
	if sp.ID == "" {
		return errors.New("node: speaker has no device id")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().Unix()
	res, err := tx.Exec(`UPDATE airplay_speakers SET
			name=CASE WHEN ?<>'' THEN ? ELSE name END,
			address=CASE WHEN ?<>'' THEN ? ELSE address END,
			port=CASE WHEN ?>0 THEN ? ELSE port END,
			host=CASE WHEN ?<>'' THEN ? ELSE host END,
			model=CASE WHEN ?<>'' THEN ? ELSE model END,
			airplay2=?,
			txt=CASE WHEN ?<>'' THEN ? ELSE txt END,
			raop=CASE WHEN ?<>'' THEN ? ELSE raop END,
			max_rate=CASE WHEN ?>0 THEN ? ELSE max_rate END,
			last_seen=?
		WHERE hw=?`,
		sp.Name, sp.Name, sp.Address, sp.Address, sp.Port, sp.Port, sp.Host, sp.Host,
		sp.Model, sp.Model, boolInt(sp.AirPlay2),
		airplay.EncodePairs(sp.Text), airplay.EncodePairs(sp.Text),
		airplay.EncodePairs(sp.RAOP.ToPairs()), airplay.EncodePairs(sp.RAOP.ToPairs()),
		sp.MaxRate, sp.MaxRate, now, sp.ID)
	if err != nil {
		return err
	}
	seen, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if seen == 0 {
		// The operator removed this speaker and it is still advertising itself. Nothing else is
		// written: an output row with no speaker behind it would appear in 播放设备管理 as a device
		// that can never play, and re-adding the speaker's own row is not discovery's to decide.
		return nil
	}
	deviceChanged, err := upsertAirPlayDevice(tx, sp)
	if err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if seen > 0 || deviceChanged {
		s.NotifyChanges()
	}
	return nil
}

// upsertAirPlayDevice writes the host-node output row a speaker contributes. A row that does not exist
// yet is created switched off and untouched-by-the-operator, because discovery is what calls this and
// being found is not being chosen. A row that exists keeps its enabled, enabled_set, operator label,
// volume and sort position through every later sighting: the switch is the operator's, and an address
// or capability refresh must not reach it.
//
// The advertised name goes into reported_name; name stays empty so a label the operator typed is what
// the console keeps showing.
func upsertAirPlayDevice(tx *sql.Tx, sp airplay.Speaker) (bool, error) {
	var formats string
	if len(sp.Formats) > 0 {
		formats = strings.Join(sp.Formats, ",")
	}
	res, err := tx.Exec(`INSERT INTO node_devices
		(node_id,hw,name,reported_name,enabled,enabled_set,sort,volume,transport,formats,max_rate)
		VALUES(?,?,'',?,0,0,(SELECT COALESCE(MAX(sort),-1)+1 FROM node_devices WHERE node_id=?),100,?,?,?)
		ON CONFLICT(node_id,hw) DO UPDATE SET transport=excluded.transport,formats=excluded.formats,
			max_rate=excluded.max_rate,
			reported_name=CASE WHEN excluded.reported_name<>'' AND node_devices.reported_name IS NOT excluded.reported_name
				THEN excluded.reported_name ELSE node_devices.reported_name END
		WHERE node_devices.transport IS NOT excluded.transport OR node_devices.formats IS NOT excluded.formats
			OR node_devices.max_rate IS NOT excluded.max_rate
			OR (excluded.reported_name<>'' AND node_devices.reported_name IS NOT excluded.reported_name)`,
		LocalNodeID, sp.ID, sp.Name, LocalNodeID, airplay.Transport, formats, sp.MaxRate)
	if err != nil {
		return false, err
	}
	count, err := res.RowsAffected()
	return count > 0, err
}

// RemoveAirPlay deletes a speaker's registry row and its output. What is bound to the device key goes
// with it — queue, DSP, sleep timer: an output the operator removed has nothing to advance through, and
// leaving the rows behind would resurrect their choices the next time the same device id was
// registered. Play history stays, because what was played is a fact about the library.
//
// Unlike a renderer, there is no node row to delete: the speaker is a device of the host, and the host
// outlives it. The per-node queue tables are therefore deliberately untouched — they belong to the
// machine, not to this one output.
func (s *Service) RemoveAirPlay(hw string) error {
	if hw == "" {
		return ErrNotAirPlay
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	key := LocalNodeID + "::" + hw
	var res sql.Result
	for _, stmt := range []struct {
		sql  string
		args []any
	}{
		{`DELETE FROM airplay_speakers WHERE hw=?`, []any{hw}},
		{`DELETE FROM node_devices WHERE node_id=? AND hw=?`, []any{LocalNodeID, hw}},
		{`DELETE FROM playback_queue WHERE device_key=?`, []any{key}},
		{`DELETE FROM playback_device_dsp WHERE device_key=?`, []any{key}},
		{`DELETE FROM playback_sleep_timer WHERE device_key=?`, []any{key}},
	} {
		if res, err = tx.Exec(stmt.sql, stmt.args...); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	return s.notifyAffected(res, nil)
}

// SetAirPlayOffline marks a speaker unreachable when a control attempt proves it, so the console stops
// offering a device that answered a browse minutes ago and is gone now. The online window would let the
// row drift stale on its own; this is the instant version.
func (s *Service) SetAirPlayOffline(hw string) error {
	if hw == "" {
		return ErrNotAirPlay
	}
	return s.notifyAffected(s.db.Exec(`UPDATE airplay_speakers SET last_seen=0 WHERE hw=? AND last_seen<>0`, hw))
}

// SweepAirPlayPresence wakes the inventory subscribers when a registered speaker's online window
// lapses. The verdict itself is read-time arithmetic on last_seen (see scanAirPlayRow), so the
// lapse writes nothing and nobody notifies: a console holding an open device stream would keep
// offering a speaker that can no longer be dialled until something else moved. This sweep writes
// nothing either — last_seen is the "was reachable at" fact the device-management list shows, and
// the speaker's rows and operator switches survive its sleep so the next browse pass restores it
// on its own. Only the going-offline direction matters here: coming back online is itself a write
// (RegisterAirPlay, AirPlayPresence), and every write path already notifies.
func (s *Service) SweepAirPlayPresence() error {
	list, err := s.ListAirPlay()
	if err != nil {
		return err
	}
	online := make(map[string]bool, len(list))
	for _, a := range list {
		online[a.HW] = a.Online
	}
	s.presenceMu.Lock()
	expired := false
	for hw, on := range online {
		if s.presenceOnline[hw] && !on {
			expired = true
		}
	}
	s.presenceOnline = online
	s.presenceMu.Unlock()
	if expired {
		s.NotifyChanges()
	}
	return nil
}

// SetAirPlayCompat records the operator's RAOP compatibility-mode choice for one speaker. It is
// not a sighting: RegisterAirPlay and AirPlayPresence never write the column, so the next browse
// pass cannot undo this, and every later spec build reads it back through SpecSpeaker. The
// speaker row has to exist — flipping the switch on a device this server has never registered
// would invent a row discovery did not see.
func (s *Service) SetAirPlayCompat(hw string, enabled bool) error {
	if hw == "" {
		return ErrNotAirPlay
	}
	res, err := s.db.Exec(`UPDATE airplay_speakers SET compat=? WHERE hw=?`, boolInt(enabled), hw)
	if err != nil {
		return err
	}
	// Same contract as the credential writes: no row is ErrNotAirPlay (a 404 the console can
	// name), and a hit notifies so the device list repaints the badge.
	return s.touchedAirPlaySecret(res, err)
}
