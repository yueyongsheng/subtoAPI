package conversation

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

const continued = `{"input":[{"role":"user","content":"old context, not a fresh question"},{"type":"function_call_output","output":"not a question"}]}`

func authorizedHandover(t *testing.T, s *Service) string {
	t.Helper()
	_, err := s.db.Exec(`UPDATE conversation_keys SET consent_at=now()-interval '6 hours' WHERE api_key_id=11`)
	require.NoError(t, err)
	g := s.policy.Load().grants[11]
	now := time.Now().Unix()
	thread := s.digest("thread", g.owner, g.key, g.scope, "session")
	match := s.digest("codex-turn", thread, "turn-A")
	sig := s.digest("handover-v1", g.owner, g.key, g.scope, g.generation, g.days, thread, match, now-14400, now)
	payload, err := json.Marshal([]map[string]any{{"first": now - 14400, "issued": now, "proof": sig}})
	require.NoError(t, err)
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".conversation-handover.json"), payload, 0600))
	s.loadHandovers(dir)
	return dir
}

func TestVerifiedLiveHandover(t *testing.T) {
	s, b := isolated(t)
	ctx := t.Context()
	authorizedHandover(t, s)
	start := func(body string) *Exchange { return s.BeginLive(1, 11, "session", liveMeta, []byte(body), time.Now()) }
	deliverLive(t, s, start(continued), tool, "first-after-upgrade")
	f := day(11)
	p, e := s.Search(ctx, 1, f)
	require.NoError(t, e)
	require.Len(t, p.Items, 1)
	first := p.Items[0]
	require.Equal(t, "running", first.Status)
	require.Equal(t, 1, p.Requests)
	require.Empty(t, first.Title)
	require.WithinDuration(t, time.Now().Add(7*24*time.Hour-4*time.Hour), first.Expires, 5*time.Second)
	f.Thread = first.Thread
	p, e = s.Search(ctx, 1, f)
	require.NoError(t, e)
	require.Len(t, p.Items, 1)
	require.True(t, p.Items[0].MissingPrompt)
	require.Empty(t, p.Items[0].Prompt)
	require.Empty(t, p.Items[0].Answer)
	s.handovers = nil
	deliverLive(t, s, start(toolResult("resp_tool")), mixedFinal, "after-restart")
	p, e = s.Search(ctx, 1, f)
	require.NoError(t, e)
	require.Len(t, p.Items, 1)
	row := p.Items[0]
	require.True(t, row.MissingPrompt)
	require.Empty(t, row.Prompt)
	require.Equal(t, "complete", row.Status)
	require.Equal(t, first.ID, row.ID)
	require.Equal(t, 2, p.Requests)
	require.Equal(t, "处理完成。\n- 项目一\n- 项目二", row.Answer)
	require.Equal(t, first.Expires, row.Expires)
	retireReplaced(t, s)
	require.Len(t, b.data, 1)
}

func refusedStep(t *testing.T, s *Service, session, meta, input, id string) {
	t.Helper()
	x := s.BeginLive(1, 11, session, meta, []byte(input), time.Now().Add(time.Millisecond))
	require.NotNil(t, x)
	tap := x.Attempt()
	tap.Observe([]byte(tool))
	done := tap.Finish()
	require.NotNil(t, done)
	x.Close()
	done(id)
	a := <-s.queue
	s.queued.Add(-a.weight())
	ledger(t, s, a)
	require.ErrorIs(t, s.store(t.Context(), a), ErrDenied)
}

func TestHandoverRequiresExactActiveGrant(t *testing.T) {
	s, b := isolated(t)
	ctx := t.Context()
	dir := authorizedHandover(t, s)
	refusedStep(t, s, "wrong", liveMeta, continued, "wrong-session")
	refusedStep(t, s, "session", `{"turn_id":"other"}`, continued, "wrong-turn")
	refusedStep(t, s, "session", "", continued, "unstable")
	s.handovers[0].Proof = "invalid"
	refusedStep(t, s, "session", liveMeta, continued, "invalid")
	s.loadHandovers(dir)
	s.handovers[0].Issued -= 10000
	refusedStep(t, s, "session", liveMeta, continued, "expired")
	s.loadHandovers(dir)
	_, err := s.db.Exec(`UPDATE conversation_keys SET consent_at=now()-interval '30 minutes' WHERE api_key_id=11`)
	require.NoError(t, err)
	refusedStep(t, s, "session", liveMeta, continued, "prior")
	require.NoError(t, s.Recording(ctx, 1, 11, 2, false, false))
	require.NoError(t, s.Recording(ctx, 1, 11, 3, true, true))
	refusedStep(t, s, "session", liveMeta, continued, "reopened")
	require.Empty(t, b.data)
	p, e := s.Search(ctx, 1, day(11))
	require.NoError(t, e)
	require.Empty(t, p.Items)
}

func TestHandoverDoesNotReopenDeletedOrCompletedTurn(t *testing.T) {
	s, _ := isolated(t)
	ctx := t.Context()
	authorizedHandover(t, s)
	x := s.BeginLive(1, 11, "session", liveMeta, []byte(continued), time.Now())
	deliverLive(t, s, x, mixedFinal, "only-final")
	refusedStep(t, s, "session", liveMeta, continued, "closed")
	p, e := s.Search(ctx, 1, day(11))
	require.NoError(t, e)
	require.Len(t, p.Items, 1)
	require.Equal(t, "complete", p.Items[0].Status)
	require.NoError(t, s.AdminDelete(ctx, testAdmin, 1, 11, previewThread(t, s, 11, p.Items[0].Thread)))
	authorizedHandover(t, s) // even a newly signed proof cannot bypass a deletion fence
	refusedStep(t, s, "session", liveMeta, continued, "deleted")
	p, e = s.Search(ctx, 1, day(11))
	require.NoError(t, e)
	require.Empty(t, p.Items)
}

func TestHistoryUnlinkedActivityAndDiagnostics(t *testing.T) {
	s, _ := isolated(t)
	ctx := t.Context()
	f := day(11)
	s.NoteChild(1, 11)
	s.NoteChild(1, 12)
	x := s.BeginLive(1, 11, "no-opening", liveMeta, []byte(continued), time.Now())
	tap := x.Attempt()
	tap.Observe([]byte(tool))
	done := tap.Finish()
	x.Close()
	done("unmatched")
	a := <-s.queue
	ledger(t, s, a)
	s.process(ctx, a)
	p, e := s.Search(ctx, 1, f)
	require.NoError(t, e)
	require.Empty(t, p.Items)
	require.Equal(t, 1, p.Unlinked)
	require.NotNil(t, p.LastRequest)
	require.NotNil(t, p.Diagnostic)
	require.Equal(t, "unmatched", p.Diagnostic.Reason)
	require.NotNil(t, p.Diagnostic.ChildAt)
	admin, e := s.Policy(ctx, 1, true)
	require.NoError(t, e)
	require.Equal(t, p.Diagnostic, admin.Keys[0].Diagnostic)
	viewer, e := s.Search(ctx, 3, f)
	require.NoError(t, e)
	require.Nil(t, viewer.Diagnostic)
	require.Nil(t, viewer.LastRequest)
	require.Zero(t, viewer.Unlinked)
	f.Model = "different"
	p, e = s.Search(ctx, 1, f)
	require.NoError(t, e)
	require.Nil(t, p.Diagnostic)
	require.Nil(t, p.LastRequest)
	require.Zero(t, p.Unlinked)
	require.NoError(t, s.Recording(ctx, 1, 11, 2, false, false))
	p, e = s.Search(ctx, 1, day(11))
	require.NoError(t, e)
	require.Nil(t, p.Diagnostic)
}
