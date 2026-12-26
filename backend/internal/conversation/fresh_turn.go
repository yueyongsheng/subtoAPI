package conversation

import (
	"encoding/binary"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/tidwall/gjson"
)

// A client timestamp never grants permission or chooses a question. Only allow
// extra context handling on a fresh, explicit user turn, with the same thread
// as the authenticated HTTP request. Retain the normal grant checks at commit.
func freshUserStart(session, turn, header, body string, received time.Time) (time.Time, bool) {
	if !startFields(header, session, turn, true) || (body != "" && !startFields(body, session, turn, false)) {
		return time.Time{}, false
	}
	id, err := uuid.Parse(turn)
	if err != nil || id.Version() != 7 || id.Variant() != uuid.RFC4122 || id.String() != turn {
		return time.Time{}, false
	}
	born := time.UnixMilli(int64(binary.BigEndian.Uint64(id[:8]) >> 16))
	if born.After(received) || received.Sub(born) > 30*time.Second {
		return time.Time{}, false
	}
	return born, true
}
func startFields(raw, session, turn string, required bool) bool {
	meta := gjson.Parse(raw)
	if !meta.IsObject() {
		return false
	}
	expected := map[string]string{"turn_id": turn, "thread_id": session, "source": "codex", "thread_source": "user", "request_kind": "turn"}
	seen := map[string]bool{}
	ok := true
	meta.ForEach(func(k, v gjson.Result) bool {
		if want, check := expected[k.Str]; check {
			ok = !seen[k.Str] && v.Type == gjson.String && v.Str == want
			seen[k.Str] = true
		}
		return ok
	})
	return ok && (!required || len(seen) == len(expected))
}

func passiveContextLine(text string) bool {
	lower := strings.ToLower(clip(strings.TrimSpace(text), 96))
	for _, prefix := range []string{"<app-context>", "<environment_context>", "<permissions instructions>", "<collaboration_mode>", "<ide_opened_file>", "<ide_selection>"} {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	return false
}
func passiveContext(item gjson.Result) bool {
	content := item.Get("content")
	if content.Type == gjson.String {
		return passiveContextLine(content.Str)
	}
	if !content.IsArray() {
		return false
	}
	ok := false
	content.ForEach(func(_, v gjson.Result) bool {
		ok = v.Get("type").Str == "input_text" && passiveContextLine(v.Get("text").Str)
		return ok
	})
	return ok
}

// Only the trailing user segment of a fresh request is eligible. Tool calls,
// replies, images without text and notifications are hard boundaries. Never
// search arbitrary earlier context for the most recent nonempty question.
func currentUserSegment(input gjson.Result) (gjson.Result, bool) {
	var user gjson.Result
	opaque := false
	input.ForEach(func(_, item gjson.Result) bool {
		role, kind := item.Get("role").Str, item.Get("type").Str
		switch {
		case kind != "" && kind != "message":
			user = gjson.Result{}
			opaque = false
		case role == "developer":
			opaque = opaque || !passiveContext(item)
		case role == "user":
			if !passiveContext(item) {
				user = item
				opaque = false
			}
		default:
			user = gjson.Result{}
			opaque = false
		}
		return true
	})
	return user, opaque
}
