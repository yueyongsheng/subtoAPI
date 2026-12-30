package conversation

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestOwnerCanSeparateUsageBeforeRecording(t *testing.T) {
	s, _ := isolated(t)
	ctx := t.Context()
	f := day(11)
	f.From = time.Now().In(beijing).AddDate(0, 0, -1).Format(time.DateOnly)
	deliverLive(t, s, s.BeginLive(1, 11, "existing", liveMeta, []byte(question), time.Now()), mixedFinal, "linked")
	_, err := s.db.Exec(`INSERT INTO usage_logs (user_id,api_key_id,request_id,created_at,model,actual_cost) VALUES (1,11,'prior',now()-interval '1 minute','billing-model',1),(1,11,'other',now()-interval '1 minute','other-model',2),(1,11,'after',now()+interval '1 second','billing-model',3); UPDATE conversation_keys SET consent_at=clock_timestamp() WHERE api_key_id=11`)
	require.NoError(t, err)
	p, err := s.Search(ctx, 1, f)
	require.NoError(t, err)
	require.Equal(t, 1, p.Requests)
	require.Equal(t, 3, p.Unlinked)
	require.Equal(t, 2, p.BeforeRecording)
	require.InDelta(t, 6.0, *p.Other, .000001)
	f.Model = "billing-model"
	p, err = s.Search(ctx, 1, f)
	require.NoError(t, err)
	require.Equal(t, 2, p.Unlinked)
	require.Equal(t, 1, p.BeforeRecording)
	viewer, err := s.Search(ctx, 3, f)
	require.NoError(t, err)
	require.Zero(t, viewer.BeforeRecording)
	require.Zero(t, viewer.Unlinked)
	_, err = s.db.Exec(`UPDATE conversation_keys SET recording=false WHERE api_key_id=11`)
	require.NoError(t, err)
	p, err = s.Search(ctx, 1, f)
	require.NoError(t, err)
	require.Zero(t, p.BeforeRecording)
}

func TestRecordingWindowDistinguishesOldTaskAndNewTurnInSameSession(t *testing.T) {
	s, objects := isolated(t)
	ctx := t.Context()
	session, fresh := rootSample(t)
	const continuation = `{"input":[{"type":"function_call_output","output":"not a prompt"}]}`
	// A persistent task can keep the same root for hours after the switch.
	stamp := time.Now().Add(-9 * time.Hour).UnixMilli()
	turn := fmt.Sprintf("%08x-%04x-7000-8000-000000000001", stamp>>16, stamp&65535)
	old := fmt.Sprintf(`{"thread_source":"user","source":"codex","request_kind":"turn","thread_id":%[1]q,"session_id":%[1]q,"root_turn_id":%[2]q,"turn_id":%[2]q,"turn_started_at_unix_ms":%[3]d}`, session, turn, stamp)
	send := func(meta, body, event, id string, state bool) {
		t.Helper()
		x := s.BeginLiveStep(1, 11, session, meta, []byte(body), time.Now(), state)
		require.NotNil(t, x)
		tap := x.Attempt()
		tap.Observe([]byte(event))
		finish := tap.Finish()
		require.NotNil(t, finish)
		x.Close()
		ledger(t, s, candidate{grant: grant{key: 11}, request: id})
		finish(id)
		for len(s.queue) > 0 {
			s.process(ctx, <-s.queue)
		}
	}
	f := day(11)
	f.From = time.Now().In(beijing).AddDate(0, 0, -1).Format(time.DateOnly)
	check := func(reason string) Page {
		t.Helper()
		p, err := s.Search(ctx, 1, f)
		require.NoError(t, err)
		require.NotNil(t, p.Diagnostic)
		require.Equal(t, reason, p.Diagnostic.Reason)
		return p
	}
	send(strings.Replace(old, "root_turn_id", "other", 1), continuation, tool, "unknown", true)
	check("unmatched")
	send(fresh, continuation, tool, "no-opening", true)
	check("unmatched")
	send(old, continuation, tool, "old-step", true)
	s.NoteChild(1, 11)
	p := check("before_recording")
	require.NotNil(t, p.Diagnostic.ChildAt)
	require.Empty(t, p.Items)
	require.Empty(t, objects.data)
	require.Equal(t, 3, p.Unlinked)
	require.Zero(t, p.BeforeRecording)
	viewer, err := s.Search(ctx, 3, f)
	require.NoError(t, err)
	require.Nil(t, viewer.Diagnostic)
	policy, err := s.Policy(ctx, 1, true)
	require.NoError(t, err)
	for _, k := range policy.Keys {
		if k.ID == 11 {
			require.NotNil(t, k.Diagnostic)
			require.Equal(t, "before_recording", k.Diagnostic.Reason)
		}
	}
	send(old, continuation, mixedFinal, "old-answer", true)
	check("before_recording")
	require.Empty(t, objects.data)
	send(fresh, mixedQuestion, mixedFinal, "new-question", false)
	p = check("complete")
	require.Len(t, p.Items, 1)
	require.Equal(t, 1, p.Requests)
	require.Equal(t, 4, p.Unlinked)
	f.Thread = p.Items[0].Thread
	detail, err := s.Search(ctx, 1, f)
	require.NoError(t, err)
	require.Len(t, detail.Items, 1)
	require.Equal(t, "看一下订单", detail.Items[0].Prompt)
	require.Equal(t, "处理完成。\n- 项目一\n- 项目二", detail.Items[0].Answer)
}
