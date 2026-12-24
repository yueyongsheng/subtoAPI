package conversation

import (
	"bytes"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/tidwall/gjson"
)

const (
	maxText   = 32 << 10 // Independently bound each half of a 64 KiB turn.
	maxFrame  = 192 << 10
	maxObject = 6*maxText*2 + 512
	maxInput  = 8 << 20
)

var privateText = []*regexp.Regexp{
	regexp.MustCompile("(?s)\x60\x60\x60.*?(?:\x60\x60\x60|$)"),
	regexp.MustCompile(`(?is)-----BEGIN [^-]*PRIVATE KEY-----.*?(?:-----END [^-]*PRIVATE KEY-----|$)`),
	regexp.MustCompile(`(?i)(?:bearer\s+|sk[-_]|gh[pousr]_|github_pat_|AKIA|eyJ)[a-z0-9._+/=-]{4,}`),
	regexp.MustCompile(`(?i)(?:api[-_ ]?key|access[-_ ]?key|secret|password|passwd|authorization|cookie|token|密码|密钥|秘钥|口令)["']?\s*[=:：]\s*[^\r\n]+`),
	regexp.MustCompile(`(?i)[a-z0-9._%+-]+@[a-z0-9.-]+\.[a-z]{2,}|\b1[3-9][0-9]{9}\b|\b[0-9]{17}[0-9X]\b|\b[a-z0-9_+/=-]{40,}\b`),
	regexp.MustCompile(`(?i)\b[a-z]+://[^\s/]+:[^\s/]+@[^\s]+`),
}

func redact(v string) string {
	v = strings.ToValidUTF8(v, "")
	for _, rx := range privateText {
		v = rx.ReplaceAllString(v, "[已隐藏]")
	}
	return strings.TrimSpace(v)
}
func clip(v string, max int) string {
	if len(v) <= max {
		return v
	}
	for max > 0 && !utf8.RuneStart(v[max]) {
		max--
	}
	return v[:max]
}
func textOf(item gjson.Result, kind string) (string, bool) {
	content := item.Get("content")
	if content.Type == gjson.String {
		return strings.Clone(clip(content.Str, maxText)), len(content.Str) > maxText
	}
	var b strings.Builder
	cut := false
	if content.IsArray() {
		content.ForEach(func(_, v gjson.Result) bool {
			if v.Get("type").Str != kind {
				return true
			}
			text := v.Get("text").Str
			if b.Len() > 0 && b.Len() < maxText {
				_ = b.WriteByte('\n')
			}
			if len(text) > maxText-b.Len() {
				cut = true
			}
			_, _ = b.WriteString(clip(text, maxText-b.Len()))
			return !cut
		})
	}
	return b.String(), cut
}
func explicitPrompt(v string) bool {
	v = strings.TrimSpace(v)
	if v == "" {
		return false
	}
	lowered := strings.ToLower(v)
	for _, prefix := range []string{"# agents.md instructions", "<environment_context>", "<system-reminder>", "<permissions instructions>", "<turn_aborted>", "<user_instructions>", "<app-context>", "<subagent_notification>", "<instructions>", "<skill>", "<untrusted", "<image", "<additional_context>", "<ide_", "<file", "<attached", "<context>", "<collaboration_mode>", "<realtime_", "<shell_", "<developer_", "<codex_", "<agent_", "## open tabs", "# context from my ide", "# files mentioned by the user:"} {
		if strings.Contains(lowered, prefix) {
			return false
		}
	}
	return true
}

type candidate struct {
	grant                                      grant
	started                                    time.Time
	thread, match, previous, response, request string
	prompt, answer, status                     string
	continuation, ungrouped, cut, identified   bool
}

// Only the last explicit human message can create a turn. A tool continuation
// can finish an existing, still pending turn but must never recreate old prompts.
func (s *Service) input(g grant, session string, body []byte, started time.Time) (candidate, bool) {
	a := candidate{grant: g, started: started, ungrouped: session == ""}
	if session == "" {
		session = uuid.NewString()
	}
	a.thread = s.digest("thread", g.owner, g.key, g.scope, session)
	root := gjson.ParseBytes(body)
	input := root.Get("input")
	prev := root.Get("previous_response_id").Str
	if prev != "" && len(prev) <= 255 {
		a.previous = s.digest("response", prev)
	}
	var text, messageID string
	ordinal := 0
	var lastKind string
	var lastUser gjson.Result
	if input.Type == gjson.String {
		text = clip(input.Str, maxText)
		a.cut = len(input.Str) > maxText
		lastKind = "human"
	} else if input.IsArray() {
		input.ForEach(func(_, item gjson.Result) bool {
			kind := item.Get("type").Str
			role := item.Get("role").Str
			switch {
			case role == "user" && (kind == "message" || kind == ""):
				ordinal++
				lastUser = item
				lastKind = "human"
			case kind == "function_call_output" || kind == "custom_tool_call_output" || kind == "tool_search_output":
				lastKind = "tool"
			default:
				lastKind = "other"
			}
			return true
		})
	}
	if lastKind == "tool" {
		a.continuation = true
		if a.ungrouped {
			return a, false
		}
	} else if lastKind != "human" {
		return a, false
	}
	if lastUser.Exists() {
		text, a.cut = textOf(lastUser, "input_text")
		messageID = lastUser.Get("id").Str
	}
	// Discard IDE context that precedes the explicit request delimiter.
	if i := strings.LastIndex(text, "## My request:"); i >= 0 {
		text = text[i+len("## My request:"):]
	}
	text = strings.TrimSpace(text)
	if explicitPrompt(text) {
		if messageID != "" {
			a.match = s.digest("message-id", a.thread, messageID)
			a.identified = !a.continuation
		} else {
			a.match = s.digest("message", a.thread, ordinal, text)
		}
		if !a.continuation {
			a.prompt = strings.Clone(text)
		}
	}
	return a, a.prompt != "" || (a.continuation && (a.previous != "" || a.match != ""))
}

// Tap observes only complete SSE data fields successfully written downstream.
// It never holds a gin.Context or a reference to the raw request after Begin.
type Tap struct {
	mu                                                        sync.Mutex
	s                                                         *Service
	item                                                      candidate
	line                                                      []byte
	skip, completed, tools, commentary, final, failed, closed bool
	delta                                                     strings.Builder
}

func (t *Tap) Observe(p []byte) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return
	}
	for len(p) > 0 {
		i := bytes.IndexByte(p, '\n')
		part := p
		if i >= 0 {
			part = p[:i]
		}
		if len(t.line)+len(part) > maxFrame {
			t.skip = true
			t.item.cut = true
		}
		if !t.skip {
			t.line = append(t.line, part...)
		}
		if i < 0 {
			return
		}
		t.endLine()
		p = p[i+1:]
	}
}
func (t *Tap) endLine() {
	if !t.skip && bytes.HasPrefix(t.line, []byte("data:")) {
		data := bytes.TrimSpace(t.line[5:])
		if len(data) > 0 && data[0] == '{' && gjson.ValidBytes(data) {
			t.event(gjson.ParseBytes(data))
		}
	}
	t.line = t.line[:0]
	t.skip = false
}
func (t *Tap) output(v gjson.Result) {
	switch v.Get("type").Str {
	case "function_call", "custom_tool_call", "tool_search_call", "computer_call":
		t.tools = true
	case "message":
		if v.Get("role").Str != "assistant" {
			return
		}
		if v.Get("phase").Str == "commentary" {
			t.commentary = true
			t.delta.Reset()
			return
		}
		if text, cut := textOf(v, "output_text"); text != "" {
			if t.item.answer != "" {
				text = "\n" + text
			}
			space := maxText - len(t.item.answer)
			t.item.answer += clip(text, space)
			t.item.cut = t.item.cut || cut || len(text) > space
			t.final = t.final || v.Get("phase").Str == "final_answer"
		}
	}
}
func (t *Tap) event(ev gjson.Result) {
	switch ev.Get("type").Str {
	case "response.output_item.added":
		t.commentary = ev.Get("item.phase").Str == "commentary"
		t.delta.Reset()
	case "response.output_text.delta":
		if t.commentary {
			return
		}
		d := ev.Get("delta").Str
		remain := maxText - t.delta.Len()
		if len(d) > remain {
			t.item.cut = true
		}
		_, _ = t.delta.WriteString(clip(d, remain))
	case "response.output_text.done":
		if !t.commentary && t.delta.Len() == 0 {
			text := ev.Get("text").Str
			_, _ = t.delta.WriteString(clip(text, maxText))
			t.item.cut = t.item.cut || len(text) > maxText
		}
	case "response.output_item.done":
		t.output(ev.Get("item"))
	case "response.failed", "response.incomplete", "error":
		t.failed = true
	case "response.completed":
		t.completed = true
		if id := ev.Get("response.id").Str; id != "" && len(id) <= 255 {
			t.item.response = t.s.digest("response", id)
		}
		// A completed snapshot repeats item.done events. Prefer its ordered
		// messages once, falling back to the streamed text when output is absent.
		previous := t.item.answer
		t.item.answer = ""
		ev.Get("response.output").ForEach(func(_, item gjson.Result) bool { t.output(item); return true })
		if t.item.answer == "" {
			t.item.answer = previous
		}
	}
}

// Finish returns a small closure retaining only the bounded candidate while the
// independent usage worker obtains the authoritative billing request identifier.
func (t *Tap) Finish() func(string) {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return nil
	}
	t.closed = true
	defer func() { <-t.s.slots }()
	if len(t.line) > 0 {
		t.endLine()
	}
	a := t.item
	if a.answer == "" && !t.commentary {
		a.answer = t.delta.String()
	}
	switch {
	case t.failed || !t.completed:
		a.status = "partial"
	case t.tools && !t.final:
		a.answer = ""
		a.status = "pending"
	case a.answer == "":
		a.status = "partial"
	default:
		a.status = "complete"
	}
	if a.cut {
		a.status = "truncated"
	}
	if t.tools && !t.final {
		a.answer = ""
	}
	s := t.s
	return func(id string) {
		if id == "" || len(id) > 512 {
			return
		}
		job := a
		job.request = strings.Clone(id)
		s.enqueue(job)
	}
}
func shortTitle(v string) string {
	v = strings.TrimSpace(strings.SplitN(v, "\n", 2)[0])
	r := []rune(v)
	if len(r) > 48 {
		v = string(r[:48]) + "…"
	}
	return v
}
func titleAAD(key int64, thread string) string {
	return "title/" + strconv.FormatInt(key, 10) + "/" + thread
}
