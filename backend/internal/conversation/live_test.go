package conversation

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

const liveMeta = `{"thread_id":"main","turn_id":"turn-A"}`

func TestLiveQuestionVisibleBeforeFirstByte(t *testing.T) {
	s, b := isolated(t)
	s.start()
	defer s.Close()
	x := s.BeginLive(1, 11, "session", liveMeta, []byte(mixedQuestion), time.Now().Add(time.Millisecond))
	require.NotNil(t, x)
	defer x.Close()
	require.Eventually(t, func() bool { return s.queued.Load() == 0 }, 3*time.Second, time.Millisecond*10)
	f := day(11)
	page, err := s.Search(t.Context(), 1, f)
	require.NoError(t, err)
	require.Len(t, page.Items, 1)
	require.Equal(t, "running", page.Items[0].Status)
	require.Equal(t, 1, page.Items[0].OpenTurns)
	require.Zero(t, page.Items[0].Requests)
	require.Zero(t, page.Items[0].Pending)
	require.Zero(t, page.Cost)
	f.Thread = page.Items[0].Thread
	detail, err := s.Search(t.Context(), 3, f)
	require.NoError(t, err)
	require.Len(t, detail.Items, 1)
	require.Equal(t, "看一下订单", detail.Items[0].Prompt)
	require.Empty(t, detail.Items[0].Answer)
	require.Len(t, b.data, 1)
	for _, v := range b.data {
		require.NotContains(t, string(v), "订单")
	}
}

func deliverLive(t *testing.T, s *Service, x *Exchange, event, request string) {
	t.Helper()
	tap := x.Attempt()
	require.NotNil(t, tap)
	tap.Observe([]byte(event))
	done := tap.Finish()
	require.NotNil(t, done)
	x.Close()
	job := candidate{grant: grant{key: 11}, request: request}
	ledger(t, s, job)
	done(request)
	for len(s.queue) > 0 {
		a := <-s.queue
		s.queued.Add(-a.weight())
		require.NoError(t, s.store(t.Context(), a))
	}
}

func TestLiveAcrossMidnightRestartAndCompaction(t *testing.T) {
	s, b := isolated(t)
	ctx := t.Context()
	live := func(body string) *Exchange {
		return s.BeginLive(1, 11, "thread", liveMeta, []byte(body), time.Now().Add(time.Millisecond))
	}
	x := live(mixedQuestion)
	require.NotNil(t, x)
	require.Nil(t, x.Attempt().Finish()) // no output on the first upstream attempt
	deliverLive(t, s, x, tool, "step1")
	_, err := s.db.Exec(`UPDATE conversation_keys SET consent_at=now()-interval '3 days';UPDATE conversation_turns SET created_at=now()-interval '25 hours';UPDATE usage_logs SET created_at=now()-interval '25 hours'`)
	require.NoError(t, err)
	// A brand-new process has only the durable archive, matching key and grants.
	s = &Service{db: s.db, bucket: b, matchKey: s.matchKey, cipher: s.cipher, disk: s.disk, queue: make(chan candidate, 512), slots: make(chan struct{}, 32), readers: make(chan struct{}, 3), aggregating: make(chan struct{}, 1)}
	s.refresh()
	follow := `{"input":[{"role":"user","content":"Another language model started to solve this problem"},{"type":"function_call_output","output":"hidden"}]}`
	deliverLive(t, s, live(follow), `data: {"type":"response.completed","response":{"id":"resp_more","output":[{"type":"function_call"}]}}`, "step2")
	f := day(11)
	p, err := s.Search(ctx, 1, f)
	require.NoError(t, err)
	require.Len(t, p.Items, 1)
	require.Equal(t, "running", p.Items[0].Status)
	require.Equal(t, 1, p.Requests)
	deliverLive(t, s, live(follow), mixedFinal, "step3")
	f.Thread = p.Items[0].Thread
	f.From = time.Now().In(beijing).AddDate(0, 0, -2).Format(time.DateOnly)
	p, err = s.Search(ctx, 1, f)
	require.NoError(t, err)
	require.Len(t, p.Items, 1)
	require.Equal(t, "complete", p.Items[0].Status)
	require.Zero(t, p.Items[0].OpenTurns)
	require.Equal(t, "看一下订单", p.Items[0].Prompt)
	require.Equal(t, "处理完成。\n- 项目一\n- 项目二", p.Items[0].Answer)
	require.Equal(t, 3, p.Requests)
	require.InDelta(t, 0.0375, p.Cost, 0.000001)
	require.Empty(t, s.slots)
}

func retireReplaced(t *testing.T, s *Service) {
	t.Helper()
	_, err := s.db.Exec(`UPDATE conversation_objects SET purge_after=now() WHERE turn_id IS NULL`)
	require.NoError(t, err)
	require.NoError(t, s.sweep(t.Context()))
}

func TestLiveIdleResumeStopAndDelete(t *testing.T) {
	s, b := isolated(t)
	ctx := t.Context()
	begin := func(meta, body string) *Exchange {
		return s.BeginLive(1, 11, "session", meta, []byte(body), time.Now().Add(time.Millisecond))
	}
	deliverLive(t, s, begin(liveMeta, question), tool, "begin")
	_, err := s.db.Exec(`UPDATE conversation_keys SET consent_at=now()-interval '5 hours';UPDATE conversation_turns SET created_at=now()-interval '4 hours';UPDATE usage_logs SET created_at=now()-interval '3 hours'`)
	require.NoError(t, err)
	f := day(11)
	f.From = time.Now().In(beijing).AddDate(0, 0, -1).Format(time.DateOnly)
	status := func(want string) Row {
		p, e := s.Search(ctx, 1, f)
		require.NoError(t, e)
		require.Len(t, p.Items, 1)
		require.Equal(t, want, p.Items[0].Status)
		return p.Items[0]
	}
	first := status("waiting")
	deliverLive(t, s, begin(liveMeta, toolResult("resp_tool")), `data: {"type":"response.completed","response":{"id":"resp_2","output":[{"type":"function_call"}]}}`, "continued")
	require.Equal(t, first.Expires, status("running").Expires)
	require.NoError(t, s.Recording(ctx, 1, 11, 2, false, false))
	status("interrupted")
	require.NoError(t, s.Recording(ctx, 1, 11, 3, true, true))
	status("interrupted")
	late := begin(liveMeta, toolResult("resp_2"))
	tap := late.Attempt()
	tap.Observe([]byte(stream("too late")))
	tap.Finish()("late")
	late.Close()
	require.ErrorIs(t, s.store(ctx, <-s.queue), ErrDenied)
	require.NoError(t, s.AdminDelete(ctx, testAdmin, 1, 11, previewThread(t, s, 11, first.Thread)))
	retireReplaced(t, s)
	require.Empty(t, b.data)
	p, err := s.Search(ctx, 1, f)
	require.NoError(t, err)
	require.Empty(t, p.Items)
}

func TestHistoryLatestQuestionDeterminesThreadState(t *testing.T) {
	s, _ := isolated(t)
	ctx := t.Context()
	begin := func(meta, body string) *Exchange {
		return s.BeginLive(1, 11, "session", meta, []byte(body), time.Now().Add(time.Millisecond))
	}
	deliverLive(t, s, begin(liveMeta, question), tool, "earlier")
	_, err := s.db.Exec(`UPDATE conversation_keys SET consent_at=now()-interval '5 hours';
 UPDATE conversation_turns SET created_at=now()-interval '4 hours';
 UPDATE usage_logs SET created_at=now()-interval '3 hours'`)
	require.NoError(t, err)
	const second = `{"thread_id":"main","turn_id":"turn-B"}`
	deliverLive(t, s, begin(second, `{"input":"new question"}`), stream("new answer"), "newer")

	f := day(11)
	f.From = time.Now().In(beijing).AddDate(0, 0, -1).Format(time.DateOnly)
	page, err := s.Search(ctx, 1, f)
	require.NoError(t, err)
	require.Len(t, page.Items, 1)
	row := page.Items[0]
	require.Equal(t, "complete", row.Status)
	require.Equal(t, 2, row.Turns)
	require.Equal(t, 2, row.Requests)
	require.Equal(t, 1, row.OpenTurns)
	f.Thread = row.Thread
	detail, err := s.Search(ctx, 1, f)
	require.NoError(t, err)
	require.Len(t, detail.Items, 2)
	require.Equal(t, "new answer", detail.Items[0].Answer)
	require.Equal(t, "waiting", detail.Items[1].Status)
	require.Empty(t, detail.Items[1].Answer)

	// A later tool step for the older question updates activity, not the latest question.
	deliverLive(t, s, begin(liveMeta, toolResult("resp_tool")),
		`data: {"type":"response.completed","response":{"id":"resp_late","output":[{"type":"function_call"}]}}`, "late-step")
	f.Thread = ""
	page, err = s.Search(ctx, 3, f)
	require.NoError(t, err)
	require.Len(t, page.Items, 1)
	require.Equal(t, "complete", page.Items[0].Status)
	require.Equal(t, row.ID, page.Items[0].ID)
	require.True(t, page.Items[0].At.After(row.At))
	require.Equal(t, 3, page.Requests)
	require.Equal(t, 1, page.Items[0].OpenTurns)

	deliverLive(t, s, begin(liveMeta, toolResult("resp_late")), stream("resumed answer"), "late-answer")
	f.Thread = row.Thread
	detail, err = s.Search(ctx, 1, f)
	require.NoError(t, err)
	require.Len(t, detail.Items, 2)
	require.Equal(t, "resumed answer", detail.Items[0].Answer)
	require.Equal(t, "new answer", detail.Items[1].Answer)
	require.Equal(t, 4, detail.Requests)
}

func TestLiveParallelTurnsAndConflictingReferences(t *testing.T) {
	s, _ := isolated(t)
	ctx := t.Context()
	start := func(meta, body string) *Exchange {
		return s.BeginLive(1, 11, "thread", meta, []byte(body), time.Now().Add(time.Millisecond))
	}
	const second = `{"thread_id":"main","turn_id":"turn-B"}`
	require.Nil(t, start(`{"turn_id":"A","parent_thread_id":"child"}`, question))
	require.Nil(t, start(liveMeta, `{"client_metadata":{"x-codex-turn-metadata":{"turn_id":"B"}},"input":"not safe to join"}`))
	require.Nil(t, start(liveMeta, `{"input":[{"role":"user","content":[{"type":"input_image"}]}]}`))
	deliverLive(t, s, start(liveMeta, `{"input":"first"}`), tool, "1")
	deliverLive(t, s, start(second, `{"input":"second"}`), `data: {"type":"response.completed","response":{"id":"resp_two","output":[{"type":"function_call"}]}}`, "2")
	bad := start(second, toolResult("resp_tool"))
	tp := bad.Attempt()
	tp.Observe([]byte(stream("wrong answer")))
	tp.Finish()("bad")
	bad.Close()
	a := <-s.queue
	s.queued.Add(-a.weight())
	require.ErrorIs(t, s.store(ctx, a), ErrDenied)
	deliverLive(t, s, start(second, toolResult("resp_two")), stream("B"), "3")
	deliverLive(t, s, start(liveMeta, toolResult("resp_tool")), stream("A"), "4")
	f := day(11)
	f.Thread = a.thread
	p, e := s.Search(ctx, 1, f)
	require.NoError(t, e)
	require.Len(t, p.Items, 2)
	got := map[string]string{}
	for _, r := range p.Items {
		got[r.Prompt] = r.Answer
		require.Equal(t, 2, r.Requests)
	}
	require.Equal(t, map[string]string{"first": "A", "second": "B"}, got)
}

func TestLiveAbortNeverPersistsPartialReply(t *testing.T) {
	s, _ := isolated(t)
	ctx := t.Context()
	x := s.BeginLive(1, 11, "thread", liveMeta, []byte(question), time.Now().Add(time.Millisecond))
	tap := x.Attempt()
	tap.Observe([]byte(`data: {"type":"response.output_text.delta","delta":"partial"}`))
	require.Nil(t, tap.Finish())
	x.Close()
	for len(s.queue) > 0 {
		a := <-s.queue
		s.queued.Add(-a.weight())
		require.NoError(t, s.store(ctx, a))
	}
	f := day(11)
	f.Thread = x.item.thread
	p, e := s.Search(ctx, 1, f)
	require.NoError(t, e)
	require.Len(t, p.Items, 1)
	require.Equal(t, "interrupted", p.Items[0].Status)
	require.Empty(t, p.Items[0].Answer)
	require.Zero(t, p.Requests)
}
