package library

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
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

// The music folder page now edits one source at a time, so the only global value
// left is the process configuration: Enabled is a kill switch (HIFIHUB_AUTO_SCAN
// off keeps every source out of the schedule) and Interval is the default a source
// falls back to when it carries no interval of its own. The old settings card
// stored an override in server_state; it is read only to report the legacy value
// and to convert the sources that used to follow it. IntervalMinutes is clamped so
// a pass cannot be scheduled so tightly that the walk never finishes between runs.
// Per-source settings live on the mount row (Mount.AutoScan and
// Mount.ScanIntervalMin) and are resolved by autoScanFor.
const (
	autoScanSettingsKey = "library.autoscan.v1"
	MinAutoScanMinutes  = 1
	MaxAutoScanMinutes  = 43200
	autoscanSourceEnv   = "config"
	autoscanSourceSaved = "settings"
)

// autoScanSource names where the legacy global values came from.
func autoScanSource(over AutoScanOverride) string {
	if over.Enabled == nil && over.IntervalMinutes == nil {
		return autoscanSourceEnv
	}
	return autoscanSourceSaved
}

var ErrAutoScanInterval = fmt.Errorf("扫描间隔须为 %d 至 %d 分钟", MinAutoScanMinutes, MaxAutoScanMinutes)

// Per-source scan settings live on the mount row so one NAS can be left out of
// the schedule, or scanned on its own rhythm. Each field carries its own "not
// said" value: -1 for the switch, 0 for the interval, which is why neither can be
// stored as a plain zero. Both are legacy-tolerant: the console only ever writes
// 0 or 1, and an interval of 0 stands for the startup default.
const (
	// AutoScanFollow is the stored value from before the per-source row existed.
	// It reads as "on" — the startup kill switch still applies — and
	// MigrateAutoScanDefaults converts the row away from it at boot.
	AutoScanFollow = -1
	// AutoScanOff keeps this source out of the schedule. It only affects the
	// schedule: a manual 更新扫描 still works.
	AutoScanOff = 0
	// AutoScanOn puts this source in the schedule on its own interval.
	AutoScanOn = 1
	// AutoScanFollowInterval is the stored scan_interval_min meaning "use the
	// startup default", which is 30 minutes unless the environment changed it.
	AutoScanFollowInterval = 0
)

// ErrAutoScanFlag rejects anything outside the documented values so a typo cannot
// store a source that silently never scans. -1 is still accepted because rows
// written before the per-source row existed carry it.
var ErrAutoScanFlag = errors.New("自动扫描开关须为 0（关闭）或 1（启用），-1 为旧数据兼容值")

// validateAutoScanFlag is the stored-value gate for mounts.auto_scan.
func validateAutoScanFlag(v int) error {
	switch v {
	case AutoScanFollow, AutoScanOff, AutoScanOn:
		return nil
	}
	return ErrAutoScanFlag
}

// validateAutoScanStoredInterval accepts the per-source interval, where 0 means
// "use the startup default" and anything else obeys the same bounds the
// settings page uses.
func validateAutoScanStoredInterval(minutes int) error {
	if minutes == AutoScanFollowInterval {
		return nil
	}
	return validateAutoScanMinutes(minutes)
}

// autoScanFor resolves what one source actually does. The source's own switch
// decides whether it is scheduled, with the process kill switch on top of it, so a
// source the operator turned off is never walked and one turned on walks even
// though no global card is left to enable it. An interval of 0, or a value the
// console could never have stored, falls back to the startup default. DriftDelay
// and StartDelay are deliberately not per source: they pace the loop and the boot,
// not a directory.
func autoScanFor(m Mount, in AutoScanOptions) (bool, time.Duration) {
	o := in.normalized()
	enabled := o.Enabled && m.AutoScan != AutoScanOff
	if m.AutoScan != AutoScanOff && m.AutoScan != AutoScanOn && m.AutoScan != AutoScanFollow {
		// An out-of-range stored value (a hand-edited row) stays scheduled rather
		// than disabling a library nobody asked to disable.
		slog.Warn("音乐源自动扫描取值无效，按启用处理", "mount", m.ID, "auto_scan", m.AutoScan)
	}
	interval := o.Interval
	if m.ScanIntervalMin >= MinAutoScanMinutes && m.ScanIntervalMin <= MaxAutoScanMinutes {
		interval = minutesToInterval(m.ScanIntervalMin)
	}
	return enabled, interval
}

// AutoScanOverride is what the removed global card used to store in server_state.
// The scheduler no longer reads it: it only survives so the compatibility GET can
// report the legacy value, and so the boot migration can convert the sources that
// used to follow it. A nil field means the process configuration decided it.
type AutoScanOverride struct {
	Enabled         *bool `json:"enabled,omitempty"`
	IntervalMinutes *int  `json:"interval_minutes,omitempty"`
}

// AutoScanState is the compatibility view of those legacy global values. Nothing on
// the settings page edits it any more; each source carries its own settings.
type AutoScanState struct {
	Enabled         bool `json:"enabled"`
	IntervalMinutes int  `json:"interval_minutes"`
	// Source tells a reader whether the legacy values came from a saved setting or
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

// ResolveAutoScan returns the options a source is measured against: the process
// configuration only. The stored global override is no longer part of the schedule,
// because the music folder page now configures every source itself, so raising
// HIFIHUB_AUTO_SCAN_INTERVAL changes the default for the sources that kept their
// interval at 0 and HIFIHUB_AUTO_SCAN=false still keeps the whole loop idle.
func (s *Service) ResolveAutoScan() AutoScanOptions {
	s.autoScanMu.Lock()
	defer s.autoScanMu.Unlock()
	return s.autoScanEnv.normalized()
}

// legacyAutoScan reads the global values the removed settings card was enforcing:
// the process configuration with the stored override on top. Only the compatibility
// GET and the boot migration look at them.
func (s *Service) legacyAutoScan() (AutoScanOptions, AutoScanOverride, error) {
	s.autoScanMu.Lock()
	base := s.autoScanEnv
	s.autoScanMu.Unlock()
	over, err := readAutoScanOverride(s.db)
	if err != nil {
		return base.normalized(), AutoScanOverride{}, err
	}
	return base.apply(over), over, nil
}

// GetAutoScan is the compatibility read of the legacy global values. A storage
// failure is returned as an error: a reader must not be shown defaults the server
// just failed to read.
func (s *Service) GetAutoScan() (AutoScanState, error) {
	o, over, err := s.legacyAutoScan()
	if err != nil {
		return AutoScanState{}, err
	}
	return autoScanState(o, over), nil
}

// MigrateAutoScanDefaults converts the sources that used to follow the global card
// to an explicit setting of their own, once, at boot. A row that still says -1 takes
// the value that card was enforcing: on when the legacy global switch was on, off
// when it was off. An interval the console could never have stored is normalised to
// 0, which keeps standing for the startup default of 30 minutes, so a source that
// asked for its own rhythm keeps it. The statements are idempotent: after a run no
// row is left outside {0, 1} or with a half-written interval, so restarting repeats
// the work only in the sense that it changes nothing.
func (s *Service) MigrateAutoScanDefaults() (int64, error) {
	o, over, err := s.legacyAutoScan()
	if err != nil {
		// A corrupt or unreadable legacy row cannot decide anything; the sources
		// then follow the process configuration, which is what an unset row meant.
		slog.Warn("读取定时扫描全局旧值失败，按启动配置换算音乐源", "err", err)
		o, over = s.ResolveAutoScan(), AutoScanOverride{}
	}
	target := int64(AutoScanOff)
	if o.Enabled {
		target = AutoScanOn
	}
	// Count the sources that are about to change rather than adding up the two
	// statements: one row can be touched by both, and the caller wants to know how many
	// music sources the conversion spoke about.
	var sources int64
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM mounts
		WHERE (auto_scan<>0 AND auto_scan<>1) OR scan_interval_min<0 OR scan_interval_min>?`,
		MaxAutoScanMinutes).Scan(&sources); err != nil {
		return 0, err
	}
	if sources == 0 {
		return 0, nil
	}
	if _, err := s.db.Exec(`UPDATE mounts SET auto_scan=? WHERE auto_scan<>0 AND auto_scan<>1`, target); err != nil {
		return 0, err
	}
	if _, err := s.db.Exec(`UPDATE mounts SET scan_interval_min=?
		WHERE scan_interval_min<0 OR scan_interval_min>?`, AutoScanFollowInterval, MaxAutoScanMinutes); err != nil {
		return 0, err
	}
	slog.Info("音乐源自动扫描设置已换算为按源数值", "sources", sources, "auto_scan", target,
		"legacy_enabled", o.Enabled, "legacy_source", autoScanSource(over))
	return sources, nil
}

// NotifyMountScanChange makes one source's scan settings live in the running
// scheduler: the loop wakes so the next wait is timed against the new interval, and
// when the source that was just turned off is the one being walked right now, that
// walk is aborted instead of finishing something nobody asked for.
func (s *Service) NotifyMountScanChange(mountID string, enabled bool) {
	if !enabled {
		if p := s.ScanProgress(); p.Running && p.SourceID == mountID {
			s.autoScanMu.Lock()
			abort := s.autoScanAbort
			s.autoScanMu.Unlock()
			if abort != nil {
				abort()
			}
		}
	}
	s.notifyAutoScan()
}

// autoScanState is the compatibility view of an option set: the source says
// whether the legacy row or the process configuration last decided a field.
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
	// backoff holds when a source that tripped the read-failure breaker may next be
	// walked, and failStreak counts the consecutive breaker trips behind it. Without
	// them a cloud source whose authorization expired would be re-walked on every
	// ordinary interval — hours of hopeless requests, forever.
	backoff    map[string]time.Time
	failStreak map[string]int
}

// pass scans every mounted source whose own settings let it run and that is due.
// Multiple sources can scan in parallel; each source's scan is independent.
// A source turned off, or any source at all while the startup kill switch is off,
// is skipped before its age is looked at. It reports whether any source needs
// the short retry.
func (a *autoScanner) pass(ctx context.Context) bool {
	ms, err := a.s.ListMounts()
	if err != nil {
		slog.Warn("定时增量扫描：读取音乐源失败", "err", err)
		return false
	}
	// Collect sources that are due for scanning
	due := []Mount{}
	for _, m := range ms {
		if ctx.Err() != nil {
			break
		}
		if a.isDue(m) {
			due = append(due, m)
		}
	}
	if len(due) == 0 {
		return false
	}
	// Launch scans in parallel, one goroutine per source
	var wg sync.WaitGroup
	retryCh := make(chan string, len(due))
	for _, m := range due {
		wg.Add(1)
		go func(m Mount) {
			defer wg.Done()
			retry := a.scanSource(ctx, m)
			if retry {
				retryCh <- m.ID
			}
		}(m)
	}
	// Wait for all scans to complete
	wg.Wait()
	close(retryCh)
	// Collect retry requests
	retry := false
	for id := range retryCh {
		a.retrySoon[id] = true
		retry = true
	}
	return retry
}

// isDue reports whether a source is due for a scan based on its interval and last scan time.
func (a *autoScanner) isDue(m Mount) bool {
	if m.Status != StatusMounted {
		delete(a.retrySoon, m.ID)
		delete(a.backoff, m.ID)
		delete(a.failStreak, m.ID)
		return false
	}
	enabled, interval := autoScanFor(m, a.opts)
	if !enabled {
		delete(a.retrySoon, m.ID)
		delete(a.backoff, m.ID)
		delete(a.failStreak, m.ID)
		return false
	}
	// A breaker-delayed source waits out its window; the entry is dropped when it
	// expires so a later success-and-failure cycle starts the doubling fresh from
	// the streak, not from a stale due time.
	if until, ok := a.backoff[m.ID]; ok {
		if time.Now().Before(until) {
			return false
		}
		delete(a.backoff, m.ID)
	}
	minAge := int64(interval / time.Second)
	due := m.LastScan <= 0 || minAge <= 0 || time.Now().Unix()-m.LastScan >= minAge
	return due || a.retrySoon[m.ID]
}

const (
	// autoScanMinBackoff is the first delay a breaker-tripped source gets: an hour
	// at least, so the scheduler never retries a hopeless walk faster than it was
	// already attempting healthy ones.
	autoScanMinBackoff = time.Hour
	// autoScanMaxBackoff caps the doubling: a source left broken for days is
	// retried twice a day, which still recovers by itself once the operator fixes
	// the authorization, while a manual 更新扫描 always works immediately.
	autoScanMaxBackoff = 12 * time.Hour
)

// noteFailure doubles one source's retry window for each consecutive failure-rate
// breaker trip (1h, 2h, 4h … capped at 12h) and returns the delay applied.
func (a *autoScanner) noteFailure(id string) time.Duration {
	if a.backoff == nil {
		a.backoff = map[string]time.Time{}
	}
	if a.failStreak == nil {
		a.failStreak = map[string]int{}
	}
	a.failStreak[id]++
	delay := autoScanMinBackoff << min(a.failStreak[id]-1, 8)
	if delay > autoScanMaxBackoff || delay <= 0 {
		delay = autoScanMaxBackoff
	}
	a.backoff[id] = time.Now().Add(delay)
	return delay
}

// noteSuccess retires the breaker state: a source that scanned through is back on
// its ordinary schedule, and its streak starts over at the next trip.
func (a *autoScanner) noteSuccess(id string) {
	delete(a.backoff, id)
	delete(a.failStreak, id)
}

func (a *autoScanner) scanSource(ctx context.Context, m Mount) (retry bool) {
	// Recheck the source state; it may have changed since isDue
	current, err := a.s.GetMount(m.ID)
	if err != nil {
		slog.Warn("定时增量扫描：读取音乐源失败", "mount", m.ID, "err", err)
		return false
	}
	m = current
	if !a.isDue(m) {
		return false
	}
	// ScanChanges handles per-source locking and cancellation
	res, err := a.s.ScanChanges(ctx, m.ID, false)
	if err != nil {
		switch {
		case ctx.Err() != nil:
			slog.Info("定时增量扫描已取消", "mount", m.ID)
		case errors.Is(err, ErrScanFailureRate):
			// The walk itself stopped early and the source row carries the reason;
			// here the schedule learns to leave this source alone for a while,
			// doubling each time it trips again.
			delay := a.noteFailure(m.ID)
			slog.Warn("定时增量扫描触发失败率熔断，已延后该源下一轮", "mount", m.ID,
				"backoff", delay.String(), "连续熔断", a.failStreak[m.ID])
			return false
		default:
			slog.Warn("定时增量扫描失败", "mount", m.ID, "err", err)
		}
	} else {
		slog.Info("定时增量扫描完成", "mount", m.ID, "count", res.Count,
			"added", res.Added, "updated", res.Updated, "unchanged", res.Unchanged,
			"removed", res.Removed, "deferred", res.Deferred)
		a.noteSuccess(m.ID)
	}
	if res.Deferred > 0 {
		return true
	}
	delete(a.retrySoon, m.ID)
	return false
}

// setAutoScanAbort publishes the cancel function of the pass that is walking now,
// so turning off the source it is walking stops that walk instead of waiting for it
// to end.
func (s *Service) setAutoScanAbort(cancel context.CancelFunc) {
	s.autoScanMu.Lock()
	s.autoScanAbort = cancel
	s.autoScanMu.Unlock()
}

// AutoScanLoop runs update-mode scans until ctx is cancelled. The startup
// configuration is re-read before every wait, and every source's own switch and
// interval are read in the same pass, so editing a source in the settings page takes
// effect without a restart; a kill-switched scan parks on the wake channel instead of
// exiting, so re-enabling it works the same way. The wait starts when a pass
// finishes, so a long NAS walk never overlaps with the next one and a pass that
// had to skip in-flight copies comes back soon instead of waiting a full interval.
func (s *Service) AutoScanLoop(ctx context.Context) {
	a := &autoScanner{s: s, retrySoon: map[string]bool{}}
	wake := s.autoScanNotifier()
	first := true
	for {
		opts := s.ResolveAutoScan()
		a.opts = opts
		if !opts.Enabled {
			if first {
				slog.Info("定时增量扫描已由启动配置关闭，音乐源需手动更新")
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

// nextDelay is how long the loop may idle before it looks again. The startup
// interval is the ceiling, but a source that asked to be scanned sooner must be seen
// sooner, so the shortest interval among the sources that are actually scheduled
// wins. This only decides when the loop looks: pass still skips every source whose
// own age has not elapsed, so a source asking for an hour is not walked on a minute
// tick. A listing failure keeps the previous default rhythm rather than spinning.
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
