package conversation

import (
	"errors"
	"time"
)

// These observations describe the last hour on this instance, never past
// ledger entries. No request identifiers, raw errors, prompts or model output.
type Diagnostic struct {
	Reason  string     `json:"reason,omitempty"`
	At      *time.Time `json:"at,omitempty"`
	ChildAt *time.Time `json:"child_at,omitempty"`
}

type observation struct {
	generation, scope int64
	reason            string
	at                time.Time
}

func (s *Service) note(g grant, reason string) {
	if g.key <= 0 {
		return
	}
	s.observed.Store([2]int64{g.key, 0}, observation{g.generation, g.scope, reason, time.Now()})
}

// NoteChild is deliberately separate so a high volume of delegated calls
// cannot hide what happened to the main turn.
func (s *Service) NoteChild(owner, key int64) {
	p := s.policy.Load()
	if p == nil || p.blocked != "" || time.Since(p.at) > time.Minute {
		return
	}
	if g, ok := p.grants[key]; ok && g.owner == owner {
		s.observed.Store([2]int64{key, 1}, observation{g.generation, g.scope, "", time.Now()})
	}
}

func (s *Service) diagnostic(key, scope, generation int64, from, to time.Time) *Diagnostic {
	var d Diagnostic
	for i := range int64(2) {
		v, ok := s.observed.Load([2]int64{key, i})
		if !ok {
			continue
		}
		o, valid := v.(observation)
		if !valid || o.generation != generation || o.scope != scope || time.Since(o.at) >= time.Hour || o.at.Before(from) || (!to.IsZero() && !o.at.Before(to)) {
			continue
		}
		if i == 0 {
			d.Reason = o.reason
			d.At = &o.at
		} else {
			d.ChildAt = &o.at
		}
	}
	if d.ChildAt == nil && d.At == nil {
		return nil
	}
	return &d
}

func (s *Service) noteResult(a candidate, err error) {
	switch {
	case err == nil && a.status == "usage":
		return // A receipt does not describe the state of the conversation.
	case errors.Is(err, errQuota):
		s.note(a.grant, "quota")
	case errors.Is(err, ErrDenied):
		// Only explain a rejected continuation. rootStart validates the user,
		// thread, root turn and UUIDv7 clock. Allow its one-second tolerance
		// at the boundary. Never infer timing from session age or usage alone.
		if a.continuation && a.root > 0 && a.root < a.grant.sinceMS-1000 {
			s.note(a.grant, "before_recording")
		} else if a.continuation {
			s.note(a.grant, "unmatched")
		} else {
			s.note(a.grant, "skipped")
		}
	case err != nil:
		s.note(a.grant, "failure")
	case a.status == "interrupted":
		s.note(a.grant, "interrupted")
	case a.status == "complete" || a.status == "truncated":
		s.note(a.grant, "complete")
	default:
		s.note(a.grant, "running")
	}
}
