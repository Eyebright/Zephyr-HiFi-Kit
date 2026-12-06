package library

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
)

// AutoScanOptions configures the periodic incremental rescan of mounted music
// sources. Each pass runs the same update-mode walk the "更新扫描" button does:
// files whose mtime and size still match the index are never re-probed, so an
// idle library costs one directory walk per interval.
type AutoScanOptions struct {
	// Enabled off keeps the loop from doing anything; the caller can either skip
	// starting it or pass this through, both log the reason.
	Enabled bool
	// Interval is both the pause between passes and the minimum age of a source's
	// last successful scan, so a manual scan shortly before a pass is not redone.
	Interval time.Duration
	// DriftDelay shortens the next wait when a pass had to defer files that were
	// still being copied when the walk reached them.
	DriftDelay time.Duration
	// StartDelay lets the boot work (interrupted-scan resume, source reconnect)
	// get the disk first.
	StartDelay time.Duration
}

const (
	defaultAutoScanInterval = 30 * time.Minute
	defaultAutoScanDrift    = time.Minute
	defaultAutoScanStart    = 2 * time.Minute
)

// DefaultAutoScanOptions is the startup configuration a Service falls back to
// when nothing has been stored and no environment value was supplied.
func DefaultAutoScanOptions() AutoScanOptions {
	return AutoScanOptions{Enabled: true, Interval: defaultAutoScanInterval,
		DriftDelay: defaultAutoScanDrift, StartDelay: defaultAutoScanStart}
}

// normalized fills in the defaults an unset option stands for.
func (o AutoScanOptions) normalized() AutoScanOptions {
	if o.Interval <= 0 {
		o.Interval = defaultAutoScanInterval
	}
	if o.DriftDelay <= 0 {
		o.DriftDelay = defaultAutoScanDrift
	}
	if o.StartDelay <= 0 {
		o.StartDelay = defaultAutoScanStart
	}
	return o
}

// The settings page edits two of these four values, and both of those two are a
// global default plus a master switch: Interval is what a source follows when it
// carries no interval of its own (and the ceiling on how often the loop looks),
// while Enabled off keeps every source out of the schedule no matter what it asks
// for. The other two belong to the process configuration. IntervalMinutes is
// clamped so a pass cannot be scheduled so tightly that the walk never finishes
// between runs. Per-source overrides live on the mount row (Mount.AutoScan and
// Mount.ScanIntervalMin) and are resolved by autoScanFor.
const (
	autoScanSettingsKey = "library.autoscan.v1"
	MinAutoScanMinutes  = 1
	MaxAutoScanMinutes  = 43200
	autoscanSourceEnv   = "config"
	autoscanSourceSaved = "settings"
)

// autoScanSource names where the effective values came from.
func autoScanSource(over AutoScanOverride) string {
	if over.Enabled == nil && over.IntervalMinutes == nil {
		return autoscanSourceEnv
	}
	return autoscanSourceSaved
}

var ErrAutoScanInterval = fmt.Errorf("扫描间隔须为 %d 至 %d 分钟", MinAutoScanMinutes, MaxAutoScanMinutes)

// ErrAutoScanRequired rejects a save that would change nothing, so the console
// never reports success for a request it should not have sent.
var ErrAutoScanRequired = errors.New("需要 enabled、interval_minutes 或 reset")

// Per-source scan overrides live on the mount row so one NAS can be left out of
// the schedule, or scanned on its own rhythm, without touching the global card.
// Each field carries its own "not said" value: -1 for the switch, 0 for the
// interval, which is why neither can be stored as a plain zero.
const (
	// AutoScanFollow lets the global card decide for this source.
	AutoScanFollow = -1
	// AutoScanOff keeps this source out of the schedule even while the global
	// switch is on. It only affects the schedule: a manual 更新扫描 still works.
	AutoScanOff = 0
	// AutoScanOn states the operator's intent explicitly. Behaviour matches
	// AutoScanFollow today, because the global switch is a master rather than a
	// default: neither value scans while it is off.
	AutoScanOn = 1
	// AutoScanFollowInterval is the stored scan_interval_min meaning "global".
	AutoScanFollowInterval = 0
)

// ErrAutoScanFlag rejects anything outside the three documented values so a
// typo cannot store a source that silently never scans.
var ErrAutoScanFlag = errors.New("自动扫描开关须为 -1（跟随全局）、0（关闭）或 1（启用）")

// validateAutoScanFlag is the stored-value gate for mounts.auto_scan.
func validateAutoScanFlag(v int) error {
	switch v {
	case AutoScanFollow, AutoScanOff, AutoScanOn:
		return nil
	}
	return ErrAutoScanFlag
}

// validateAutoScanStoredInterval accepts the per-source interval, where 0 means
// "follow the global interval" and anything else obeys the same bounds the
// settings page uses.
func validateAutoScanStoredInterval(minutes int) error {
	if minutes == AutoScanFollowInterval {
		return nil
	}
	return validateAutoScanMinutes(minutes)
}

// autoScanFor resolves what one source actually does under the current global
// configuration. A source the operator turned off is never walked, and a source
// turned on still needs the global switch, so the master stays a master.
// DriftDelay and StartDelay are deliberately not per source: they pace the loop
// and the boot, not a directory.
func autoScanFor(m Mount, o AutoScanOptions) (bool, time.Duration) {
	enabled := o.Enabled
	if m.AutoScan == AutoScanOff {
		enabled = false
	}
	if m.AutoScan != AutoScanOff && m.AutoScan != AutoScanOn && m.AutoScan != AutoScanFollow {
		// An out-of-range stored value (a hand-edited row) follows the global
		// switch rather than disabling a library nobody asked to disable.
		slog.Warn("音乐源自动扫描取值无效，按跟随全局处理", "mount", m.ID, "auto_scan", m.AutoScan)
	}
	interval := o.Interval
	if m.ScanIntervalMin > AutoScanFollowInterval {
		interval = minutesToInterval(m.ScanIntervalMin)
	}
	return enabled, interval
}

// AutoScanOverride is what the settings page has actually stored. A nil field
// keeps following the server's startup configuration, so raising
// HIFIHUB_AUTO_SCAN_INTERVAL still takes effect until somebody edits that value
// in the console.
type AutoScanOverride struct {
	Enabled         *bool `json:"enabled,omitempty"`
	IntervalMinutes *int  `json:"interval_minutes,omitempty"`
}

// AutoScanState is the effective configuration the console reads back.
type AutoScanState struct {
	Enabled         bool `json:"enabled"`
	IntervalMinutes int  `json:"interval_minutes"`
	// Source tells the console whether the values came from a saved setting or
	// still follow the process environment.
	Source string `json:"source"`
}

func minutesToInterval(minutes int) time.Duration {
	return time.Duration(minutes) * time.Minute
}

func intervalToMinutes(d time.Duration) int {
	minutes := int(d.Round(time.Minute) / time.Minute)
	if minutes < 1 {
		return 1
	}
	return minutes
}

// validateAutoScanMinutes rejects nonsense before it reaches storage.
func validateAutoScanMinutes(minutes int) error {
	if minutes < MinAutoScanMinutes || minutes > MaxAutoScanMinutes {
		return ErrAutoScanInterval
	}
	return nil
}

// ValidateAutoScanMinutes is the console's pre-flight check for the interval
// field; it reports the same error the stored write would return.
func ValidateAutoScanMinutes(minutes int) error { return validateAutoScanMinutes(minutes) }

func readAutoScanOverride(q interface {
	QueryRow(string, ...any) *sql.Row
}) (AutoScanOverride, error) {
	var value string
	err := q.QueryRow(`SELECT value FROM server_state WHERE key=?`, autoScanSettingsKey).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return AutoScanOverride{}, nil
	}
	if err != nil {
		return AutoScanOverride{}, err
	}
	dec := json.NewDecoder(strings.NewReader(value))
	dec.DisallowUnknownFields()
	var out AutoScanOverride
	if err := dec.Decode(&out); err != nil {
		return AutoScanOverride{}, fmt.Errorf("stored auto scan settings are invalid: %w", err)
	}
	if out.Enabled == nil && out.IntervalMinutes == nil {
		return AutoScanOverride{}, nil
	}
	if out.IntervalMinutes != nil {
		if err := validateAutoScanMinutes(*out.IntervalMinutes); err != nil {
			return AutoScanOverride{}, err
		}
	}
	return out, nil
}

// apply merges a stored override into the startup configuration.
func (o AutoScanOptions) apply(over AutoScanOverride) AutoScanOptions {
	if over.Enabled != nil {
		o.Enabled = *over.Enabled
	}
	if over.IntervalMinutes != nil {
		o.Interval = minutesToInterval(*over.IntervalMinutes)
	}
	return o.normalized()
}

// SetAutoScanDefaults records the process configuration the scheduler starts
// from. It deliberately does not wake the loop: the scheduler reads these values
// on its own first pass, so waking it here would fire that pass before the start
// delay has let the boot work (source reconnect, interrupted-scan resume) settle.
func (s *Service) SetAutoScanDefaults(o AutoScanOptions) {
	s.autoScanMu.Lock()
	s.autoScanEnv = o.normalized()
	s.autoScanMu.Unlock()
}

// autoScanNotifier returns the shared wake channel, creating it for a Service
// that was not built by New.
func (s *Service) autoScanNotifier() chan struct{} {
	s.autoScanMu.Lock()
	defer s.autoScanMu.Unlock()
	if s.autoScanWake == nil {
		s.autoScanWake = make(chan struct{}, 1)
	}
	return s.autoScanWake
}

// notifyAutoScan interrupts whatever wait the scheduler is in so a saved change
// takes effect at once. It never blocks: a pending wake already covers it.
func (s *Service) notifyAutoScan() {
	wake := s.autoScanNotifier()
	select {
	case wake <- struct{}{}:
	default:
	}
}

// ResolveAutoScan returns the effective options: the stored override wins, and a
// source that has never been edited follows the process configuration. A storage
// failure is reported alongside the last known values so the scheduler can keep
// running on stale-but-safe settings instead of silently scanning everything.
func (s *Service) ResolveAutoScan() (AutoScanOptions, error) {
	s.autoScanMu.Lock()
	base, last := s.autoScanEnv, s.autoScanOver
	s.autoScanMu.Unlock()
	over, err := readAutoScanOverride(s.db)
	if err != nil {
		slog.Warn("读取定时扫描设置失败，沿用上次生效值", "err", err)
		return base.apply(last), err
	}
	s.autoScanMu.Lock()
	s.autoScanOver = over
	s.autoScanMu.Unlock()
	return base.apply(over), nil
}

// GetAutoScan is the console's read view of the effective configuration. A
// storage failure is returned as an error: the console must not render defaults
// it just failed to read.
func (s *Service) GetAutoScan() (AutoScanState, error) {
	s.autoScanMu.Lock()
	base := s.autoScanEnv
	s.autoScanMu.Unlock()
	over, err := readAutoScanOverride(s.db)
	if err != nil {
		return AutoScanState{}, err
	}
	s.autoScanMu.Lock()
	s.autoScanOver = over
	s.autoScanMu.Unlock()
	o := base.apply(over)
	return autoScanState(o, over), nil
}

// UpdateAutoScan stores the console's choices and makes them take effect in the
// running scheduler: a disabled scan aborts the pass that is walking right now,
// and any change wakes the loop so the next wait uses the new interval.
// A nil argument leaves that field following the process configuration.
func (s *Service) UpdateAutoScan(enabled *bool, minutes *int) (AutoScanState, error) {
	if enabled == nil && minutes == nil {
		return AutoScanState{}, ErrAutoScanRequired
	}
	if minutes != nil {
		if err := validateAutoScanMinutes(*minutes); err != nil {
			return AutoScanState{}, err
		}
	}
	tx, err := s.db.BeginTx(context.Background(), nil)
	if err != nil {
		return AutoScanState{}, err
	}
	defer tx.Rollback()
	// Reserve the writer before reading, as the other stored settings do.
	if _, err = tx.Exec(`UPDATE server_state SET value=value WHERE key=?`, autoScanSettingsKey); err != nil {
		return AutoScanState{}, err
	}
	// The stored row, not the in-memory mirror, decides the fields this request
	// does not mention: two consoles editing different fields must not lose one.
	merged, err := readAutoScanOverride(tx)
	if err != nil {
		return AutoScanState{}, err
	}
	if enabled != nil {
		merged.Enabled = enabled
	}
	if minutes != nil {
		merged.IntervalMinutes = minutes
	}
	encoded, err := json.Marshal(merged)
	if err != nil {
		return AutoScanState{}, err
	}
	if _, err = tx.Exec(`INSERT INTO server_state(key,value) VALUES(?,?)
		ON CONFLICT(key) DO UPDATE SET value=excluded.value`, autoScanSettingsKey, string(encoded)); err != nil {
		return AutoScanState{}, err
	}
	if err = tx.Commit(); err != nil {
		return AutoScanState{}, err
	}
	s.autoScanMu.Lock()
	s.autoScanOver = merged
	base := s.autoScanEnv
	s.autoScanMu.Unlock()
	effective := base.apply(merged)
	s.publishAutoScan(effective)
	slog.Info("定时增量扫描设置已更新", "enabled", effective.Enabled, "interval", effective.Interval.String())
	return autoScanState(effective, merged), nil
}

// ResetAutoScan drops the stored override entirely so every field follows the
// process configuration again, hot, without a restart.
func (s *Service) ResetAutoScan() (AutoScanState, error) {
	tx, err := s.db.BeginTx(context.Background(), nil)
	if err != nil {
		return AutoScanState{}, err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(`UPDATE server_state SET value=value WHERE key=?`, autoScanSettingsKey); err != nil {
		return AutoScanState{}, err
	}
	if _, err = tx.Exec(`DELETE FROM server_state WHERE key=?`, autoScanSettingsKey); err != nil {
		return AutoScanState{}, err
	}
	if err = tx.Commit(); err != nil {
		return AutoScanState{}, err
	}
	s.autoScanMu.Lock()
	s.autoScanOver = AutoScanOverride{}
	effective := s.autoScanEnv.normalized()
	s.autoScanMu.Unlock()
	s.publishAutoScan(effective)
	slog.Info("定时增量扫描设置已恢复启动配置", "enabled", effective.Enabled, "interval", effective.Interval.String())
	return autoScanState(effective, AutoScanOverride{}), nil
}

// publishAutoScan makes a freshly effective configuration live: turning the scan
// off stops the pass that is walking right now, and any change wakes a loop that is
// waiting out the old delay so it re-times against the new value.
func (s *Service) publishAutoScan(o AutoScanOptions) {
	if !o.Enabled {
		s.autoScanMu.Lock()
		abort := s.autoScanAbort
		s.autoScanMu.Unlock()
		if abort != nil {
			abort()
		}
	}
	s.notifyAutoScan()
}

// autoScanState is the console view of an effective option set: the source says
// which of the two layers last decided a field.
func autoScanState(o AutoScanOptions, over AutoScanOverride) AutoScanState {
	return AutoScanState{Enabled: o.Enabled, IntervalMinutes: intervalToMinutes(o.Interval),
		Source: autoScanSource(over)}
}

// autoScanner is one scheduler's worth of state: which sources still look
// unfinished. It stays in memory on purpose — a restart re-runs a full update
// pass anyway, which is also how a missed window while offline is recovered.
type autoScanner struct {
	s         *Service
	opts      AutoScanOptions
	retrySoon map[string]bool
}

// pass scans every mounted source whose own settings let it run and that is due,
// oldest configuration first. A source turned off, or one the global switch has
// closed, is skipped before its age is looked at. It reports whether any source
// needs the short retry, and never queues a scan behind one that is already
// running: the single scan slot is shared with manual scans and the boot resume,
// and a busy slot ends the pass.
func (a *autoScanner) pass(ctx context.Context) bool {
	ms, err := a.s.ListMounts()
	if err != nil {
		slog.Warn("定时增量扫描：读取音乐源失败", "err", err)
		return false
	}
	retry := false
	for _, m := range ms {
		if ctx.Err() != nil {
			return retry
		}
		if m.Status != StatusMounted {
			delete(a.retrySoon, m.ID)
			continue
		}
		// The source's own switch is read before the due test, and its own interval
		// replaces the global one for the age comparison. The order matters: a source
		// the operator turned off never gets scanned, so its last_scan keeps ageing,
		// and testing due-ness first would find it overdue forever.
		enabled, interval := autoScanFor(m, a.opts)
		if !enabled {
			delete(a.retrySoon, m.ID)
			continue
		}
		// A source that has never been scanned, or whose last scan is older than its
		// own interval, is due. One that just failed keeps last_scan at the last
		// success, so it stays due and is retried on the next pass.
		minAge := int64(interval / time.Second)
		due := m.LastScan <= 0 || minAge <= 0 || time.Now().Unix()-m.LastScan >= minAge
		if !due && !a.retrySoon[m.ID] {
			continue
		}
		if !a.s.MarkScanStarted(m.ID) {
			slog.Info("定时增量扫描跳过：已有扫描进行中", "mount", m.ID)
			return retry
		}
		res, err := a.s.ScanChanges(ctx, m.ID, false)
		if err != nil {
			slog.Warn("定时增量扫描失败", "mount", m.ID, "err", err)
		} else {
			slog.Info("定时增量扫描完成", "mount", m.ID, "count", res.Count,
				"added", res.Added, "updated", res.Updated, "unchanged", res.Unchanged,
				"removed", res.Removed, "deferred", res.Deferred)
		}
		if res.Deferred > 0 {
			a.retrySoon[m.ID] = true
			retry = true
		} else {
			delete(a.retrySoon, m.ID)
		}
		if ctx.Err() != nil {
			return retry
		}
	}
	return retry
}

// setAutoScanAbort publishes the cancel function of the pass that is walking now,
// so saving "off" in the console stops it instead of waiting for the walk to end.
func (s *Service) setAutoScanAbort(cancel context.CancelFunc) {
	s.autoScanMu.Lock()
	s.autoScanAbort = cancel
	s.autoScanMu.Unlock()
}

// AutoScanLoop runs update-mode scans until ctx is cancelled. The effective
// configuration is re-read before every wait, so turning the scan off or changing
// the interval in the settings page takes effect without a restart; a disabled
// scan parks on the wake channel instead of exiting, so re-enabling it works the
// same way. Each source's own switch and interval are read in the same pass, so
// editing one source needs no restart either. The wait starts when a pass
// finishes, so a long NAS walk never overlaps with the next one and a pass that
// had to skip in-flight copies comes back soon instead of waiting a full interval.
func (s *Service) AutoScanLoop(ctx context.Context) {
	a := &autoScanner{s: s, retrySoon: map[string]bool{}}
	wake := s.autoScanNotifier()
	first := true
	for {
		opts, _ := s.ResolveAutoScan()
		a.opts = opts
		if !opts.Enabled {
			if first {
				slog.Info("定时增量扫描已关闭，音乐源需在设置页手动更新")
			}
			first = false
			if !waitFor(ctx, wake, 0) {
				return
			}
			continue
		}
		if first {
			slog.Info("定时增量扫描已启动", "interval", opts.Interval.String(), "drift_delay", opts.DriftDelay.String())
			if !waitFor(ctx, wake, opts.StartDelay) {
				return
			}
		}
		first = false
		retry := a.runPass(ctx)
		if ctx.Err() != nil {
			return
		}
		next := a.nextDelay()
		if retry && opts.DriftDelay < next {
			next = opts.DriftDelay
		}
		if !waitFor(ctx, wake, next) {
			return
		}
	}
}

// runPass wraps one pass in a context the settings page can abort.
func (a *autoScanner) runPass(ctx context.Context) bool {
	runCtx, cancel := context.WithCancel(ctx)
	a.s.setAutoScanAbort(cancel)
	defer func() {
		cancel()
		a.s.setAutoScanAbort(nil)
	}()
	return a.pass(runCtx)
}

// nextDelay is how long the loop may idle before it looks again. The global
// interval is the ceiling, but a source that asked to be scanned sooner must be
// seen sooner, so the shortest interval among the sources that are actually
// scheduled wins. This only decides when the loop looks: pass still skips every
// source whose own age has not elapsed, so a source asking for an hour is not
// walked on a minute tick. A listing failure keeps the previous global rhythm
// rather than spinning.
func (a *autoScanner) nextDelay() time.Duration {
	next := a.opts.normalized().Interval
	ms, err := a.s.ListMounts()
	if err != nil {
		slog.Warn("定时增量扫描：读取音乐源间隔失败", "err", err)
		return next
	}
	for _, m := range ms {
		if m.Status != StatusMounted {
			continue
		}
		enabled, interval := autoScanFor(m, a.opts)
		if !enabled || interval <= 0 {
			continue
		}
		if interval < next {
			next = interval
		}
	}
	return next
}

// waitFor returns false as soon as the loop is being stopped, true when d has
// elapsed or the scheduler was woken. A wake signal (settings saved, scan turned
// on) ends the wait early so the loop re-reads the configuration; d <= 0 means
// "wait to be woken".
func waitFor(ctx context.Context, wake chan struct{}, d time.Duration) bool {
	var tick <-chan time.Time
	if d > 0 {
		timer := time.NewTimer(d)
		defer timer.Stop()
		tick = timer.C
	}
	select {
	case <-ctx.Done():
		return false
	case <-wake:
		return true
	case <-tick:
		return true
	}
}
