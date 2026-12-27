package conversation

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func rootSample(t *testing.T) (string, string) {
	t.Helper()
	session, err := uuid.NewV7()
	require.NoError(t, err)
	turn, err := uuid.NewV7()
	require.NoError(t, err)
	sec, nsec := turn.Time().UnixTime()
	return session.String(), fmt.Sprintf(`{"session_id":%[1]q,"thread_id":%[1]q,"turn_id":%[2]q,"root_turn_id":%[2]q,"request_kind":"turn","thread_source":"user","turn_started_at_unix_ms":%[3]d}`, session.String(), turn.String(), time.Unix(sec, nsec).UnixMilli())
}

func TestSupplementRealClientSequence(t *testing.T) {
	for _, mode := range []string{"open", "racing", "racing-codex", "racing-tools"} {
		t.Run(mode, func(t *testing.T) {
			s, b := isolated(t)
			session, meta := rootSample(t)
			if mode == "racing-codex" {
				meta = strings.Replace(meta, "{", `{"source":"codex",`, 1)
			}
			step := func(body string, state bool) *Exchange {
				return s.BeginLiveStep(1, 11, session, meta, []byte(body), time.Now(), state)
			}
			x := step(mixedQuestion, false)
			require.NotNil(t, x)
			deliverLive(t, s, x, tool, "call")
			f := day(11)
			f.Thread = x.item.thread
			get := func(n int) Row {
				t.Helper()
				p, err := s.Search(t.Context(), 1, f)
				require.NoError(t, err)
				require.Len(t, p.Items, 1)
				require.Equal(t, n, p.Requests)
				return p.Items[0]
			}
			n := 1
			if mode != "open" {
				deliverLive(t, s, step(`{"input":[{"type":"function_call_output","output":"none"}]}`, true), strings.Replace(mixedFinal, "resp_final", "resp_stale", 1), "hidden")
				n++
			}
			before := get(n)
			extra := step(supplementBody, true)
			require.NotNil(t, extra)
			require.True(t, extra.item.continuation)
			require.Equal(t, "请附上日期", extra.item.supplement)
			if mode == "racing-tools" {
				deliverLive(t, s, extra, strings.Replace(tool, "resp_tool", "resp_follow", 1), "follow")
				n++
				running := get(n)
				require.Empty(t, running.Answer)
				require.Equal(t, "running", running.Status)
				extra = step(`{"input":[{"type":"function_call_output","output":"none"}]}`, true)
			}
			deliverLive(t, s, extra, strings.Replace(mixedFinal, "处理完成。", "核对完成。", 1), "visible")
			after := get(n + 1)
			require.Equal(t, "看一下订单\n\n【补充】\n请附上日期", after.Prompt)
			require.Equal(t, "核对完成。\n- 项目一\n- 项目二", after.Answer)
			require.Equal(t, "complete", after.Status)
			require.Equal(t, before.ID, after.ID)
			require.Equal(t, before.Expires, after.Expires)
			require.Equal(t, before.Title, after.Title)
			retireReplaced(t, s)
			require.Len(t, b.data, 1)
		})
	}
}

func TestSupplementNoAmbiguousRoot(t *testing.T) {
	s, _ := sandbox(t)
	session, meta := rootSample(t)
	g := s.policy.Load().grants[11]
	test := func(header, body string) string {
		a, _ := s.input(g, session, header, []byte(body), time.Now(), true)
		return a.supplement
	}
	require.Equal(t, "请附上日期", test(meta, supplementBody))
	for _, f := range []string{"root_turn_id", "turn_started_at_unix_ms", "session_id", "thread_id", "thread_source", "request_kind"} {
		require.Empty(t, test(strings.Replace(meta, `"`+f+`"`, `"other"`, 1), supplementBody))
		require.Empty(t, test(strings.Replace(meta, "{", `{"`+f+`":"unknown",`, 1), supplementBody))
	}
	for _, extra := range []string{`"source":"other"`, `"parent_thread_id":"foreign"`, `"source":null`, `"thread_source":"agent_created_thread"`} {
		require.Empty(t, test(strings.Replace(meta, "{", "{"+extra+",", 1), supplementBody))
	}
}

func TestSupplementTerminalGuards(t *testing.T) {
	s, b := isolated(t)
	ctx := t.Context()
	session, meta := rootSample(t)
	x := s.BeginLive(1, 11, session, meta, []byte(mixedQuestion), time.Now())
	require.NotNil(t, x)
	deliverLive(t, s, x, mixedFinal, "initial")
	retireReplaced(t, s)
	step := s.BeginLiveStep(1, 11, session, meta, []byte(supplementBody), time.Now(), true)
	require.NotNil(t, step)
	tap := step.Attempt()
	tap.Observe([]byte(strings.Replace(mixedFinal, "resp_final", "resp_new", 1)))
	done := tap.Finish()
	require.NotNil(t, done)
	step.Close()
	done("replace")
	a := <-s.queue
	s.queued.Add(-a.weight())
	require.NotEmpty(t, s.racingResponse(a))
	require.ErrorIs(t, s.store(ctx, a), ErrDenied)
	ledger(t, s, a)
	for name, alter := range map[string]func(*candidate){
		"reused reply":           func(c *candidate) { c.response = s.digest("response", "resp_final") },
		"reused bill":            func(c *candidate) { c.request = "initial" },
		"reused text":            func(c *candidate) { c.supplement = "看一下订单" },
		"unrelated task":         func(c *candidate) { c.match = s.digest("another task") },
		"unrelated session":      func(c *candidate) { c.thread = s.digest("another session") },
		"other step":             func(c *candidate) { c.previous = s.digest("another reply") },
		"unconfirmed origin":     func(c *candidate) { c.root = 0 },
		"inconsistent timestamp": func(c *candidate) { c.root++ },
		"generation changed":     func(c *candidate) { c.grant.generation++ },
		"no reply identity":      func(c *candidate) { c.response = "" },
		"usage only":             func(c *candidate) { c.status = "usage"; c.answer = "" },
		"out of order":           func(c *candidate) { c.started = c.started.Add(-time.Second) },
	} {
		t.Run(name, func(t *testing.T) { v := a; alter(&v); require.ErrorIs(t, s.store(ctx, v), ErrDenied) })
	}
	original := s.finals[a.thread]
	late := original
	late.finished = a.started.Add(-steerGrace - time.Nanosecond)
	s.finals[a.thread] = late
	require.ErrorIs(t, s.store(ctx, a), ErrDenied)
	delete(s.finals, a.thread)
	require.ErrorIs(t, s.store(ctx, a), ErrDenied)
	s.finals[a.thread] = original
	later := s.BeginLive(1, 11, session, strings.Replace(freshUserMetadata(t), `"thread_id":"a"`, `"thread_id":"`+session+`"`, 1), []byte(mixedQuestion), time.Now())
	require.NotNil(t, later)
	job := <-s.queue
	s.queued.Add(-job.weight())
	require.NoError(t, s.store(ctx, job))
	later.Close()
	require.ErrorIs(t, s.store(ctx, a), ErrDenied)
	require.Len(t, b.data, 2)
	var n int
	require.NoError(t, s.db.QueryRow(`SELECT count(*) FROM conversation_requests`).Scan(&n))
	require.Equal(t, 1, n)
}
