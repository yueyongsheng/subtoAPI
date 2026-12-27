package conversation

import (
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/tidwall/gjson"
)

// Codex app-server can omit source. In that case require both copies of the
// client session and root turn IDs, an explicit user turn and a matching UUIDv7
// timestamp. Never use this compatibility path to recover an opening prompt.
func rootStart(header, body, session, turn string) int64 {
	if !startFields(header, session, turn, false) || (body != "" && !startFields(body, session, turn, false)) {
		return 0
	}
	sid, err := uuid.Parse(session)
	if err != nil || sid.Version() != 7 || sid.Variant() != uuid.RFC4122 || sid.String() != session {
		return 0
	}
	id, err := uuid.Parse(turn)
	if err != nil || id.Version() != 7 || id.Variant() != uuid.RFC4122 || id.String() != turn {
		return 0
	}
	sec, nsec := id.Time().UnixTime()
	born := time.Unix(sec, nsec).UnixMilli()
	stamp := gjson.Get(header, "turn_started_at_unix_ms").Int()
	if stamp < born-1000 || stamp > born+1000 {
		return 0
	}
	expected := map[string]string{
		"session_id": session, "thread_id": session, "root_turn_id": turn, "turn_id": turn,
		"request_kind": "turn", "thread_source": "user", "turn_started_at_unix_ms": strconv.FormatInt(stamp, 10),
	}
	for i, raw := range []string{header, body} {
		if raw == "" {
			continue
		}
		seen := map[string]bool{}
		ok := true
		gjson.Parse(raw).ForEach(func(k, v gjson.Result) bool {
			if want, check := expected[k.Str]; check {
				kind := gjson.String
				if k.Str == "turn_started_at_unix_ms" {
					kind = gjson.Number
				}
				ok = !seen[k.Str] && v.Type == kind && v.String() == want
				seen[k.Str] = true
			}
			return ok
		})
		if !ok || (i == 0 && len(seen) != len(expected)) {
			return 0
		}
	}
	return stamp
}

// A client's steering input can be queued while the gateway delivers an
// answer which the client then suppresses. The serial archive worker keeps a
// bounded set of just-committed response digests. No text, raw client IDs or
// transport state are retained. A restart deliberately loses these hints.
const steerGrace = 10 * time.Second

type finalReceipt struct {
	grant           grant
	match, response string
	root            int64
	finished        time.Time
}

func (s *Service) rememberFinal(a candidate) {
	delete(s.finals, a.thread)
	if a.root == 0 || a.response == "" || a.status != "complete" || a.finished.IsZero() {
		return
	}
	// Evict by completion order only at capacity. A valid request can arrive
	// within seconds and spend much longer generating its replacement reply.
	if len(s.finals) >= 128 {
		var oldest string
		for k, r := range s.finals {
			if oldest == "" || r.finished.Before(s.finals[oldest].finished) {
				oldest = k
			}
		}
		delete(s.finals, oldest)
	}
	if s.finals == nil {
		s.finals = make(map[string]finalReceipt)
	}
	s.finals[a.thread] = finalReceipt{a.grant, a.match, a.response, a.root, a.finished}
}

func (s *Service) racingResponse(a candidate) string {
	if a.supplement == "" || a.root == 0 || !a.stable || !a.continuation || a.request == "" || a.response == "" || (a.status != "complete" && a.status != "truncated" && a.status != "pending") {
		return ""
	}
	r, ok := s.finals[a.thread]
	if !ok || r.grant != a.grant || r.root != a.root || r.match != a.match || r.response == a.response || (a.previous != "" && a.previous != r.response) {
		return ""
	}
	// Use the server's receipt time, not model latency or the client clock.
	if elapsed := a.started.Sub(r.finished); elapsed < 0 || elapsed > steerGrace {
		return ""
	}
	return r.response
}
