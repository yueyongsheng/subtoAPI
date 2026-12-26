package conversation

import (
	"context"
	"crypto/hmac"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"
)

// A pre-live release could lose its in-memory opening during replacement.
// An operator can attest to an exact, still-active authorized turn from
// transport metadata. Proofs contain no customer identifiers or text. They
// cannot be supplied by a client, and do nothing until a new billed step.
type handover struct {
	First  int64  `json:"first"`
	Issued int64  `json:"issued"`
	Proof  string `json:"proof"`
}

var errNoOpening = errors.New("no matching open turn")

func (s *Service) loadHandovers(root string) {
	if root == "" || filepath.Dir(filepath.Clean(root)) == filepath.Clean(root) {
		return
	}
	path := filepath.Join(root, ".conversation-handover.json")
	st, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	if err != nil || !st.Mode().IsRegular() || st.Size() > 16<<10 {
		s.failed("handover")
		return
	}
	f, err := os.Open(path) // #nosec G304 -- fixed filename in the operator's data mount
	if err != nil {
		s.failed("handover")
		return
	}
	defer func() { _ = f.Close() }()
	raw, err := io.ReadAll(io.LimitReader(f, (16<<10)+1))
	var entries []handover
	if err != nil || len(raw) > 16<<10 || json.Unmarshal(raw, &entries) != nil || len(entries) > 64 {
		s.failed("handover")
		return
	}
	s.handovers = entries
}

// Check the proof on input to reject any repeated prompt, then again before
// the first durable write. Only a fresh, billed step can create the record.
func (s *Service) handoverStart(a candidate) (time.Time, bool) {
	if !a.stable || !a.identified || a.ungrouped || a.match == "" {
		return time.Time{}, false
	}
	g := a.grant
	now := time.Now()
	for _, h := range s.handovers {
		first, issued := time.Unix(h.First, 0), time.Unix(h.Issued, 0)
		if !first.Before(issued) || a.started.Before(issued) || now.Sub(issued) > 2*time.Hour || !first.Add(time.Duration(g.days)*24*time.Hour).After(now) {
			continue
		}
		want := s.digest("handover-v1", g.owner, g.key, g.scope, g.generation, g.days, a.thread, a.match, h.First, h.Issued)
		if !hmac.Equal([]byte(h.Proof), []byte(want)) {
			continue
		}
		return first, true
	}
	return time.Time{}, false
}

func (s *Service) resume(ctx context.Context, a candidate) error {
	if !a.continuation || a.opening != nil || a.request == "" || a.prompt != "" {
		return ErrDenied
	}
	first, ok := s.handoverStart(a)
	// A fresh live user request with an opaque trailing developer message
	// can record its own billed activity, never a guessed question.
	if a.freshUnclear && a.stable && a.identified && !a.ungrouped && a.match != "" && a.previous == "" {
		first, ok = a.started, true
	}
	if !ok {
		return ErrDenied
	}
	// Recheck consent against the original start under the usual write lock.
	// Never reconstruct the question from a historical user message in input.
	a.started = first
	a.missingPrompt = true
	switch a.status {
	case "pending":
		a.status = "running"
		a.answer = ""
		a.cut = false
	case "complete", "truncated":
		if a.answer == "" {
			return ErrDenied
		}
	default:
		return ErrDenied
	}
	return s.insert(ctx, a, []string{a.request})
}
