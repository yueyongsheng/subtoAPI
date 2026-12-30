package conversation

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

const testAdmin int64 = 9

// Opt in with a disposable loopback PostgreSQL instance. Each test creates and
// drops its own empty schema. Never read the application database configuration.
func isolated(t *testing.T) (*Service, *memoryStore) {
	t.Helper()
	port := os.Getenv("HISTORY_TEST_PORT")
	if port == "" {
		t.Skip("HISTORY_TEST_PORT not set")
	}
	n, e := strconv.Atoi(port)
	require.NoError(t, e)
	require.Greater(t, n, 1024)
	schema := "history_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	t.Setenv("PGHOST", "127.0.0.1")
	t.Setenv("PGPORT", port)
	t.Setenv("PGDATABASE", "postgres")
	t.Setenv("PGUSER", "demo")
	t.Setenv("PGSSLMODE", "disable")
	t.Setenv("PGOPTIONS", "-c search_path="+schema)
	db, err := sql.Open("postgres", "")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	_, err = db.Exec("CREATE SCHEMA " + schema)
	require.NoError(t, err)
	t.Cleanup(func() { _, err := db.Exec("DROP SCHEMA " + schema + " CASCADE"); require.NoError(t, err) })
	_, err = db.Exec(`CREATE TABLE users(id bigint PRIMARY KEY,email text,role text DEFAULT 'user',status text DEFAULT 'active',deleted_at timestamptz);
 CREATE TABLE api_keys(id bigint PRIMARY KEY,user_id bigint REFERENCES users(id),name text,status text DEFAULT 'active',deleted_at timestamptz);
 CREATE TABLE usage_logs(id bigserial PRIMARY KEY,api_key_id bigint,user_id bigint,request_id text,created_at timestamptz DEFAULT now(),actual_cost numeric(20,10),requested_model text,model text);
 INSERT INTO users(id) VALUES(1),(2),(3),(4);
 INSERT INTO users(id,role) VALUES(9,'admin');
 INSERT INTO api_keys(id,user_id,name) VALUES(11,1,'Orders'),(12,1,'Reports'),(21,2,'Private');`)
	require.NoError(t, err)
	ddl, err := os.ReadFile("../../migrations/254_conversation_history.sql")
	require.NoError(t, err)
	_, err = db.Exec(string(ddl))
	require.NoError(t, err)
	ddl, err = os.ReadFile("../../migrations/255_history_summaries.sql")
	require.NoError(t, err)
	_, err = db.Exec(string(ddl))
	require.NoError(t, err)
	ddl, err = os.ReadFile("../../migrations/256_history_record_controls.sql")
	require.NoError(t, err)
	_, err = db.Exec(string(ddl))
	require.NoError(t, err)
	s, m := sandbox(t)
	s.db = db
	s.refresh()
	ctx := t.Context()
	require.False(t, s.Member(1))
	p, err := s.Policy(ctx, 1, true)
	require.NoError(t, err)
	require.Len(t, p.Keys, 2)
	require.Equal(t, 2048, p.Quota)
	require.Equal(t, 512, p.Keys[0].Quota)
	p.Enabled = true
	p.Keys[0].Viewer = 3
	for i := range p.Keys {
		p.Keys[i].Allowed = true
	}
	require.NoError(t, s.Configure(ctx, testAdmin, p))
	require.ErrorIs(t, s.Configure(ctx, testAdmin, p), ErrInvalid)
	require.True(t, s.Member(3))
	require.False(t, s.Member(2))
	require.Nil(t, s.Begin(1, 11, "x", []byte(question), time.Now()))
	require.ErrorIs(t, s.Recording(ctx, 1, 11, 1, true, false), ErrInvalid)
	require.ErrorIs(t, s.Recording(ctx, 3, 11, 1, true, true), ErrDenied)
	for _, id := range []int64{11, 12} {
		require.NoError(t, s.Recording(ctx, 1, id, 1, true, true))
	}
	return s, m
}
func day(key int64) Filter {
	now := time.Now().In(beijing).Format(time.DateOnly)
	return Filter{Key: key, From: now, To: now, Page: 1}
}
func ledger(t *testing.T, s *Service, a candidate) {
	t.Helper()
	ledgerDB(t, s.db, a)
}
func ledgerDB(t *testing.T, db *sql.DB, a candidate) {
	t.Helper()
	_, err := db.Exec(`INSERT INTO usage_logs(api_key_id,user_id,request_id,actual_cost,requested_model,model) VALUES($1,1,$2,0.0125,'billing-model','upstream')`, a.grant.key, a.request)
	require.NoError(t, err)
}
func TestPostgresHistory(t *testing.T) {
	s, m := isolated(t)
	ctx := t.Context()
	f := day(11)
	for i := 0; i < 32; i++ {
		id := fmt.Sprint(i)
		a := collect(t, s, 11, "same", question, stream("reply-"+id+" user@example.invalid"), id)
		ledger(t, s, a)
		require.NoError(t, s.store(ctx, a))
		require.ErrorIs(t, s.store(ctx, a), ErrDenied)
	}
	other := collect(t, s, 12, "same", question, stream("second key"), "o")
	ledger(t, s, other)
	require.NoError(t, s.store(ctx, other))
	ledger(t, s, candidate{grant: grant{key: 11}, request: "elsewhere"})
	f.Model = "billing-model"
	page, err := s.Search(ctx, 1, f)
	require.NoError(t, err)
	require.Len(t, page.Items, 1)
	require.Equal(t, 32, page.Turns)
	require.Equal(t, 32, page.Requests)
	require.InDelta(t, 0.40, page.Cost, 0.000001)
	require.InDelta(t, 0.0125, *page.Other, 0.000001)
	thread := page.Items[0].Thread
	require.NotEqual(t, other.thread, thread)
	require.Equal(t, "排查导出漏行", page.Items[0].Title)
	require.Empty(t, page.Items[0].Answer)
	for name, v := range m.data {
		require.NotContains(t, name, "same")
		require.NotContains(t, string(v), "reply-")
		require.NotContains(t, string(v), "排查")
	}
	f.Keyword = "REPLY-19"
	hits, err := s.Search(ctx, 3, f)
	require.NoError(t, err)
	require.Nil(t, hits.Other)
	require.Equal(t, 1, hits.Total)
	f.Keyword = "no match"
	hits, err = s.Search(ctx, 1, f)
	require.NoError(t, err)
	require.Empty(t, hits.Items)
	f.Keyword = ""
	f.Thread = thread
	var got []string
	for i := 1; i <= 2; i++ {
		f.Page = i
		p, err := s.Search(ctx, 3, f)
		require.NoError(t, err)
		require.Equal(t, 32, p.Total)
		for _, r := range p.Items {
			require.Equal(t, "排查导出漏行", r.Prompt)
			require.Equal(t, 1, r.Requests)
			got = append(got, r.Answer)
		}
	}
	require.Len(t, got, 32)
	for i := range 32 {
		require.Equal(t, fmt.Sprintf("reply-%d [已隐藏]", 31-i), got[i])
	}
	f.Page = 1
	for _, u := range []int64{2, 4} {
		_, err = s.Search(ctx, u, f)
		require.ErrorIs(t, err, ErrDenied)
	}
	_, err = s.Search(ctx, 3, day(12))
	require.ErrorIs(t, err, ErrDenied)
	title := "检验分页"
	require.ErrorIs(t, s.Rename(ctx, 3, 11, thread, title), ErrDenied)
	require.NoError(t, s.Rename(ctx, 1, 11, thread, title))
	f.Keyword = title
	hits, err = s.Search(ctx, 1, f)
	require.NoError(t, err)
	require.Equal(t, title, hits.Items[0].Title)
	var count int
	require.NoError(t, s.db.QueryRow("SELECT count(*) FROM usage_logs").Scan(&count))
	require.Equal(t, 34, count)
}
func TestPostgresToolsAndDeletion(t *testing.T) {
	s, m := isolated(t)
	ctx := t.Context()
	a := collect(t, s, 11, "a", question, tool, "q")
	b := collect(t, s, 11, "a", `{"input":[{"type":"function_call_output","output":"do not store"}],"previous_response_id":"resp_tool"}`, stream("end"), "finish")
	for _, v := range []candidate{a, b} {
		ledger(t, s, v)
		require.NoError(t, s.store(ctx, v))
	}
	f := day(11)
	f.Thread = a.thread
	p, err := s.Search(ctx, 1, f)
	require.NoError(t, err)
	require.Equal(t, 1, p.Turns)
	require.Equal(t, 2, p.Requests)
	require.Equal(t, "end", p.Items[0].Answer)
	require.Equal(t, "complete", p.Items[0].Status)
	pending := collect(t, s, 11, "a", question, stream("too late"), "queued")
	require.NoError(t, s.AdminDelete(ctx, testAdmin, 1, 11, previewThread(t, s, 11, a.thread)))
	require.ErrorIs(t, s.store(ctx, pending), ErrDenied)
	p, err = s.Search(ctx, 1, f)
	require.NoError(t, err)
	require.Empty(t, p.Items)
	replay := collect(t, s, 11, "a", question, stream("old context"), "new-request")
	require.ErrorIs(t, s.store(ctx, replay), ErrDenied)
	retireReplaced(t, s)
	require.Empty(t, m.data)
	a = collect(t, s, 11, "a", `{"input":[{"role":"user","id":"msg_test","content":"new turn"}]}`, stream("new reply"), "fresh")
	require.NoError(t, s.store(ctx, a))
	a.request = "retried"
	require.ErrorIs(t, s.store(ctx, a), ErrDenied)
	_, err = s.db.Exec(`UPDATE conversation_turns SET expires_at=now()-interval '1 second'`)
	require.NoError(t, err)
	p, err = s.Search(ctx, 1, f)
	require.NoError(t, err)
	require.Empty(t, p.Items)
	m.fail = true
	require.Error(t, s.sweep(ctx))
	m.fail = false
	_, err = s.db.Exec("UPDATE conversation_objects SET purge_after=now()")
	require.NoError(t, err)
	require.NoError(t, s.sweep(ctx))
	require.Empty(t, m.data)
}
func TestPostgresRevocationDuringReadAndWrite(t *testing.T) {
	s, m := isolated(t)
	ctx := t.Context()
	a := collect(t, s, 11, "x", question, stream("private"), "a")
	require.NoError(t, s.store(ctx, a))
	f := day(11)
	f.Thread = a.thread
	p, err := s.Policy(ctx, 1, true)
	require.NoError(t, err)
	p.Keys[0].Viewer = 4
	m.onGet = func() { m.onGet = nil; require.NoError(t, s.Configure(ctx, testAdmin, p)) }
	_, err = s.Search(ctx, 3, f)
	require.ErrorIs(t, err, ErrDenied)
	page, err := s.Search(ctx, 4, f)
	require.NoError(t, err)
	require.Empty(t, page.Items)
	require.Nil(t, s.Begin(1, 11, "x", []byte(question), time.Now()))
	p, err = s.Policy(ctx, 1, true)
	require.NoError(t, err)
	require.NoError(t, s.Recording(ctx, 1, 11, p.Keys[0].Generation, true, true))
	next := collect(t, s, 11, "x", question, stream("next"), "b")
	require.NotEqual(t, a.thread, next.thread)
	m.afterPut = func() { p.Enabled = false; require.NoError(t, s.Configure(ctx, testAdmin, p)) }
	require.ErrorIs(t, s.store(ctx, next), ErrDenied)
	_, err = s.Search(ctx, 1, f)
	require.ErrorIs(t, err, ErrDenied)
	require.Len(t, m.data, 2)
	_, err = s.db.Exec("UPDATE conversation_objects SET purge_after=now() WHERE turn_id IS NULL")
	require.NoError(t, err)
	require.NoError(t, s.sweep(ctx))
	require.Len(t, m.data, 1)
}
func TestPostgresQuotaAndGuard(t *testing.T) {
	s, m := isolated(t)
	ctx := t.Context()
	s.disk = func() (float64, error) { return 80, nil }
	s.refresh()
	require.Nil(t, s.Begin(1, 11, "a", []byte(question), time.Now()))
	require.ErrorIs(t, s.Recording(ctx, 1, 11, 2, true, true), errUnavailable)
	s.disk = func() (float64, error) { return 43, nil }
	s.refresh()
	a := collect(t, s, 11, "a", question, stream("reply"), "error")
	m.fail = true
	require.ErrorIs(t, s.store(ctx, a), context.DeadlineExceeded)
	m.fail = false
	p, err := s.Policy(ctx, 1, true)
	require.NoError(t, err)
	p.Quota = 2
	p.Keys[0].Quota = 1
	require.NoError(t, s.Configure(ctx, testAdmin, p))
	s.db.SetMaxOpenConns(6)
	var wg sync.WaitGroup
	results := make(chan error, 24)
	for i := range 24 {
		v := collect(t, s, 11, "a", question, stream("reply"), fmt.Sprint(i))
		v.prompt = strings.Repeat("a ", maxText/2)
		v.answer = v.prompt
		wg.Go(func() { results <- s.store(ctx, v) })
	}
	wg.Wait()
	close(results)
	n := 0
	for e := range results {
		if e == nil {
			n++
		} else {
			require.ErrorIs(t, e, errQuota)
		}
	}
	require.Equal(t, 15, n)
	p, err = s.Policy(ctx, 1, true)
	require.NoError(t, err)
	require.Less(t, p.Used, int64(mib))
	p.Quota = 1
	require.NoError(t, s.Configure(ctx, testAdmin, p))
	a = collect(t, s, 12, "b", question, stream("reply"), "other")
	a.prompt = strings.Repeat("b ", maxText/2)
	a.answer = a.prompt
	require.ErrorIs(t, s.store(ctx, a), errQuota)
}

func TestPostgresArchiveDiskHysteresis(t *testing.T) {
	s, m := isolated(t)
	ctx := t.Context()
	dir := t.TempDir()
	s.guard = newDiskGuard(dir)
	setDisk := func(pct float64, want string) {
		t.Helper()
		s.disk = func() (float64, error) { return pct, nil }
		s.refresh()
		p, err := s.Policy(ctx, 1, true)
		require.NoError(t, err)
		require.Equal(t, want, p.Guard)
		require.Equal(t, pct, p.Disk)
		require.True(t, s.Member(3))
	}
	setDisk(70, "")
	first := collect(t, s, 11, "first", question, stream("first"), "first")
	ledger(t, s, first)
	require.NoError(t, s.store(ctx, first))
	setDisk(79.9999, "")
	queued := collect(t, s, 11, "queued", question, stream("queued"), "queued")
	ledger(t, s, queued)
	setDisk(80, "disk")
	require.ErrorIs(t, s.store(ctx, queued), ErrDenied)
	require.Len(t, m.data, 1)
	require.Nil(t, s.Begin(1, 11, "paused", []byte(question), time.Now()))
	require.ErrorIs(t, s.Recording(ctx, 1, 11, 2, true, true), errUnavailable)
	s.guard = newDiskGuard(dir) // re-open the same data mount
	setDisk(79, "disk")
	s.disk = func() (float64, error) { return 0, errUnavailable }
	s.refresh()
	require.Equal(t, "disk_unknown", s.policy.Load().blocked)
	setDisk(78, "disk")
	page, err := s.Search(ctx, 3, day(11))
	require.NoError(t, err)
	require.Equal(t, 1, page.Turns)
	require.NoError(t, s.Recording(ctx, 1, 12, 2, false, false))
	setDisk(77.99, "")
	require.Nil(t, s.Begin(1, 12, "disabled", []byte(question), time.Now()))
	after := collect(t, s, 11, "after", question, stream("after"), "after")
	ledger(t, s, after)
	require.NoError(t, s.store(ctx, after))
	var usageCount, historyCount int
	require.NoError(t, s.db.QueryRow("SELECT (SELECT count(*) FROM usage_logs), (SELECT count(*) FROM conversation_requests)").Scan(&usageCount, &historyCount))
	require.Equal(t, 3, usageCount)
	require.Equal(t, 2, historyCount)
	require.Len(t, m.data, 2)
}

func TestPostgresDiskPauseAllowsDeletionAndExpiry(t *testing.T) {
	s, m := isolated(t)
	ctx := t.Context()
	manual := collect(t, s, 11, "manual", question, stream("remove"), "manual")
	expiring := collect(t, s, 12, "expiring", question, stream("expire"), "expiring")
	for _, a := range []candidate{manual, expiring} {
		ledger(t, s, a)
		require.NoError(t, s.store(ctx, a))
	}
	require.Len(t, m.data, 2)
	s.disk = func() (float64, error) { return 85, nil }
	s.refresh()
	require.Equal(t, "disk", s.policy.Load().blocked)
	summary := previewThread(t, s, 11, manual.thread)
	require.ErrorIs(t, s.AdminDelete(ctx, 3, 1, 11, summary), ErrDenied)
	require.ErrorIs(t, s.AdminDelete(ctx, 1, 1, 11, summary), ErrDenied)
	require.NoError(t, s.AdminDelete(ctx, testAdmin, 1, 11, summary))
	require.NoError(t, s.sweep(ctx))
	require.Len(t, m.data, 1)
	_, err := s.db.Exec(`UPDATE conversation_turns SET expires_at=now()-interval '1 second' WHERE api_key_id=12`)
	require.NoError(t, err)
	require.NoError(t, s.sweep(ctx))
	require.Empty(t, m.data)
	var usages int
	require.NoError(t, s.db.QueryRow("SELECT count(*) FROM usage_logs").Scan(&usages))
	require.Equal(t, 2, usages)
	require.Equal(t, "disk", s.policy.Load().blocked)
}
