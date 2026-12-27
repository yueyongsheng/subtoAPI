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
	maxText            = 32 << 10  // Independently bound each half of a 64 KiB turn.
	maxFrame           = 192 << 10 // Normal line buffer and text processing limit.
	maxEnvelope        = 1 << 20   // Bound transient parsing separately from stored text.
	largeEnvelopeSlots = 4
	maxObject          = 6*maxText*2 + 512
	maxInput           = 8 << 20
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

type candidate struct {
	root                                       int64
	finished                                   time.Time
	missingPrompt                              bool
	freshUnclear                               bool
	opening                                    *opening
	stable                                     bool
	grant                                      grant
	started                                    time.Time
	thread, match, previous, response, request string
	prompt, supplement, answer, status         string
	continuation, ungrouped, cut, identified   bool
}

// Only the last explicit human message can create a turn. A tool continuation
// can finish an existing, still pending turn but must never recreate old prompts.
func (s *Service) input(g grant, session, metadata string, body []byte, started time.Time, hasState bool) (candidate, bool) {
	a := candidate{grant: g, started: started, ungrouped: session == ""}
	if session == "" {
		session = uuid.NewString()
	}
	a.thread = s.digest("thread", g.owner, g.key, g.scope, session)
	root := gjson.ParseBytes(body)
	bodyMeta := root.Get("client_metadata.x-codex-turn-metadata").String()
	if ChildTaskMetadata(metadata) {
		s.NoteChild(g.owner, g.key)
		return a, false
	}
	// A checkpoint can reuse both identifiers and emit a completed assistant
	// message. Reject background requests before creating an Exchange, so
	// neither Finish nor Close can change the user's live turn.
	if !mainRequest(metadata) || !mainRequest(bodyMeta) {
		return a, false
	}
	turn, valid := clientTurn(metadata, bodyMeta)
	if !valid {
		s.note(g, "skipped")
		return a, false
	}
	if root.Get("model").Str == "codex-auto-review" {
		return a, false
	}
	if ChildTaskMetadata(bodyMeta) || root.Get("client_metadata.x-openai-subagent").String() != "" || root.Get("client_metadata.x-codex-parent-thread-id").String() != "" {
		s.NoteChild(g.owner, g.key)
		return a, false
	}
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
		plain := withoutMedia(promptText(input.Str))
		text = clip(plain, maxText)
		a.cut = len(plain) > maxText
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
			case kind == "function_call_output" || kind == "custom_tool_call_output" || kind == "tool_search_output" || kind == "computer_call_output" || kind == "local_shell_call_output" || kind == "shell_call_output" || kind == "apply_patch_call_output" || kind == "mcp_approval_response":
				lastKind = "tool"
			default:
				lastKind = "other"
			}
			return true
		})
	}
	if lastKind != "tool" && checkpointInstruction(input, lastUser) {
		return a, false
	}
	// Stable transport identity is independent of the last input item. Codex
	// can end a step with a developer message, an automatic notification or
	// a compacted context. Never recover a prompt by walking back through it.
	if turn != "" && !a.ungrouped {
		a.match = s.digest("codex-turn", a.thread, turn)
		a.stable, a.identified = true, true
		a.root = rootStart(metadata, bodyMeta, session, turn)
		_, attested := s.handoverStart(a)
		if !attested && !hasState && prev == "" && input.IsArray() && (lastKind == "other" || (lastKind == "human" && passiveContext(lastUser))) {
			if first, fresh := freshUserStart(session, turn, metadata, bodyMeta, started); fresh {
				current, opaque := currentUserSegment(input)
				if current.Exists() && !checkpointInstruction(input, current) {
					plain, cut := textOf(current, "input_text")
					if plain != "" {
						a.started = first
						a.continuation, a.freshUnclear = opaque, opaque
						if !opaque {
							a.prompt = strings.Clone(plain)
							a.cut = cut
						}
						return a, true
					}
				}
			}
		}
		if attested || lastKind != "human" {
			a.cut = false
			a.continuation = true
			return a, true
		}
	}
	if lastKind == "tool" {
		a.continuation = true
		if a.ungrouped {
			s.note(g, "unmatched")
			return a, false
		}
	} else if lastKind != "human" {
		s.note(g, "no_text")
		return a, false
	}
	if lastUser.Exists() {
		text, a.cut = textOf(lastUser, "input_text")
		messageID = lastUser.Get("id").Str
	}
	if text != "" {
		// A follow-up within a running turn must never open a second turn.
		// Trust only the terminal explicit user message and consistent metadata.
		if a.stable && hasState {
			if (metadata != "" && !startFields(metadata, session, turn, false)) ||
				(bodyMeta != "" && !startFields(bodyMeta, session, turn, false)) {
				s.note(g, "unmatched")
				return a, false
			}
			a.continuation = true
			if lastUser.Exists() && (a.root != 0 || startFields(metadata, session, turn, true)) && !localImageDiagnostic(text) {
				a.supplement = strings.Clone(text)
			} else {
				a.cut = false
			}
			return a, true
		}
		if !a.stable {
			if messageID != "" {
				a.match = s.digest("message-id", a.thread, messageID)
				a.identified = !a.continuation
			} else {
				a.match = s.digest("message", a.thread, ordinal, text)
			}
		}
		if !a.continuation {
			a.prompt = strings.Clone(text)
		}
	} else if a.stable && (a.previous != "" || input.Type == gjson.String || input.Get("1").Exists() ||
		lastUser.Get("content").Type == gjson.String || lastUser.Get(`content.#(type=="input_text")`).Exists()) {
		// A filtered wrapper can continue only an existing or explicitly attested
		// main turn. A standalone image still creates no history.
		a.continuation = true
		a.cut = false
	}
	ok := a.prompt != "" || (a.continuation && (a.previous != "" || a.match != ""))
	if !ok {
		s.note(g, "no_text")
	}
	return a, ok
}

// Tap observes only complete SSE data fields successfully written downstream.
// It never holds a gin.Context or a reference to the raw request after Begin.
type Tap struct {
	exchange                                               *Exchange
	mu                                                     sync.Mutex
	s                                                      *Service
	item                                                   candidate
	line                                                   []byte
	large                                                  bool
	skip, completed, tools, ignored, final, failed, closed bool
	sawMessage, explicit, answerCut, deltaCut              bool
	delta                                                  strings.Builder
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
		if !t.skip && (len(part) > maxEnvelope-len(t.line) ||
			(len(t.line)+len(part) > maxFrame && !t.reserveLarge())) {
			t.skip = true
			// An oversized item could hide a tool or a phase change.
			t.failed = true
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

// Large tool schemas and encrypted reasoning can share a terminal frame with
// a short final message. Reserve only while consuming that line. Never wait on
// other streams and never raise the prompt, delta or persisted object limits.
func (t *Tap) reserveLarge() bool {
	if t.large {
		return true
	}
	if t.s.largeFrames.Add(1) > largeEnvelopeSlots {
		t.s.largeFrames.Add(-1)
		return false
	}
	t.large = true
	buf := make([]byte, len(t.line), maxEnvelope)
	copy(buf, t.line)
	t.line = buf
	return true
}
func (t *Tap) endLine() {
	if !t.skip && bytes.HasPrefix(t.line, []byte("data:")) {
		data := bytes.TrimSpace(t.line[5:])
		if len(data) > 0 && data[0] == '{' && gjson.ValidBytes(data) {
			t.event(gjson.ParseBytes(data))
		}
	}
	if t.large {
		t.line = nil
		t.large = false
		t.s.largeFrames.Add(-1)
	} else {
		t.line = t.line[:0]
	}
	t.skip = false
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

func assistantText(item gjson.Result) bool {
	if item.Get("type").Str != "message" || item.Get("role").Str != "assistant" {
		return false
	}
	phase := item.Get("phase").Str
	return phase == "" || phase == "final_answer"
}

func (t *Tap) output(item gjson.Result) {
	kind := item.Get("type").Str
	switch kind {
	case "function_call", "custom_tool_call", "tool_search_call", "computer_call", "local_shell_call", "shell_call", "apply_patch_call", "mcp_approval_request":
		t.tools = true
	}
	if kind != "message" {
		return
	}
	t.sawMessage = true
	status := item.Get("status").Str
	if !assistantText(item) || (status != "" && status != "completed") {
		if !t.final {
			t.item.answer = ""
		}
		return
	}
	final := item.Get("phase").Str == "final_answer"
	if !final && t.final {
		return
	}
	// A snapshot can repeat streamed items and include unphased progress.
	// Keep a single final message, preserving all its text parts in order.
	t.item.answer, t.answerCut = textOf(item, "output_text")
	t.final = final
}

func (t *Tap) event(ev gjson.Result) {
	switch ev.Get("type").Str {
	case "response.output_item.added":
		item := ev.Get("item")
		t.ignored = !assistantText(item)
		t.explicit = item.Get("phase").Str == "final_answer"
		t.delta.Reset()
		t.deltaCut = false
	case "response.output_text.delta", "response.output_text.done":
		if t.ignored {
			return
		}
		d := ev.Get("delta").Str
		if ev.Get("type").Str == "response.output_text.done" {
			if t.delta.Len() > 0 {
				return
			}
			d = ev.Get("text").Str
		}
		remain := maxFrame - t.delta.Len()
		t.deltaCut = t.deltaCut || len(d) > remain
		_, _ = t.delta.WriteString(clip(d, remain))
	case "response.output_item.done":
		t.output(ev.Get("item"))
	case "response.failed", "response.incomplete", "error", "response.cancelled":
		t.failed = true
	case "response.completed":
		if status := ev.Get("response.status").Str; status != "" && status != "completed" {
			t.failed = true
			return
		}
		t.completed = true
		if ev.Get("response.output.0").Exists() && !t.explicit {
			t.ignored = true
		}
		if id := ev.Get("response.id").Str; id != "" && len(id) <= 255 {
			t.item.response = t.s.digest("response", id)
		}
		ev.Get("response.output").ForEach(func(_, item gjson.Result) bool { t.output(item); return true })
	}
}

// Only final replies can complete an existing question. A tool step may
// attach a billing reference, never the tool output or a progress message.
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
	if t.exchange == nil {
		defer func() { <-t.s.slots }()
	}
	if len(t.line) > 0 {
		t.endLine()
	}
	if t.failed || !t.completed {
		return nil
	}
	a := t.item
	if (!t.sawMessage || (t.explicit && !t.final)) && !t.ignored && !t.deltaCut {
		plain := replyText(t.delta.String())
		a.answer = clip(plain, maxText)
		t.answerCut = len(plain) > maxText
		t.final = t.explicit
	}
	switch {
	case (t.tools && !t.final) || (a.stable && a.continuation && a.answer == "" && !t.final):
		// A completed context-only step can be accounted for without persisting
		// its notifications, tool results, progress text or any intermediate data.
		if a.ungrouped {
			return nil
		}
		a.answer = ""
		a.status = "pending"
	case a.answer == "":
		return nil
	case a.cut || t.answerCut:
		a.status = "truncated"
	default:
		a.status = "complete"
	}
	if t.exchange != nil {
		t.exchange.settled = true
		a.finished = time.Now()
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

// Older clients omit request_kind. An explicit kind must unambiguously
// describe ordinary turn sampling, including a tool continuation.
func mainRequest(raw string) bool {
	if raw == "" {
		return true
	}
	meta := gjson.Parse(raw)
	if !meta.IsObject() {
		return false
	}
	seen, ok := false, true
	meta.ForEach(func(k, v gjson.Result) bool {
		if k.Str == "request_kind" {
			ok = !seen && v.Type == gjson.String && v.Str == "turn"
			seen = true
		}
		return ok
	})
	return ok
}

// Header and body can both carry turn metadata. Do not choose between
// conflicting identifiers or preserve any of the raw metadata.
func clientTurn(sources ...string) (string, bool) {
	var turn string
	for _, raw := range sources {
		if raw == "" {
			continue
		}
		if !gjson.Valid(raw) {
			return "", false
		}
		v := gjson.Get(raw, "turn_id")
		if !v.Exists() || v.Type == gjson.Null {
			continue
		}
		if v.Type != gjson.String || len(v.Str) > 255 || strings.TrimSpace(v.Str) == "" || (turn != "" && turn != v.Str) {
			return "", false
		}
		turn = v.Str
	}
	return turn, true
}
