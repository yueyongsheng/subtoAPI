package conversation

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

const supplementBody = `{"input":[{"role":"user","content":"earlier"},{"type":"function_call_output","output":"tool text"},{"role":"user","content":[{"type":"input_text","text":"# Files mentioned by the user: private.png\n## My request: 请附上日期"},{"type":"input_image","image_url":"excluded"},{"type":"input_text","text":"Codex could not read the local image at ` + "`private.png`" + `: failed"}]}]}`

func supplementStep(s *Service, meta, body string) *Exchange {
	return s.BeginLiveStep(1, 11, "a", meta, []byte(body), time.Now(), true)
}

func TestSupplementDuringTurn(t *testing.T) {
	s, b := isolated(t)
	meta := freshUserMetadata(t)
	original := s.BeginLive(1, 11, "a", meta, []byte(mixedQuestion), time.Now())
	deliverLive(t, s, original, tool, "first")
	f := day(11)
	f.Thread = original.item.thread
	detail := func(n int) Row {
		t.Helper()
		p, err := s.Search(t.Context(), 3, f)
		require.NoError(t, err)
		require.Len(t, p.Items, 1)
		require.Equal(t, n, p.Requests)
		return p.Items[0]
	}
	first := detail(1)
	x := supplementStep(s, meta, supplementBody)
	require.NotNil(t, x)
	require.True(t, x.item.continuation)
	require.Nil(t, x.item.opening)
	require.Empty(t, s.queue)
	require.Equal(t, "看一下订单", detail(1).Prompt)
	deliverLive(t, s, x, strings.Replace(tool, "resp_tool", "resp_step", 1), "second")
	second := detail(2)
	require.Equal(t, "看一下订单\n\n【补充】\n请附上日期", second.Prompt)
	require.Empty(t, second.Answer)
	require.Equal(t, "running", second.Status)
	// Network replay with a new receipt should count only its usage.
	deliverLive(t, s, supplementStep(s, meta, supplementBody), strings.Replace(tool, "resp_tool", "resp_again", 1), "retry")
	require.Equal(t, second.Prompt, detail(3).Prompt)
	deliverLive(t, s, supplementStep(s, meta, `{"input":[{"role":"user","content":"还要列数量"}]}`), mixedFinal, "final")
	last := detail(4)
	require.Equal(t, second.Prompt+"\n\n【补充】\n还要列数量", last.Prompt)
	require.Equal(t, "处理完成。\n- 项目一\n- 项目二", last.Answer)
	require.Equal(t, "complete", last.Status)
	require.Equal(t, first.Expires, last.Expires)
	f.Thread = ""
	f.Keyword = "请附上日期"
	p, err := s.Search(t.Context(), 1, f)
	require.NoError(t, err)
	require.Len(t, p.Items, 1)
	require.Equal(t, "看一下订单", p.Items[0].Title)
	require.Equal(t, 1, p.Turns)
	require.Equal(t, 4, p.Requests)
	require.InDelta(t, 0.05, p.Cost, 0.000001)
	retireReplaced(t, s)
	require.Len(t, b.data, 1)
	for _, data := range b.data {
		require.NotContains(t, string(data), "日期")
	}
}

func TestSupplementLimitsAndBoundaries(t *testing.T) {
	s, _ := sandbox(t)
	meta := freshUserMetadata(t)
	g := s.policy.Load().grants[11]
	item := func(header, body string, hasState bool) candidate {
		c, _ := s.input(g, "a", header, []byte(body), time.Now(), hasState)
		return c
	}
	plain := `{"input":[{"role":"user","content":"new detail"}]}`
	c := item(meta, plain, true)
	require.Equal(t, "new detail", c.supplement)
	require.Empty(t, c.prompt)
	require.True(t, c.stable && c.continuation)
	require.Greater(t, c.weight(), int64(1024))
	fresh := item(meta, plain, false)
	require.Equal(t, "new detail", fresh.prompt)
	require.False(t, fresh.continuation)
	require.Empty(t, fresh.supplement)
	for _, header := range []string{liveMeta, "", strings.Replace(meta, `"a"`, `"b"`, 1), strings.Replace(meta, `"user"`, `"worker"`, 1), strings.Replace(meta, `"turn"`, `"compaction"`, 1), strings.Replace(meta, `"codex"`, `"other"`, 1), strings.Replace(meta, `"turn_id"`, `"thread_id":"a","turn_id"`, 1), strings.Replace(meta, `"source"`, `"parent_thread_id":"parent","source"`, 1)} {
		require.Empty(t, item(header, plain, true).supplement)
	}
	for _, body := range []string{`{"input":"untyped"}`, `{"input":[{"role":"user","content":"<send_user_message_question_reply>machine"}]}`, `{"input":[{"role":"user","content":"<subagent_notification>internal"}]}`, `{"input":[{"role":"user","content":"older"},{"role":"user","content":[{"type":"input_image","image_url":"only"}]}]}`, wrappedFresh, `{"input":[{"role":"user","content":"older"},{"type":"function_call_output","output":"secret"}]}`, `{"input":[{"role":"user","content":"older"},{"role":"assistant","content":"reply"}]}`, `{"client_metadata":{"x-codex-turn-metadata":{"thread_id":"other"}},` + plain[1:], `{"client_metadata":{"x-codex-turn-metadata":{"request_kind":"memory"}},` + plain[1:], `{"model":"codex-auto-review",` + plain[1:]} {
		require.Empty(t, item(meta, body, true).supplement, body)
	}
}

func supplementCandidate(t *testing.T, s *Service, meta, id string) candidate {
	t.Helper()
	x := supplementStep(s, meta, supplementBody)
	require.NotNil(t, x)
	require.Nil(t, x.item.opening)
	tap := x.Attempt()
	tap.Observe([]byte(strings.Replace(tool, "resp_tool", "resp_"+id, 1)))
	done := tap.Finish()
	require.NotNil(t, done)
	x.Close()
	done(id)
	require.Len(t, s.queue, 1)
	a := <-s.queue
	s.queued.Add(-a.weight())
	return a
}

func TestSupplementRequiresCurrentReceiptAndAuthorization(t *testing.T) {
	s, b := isolated(t)
	ctx := t.Context()
	meta := freshUserMetadata(t)
	deliverLive(t, s, s.BeginLive(1, 11, "a", meta, []byte(mixedQuestion), time.Now()), tool, "first")
	a := supplementCandidate(t, s, meta, "missing")
	require.ErrorIs(t, s.store(ctx, a), ErrDenied)
	ledger(t, s, a)
	_, err := s.db.Exec(`UPDATE usage_logs SET created_at=now()-interval '3 days' WHERE request_id='missing'`)
	require.NoError(t, err)
	require.ErrorIs(t, s.store(ctx, a), ErrDenied)
	wrong := supplementCandidate(t, s, freshUserMetadata(t), "wrong-turn")
	ledger(t, s, wrong)
	require.ErrorIs(t, s.store(ctx, wrong), ErrDenied)
	cross := supplementCandidate(t, s, meta, "wrong-session")
	cross.thread = s.digest("other")
	ledger(t, s, cross)
	require.ErrorIs(t, s.store(ctx, cross), ErrDenied)
	replay := supplementCandidate(t, s, meta, "first")
	require.ErrorIs(t, s.store(ctx, replay), ErrDenied)
	require.Len(t, b.data, 1)
	valid := supplementCandidate(t, s, meta, "second")
	ledger(t, s, valid)
	require.NoError(t, s.store(ctx, valid))
	require.ErrorIs(t, s.store(ctx, valid), ErrDenied)
	late := supplementCandidate(t, s, meta, "late")
	ledger(t, s, late)
	late.supplement = "must not be visible"
	b.afterPut = func() { require.NoError(t, s.Recording(ctx, 1, 11, 2, false, false)) }
	require.ErrorIs(t, s.store(ctx, late), ErrDenied)
	b.afterPut = nil
	require.NoError(t, s.Recording(ctx, 1, 11, 3, true, true))
	again := supplementCandidate(t, s, meta, "again")
	ledger(t, s, again)
	require.ErrorIs(t, s.store(ctx, again), ErrDenied)
	f := day(11)
	f.Thread = a.thread
	p, e := s.Search(ctx, 1, f)
	require.NoError(t, e)
	require.Len(t, p.Items, 1)
	require.Equal(t, "看一下订单\n\n【补充】\n请附上日期", p.Items[0].Prompt)
	require.Equal(t, 2, p.Requests)
}

func TestSupplementNoReopen(t *testing.T) {
	for _, state := range []string{"complete", "expired", "deleted", "absent"} {
		t.Run(state, func(t *testing.T) {
			s, b := isolated(t)
			meta := freshUserMetadata(t)
			ctx := t.Context()
			if state != "absent" {
				x := s.BeginLive(1, 11, "a", meta, []byte(mixedQuestion), time.Now())
				event := tool
				if state == "complete" {
					event = mixedFinal
				}
				deliverLive(t, s, x, event, "first")
				switch state {
				case "expired":
					_, err := s.db.Exec(`UPDATE conversation_turns SET expires_at=now()-interval '1 second'`)
					require.NoError(t, err)
				case "deleted":
					require.NoError(t, s.AdminDelete(ctx, testAdmin, 1, 11, previewThread(t, s, 11, x.item.thread)))
				}
			}
			before := len(b.data)
			a := supplementCandidate(t, s, meta, "late")
			ledger(t, s, a)
			require.ErrorIs(t, s.store(ctx, a), ErrDenied)
			require.Len(t, b.data, before)
			var linked int
			require.NoError(t, s.db.QueryRow(`SELECT count(*) FROM conversation_requests WHERE request_id='late'`).Scan(&linked))
			require.Zero(t, linked)
		})
	}
}

func TestSupplementInterruptedAndResumed(t *testing.T) {
	s, b := isolated(t)
	meta := freshUserMetadata(t)
	ctx := t.Context()
	x := s.BeginLive(1, 11, "a", meta, []byte(mixedQuestion), time.Now())
	deliverLive(t, s, x, tool, "first")
	next := supplementStep(s, meta, `{"input":[{"role":"user","content":"日期 user@example.invalid"}]}`)
	tap := next.Attempt()
	tap.Observe([]byte(`data: {"type":"response.output_text.delta","delta":"private fragment"}`))
	require.Nil(t, tap.Finish())
	bill := next.UsageOnly()
	require.NotNil(t, bill)
	next.Close()
	require.Len(t, s.queue, 1)
	interrupted := <-s.queue
	s.queued.Add(-interrupted.weight())
	require.Empty(t, interrupted.supplement)
	require.NoError(t, s.store(ctx, interrupted))
	require.Len(t, b.data, 1)
	ledger(t, s, candidate{grant: grant{key: 11}, request: "partial"})
	bill("partial")
	a := <-s.queue
	s.queued.Add(-a.weight())
	require.NoError(t, s.store(ctx, a))
	f := day(11)
	f.Thread = x.item.thread
	p, err := s.Search(ctx, 1, f)
	require.NoError(t, err)
	require.Len(t, p.Items, 1)
	require.Equal(t, "interrupted", p.Items[0].Status)
	require.Equal(t, "看一下订单\n\n【补充】\n日期 [已隐藏]", p.Items[0].Prompt)
	require.Empty(t, p.Items[0].Answer)
	deliverLive(t, s, supplementStep(s, meta, toolResult("resp_tool")), mixedFinal, "final")
	done, err := s.Search(ctx, 1, f)
	require.NoError(t, err)
	require.Len(t, done.Items, 1)
	require.Equal(t, 3, done.Requests)
	require.Equal(t, "complete", done.Items[0].Status)
	require.Equal(t, p.Items[0].Prompt, done.Items[0].Prompt)
	require.Equal(t, "处理完成。\n- 项目一\n- 项目二", done.Items[0].Answer)
}

func TestSupplementAfterMissingPrompt(t *testing.T) {
	s, _ := isolated(t)
	ctx := t.Context()
	meta := freshUserMetadata(t)
	_, err := s.db.Exec(`UPDATE conversation_keys SET consent_at=now()-interval '1 hour' WHERE api_key_id=11`)
	require.NoError(t, err)
	opaque := `{"input":[{"role":"user","content":"unknown original"},{"role":"developer","content":"opaque"}]}`
	original := s.BeginLive(1, 11, "a", meta, []byte(opaque), time.Now())
	require.NotNil(t, original)
	deliverLive(t, s, original, tool, "original")
	deliverLive(t, s, supplementStep(s, meta, supplementBody), strings.Replace(tool, "resp_tool", "resp_second", 1), "second")
	deliverLive(t, s, supplementStep(s, meta, supplementBody), mixedFinal, "final")
	f := day(11)
	f.Thread = original.item.thread
	p, err := s.Search(ctx, 1, f)
	require.NoError(t, err)
	require.Len(t, p.Items, 1)
	require.Equal(t, 3, p.Requests)
	require.True(t, p.Items[0].MissingPrompt)
	require.Equal(t, "【补充】\n请附上日期", p.Items[0].Prompt)
	require.Equal(t, "complete", p.Items[0].Status)
}

func TestSupplementSharesPromptLimit(t *testing.T) {
	s, _ := isolated(t)
	meta := freshUserMetadata(t)
	x := s.BeginLive(1, 11, "a", meta, []byte(mixedQuestion), time.Now())
	deliverLive(t, s, x, tool, "first")
	body := `{"input":[{"role":"user","content":"` + strings.Repeat("附", maxText) + `"}]}`
	deliverLive(t, s, supplementStep(s, meta, body), strings.Replace(tool, "resp_tool", "resp_more", 1), "more")
	deliverLive(t, s, supplementStep(s, meta, toolResult("resp_more")), mixedFinal, "done")
	f := day(11)
	f.Thread = x.item.thread
	p, err := s.Search(t.Context(), 1, f)
	require.NoError(t, err)
	require.Len(t, p.Items, 1)
	r := p.Items[0]
	require.Equal(t, "truncated", r.Status)
	require.True(t, strings.HasPrefix(r.Prompt, "看一下订单\n\n【补充】\n附"))
	require.LessOrEqual(t, len(r.Prompt), maxText)
	require.NotContains(t, r.Prompt, "�")
	require.Equal(t, "处理完成。\n- 项目一\n- 项目二", r.Answer)
}
