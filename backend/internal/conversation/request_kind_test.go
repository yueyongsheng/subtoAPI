package conversation

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestBackgroundRequestsNeverFinishOrInterruptMainTurn(t *testing.T) {
	s, b := isolated(t)
	authorizedHandover(t, s)
	start := func(meta, body string) *Exchange {
		return s.BeginLive(1, 11, "session", meta, []byte(body), time.Now().Add(time.Millisecond))
	}
	const turn = `{"thread_id":"main","turn_id":"turn-A","request_kind":"turn"}`
	const contextOnly = `{"input":[{"role":"developer","content":"environment update"}]}`
	deliverLive(t, s, start(turn, contextOnly), tool, "first")
	s.handovers = nil
	for _, kind := range []string{"compaction", "prewarm", "memory", "review", "future_task"} {
		meta := fmt.Sprintf(`{"thread_id":"main","turn_id":"turn-A","request_kind":%q}`, kind)
		encoded, err := json.Marshal(meta)
		require.NoError(t, err)
		for _, example := range []struct{ header, body string }{
			{meta, contextOnly},
			{meta, mixedQuestion},
			{turn, fmt.Sprintf(`{"client_metadata":{"x-codex-turn-metadata":%s},"input":"background"}`, encoded)},
			{"", fmt.Sprintf(`{"client_metadata":{"x-codex-turn-metadata":%s},"input":"background"}`, meta)},
		} {
			if x := start(example.header, example.body); x != nil {
				deliverLive(t, s, x, mixedFinal, "background")
				t.Fatalf("%s was admitted and could finalize the active turn", kind)
			}
		}
	}
	require.Empty(t, s.queue)
	require.Empty(t, s.slots)
	f := day(11)
	p, err := s.Search(t.Context(), 1, f)
	require.NoError(t, err)
	require.Len(t, p.Items, 1)
	require.Equal(t, "running", p.Items[0].Status)
	require.Equal(t, 1, p.Requests)
	deliverLive(t, s, start(turn, contextOnly), mixedFinal, "real-final")
	f.Thread = p.Items[0].Thread
	p, err = s.Search(t.Context(), 1, f)
	require.NoError(t, err)
	require.Len(t, p.Items, 1)
	require.Equal(t, 2, p.Requests)
	require.True(t, p.Items[0].MissingPrompt)
	require.Equal(t, "处理完成。\n- 项目一\n- 项目二", p.Items[0].Answer)
	retireReplaced(t, s)
	require.Len(t, b.data, 1)
}

func TestBackgroundCannotCreateOrResume(t *testing.T) {
	s, _ := isolated(t)
	for _, meta := range []string{`{"request_kind":"compaction"}`, `{"turn_id":"turn-A","request_kind":"prewarm"}`, `{"turn_id":"turn-A","request_kind":"memory"}`, `{"request_kind":42}`, `{"request_kind":null}`, `{"request_kind":"turn","request_kind":"compaction"}`} {
		require.Nil(t, s.BeginLive(1, 11, "session", meta, []byte(mixedQuestion), time.Now()), meta)
	}
	require.Empty(t, s.queue)
	for _, meta := range []string{"", liveMeta, `{"turn_id":"turn-A","request_kind":"turn"}`} {
		_, ok := s.input(grant{key: 11, owner: 1}, "session", meta, []byte(mixedQuestion), time.Now(), false)
		require.True(t, ok, meta)
	}
}

// Legacy clients can send the checkpoint instruction without a request kind.
func TestLegacyCheckpointIsNotASamplingStep(t *testing.T) {
	s, _ := isolated(t)
	for _, body := range []string{
		`{"input":"You are performing a CONTEXT CHECKPOINT COMPACTION. Create a handoff."}`,
		`{"input":[{"role":"user","content":[{"type":"input_text","text":"You are generating a context checkpoint for a followup."}]}]}`,
		`{"input":[{"role":"user","content":"You are performing a CONTEXT CHECKPOINT COMPACTION."},{"role":"developer","content":"context"}]}`,
	} {
		require.Nil(t, s.BeginLive(1, 11, "session", liveMeta, []byte(body), time.Now()))
	}
	require.Empty(t, s.queue)
	_, ok := s.input(grant{key: 11, owner: 1}, "session", liveMeta, []byte(`{"input":[{"role":"user","content":"You are performing a CONTEXT CHECKPOINT COMPACTION."},{"role":"user","content":"My new question"}]}`), time.Now(), false)
	require.True(t, ok)
}
