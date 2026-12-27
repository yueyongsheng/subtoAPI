package conversation

import (
	"strings"
	"time"
)

// Exchange spans all upstream attempts for a single HTTP request. Only the
// first attempt publishes a question. Each attempt has its own SSE parser.
type Exchange struct {
	s       *Service
	item    candidate
	settled bool
}

// opening is used only on the serial archive worker. The response cannot be
// applied to another copy of the same question, even after an upload failure.
type opening struct{ id int64 }

func (s *Service) BeginLive(owner, key int64, session, metadata string, body []byte, started time.Time) *Exchange {
	return s.BeginLiveStep(owner, key, session, metadata, body, started, false)
}

// BeginLiveStep treats a supplied turn state as a continuation boundary.
func (s *Service) BeginLiveStep(owner, key int64, session, metadata string, body []byte, started time.Time, hasState bool) *Exchange {
	t := s.begin(owner, key, session, metadata, body, started, hasState)
	if t == nil {
		return nil
	}
	a := t.item
	if !a.continuation {
		a.opening = &opening{}
		a.status = "running"
		s.enqueue(a)
		a.status = ""
		a.prompt = ""
	}
	return &Exchange{s: s, item: a}
}

func (x *Exchange) Attempt() *Tap {
	if x == nil {
		return nil
	}
	return &Tap{s: x.s, item: x.item, exchange: x}
}

func (x *Exchange) Close() {
	if x == nil || x.s == nil {
		return
	}
	<-x.s.slots
	if !x.settled {
		a := x.item
		a.supplement = "" // Only the billing callback may commit a user addition.
		a.status = "interrupted"
		x.s.enqueue(a)
	}
	x.s = nil
}

// UsageOnly links a billed attempt whose delivered stream could not establish
// a final answer. It can carry a confirmed user addition but cannot create a
// turn, save a partial answer or mark it complete.
// Capture the immutable grant and identity before Close releases the exchange.
func (x *Exchange) UsageOnly() func(string) {
	if x == nil || x.s == nil || !x.item.stable || x.item.ungrouped || x.settled {
		return nil
	}
	s := x.s
	a := x.item
	a.prompt, a.answer, a.response = "", "", ""
	a.status = "usage"
	return func(id string) {
		if id == "" || len(id) > 512 {
			return
		}
		job := a
		job.request = strings.Clone(id)
		s.enqueue(job)
	}
}
