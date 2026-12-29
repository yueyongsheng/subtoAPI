package conversation

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestAdminBulkDeleteByKeys(t *testing.T) {
	s, m := isolated(t)
	ctx := t.Context()
	for i, key := range []int64{11, 11, 12} {
		a := collect(t, s, key, []string{"same", "second", "same"}[i], question, stream("answer"), []string{"first", "second", "third"}[i])
		ledger(t, s, a)
		require.NoError(t, s.store(ctx, a))
	}
	m.onGet = func() { t.Error("admin must not read private content") }
	target := BulkTarget{Scope: "keys", Keys: []int64{11}}
	before, err := s.Policy(ctx, 1, true)
	require.NoError(t, err)
	p, err := s.AdminBulkPreview(ctx, testAdmin, 1, target)
	require.NoError(t, err)
	require.Equal(t, 2, p.Threads)
	require.Equal(t, 2, p.Turns)
	require.Equal(t, 1, p.Keys)
	require.NotEmpty(t, p.Token)
	_, err = s.AdminBulkDelete(ctx, testAdmin, 1, target, p.Token)
	require.NoError(t, err)
	_, err = s.AdminBulkDelete(ctx, testAdmin, 1, target, p.Token)
	require.ErrorIs(t, err, ErrScopeChanged)
	after, err := s.Policy(ctx, 1, true)
	require.NoError(t, err)
	require.Zero(t, after.Keys[0].Used)
	require.True(t, after.Keys[0].Recording)
	require.Equal(t, before.Keys[1], after.Keys[1])
	require.NoError(t, s.sweep(ctx))
	require.Len(t, m.data, 1)
	var usage, fences int
	require.NoError(t, s.db.QueryRow("SELECT (SELECT count(*) FROM usage_logs),(SELECT count(*) FROM conversation_deleted_messages)").Scan(&usage, &fences))
	require.Equal(t, 3, usage)
	require.Equal(t, 2, fences)
}

func TestAdminBulkGuardsAndAccount(t *testing.T) {
	s, m := isolated(t)
	ctx := t.Context()
	for _, b := range []BulkTarget{
		{}, {Scope: "keys"}, {Scope: "threads", Keys: []int64{11}}, {Scope: "keys", Keys: []int64{11, 11}},
		{Scope: "account", Keys: []int64{}}, {Scope: "account", Threads: []BulkThread{{}}},
		{Scope: "keys", Keys: []int64{-1}}, {Scope: "threads", Keys: []int64{11}, Threads: []BulkThread{{Thread: "no", LastID: 1, Turns: 1}}},
	} {
		_, err := s.AdminBulkPreview(ctx, testAdmin, 1, b)
		require.ErrorIs(t, err, ErrInvalid)
	}
	b := BulkTarget{Scope: "account"}
	p, err := s.AdminBulkPreview(ctx, testAdmin, 1, b)
	require.NoError(t, err)
	require.Empty(t, p.Token)
	_, err = s.AdminBulkDelete(ctx, testAdmin, 1, b, "")
	require.ErrorIs(t, err, ErrInvalid)
	for _, actor := range []int64{0, 1, 2, 3, 4} {
		_, err = s.AdminBulkPreview(ctx, actor, 1, b)
		require.ErrorIs(t, err, ErrDenied)
	}
	a := collect(t, s, 11, "X", question, stream("first"), "x")
	require.NoError(t, s.store(ctx, a))
	p, err = s.AdminBulkPreview(ctx, testAdmin, 1, b)
	require.NoError(t, err)
	_, err = s.AdminBulkPreview(ctx, testAdmin, 1, BulkTarget{Scope: "keys", Keys: []int64{11, 21}})
	require.ErrorIs(t, err, ErrDenied)
	_, err = s.AdminBulkDelete(ctx, testAdmin, 1, BulkTarget{Scope: "keys", Keys: []int64{11}}, p.Token)
	require.ErrorIs(t, err, ErrScopeChanged)
	_, err = s.AdminBulkDelete(ctx, testAdmin, 1, b, "1.expired")
	require.ErrorIs(t, err, ErrScopeChanged)
	_, err = s.db.Exec(`INSERT INTO users(id,role) VALUES(10,'admin')`)
	require.NoError(t, err)
	_, err = s.AdminBulkDelete(ctx, 10, 1, b, p.Token)
	require.ErrorIs(t, err, ErrScopeChanged)
	_, err = s.db.Exec(`UPDATE conversation_turns SET status='complete' WHERE api_key_id=11`)
	require.NoError(t, err)
	_, err = s.AdminBulkDelete(ctx, testAdmin, 1, b, p.Token)
	require.ErrorIs(t, err, ErrScopeChanged)
	p, err = s.AdminBulkPreview(ctx, testAdmin, 1, b)
	require.NoError(t, err)
	require.NoError(t, s.store(ctx, collect(t, s, 12, "X", question, stream("second"), "y")))
	_, err = s.AdminBulkDelete(ctx, testAdmin, 1, b, p.Token)
	require.ErrorIs(t, err, ErrScopeChanged)
	_, err = s.db.Exec(`UPDATE api_keys SET deleted_at=now() WHERE id=11; UPDATE conversation_keys SET recording=false,allowed=false WHERE api_key_id=12;UPDATE conversation_turns SET expires_at=now()-interval '1 hour' WHERE api_key_id=12`)
	require.NoError(t, err)
	other, err := s.Policy(ctx, 2, true)
	require.NoError(t, err)
	other.Enabled = true
	other.Keys[0].Allowed = true
	other.Keys[0].AuthorizedStart = true
	require.NoError(t, s.Configure(ctx, testAdmin, other))
	a.grant = s.policy.Load().grants[21]
	a.started = time.Now()
	require.NoError(t, s.store(ctx, a))
	p, err = s.AdminBulkPreview(ctx, testAdmin, 1, b)
	require.NoError(t, err)
	require.Equal(t, 2, p.Keys)
	require.Equal(t, 2, p.Threads)
	_, err = s.AdminBulkDelete(ctx, testAdmin, 2, b, p.Token)
	require.ErrorIs(t, err, ErrScopeChanged)
	_, err = s.AdminBulkDelete(ctx, testAdmin, 1, b, p.Token)
	require.NoError(t, err)
	require.NoError(t, s.sweep(ctx))
	require.Len(t, m.data, 1)
	remaining, err := s.AdminThreads(ctx, testAdmin, 2, 21, 1)
	require.NoError(t, err)
	require.Len(t, remaining.Items, 1)
}

func TestAdminBulkThreadsAndDependentReports(t *testing.T) {
	s, _ := isolated(t)
	ctx := t.Context()
	var chosen []BulkThread
	for _, name := range []string{"a", "b", "keep"} {
		a := collect(t, s, 11, name, question, stream("reply"), name)
		require.NoError(t, s.store(ctx, a))
		row := previewThread(t, s, 11, a.thread)
		if name != "keep" {
			chosen = append(chosen, BulkThread{row.Thread, row.LastID, row.Turns})
		}
	}
	target := BulkTarget{Scope: "threads", Keys: []int64{11}, Threads: chosen}
	old, err := s.AdminBulkPreview(ctx, testAdmin, 1, target)
	require.NoError(t, err)
	_, err = s.db.Exec(`INSERT INTO conversation_reports(id,user_id,fingerprint,key_ids,source_count,thread_count,model,effort,options,state,expires_at)
 VALUES('11111111-1111-4111-8111-111111111111',1,'a','{11}',2,2,'model','low','x','running',now()+interval '1 day'),
 ('22222222-2222-4222-8222-222222222222',1,'b','{11}',1,1,'model','low','x','ready',now()+interval '1 day');
 INSERT INTO conversation_report_sources(report_id,position,turn_id,prompt_object,reply_object)
 SELECT r.id,t.id,t.id,t.prompt_object,COALESCE(t.reply_object,'') FROM conversation_reports r CROSS JOIN conversation_turns t WHERE (r.fingerprint='a')=(t.id<=2)`)
	require.NoError(t, err)
	_, err = s.AdminBulkPreview(ctx, testAdmin, 1, target)
	require.ErrorIs(t, err, ErrSummaryBusy)
	_, err = s.db.Exec(`UPDATE conversation_reports SET state='ready'`)
	require.NoError(t, err)
	_, err = s.AdminBulkDelete(ctx, testAdmin, 1, target, old.Token)
	require.ErrorIs(t, err, ErrScopeChanged)
	p, err := s.AdminBulkPreview(ctx, testAdmin, 1, target)
	require.NoError(t, err)
	require.Equal(t, 1, p.Reports)
	require.Equal(t, 2, p.Threads)
	chosen[0].LastID++
	_, err = s.AdminBulkPreview(ctx, testAdmin, 1, target)
	require.ErrorIs(t, err, ErrScopeChanged)
	chosen[0].LastID--
	_, err = s.AdminBulkDelete(ctx, testAdmin, 1, target, p.Token)
	require.NoError(t, err)
	var left string
	require.NoError(t, s.db.QueryRow(`SELECT string_agg(fingerprint,',') FROM conversation_reports`).Scan(&left))
	require.Equal(t, "b", left)
	page, err := s.AdminThreads(ctx, testAdmin, 1, 11, 1)
	require.NoError(t, err)
	require.Len(t, page.Items, 1)
}

func TestAdminBulkAllPagesConcurrentConfirm(t *testing.T) {
	s, _ := isolated(t)
	ctx := t.Context()
	_, err := s.db.Exec(`INSERT INTO conversation_turns(api_key_id,scope,thread_id,match_id,prompt_object,title,status,ungrouped,size_bytes,created_at,expires_at)
 SELECT 11+(n%2),1,lpad(n::text,64,'0'),lpad(n::text,64,'0'),'object-'||n,'x','complete',false,10,now(),now()+interval '1 day' FROM generate_series(1,1200) n`)
	require.NoError(t, err)
	target := BulkTarget{Scope: "keys", Keys: []int64{11, 12}}
	p, err := s.AdminBulkPreview(ctx, testAdmin, 1, target)
	require.NoError(t, err)
	require.Equal(t, 1200, p.Threads)
	require.Equal(t, 2, p.Keys)
	results := make(chan error, 2)
	for range 2 {
		go func() { _, e := s.AdminBulkDelete(ctx, testAdmin, 1, target, p.Token); results <- e }()
	}
	first, second := <-results, <-results
	if first != nil {
		first, second = second, first
	}
	require.NoError(t, first)
	require.ErrorIs(t, second, ErrScopeChanged)
	policy, err := s.Policy(ctx, 1, true)
	require.NoError(t, err)
	require.Zero(t, policy.Used)
	for _, k := range policy.Keys {
		require.True(t, k.Recording)
		require.True(t, k.Allowed)
		require.NotNil(t, k.Consent)
	}
}
