package conversation

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestLiveLargeEventKeepsOnlyFinalText(t *testing.T) {
	s, b := isolated(t)
	x := s.BeginLive(1, 11, "session", liveMeta, []byte(mixedQuestion), time.Now())
	require.NotNil(t, x)
	// A large response envelope must not discard a small, explicit final answer.
	event := `data: {"type":"response.completed","response":{"id":"big","output":[{"type":"reasoning","encrypted_content":"` + strings.Repeat("x", 260<<10) + `"},{"type":"message","role":"assistant","phase":"final_answer","content":[{"type":"output_text","text":"已完成"}]}]}}` + "\n\n"
	deliverLive(t, s, x, event, "big-bill")
	f := day(11)
	f.Thread = x.item.thread
	p, err := s.Search(t.Context(), 1, f)
	require.NoError(t, err)
	require.Len(t, p.Items, 1)
	require.Equal(t, "已完成", p.Items[0].Answer)
	require.Equal(t, "看一下订单", p.Items[0].Prompt)
	require.Equal(t, 1, p.Requests)
	retireReplaced(t, s)
	for _, v := range b.data {
		require.Less(t, len(v), 512)
	}
}

func TestLiveUsageSurvivesInterruptedAndOversizedStep(t *testing.T) {
	s, _ := isolated(t)
	for i, raw := range []string{`data: {"type":"response.output_text.delta","delta":"partial"}`, `data: {"type":"response.completed","response":{"output":[],"unknown":"` + strings.Repeat("x", maxEnvelope) + `"}}` + "\n\n"} {
		session := []string{"first", "second"}[i]
		x := s.BeginLive(1, 11, session, liveMeta, []byte(mixedQuestion), time.Now())
		tap := x.Attempt()
		tap.Observe([]byte(raw))
		require.Nil(t, tap.Finish())
		bill := x.UsageOnly()
		require.NotNil(t, bill)
		x.Close()
		r := "partial-" + session
		ledger(t, s, candidate{grant: grant{key: 11}, request: r})
		bill(r)
		for len(s.queue) > 0 {
			a := <-s.queue
			s.queued.Add(-a.weight())
			require.NoError(t, s.store(t.Context(), a))
		}
		f := day(11)
		f.Thread = x.item.thread
		p, err := s.Search(t.Context(), 1, f)
		require.NoError(t, err)
		require.Len(t, p.Items, 1)
		require.Equal(t, 1, p.Requests)
		require.Equal(t, "interrupted", p.Items[0].Status)
		require.Empty(t, p.Items[0].Answer)
		later := s.BeginLive(1, 11, session, liveMeta, []byte(continued), time.Now())
		deliverLive(t, s, later, mixedFinal, "final-"+session)
		p, err = s.Search(t.Context(), 1, f)
		require.NoError(t, err)
		require.Len(t, p.Items, 1)
		require.Equal(t, 2, p.Requests)
		require.Equal(t, "处理完成。\n- 项目一\n- 项目二", p.Items[0].Answer)
	}
}

func TestLiveUsageCannotCreateAQuestionOrCrossGrants(t *testing.T) {
	s, b := isolated(t)
	plain := s.BeginLive(1, 11, "session", "", []byte(question), time.Now())
	require.Nil(t, plain.UsageOnly())
	plain.Close()
	for len(s.queue) > 0 {
		a := <-s.queue
		s.queued.Add(-a.weight())
		require.NoError(t, s.store(t.Context(), a))
	}
	require.Len(t, b.data, 1)
	for _, session := range []string{"wrong", "session"} {
		x := s.BeginLive(1, 11, session, liveMeta, []byte(continued), time.Now())
		bill := x.UsageOnly()
		require.NotNil(t, bill)
		bill("")
		bill("orphan")
		require.Len(t, s.queue, 1)
		a := <-s.queue
		s.queued.Add(-a.weight())
		require.ErrorIs(t, s.store(t.Context(), a), ErrDenied)
		x.Close()
		for len(s.queue) > 0 {
			a := <-s.queue
			s.queued.Add(-a.weight())
			require.ErrorIs(t, s.store(t.Context(), a), ErrDenied)
		}
	}
	x := s.BeginLive(1, 11, "session", liveMeta, []byte(mixedQuestion), time.Now())
	bill := x.UsageOnly()
	x.Close()
	for len(s.queue) > 0 {
		a := <-s.queue
		s.queued.Add(-a.weight())
		require.NoError(t, s.store(t.Context(), a))
	}
	_, err := s.db.Exec(`UPDATE conversation_keys SET recording=false,generation=generation+1 WHERE api_key_id=11`)
	require.NoError(t, err)
	bill("late")
	a := <-s.queue
	s.queued.Add(-a.weight())
	require.ErrorIs(t, s.store(t.Context(), a), ErrDenied)
	var n int
	require.NoError(t, s.db.QueryRow(`SELECT count(*) FROM conversation_requests`).Scan(&n))
	require.Zero(t, n)
}

func TestLargeLineBudgetIsBoundedAndReleased(t *testing.T) {
	s, _ := sandbox(t)
	var active []*Tap
	for i := 0; i < largeEnvelopeSlots+1; i++ {
		tap := s.Begin(1, 11, "session", []byte(question), time.Now())
		require.NotNil(t, tap)
		tap.Observe([]byte(strings.Repeat("x", maxFrame+1)))
		active = append(active, tap)
	}
	require.EqualValues(t, largeEnvelopeSlots, s.largeFrames.Load())
	require.True(t, active[largeEnvelopeSlots].failed)
	for _, tap := range active {
		require.Nil(t, tap.Finish())
	}
	require.Zero(t, s.largeFrames.Load())
	require.Empty(t, s.slots)
}
