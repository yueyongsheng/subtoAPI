package conversation

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestStableContextContinuation(t *testing.T) {
	s, b := isolated(t)
	authorizedHandover(t, s)
	start := func(body string) *Exchange {
		return s.BeginLive(1, 11, "session", liveMeta, []byte(body), time.Now().Add(time.Millisecond))
	}
	steps := []string{
		`{"input":[{"role":"user","content":"old context"},{"type":"function_call_output","output":"not the answer"},{"role":"developer","content":"context update"}]}`,
		`{"input":[{"role":"user","content":"<subagent_notification>not a new question</subagent_notification>"}]}`,
		`{"input":[{"type":"compaction","encrypted_content":"not a question"}]}`,
		`{"input":"<environment_context>not a question"}`,
		`{"input":[{"role":"user","content":"stale user message"},{"type":"message","role":"assistant","content":"intermediate"}]}`,
		`{"input":[],"previous_response_id":"resp_5"}`,
	}
	f := day(11)
	for i, body := range steps {
		x := start(body)
		require.NotNil(t, x, "step %d", i)
		require.True(t, x.item.continuation)
		require.Empty(t, x.item.prompt)
		require.Nil(t, x.item.opening)
		deliverLive(t, s, x, fmt.Sprintf("data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_%d\",\"output\":[{\"type\":\"function_call\"}]}}\n\n", i+1), fmt.Sprintf("step-%d", i))
		s.handovers = nil
		p, e := s.Search(t.Context(), 1, f)
		require.NoError(t, e)
		require.Len(t, p.Items, 1)
		require.Equal(t, "running", p.Items[0].Status)
		require.Equal(t, i+1, p.Requests)
		require.True(t, p.Items[0].MissingPrompt || f.Thread == "")
		require.Empty(t, p.Items[0].Prompt)
		require.Empty(t, p.Items[0].Answer)
		f.Thread = p.Items[0].Thread
	}
	deliverLive(t, s, start(steps[1]), mixedFinal, "final")
	p, e := s.Search(t.Context(), 1, f)
	require.NoError(t, e)
	require.Len(t, p.Items, 1)
	require.Equal(t, "complete", p.Items[0].Status)
	require.True(t, p.Items[0].MissingPrompt)
	require.Empty(t, p.Items[0].Prompt)
	require.Equal(t, "处理完成。\n- 项目一\n- 项目二", p.Items[0].Answer)
	require.Equal(t, len(steps)+1, p.Requests)
	retireReplaced(t, s)
	require.Len(t, b.data, 1)
}

func TestContextNeverCreatesQuestionOrReopens(t *testing.T) {
	s, b := isolated(t)
	const input = `{"input":[{"role":"user","content":"previous question"},{"role":"developer","content":"runtime context"}]}`
	begin := func(session, meta, body string) *Exchange {
		return s.BeginLive(1, 11, session, meta, []byte(body), time.Now().Add(time.Millisecond))
	}
	require.Nil(t, begin("session", "", input))
	require.Nil(t, begin("", liveMeta, input))
	require.Nil(t, begin("session", `{"turn_id":"turn-A","parent_thread_id":"child"}`, input))
	require.Nil(t, begin("session", liveMeta, `{"input":[{"role":"user","content":[{"type":"input_image"}]}]}`))
	refusedStep(t, s, "session", liveMeta, input, "no-authorized-opening")
	require.Empty(t, b.data)
	deliverLive(t, s, begin("session", liveMeta, mixedQuestion), tool, "fresh")
	refusedStep(t, s, "other", liveMeta, input, "cross-session")
	refusedStep(t, s, "session", `{"turn_id":"other"}`, input, "cross-turn")
	deliverLive(t, s, begin("session", liveMeta, input), mixedFinal, "same")
	refusedStep(t, s, "session", liveMeta, input, "closed")
	f := day(11)
	p, err := s.Search(t.Context(), 1, f)
	require.NoError(t, err)
	require.Len(t, p.Items, 1)
	f.Thread = p.Items[0].Thread
	p, err = s.Search(t.Context(), 1, f)
	require.NoError(t, err)
	require.Len(t, p.Items, 1)
	require.Equal(t, 2, p.Requests)
	require.False(t, p.Items[0].MissingPrompt)
	require.Equal(t, "看一下订单", p.Items[0].Prompt)
	require.Equal(t, "处理完成。\n- 项目一\n- 项目二", p.Items[0].Answer)
}

func TestAttestedTransportDoesNotCaptureReplayedText(t *testing.T) {
	s, _ := isolated(t)
	authorizedHandover(t, s)
	x := s.BeginLive(1, 11, "session", liveMeta, []byte(`{"input":[{"role":"user","content":"older text repeated by client"}]}`), time.Now())
	require.NotNil(t, x)
	require.Nil(t, x.item.opening)
	require.Empty(t, x.item.prompt)
	require.True(t, x.item.continuation)
	deliverLive(t, s, x, `data: {"type":"response.completed","response":{"id":"response-hold","output":[{"role":"assistant","type":"message","phase":"commentary","content":"no progress text"}]}}`, "context-only")
	f := day(11)
	p, e := s.Search(t.Context(), 1, f)
	require.NoError(t, e)
	require.Len(t, p.Items, 1)
	f.Thread = p.Items[0].Thread
	p, e = s.Search(t.Context(), 1, f)
	require.NoError(t, e)
	require.Len(t, p.Items, 1)
	require.True(t, p.Items[0].MissingPrompt)
	require.Equal(t, "running", p.Items[0].Status)
	require.Empty(t, p.Items[0].Prompt)
	require.Empty(t, p.Items[0].Answer)
	require.Equal(t, 1, p.Requests)
}
