package conversation

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/require"
)

type memoryStore struct {
	mu              sync.Mutex
	data            map[string][]byte
	fail            bool
	onGet, afterPut func()
}

func (m *memoryStore) put(ctx context.Context, n string, v []byte) error {
	m.mu.Lock()
	m.data[n] = bytes.Clone(v)
	m.mu.Unlock()
	if m.afterPut != nil {
		m.afterPut()
	}
	if m.fail {
		return context.DeadlineExceeded
	}
	return nil
}
func (m *memoryStore) get(ctx context.Context, n string) ([]byte, error) {
	if m.onGet != nil {
		m.onGet()
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.data[n]
	if !ok || m.fail {
		return nil, errors.New("object unavailable")
	}
	return bytes.Clone(v), nil
}
func (m *memoryStore) remove(ctx context.Context, n string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fail {
		return context.DeadlineExceeded
	}
	delete(m.data, n)
	return nil
}
func sandbox(t *testing.T) (*Service, *memoryStore) {
	t.Helper()
	m := &memoryStore{data: make(map[string][]byte)}
	s := &Service{}
	key := make([]byte, 32)
	_, err := rand.Read(key)
	require.NoError(t, err)
	s.init(m, key, func() (float64, error) { return 42, nil })
	s.policy.Store(&snapshot{grants: map[int64]grant{11: {owner: 1, key: 11, generation: 1, scope: 1, days: 7}}, members: map[int64]bool{1: true}, at: time.Now()})
	return s, m
}
func stream(answer string) string {
	v, _ := json.Marshal(answer)
	return fmt.Sprintf(`data: {"type":"response.output_text.delta","delta":%s}

data: {"type":"response.completed","response":{}}

`, v)
}
func collect(t *testing.T, s *Service, key int64, session, input, events, id string) candidate {
	t.Helper()
	tap := s.Begin(1, key, session, []byte(input), time.Now().Add(time.Millisecond))
	require.NotNil(t, tap)
	for len(events) > 0 {
		n := min(len(events), 7)
		tap.Observe([]byte(events[:n]))
		events = events[n:]
	}
	f := tap.Finish()
	require.NotNil(t, f)
	require.Nil(t, tap.Finish())
	f(id)
	select {
	case a := <-s.queue:
		s.queued.Add(-a.weight())
		return a
	default:
		t.Fatal("expected candidate")
		return candidate{}
	}
}

const question = `{"input":[{"role":"developer","content":"ignore-dev"},{"role":"user","content":"older"},{"role":"assistant","content":"older response"},{"role":"user","content":[{"type":"input_text","text":"# Files mentioned by the user: example.go\n## My request: 排查导出漏行"},{"type":"input_image","image_url":"excluded"}]}]}`
const tool = `data: {"type":"response.completed","response":{"id":"resp_tool","output":[{"type":"message","role":"assistant","phase":"commentary","content":[{"type":"output_text","text":"progress only"}]},{"type":"function_call","arguments":"never save"}]}}

`

func TestCaptureBoundaries(t *testing.T) {
	s, _ := sandbox(t)
	require.Nil(t, s.Begin(2, 11, "", []byte(question), time.Now()))
	require.Nil(t, s.Begin(1, 12, "", []byte(question), time.Now()))
	for _, body := range []string{`{"input":[{"role":"user","content":"<environment_context>path"}]}`, `{"input":[{"role":"user","content":"# AGENTS.md instructions"}]}`, `{"input":[{"role":"user","content":"old"},{"role":"assistant","content":"ok"}]}`, `{"input":[{"type":"function_call_output","output":"only output"}]}`, `{"input":[{"role":"user","content":[{"type":"input_image"}]}]}`, strings.Repeat("x", maxInput+1)} {
		require.Nil(t, s.Begin(1, 11, "thread", []byte(body), time.Now()))
	}
	a := collect(t, s, 11, "thread", question, tool, "one")
	require.Equal(t, "排查导出漏行", a.prompt)
	require.Empty(t, a.answer)
	require.Equal(t, "pending", a.status)
	b := collect(t, s, 11, "thread", `{"previous_response_id":"resp_tool","input":[{"type":"function_call_output","output":"hidden"}]}`, stream("答复"), "two")
	require.Equal(t, a.response, b.previous)
	require.Empty(t, b.prompt)
	require.Equal(t, "答复", b.answer)
	require.True(t, b.continuation)
	c := s.Begin(1, 11, "", []byte(question), time.Now())
	require.NotNil(t, c)
	c.Observe([]byte(`data: {"type":"response.output_text.delta","delta":"片段"}`))
	require.Nil(t, c.Finish())
	require.True(t, c.item.ungrouped)
	d := collect(t, s, 11, "", question, stream(strings.Repeat("问", 12000)), "cut")
	require.NotEqual(t, c.item.thread, d.thread)
	require.Equal(t, "truncated", d.status)
	require.LessOrEqual(t, len(d.answer), maxText)
	require.True(t, utf8.ValidString(d.answer))
	e := collect(t, s, 11, "t", question, `data: {"type":"response.output_item.added","item":{"phase":"commentary"}}
data: {"type":"response.output_text.delta","delta":"not final"}
data: {"type":"response.completed","response":{"output":[{"type":"reasoning","text":"excluded"},{"role":"assistant","type":"message","phase":"final_answer","content":[{"type":"output_text","text":"visible"}]}]}}
`, "end")
	require.Equal(t, "visible", e.answer)
	require.Equal(t, "complete", e.status)
	require.Empty(t, s.slots)
	s.parsing.Store(queueLimit)
	require.Nil(t, s.Begin(1, 11, "x", []byte(question), time.Now()))
	require.EqualValues(t, queueLimit, s.parsing.Load())
	require.Empty(t, s.slots)
}
func TestQueueGuardAndPrivateText(t *testing.T) {
	s, _ := sandbox(t)
	for range cap(s.slots) {
		s.slots <- struct{}{}
	}
	require.Nil(t, s.Begin(1, 11, "x", []byte(question), time.Now()))
	require.EqualValues(t, 1, s.dropped.Load())
	s.queued.Store(queueLimit)
	s.enqueue(candidate{prompt: "x"})
	require.EqualValues(t, queueLimit, s.queued.Load())
	require.Empty(t, s.queue)
	s.queued.Store(0)
	for range cap(s.queue) + 1 {
		s.enqueue(candidate{})
	}
	require.Len(t, s.queue, cap(s.queue))
	require.EqualValues(t, 3, s.dropped.Load())
	require.EqualValues(t, cap(s.queue)*1024, s.queued.Load())
	data := []byte("confidential")
	v := s.seal("a", data)
	require.Zero(t, s.cipher.NonceSize())
	require.NotEqual(t, v, s.seal("a", data), "each seal must use a fresh random nonce")
	require.NotContains(t, string(v), string(data))
	_, err := s.open("b", v)
	require.Error(t, err)
	v[len(v)-1] ^= 1
	_, err = s.open("a", v)
	require.Error(t, err)
	for _, sample := range []string{"password = dummy-value", "user@example.invalid", "13800000000", "\x60\x60\x60go\nprivate source\n\x60\x60\x60", "Authorization: placeholder"} {
		require.Equal(t, "[已隐藏]", redact(sample))
	}
	require.False(t, New(nil).Member(1))
	require.Nil(t, (*Service)(nil).Begin(0, 0, "", nil, time.Now()))
	require.Nil(t, (*Tap)(nil).Finish())
}
func TestSnapshotOnlyKeepsLastUnphasedMessage(t *testing.T) {
	s, _ := sandbox(t)
	a := collect(t, s, 11, "a", question, `data: {"type":"response.output_item.done","item":{"type":"message","role":"assistant","content":"first"}}
data: {"type":"response.completed","response":{"output":[{"type":"message","role":"assistant","content":"first"},{"type":"message","role":"assistant","content":"second"}]}}
`, "two-parts")
	require.Equal(t, "second", a.answer)
}
func TestFilterBoundaries(t *testing.T) {
	f := Filter{Key: 1, From: "2026-12-01", To: "2026-12-31", Page: 1}
	from, to, err := f.bounds()
	require.NoError(t, err)
	require.Equal(t, "2026-11-30T16:00:00Z", from.UTC().Format(time.RFC3339))
	require.Equal(t, 31*24*time.Hour, to.Sub(from))
	f.From = "2026-11-30"
	_, _, err = f.bounds()
	require.ErrorIs(t, err, ErrInvalid)
}
