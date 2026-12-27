package conversation

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestPostgresHistoryModelOptions(t *testing.T) {
	s, objects := isolated(t)
	ctx := t.Context()
	f := day(11)
	f.ModelsOnly = true
	f.FromTime, f.ToTime = "09:00", "09:01"
	start, end, err := f.bounds()
	require.NoError(t, err)
	// One linked request per thread, including a model outside the newest 20.
	for i := 0; i < 28; i++ {
		id := fmt.Sprint(i)
		a := collect(t, s, 11, "thread-"+id, question, stream("answer"), id)
		require.NoError(t, s.store(ctx, a))
		ledger(t, s, a)
	}
	_, err = s.db.Exec(`UPDATE usage_logs SET created_at=$1::timestamptz+request_id::int*interval '1 second',
 requested_model=CASE request_id WHEN '0' THEN 'oldest' WHEN '1' THEN '' ELSE 'main' END,
 model='fallback'`, start)
	require.NoError(t, err)
	// A continuation can use a second model. The comma belongs to its actual ID.
	_, err = s.db.Exec(`INSERT INTO conversation_requests(api_key_id,request_id,turn_id)
 SELECT 11,'continue',turn_id FROM conversation_requests WHERE request_id='21'`)
	require.NoError(t, err)
	_, err = s.db.Exec(`INSERT INTO usage_logs(api_key_id,user_id,request_id,actual_cost,model,created_at) VALUES
 (11,1,'continue',0.1,'alt, v2',$2::timestamptz-interval '1 second'),
 (11,1,'unlinked',0.1,'unlinked',$1), (12,1,'21',0.1,'other-key',$1), (11,2,'21',0.1,'other-user',$1)`, start, end)
	require.NoError(t, err)
	_, err = s.db.Exec(`UPDATE usage_logs SET created_at=$1::timestamptz-interval '1 second',requested_model='before' WHERE request_id='2'`, start)
	require.NoError(t, err)
	_, err = s.db.Exec(`UPDATE usage_logs SET created_at=$1,requested_model='after' WHERE request_id='3'`, end)
	require.NoError(t, err)
	_, err = s.db.Exec(`UPDATE usage_logs SET requested_model=CASE request_id WHEN '4' THEN 'expired' WHEN '5' THEN 'hidden' ELSE 'old-grant' END WHERE request_id IN ('4','5','6');
 UPDATE conversation_turns t SET expires_at=now()-interval '1 minute' FROM conversation_requests r WHERE t.id=r.turn_id AND r.request_id='4';
 UPDATE conversation_turns t SET status='deleted' FROM conversation_requests r WHERE t.id=r.turn_id AND r.request_id='5';
 UPDATE conversation_turns t SET scope=scope+1 FROM conversation_requests r WHERE t.id=r.turn_id AND r.request_id='6'`)
	require.NoError(t, err)
	// No content, title decryption, keyword search or billing summary is needed.
	objects.onGet = func() { t.Error("unexpected archive read") }
	f.Model, f.Keyword, f.Page = "main", "not present", 3
	owner, err := s.Search(ctx, 1, f)
	require.NoError(t, err)
	require.Equal(t, []string{"alt, v2", "fallback", "main", "old-grant", "oldest"}, owner.Models)
	require.Empty(t, owner.Items)
	require.Nil(t, owner.Other)
	require.Zero(t, owner.Requests)
	viewer, err := s.Search(ctx, 3, f)
	require.NoError(t, err)
	require.Equal(t, []string{"alt, v2", "fallback", "main", "oldest"}, viewer.Models)
	_, err = s.Search(ctx, 2, f)
	require.ErrorIs(t, err, ErrDenied)
	f.Key = 12
	_, err = s.Search(ctx, 3, f)
	require.ErrorIs(t, err, ErrDenied)
	empty, err := s.Search(ctx, 1, f)
	require.NoError(t, err)
	require.Empty(t, empty.Models)
	f.To = start.AddDate(0, 0, 31).Format(time.DateOnly)
	_, err = s.Search(ctx, 1, f)
	require.ErrorIs(t, err, ErrInvalid)
}
