package conversation

import (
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
