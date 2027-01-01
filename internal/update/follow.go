package update

import (
	"context"
	"fmt"
	"time"

	"hifihub/server/internal/domain"
	"hifihub/server/internal/store"
)

// followKV is where the administrator's one-time answer lives. It is a separate
// record from update.server because that one is rewritten by every check and
// every apply, and an upgrade in flight must never overwrite a decision.
const followKV = "update.follow"

// Reason tokens the console translates. They are stable names, not sentences, so
// a policy card never has to echo server-side Chinese into a second language.
const (
	ReasonOff       = "off"
	ReasonUndecided = "undecided"
	ReasonPinned    = "pinned"
	ReasonFrozen    = "frozen"
	ReasonBlocked   = "blocked"
	ReasonUnchecked = "unchecked"
	ReasonCurrent   = "current"
	ReasonNotify    = "notify"
	ReasonSoak      = "soak"
	ReasonReady     = "ready"
	// ReasonManual parks the card on a release the signed chain refuses to jump to
	// unattended from this version: the floor demands the documented manual route.
	ReasonManual = "manual"
)

// maxSoakHours bounds the waiting room. Beyond a week the operator is not
// soaking a release any more, they are holding a version, which is what the
// pinned policy is for.
const maxSoakHours = 168

// defaultFollow derives the starting policy from the deployment settings. An
// environment that spelled out an answer has replied on the administrator's
// behalf; one that stayed silent leaves the question open, so the console asks it
// once instead of assuming unattended restarts were wanted.
func defaultFollow(opt Options) domain.UpdateFollow {
	f := domain.UpdateFollow{Mode: domain.FollowNotify, SoakHours: opt.FollowSoakHours, Source: "config"}
	switch opt.FollowMode {
	case domain.FollowAuto, domain.FollowNotify, domain.FollowPinned:
		f.Mode = opt.FollowMode
		f.Decided = true
	case "":
		switch {
		case opt.AutoApplyExplicit:
			if opt.AutoApply {
				f.Mode = domain.FollowAuto
			}
			f.Decided = true
		case opt.AutoApply && opt.FleetEnabled:
			// Nothing was stated, so this is only the recommended pre-selection: the
			// policy stays undecided and the update loop acts on neither half until an
			// administrator answers.
			f.Mode = domain.FollowAuto
			f.Decided = false
		}
	}
	return f
}

// loadFollow restores the stored policy. An instance that predates the chooser
// inherits the answer its own records already hold, so a switch set months ago is
// neither widened nor lost; an instance that never had one keeps the deployment
// default and, when the deployment stayed silent, the pending question.
func (s *Service) loadFollow(restored bool) domain.UpdateFollow {
	if raw, ok := s.readKV(followKV); ok {
		var f domain.UpdateFollow
		store.FromJSON(raw, &f)
		if validMode(f.Mode) {
			f.SoakHours = clampSoak(f.SoakHours)
			return f
		}
	}
	f := defaultFollow(s.opt)
	if restored {
		f.Source = "inherited"
		f.Mode = domain.FollowNotify
		f.Decided = true
		if s.state.AutoApply {
			f.Mode = domain.FollowAuto
		}
	}
	return f
}

func clampSoak(hours int) int {
	if hours < 0 {
		return 0
	}
	if hours > maxSoakHours {
		return maxSoakHours
	}
	return hours
}

func validMode(m string) bool {
	return m == domain.FollowAuto || m == domain.FollowNotify || m == domain.FollowPinned
}

func (s *Service) persistFollow() { s.writeKV(followKV, store.ToJSON(s.follow)) }

// Follow returns the stored policy together with everything the update loop
// derives from it right now.
func (s *Service) Follow() domain.FollowView {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.followLocked(time.Now().Unix())
}

// followLocked resolves the policy against current state. Callers hold s.mu.
func (s *Service) followLocked(now int64) domain.FollowView {
	f := s.follow
	v := domain.FollowView{
		UpdateFollow: f,
		Enabled:      s.opt.SelfEnabled,
		CheckedAt:    s.state.CheckedAt,
		LastError:    s.state.LastError,
	}
	// Terminals track the server's own version, which only moves when a release was
	// applied deliberately or by auto-follow. So convergence needs a different answer
	// from the self-update half: it stops for an explicit pin or a freeze, and stays
	// alive while the instance is merely undecided or notify-only — that is what lets
	// a container upgraded by image keep its fleet in step with nothing unattended.
	v.FleetActive = s.policy.Enabled && !f.Frozen && f.Mode != domain.FollowPinned
	blocked := s.state.PendingVersion != "" && s.state.AutoFailedVersion == s.state.PendingVersion
	v.PendingVersion = s.state.PendingVersion
	if v.PendingVersion != "" && s.state.PendingSince > 0 && f.SoakHours > 0 {
		v.ReadyAt = s.state.PendingSince + int64(f.SoakHours)*3600
		v.Waiting = now < v.ReadyAt
	}
	switch {
	case !v.Enabled:
		v.Reason = ReasonOff
	case !f.Decided:
		v.Reason = ReasonUndecided
	case f.Mode == domain.FollowPinned:
		v.Reason = ReasonPinned
	case f.Frozen:
		v.Reason = ReasonFrozen
	case blocked:
		v.Reason = ReasonBlocked
	case s.state.CheckedAt == 0:
		v.Reason = ReasonUnchecked
	case !s.state.Available:
		v.Reason = ReasonCurrent
	case s.state.ManualFrom != "":
		// A floor release is inert for the unattended path; the card must say so
		// rather than promise an apply that Tick will never run.
		v.Reason = ReasonManual
		v.ManualFrom = s.state.ManualFrom
	case f.Mode == domain.FollowNotify:
		v.Reason = ReasonNotify
	case v.Waiting:
		v.Reason = ReasonSoak
	default:
		v.Reason = ReasonReady
	}
	v.Active = v.Reason == ReasonReady
	return v
}

// SetFollow records the administrator's answer to the one-time policy question.
// A nil soakHours leaves the configured waiting room untouched, so the console can
// change the mode without silently resetting it.
func (s *Service) SetFollow(mode string, soakHours *int) (domain.FollowView, error) {
	if !validMode(mode) {
		return s.Follow(), fmt.Errorf("升级策略需为 auto、notify 或 pinned")
	}
	soak := -1
	if soakHours != nil {
		if *soakHours < 0 || *soakHours > maxSoakHours {
			return s.Follow(), fmt.Errorf("观察期需在 0..%d 小时", maxSoakHours)
		}
		soak = *soakHours
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.follow.Mode = mode
	if soak >= 0 {
		s.follow.SoakHours = soak
	}
	s.follow.Decided = true
	s.follow.Source = "admin"
	s.follow.DecidedAt = time.Now().Unix()
	// Answering is consent to act, so a release that an earlier unattended attempt
	// gave up on gets its next try under the new policy. The soak clock is not reset:
	// time already spent watching the release is the experience the window is for.
	s.state.AutoFailedVersion = ""
	s.syncAutoApplyLocked()
	s.persistState()
	s.persistFollow()
	return s.followLocked(time.Now().Unix()), nil
}

// SetFollowFrozen parks or resumes the automatic half of the policy. The choice
// itself is kept, so resuming does not need the administrator to reconfigure.
func (s *Service) SetFollowFrozen(frozen bool) domain.FollowView {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.follow.Frozen = frozen
	s.follow.FrozenAt = 0
	if frozen {
		s.follow.FrozenAt = time.Now().Unix()
	}
	s.syncAutoApplyLocked()
	s.persistFollow()
	s.persistState()
	return s.followLocked(time.Now().Unix())
}

// noteAutoFailure records that an unattended apply gave up on this release. The
// block is keyed to the version, so a newer publication reopens the window on its
// own while the failing one waits for a human.
func (s *Service) noteAutoFailure(version string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.state.AutoFailedVersion = version
	s.persistState()
}

// RetryFollow is the one-click recovery on the overview: it clears the failed
// release and the terminals that hit their attempt ceiling, then runs the pass the
// policy would have run. A play gate is not a failure, so it stays a wait.
func (s *Service) RetryFollow(ctx context.Context) (domain.FollowView, int, error) {
	s.mu.Lock()
	s.state.AutoFailedVersion = ""
	if s.state.State == "failed" {
		s.state.State = "idle"
		s.state.LastError = ""
		s.state.Detail = "已重置自动升级，等待下一个检查周期"
	}
	s.persistState()
	s.mu.Unlock()

	retried, err := s.RetrySuspended()
	if err != nil {
		return s.Follow(), retried, err
	}
	v := s.Follow()
	switch {
	case v.Enabled && v.Active:
		if _, e := s.Apply(ctx); e != nil && e != ErrBusy {
			s.noteAutoFailure(s.ServerStatus().Latest)
			return s.Follow(), retried, e
		}
	case v.FleetActive:
		s.Converge(ctx)
	}
	return s.Follow(), retried, nil
}

// RetrySuspended puts every terminal that exhausted its attempts back in the queue
// and reports how many were waiting. Terminals that failed for a real reason will
// fail again, but only after the operator asked for one more round.
func (s *Service) RetrySuspended() (int, error) {
	res, err := s.db.Exec(`UPDATE update_nodes SET attempts=0,state='pending',command_id='',detail='' WHERE state='suspended'`)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}
