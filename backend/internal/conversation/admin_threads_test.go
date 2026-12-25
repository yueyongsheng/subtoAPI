package conversation

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func previewThread(t *testing.T, s *Service, key int64, thread string) ThreadSummary {
	t.Helper()
	page, err := s.AdminThreads(t.Context(), testAdmin, 1, key, 1)
	require.NoError(t, err)
	for _, item := range page.Items {
		if item.Thread == thread {
			return item
		}
	}
	t.Fatal("thread missing from admin preview")
	return ThreadSummary{}
}

func TestPostgresAuthorizedAdminStart(t *testing.T) {
	s, _ := isolated(t)
	ctx := t.Context()
	_, err := s.db.Exec(`INSERT INTO api_keys(id,user_id,name) VALUES(22,2,'Another')`)
	require.NoError(t, err)
	get := func() Policy {
		p, err := s.Policy(ctx, 2, true)
		require.NoError(t, err)
		return p
	}
	p := get()
	p.Enabled = true
	p.Keys[0].Allowed, p.Keys[0].AuthorizedStart = true, true
	p.Keys[1].Allowed, p.Keys[1].Recording, p.Keys[1].AdminStarted = true, true, true // read fields cannot start
	require.ErrorIs(t, s.Configure(ctx, 2, p), ErrDenied)
	require.ErrorIs(t, s.Configure(ctx, 3, p), ErrDenied)
	require.NoError(t, s.Configure(ctx, testAdmin, p))
	require.True(t, s.Member(2))
	p = get()
	require.True(t, p.Keys[0].Recording)
	require.True(t, p.Keys[0].AdminStarted)
	require.NotNil(t, p.Keys[0].Consent)
	require.False(t, p.Keys[1].Recording)
	require.Nil(t, p.Keys[1].Consent)
	require.Nil(t, s.Begin(2, 22, "no", []byte(question), time.Now()))
	// Both verification passes accept a new admin grant, but no retrospective capture.
	a := collect(t, s, 11, "authorized", question, stream("answer"), "authorized")
	a.grant = s.policy.Load().grants[21]
	a.started = p.Keys[0].Consent.Add(-time.Second)
	require.ErrorIs(t, s.store(ctx, a), ErrDenied)
	a.started = time.Now()
	require.NoError(t, s.store(ctx, a))
	// An ordinary save and a fresh admin confirmation for another key preserve the first grant.
	first := *p.Keys[0].Consent
	p.Keys[0].Quota++
	p.Keys[1].AuthorizedStart = true
	require.NoError(t, s.Configure(ctx, testAdmin, p))
	p = get()
	require.True(t, p.Keys[1].Recording)
	require.Equal(t, first, *p.Keys[0].Consent)
	require.True(t, p.Keys[0].Recording)
	require.NoError(t, s.Recording(ctx, 2, 21, p.Keys[0].Generation, false, false))
	p.Keys[0].AuthorizedStart = true
	require.ErrorIs(t, s.Configure(ctx, testAdmin, p), ErrInvalid) // stale form
	p = get()
	p.Keys[0].AuthorizedStart = true
	require.ErrorIs(t, s.Configure(ctx, testAdmin, p), ErrInvalid) // even with current generation
	p.Keys[0].AuthorizedStart = false
	p.Quota++
	require.NoError(t, s.Configure(ctx, testAdmin, p))
	p = get()
	require.False(t, p.Keys[0].Recording)
	require.True(t, p.Keys[1].Recording)
	p.Keys[0].Allowed = false
	p.Keys[1].Days = 15
	require.NoError(t, s.Configure(ctx, testAdmin, p))
	p = get()
	require.False(t, p.Keys[1].Recording)
	p.Keys[0].Allowed = true
	require.NoError(t, s.Configure(ctx, testAdmin, p))
	p = get()
	require.False(t, p.Keys[0].Recording)
	require.NoError(t, s.Recording(ctx, 2, 21, p.Keys[0].Generation, true, true))
	p = get()
	require.True(t, p.Keys[0].Recording)
	require.False(t, p.Keys[0].AdminStarted)
}

func TestPostgresStartGuardAndLegacyConsent(t *testing.T) {
	s, _ := isolated(t)
	ctx := t.Context()
	_, err := s.db.Exec(`UPDATE conversation_keys SET consent_version='history-v1' WHERE api_key_id=11`)
	require.NoError(t, err)
	s.refresh()
	require.NoError(t, s.store(ctx, collect(t, s, 11, "legacy", question, stream("ok"), "before")))
	p, err := s.Policy(ctx, 2, true)
	require.NoError(t, err)
	p.Keys[0].AuthorizedStart = true
	require.ErrorIs(t, s.Configure(ctx, testAdmin, p), ErrInvalid)
	p.Enabled = true
	require.ErrorIs(t, s.Configure(ctx, testAdmin, p), ErrInvalid)
	p.Keys[0].Allowed = true
	s.disk = func() (float64, error) { return 85, nil }
	s.refresh()
	require.ErrorIs(t, s.Configure(ctx, testAdmin, p), errUnavailable)
	require.False(t, s.Member(2))
	p.Keys[0].AuthorizedStart = false
	require.NoError(t, s.Configure(ctx, testAdmin, p))
	p, err = s.Policy(ctx, 2, true)
	require.NoError(t, err)
	require.False(t, p.Keys[0].Recording)
}

func TestPostgresAdminDeleteScopeAndPreview(t *testing.T) {
	s, m := isolated(t)
	ctx := t.Context()
	a := collect(t, s, 11, "one", question, stream("hidden"), "first")
	b := collect(t, s, 11, "two", question, stream("other"), "second")
	for _, v := range []candidate{a, b} {
		ledger(t, s, v)
		require.NoError(t, s.store(ctx, v))
	}
	for _, who := range []int64{1, 2, 3, 4} {
		_, err := s.AdminThreads(ctx, who, 1, 11, 1)
		require.ErrorIs(t, err, ErrDenied)
	}
	_, err := s.AdminThreads(ctx, testAdmin, 2, 11, 1)
	require.ErrorIs(t, err, ErrDenied)
	m.onGet = func() { t.Error("admin must not retrieve objects") }
	preview := previewThread(t, s, 11, a.thread)
	data, err := json.Marshal(preview)
	require.NoError(t, err)
	var fields map[string]any
	require.NoError(t, json.Unmarshal(data, &fields))
	require.Len(t, fields, 4)
	for _, field := range []string{"thread", "at", "turns", "last_id"} {
		require.Contains(t, fields, field)
	}
	require.ErrorIs(t, s.AdminDelete(ctx, testAdmin, 2, 11, preview), ErrDenied)
	require.ErrorIs(t, s.AdminDelete(ctx, testAdmin, 1, 12, preview), ErrDenied)
	require.ErrorIs(t, s.Rename(ctx, 1, 11, a.thread, ""), ErrInvalid)
	next := collect(t, s, 11, "one", question, stream("updated"), "third")
	ledger(t, s, next)
	require.NoError(t, s.store(ctx, next))
	require.ErrorIs(t, s.AdminDelete(ctx, testAdmin, 1, 11, preview), ErrInvalid)
	preview = previewThread(t, s, 11, a.thread)
	require.Equal(t, 2, preview.Turns)
	require.NoError(t, s.AdminDelete(ctx, testAdmin, 1, 11, preview))
	require.ErrorIs(t, s.AdminDelete(ctx, testAdmin, 1, 11, preview), ErrDenied)
	require.NoError(t, s.sweep(ctx))
	require.Len(t, m.data, 1)
	require.Equal(t, b.thread, previewThread(t, s, 11, b.thread).Thread)
	var count int
	require.NoError(t, s.db.QueryRow(`SELECT count(*) FROM usage_logs`).Scan(&count))
	require.Equal(t, 3, count)
}

func TestPostgresRetiredKeyPreservesArchive(t *testing.T) {
	s, m := isolated(t)
	ctx := t.Context()
	a := collect(t, s, 11, "keep", question, stream("archive"), "retired")
	require.NoError(t, s.store(ctx, a))
	_, err := s.db.Exec(`UPDATE api_keys SET deleted_at=now() WHERE id=11`)
	require.NoError(t, err)
	s.refresh()
	require.NoError(t, s.sweep(ctx))
	require.Len(t, m.data, 1)
	require.Nil(t, s.Begin(1, 11, "keep", []byte(question), time.Now()))
	_, err = s.Search(ctx, 1, day(11))
	require.ErrorIs(t, err, ErrDenied)
	p, err := s.Policy(ctx, 1, true)
	require.NoError(t, err)
	require.True(t, p.Keys[0].Retired)
	require.False(t, p.Keys[0].Recording)
	require.NoError(t, s.AdminDelete(ctx, testAdmin, 1, 11, previewThread(t, s, 11, a.thread)))
	require.NoError(t, s.sweep(ctx))
	require.Empty(t, m.data)
	p, err = s.Policy(ctx, 1, true)
	require.NoError(t, err)
	require.Len(t, p.Keys, 1)
}

func TestPostgresAdminThreadPages(t *testing.T) {
	s, _ := isolated(t)
	for i := range pageSize + 1 {
		name := fmt.Sprint(i)
		require.NoError(t, s.store(t.Context(), collect(t, s, 11, name, question, stream("reply"), name)))
	}
	first, err := s.AdminThreads(t.Context(), testAdmin, 1, 11, 1)
	require.NoError(t, err)
	require.Len(t, first.Items, pageSize)
	require.True(t, first.More)
	last, err := s.AdminThreads(t.Context(), testAdmin, 1, 11, 2)
	require.NoError(t, err)
	require.Len(t, last.Items, 1)
	require.False(t, last.More)
	require.Less(t, last.Items[0].LastID, first.Items[pageSize-1].LastID)
}
