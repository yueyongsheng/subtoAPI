package conversation

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func freshUserMetadata(t *testing.T) string {
	t.Helper()
	id, err := uuid.NewV7()
	require.NoError(t, err)
	return fmt.Sprintf(`{"source":"codex","thread_source":"user","thread_id":"a","turn_id":%q,"request_kind":"turn"}`, id.String())
}

const wrappedFresh = `{"input":[{"role":"user","content":"prior"},{"role":"assistant","content":"previous answer"},{"role":"user","content":[{"type":"input_text","text":"# Files mentioned by the user: demo.png\n## My request: 请核对表格"},{"type":"input_image","image_url":"never"}]},{"role":"developer","content":[{"type":"input_text","text":"<app-context>runtime</app-context>"}]}]}`

func TestFreshCodexUserTurnWithTrailingContext(t *testing.T) {
	s, _ := isolated(t)
	_, err := s.db.Exec(`UPDATE conversation_keys SET consent_at=now()-interval '1 hour' WHERE api_key_id=11`)
	require.NoError(t, err)
	meta := freshUserMetadata(t)
	x := s.BeginLive(1, 11, "a", meta, []byte(wrappedFresh), time.Now())
	require.NotNil(t, x)
	require.NotNil(t, x.item.opening)
	deliverLive(t, s, x, tool, "first")
	f := day(11)
	p, err := s.Search(t.Context(), 1, f)
	require.NoError(t, err)
	require.Len(t, p.Items, 1)
	require.Equal(t, "请核对表格", p.Items[0].Title)
	require.Equal(t, "running", p.Items[0].Status)
	f.Thread = p.Items[0].Thread
	require.Nil(t, s.BeginLive(1, 11, "a", strings.Replace(meta, `"turn"`, `"compaction"`, 1), []byte(wrappedFresh), time.Now()))
	next := s.BeginLive(1, 11, "a", meta, []byte(continued), time.Now())
	require.NotNil(t, next)
	require.Nil(t, next.item.opening)
	deliverLive(t, s, next, mixedFinal, "last")
	page, err := s.Search(t.Context(), 1, f)
	require.NoError(t, err)
	require.Len(t, page.Items, 1)
	row := page.Items[0]
	require.Equal(t, "请核对表格", row.Prompt)
	require.Equal(t, "处理完成。\n- 项目一\n- 项目二", row.Answer)
	require.Equal(t, 2, row.Requests)
	require.False(t, row.MissingPrompt)
}
func TestFreshCodexBoundaries(t *testing.T) {
	s, _ := sandbox(t)
	meta := freshUserMetadata(t)
	now := time.Now()
	g := grant{key: 11}
	for _, suffix := range []string{`{"role":"developer","content":"<environment_context>workspace</environment_context>"}`, `{"role":"user","content":[{"type":"input_text","text":"<environment_context>workspace</environment_context>"}]}`, `{"role":"developer","content":"<app-context>extra</app-context>"},{"role":"developer","content":"<permissions instructions>context</permissions instructions>"}`} {
		body := `{"input":[{"role":"user","content":"fresh"},` + suffix + `]}`
		a, ok := s.input(g, "a", meta, []byte(body), now, false)
		require.True(t, ok)
		require.Equal(t, "fresh", a.prompt)
		require.False(t, a.continuation)
	}
	for _, ctx := range []string{`{"type":"function_call_output","output":"skip"}`, `{"role":"assistant","content":"older"}`, `{"role":"user","content":"<subagent_notification>done</subagent_notification>"}`, `{"role":"user","content":[{"type":"input_image","image_url":"private"}]}`, `{"type":"compaction","encrypted_content":"skip"}`, `{"role":"developer","content":"unclassified"}`} {
		body := `{"input":[{"role":"user","content":"stale"},` + ctx + `,{"role":"developer","content":"<app-context>runtime</app-context>"}]}`
		a, _ := s.input(g, "a", meta, []byte(body), now, false)
		require.Empty(t, a.prompt, ctx)
	}
	embed, _ := json.Marshal(strings.Replace(meta, `"thread_id":"a"`, `"thread_id":"b"`, 1))
	for _, tc := range []struct {
		session, meta, body string
		at                  time.Time
	}{
		{"b", meta, wrappedFresh, now}, {"a", meta, wrappedFresh, now.Add(2 * time.Minute)}, {"a", meta, wrappedFresh, now.Add(-time.Hour)},
		{"a", liveMeta, wrappedFresh, now}, {"a", strings.Replace(meta, "user", "worker", 1), wrappedFresh, now}, {"a", strings.Replace(meta, "codex", "custom", 1), wrappedFresh, now},
		{"a", meta, `{"previous_response_id":"old",` + wrappedFresh[1:], now}, {"a", meta, `{"client_metadata":{"x-codex-turn-metadata":` + string(embed) + `},` + wrappedFresh[1:], now},
		{"a", strings.Replace(meta, `"source":"codex"`, `"source":"other","source":"codex"`, 1), wrappedFresh, now},
	} {
		a, _ := s.input(g, tc.session, tc.meta, []byte(tc.body), tc.at, false)
		require.Empty(t, a.prompt)
	}
}

func TestFreshCodexNoInferredTextOrConsentBypass(t *testing.T) {
	s, b := isolated(t)
	ctx := t.Context()
	_, err := s.db.Exec(`UPDATE conversation_keys SET consent_at=now()-interval '1 hour' WHERE api_key_id=11`)
	require.NoError(t, err)
	meta := freshUserMetadata(t)
	opaque := []byte(`{"input":[{"role":"user","content":"do not infer a question"},{"role":"developer","content":"unknown client detail"}]}`)
	a, ok := s.input(s.policy.Load().grants[11], "a", meta, opaque, time.Now(), true)
	require.True(t, ok)
	require.True(t, a.continuation)
	require.False(t, a.freshUnclear)
	require.Empty(t, a.prompt)
	x := s.BeginLive(1, 11, "a", meta, opaque, time.Now())
	require.NotNil(t, x)
	require.Nil(t, x.item.opening)
	require.True(t, x.item.freshUnclear)
	require.Empty(t, x.item.prompt)
	deliverLive(t, s, x, tool, "billed")
	f := day(11)
	page, err := s.Search(ctx, 1, f)
	require.NoError(t, err)
	require.Len(t, page.Items, 1)
	f.Thread = page.Items[0].Thread
	p, err := s.Search(ctx, 1, f)
	require.NoError(t, err)
	require.Empty(t, p.Items[0].Prompt)
	require.True(t, p.Items[0].MissingPrompt)
	require.Empty(t, p.Items[0].Answer)
	require.Equal(t, 1, p.Requests)
	follow := s.BeginLiveStep(1, 11, "a", meta, opaque, time.Now(), true)
	deliverLive(t, s, follow, mixedFinal, "answer")
	p, err = s.Search(ctx, 1, f)
	require.NoError(t, err)
	require.Equal(t, "complete", p.Items[0].Status)
	require.Empty(t, p.Items[0].Prompt)
	require.NotEmpty(t, p.Items[0].Answer)
	require.Equal(t, 2, p.Requests)
	retireReplaced(t, s)
	require.Len(t, b.data, 1)
	refusedStep(t, s, "a", meta, string(opaque), "same-completed")
	require.NoError(t, s.AdminDelete(ctx, testAdmin, 1, 11, previewThread(t, s, 11, f.Thread)))
	refusedStep(t, s, "a", meta, string(opaque), "deleted")
	next := freshUserMetadata(t)
	_, err = s.db.Exec(`UPDATE conversation_keys SET consent_at=clock_timestamp()+interval '1 second' WHERE api_key_id=11`)
	require.NoError(t, err)
	refusedStep(t, s, "a", next, string(opaque), "before-consent")
}
func TestFreshCodexDoesNotReuseEarlierOrBackgroundInput(t *testing.T) {
	s, _ := sandbox(t)
	g := grant{key: 11}
	meta := freshUserMetadata(t)
	now := time.Now()
	for _, body := range []string{
		`{"input":[{"role":"user","content":"ignored"},{"role":"assistant","content":"reply"},{"role":"developer","content":"<app-context>runtime</app-context>"}]}`,
		`{"input":[{"role":"user","content":"ignored"},{"role":"user","content":[{"type":"input_image","image_url":"skip"}]},{"role":"developer","content":"opaque"}]}`,
		`{"input":[{"role":"user","content":"ignored"},{"type":"function_call_output","output":"not user text"},{"role":"developer","content":"opaque"}]}`,
		`{"input":[{"role":"user","content":"ignored"},{"role":"user","content":"<subagent_notification>done</subagent_notification>"},{"role":"developer","content":"opaque"}]}`,
		`{"input":[{"role":"user","content":"ignored"},{"role":"user","content":"You are performing a CONTEXT CHECKPOINT COMPACTION."},{"role":"developer","content":"<app-context>runtime</app-context>"}]}`,
	} {
		a, _ := s.input(g, "a", meta, []byte(body), now, false)
		require.Empty(t, a.prompt)
		require.False(t, a.freshUnclear)
	}
	for _, body := range []string{wrappedFresh, `{"input":[{"role":"user","content":"test"},{"role":"developer","content":"ambiguous"}]}`} {
		a, _ := s.input(g, "a", meta, []byte(body), now, true)
		require.False(t, a.freshUnclear)
		require.Empty(t, a.prompt)
		for _, m := range []string{strings.Replace(meta, `"turn"`, `"compaction"`, 1), strings.Replace(meta, `"source":`, `"parent_thread_id":"a","source":`, 1)} {
			candidate, ok := s.input(g, "a", m, []byte(body), now, false)
			require.False(t, ok)
			require.Empty(t, candidate.prompt)
			require.False(t, candidate.freshUnclear)
		}
	}
}
