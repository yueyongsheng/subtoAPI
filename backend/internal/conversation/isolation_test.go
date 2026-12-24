package conversation

import (
	"context"
	"database/sql"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/lib/pq"
	"github.com/stretchr/testify/require"
)

// Use the same disposable schema through the exact connection settings used
// by the service. Keep the fixture's original pool as a gateway stand-in.
func isolatedPools(t *testing.T, s *Service) *sql.DB {
	t.Helper()
	gateway := s.db
	port, err := strconv.Atoi(os.Getenv("HISTORY_TEST_PORT"))
	require.NoError(t, err)
	cfg := &config.Config{Database: config.DatabaseConfig{Host: "127.0.0.1", Port: port, User: "demo", DBName: "postgres", SSLMode: "disable"}}
	db, err := historyDB(cfg)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	s.db = db
	s.closeDB = db.Close
	var a, b string
	require.NoError(t, gateway.QueryRow("SELECT current_schema()").Scan(&a))
	require.NoError(t, db.QueryRow("SELECT current_schema()").Scan(&b))
	require.Equal(t, a, b)
	return gateway
}

func TestPostgresIndependentHistoryPool(t *testing.T) {
	s, _ := isolated(t)
	s.db.SetMaxOpenConns(20)
	gateway := isolatedPools(t, s)
	ctx := t.Context()
	var pool []*sql.Conn
	for range historyConnections {
		c, err := s.db.Conn(ctx)
		require.NoError(t, err)
		pool = append(pool, c)
		t.Cleanup(func() { _ = c.Close() })
	}
	require.Equal(t, historyConnections, s.db.Stats().InUse)
	require.Equal(t, historyConnections, s.db.Stats().MaxOpenConnections)
	require.Equal(t, 20, gateway.Stats().MaxOpenConnections)
	// A saturated history search must fail before the permission query.
	for range cap(s.readers) {
		s.readers <- struct{}{}
	}
	before := s.db.Stats().WaitCount
	limited, done := context.WithTimeout(ctx, 100*time.Millisecond)
	defer done()
	_, err := s.Search(limited, 1, day(11))
	require.ErrorIs(t, err, errUnavailable)
	require.Equal(t, before, s.db.Stats().WaitCount)
	for range cap(s.readers) {
		<-s.readers
	}
	waiting, cancel := context.WithCancel(ctx)
	defer cancel()
	result := make(chan error, 1)
	go func() { _, e := s.Search(waiting, 1, day(11)); result <- e }()
	require.Eventually(t, func() bool { return s.db.Stats().WaitCount > before }, time.Second, time.Millisecond)
	// Even with a blocked reader and no free history connections, ingress and
	// independent usage writes must succeed without waiting for any of them.
	for i := range 8 {
		a := collect(t, s, 11, "session", question, stream("visible"), strconv.Itoa(i))
		ledgerDB(t, gateway, a)
	}
	require.Zero(t, gateway.Stats().WaitCount)
	var count int
	require.NoError(t, gateway.QueryRow("SELECT COUNT(*) FROM usage_logs").Scan(&count))
	require.Equal(t, 8, count)
	cancel()
	require.ErrorIs(t, <-result, context.Canceled)
	for _, c := range pool {
		require.NoError(t, c.Close())
	}
	s.Close()
	require.Error(t, s.db.PingContext(ctx))
	require.NoError(t, gateway.PingContext(ctx))
}

func TestPostgresHistoryTimeouts(t *testing.T) {
	s, _ := isolated(t)
	gateway := isolatedPools(t, s)
	ctx := t.Context()
	var e *pq.Error
	tx, err := gateway.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	_, err = tx.Exec("SELECT user_id FROM conversation_accounts WHERE user_id=1 FOR UPDATE")
	require.NoError(t, err)
	_, err = s.db.ExecContext(ctx, "SELECT user_id FROM conversation_accounts WHERE user_id=1 FOR UPDATE")
	require.ErrorAs(t, err, &e)
	require.Equal(t, "55P03", string(e.Code))
	require.NoError(t, tx.Rollback())
	_, err = s.db.ExecContext(ctx, "SELECT pg_sleep(4)")
	require.ErrorAs(t, err, &e)
	require.Equal(t, "57014", string(e.Code))
	require.NoError(t, gateway.PingContext(ctx))
	require.NoError(t, s.db.PingContext(ctx))
}

// One turn can straddle midnight. Never use the archive timestamp to price
// already billed requests, or count unrelated keys as matched.
func TestPostgresHistoryLedgerDates(t *testing.T) {
	s, _ := isolated(t)
	ctx := t.Context()
	isolatedPools(t, s)
	a := collect(t, s, 11, "ledger-day", question, tool, "first-day")
	b := collect(t, s, 11, "ledger-day", `{"input":[{"type":"function_call_output","output":"ignored"}],"previous_response_id":"resp_tool"}`, stream("answer"), "second-day")
	for _, task := range []candidate{a, b} {
		require.NoError(t, s.store(ctx, task))
	}
	f := day(11)
	from, _, err := f.bounds()
	require.NoError(t, err)
	_, err = s.db.Exec(`INSERT INTO usage_logs(api_key_id,user_id,request_id,actual_cost,model,created_at) VALUES
 (11,1,'first-day',0.15,'base',$1::timestamptz-interval '1 second'),(12,1,'second-day',1,'other',$1)`, from)
	require.NoError(t, err)
	p, err := s.Search(ctx, 1, f)
	require.NoError(t, err)
	require.Len(t, p.Items, 1)
	require.Equal(t, 1, p.Items[0].Pending)
	require.Zero(t, p.Requests)
	require.Zero(t, p.Cost)
	ledger(t, s, b)
	p, err = s.Search(ctx, 1, f)
	require.NoError(t, err)
	require.Len(t, p.Items, 1)
	require.Zero(t, p.Items[0].Pending)
	require.Equal(t, 1, p.Requests)
	require.InDelta(t, .0125, p.Cost, 1e-6)
	f.From = from.AddDate(0, 0, -1).Format(time.DateOnly)
	f.To = f.From
	f.Model = "base"
	p, err = s.Search(ctx, 1, f)
	require.NoError(t, err)
	require.Equal(t, 1, p.Requests)
	require.InDelta(t, .15, p.Cost, 1e-6)
	f.To = from.Format(time.DateOnly)
	f.Model = ""
	p, err = s.Search(ctx, 1, f)
	require.NoError(t, err)
	require.Equal(t, 2, p.Requests)
	require.Equal(t, 1, p.Turns)
	require.InDelta(t, .1625, p.Cost, 1e-6)
}

func TestPostgresHistorySweepBatches(t *testing.T) {
	s, _ := isolated(t)
	ctx := t.Context()
	isolatedPools(t, s)
	_, err := s.db.Exec(`INSERT INTO conversation_deleted_messages SELECT 11,i::text,now()-interval '1 minute' FROM generate_series(1,1125) i;
 INSERT INTO conversation_deleted_messages VALUES (11,'future',now()+interval '1 day');
 INSERT INTO conversation_turns(api_key_id,scope,thread_id,match_id,prompt_object,title,status,ungrouped,size_bytes,created_at,expires_at)
 SELECT CASE WHEN i<=400 THEN 11 ELSE 12 END,1,'fixture',i::text,'synthetic/'||i,'','complete',false,1,now()-interval '1 day',
 CASE WHEN i<=400 THEN now()-interval '1 minute' ELSE now()+interval '1 day' END FROM generate_series(1,615) i;
 UPDATE api_keys SET deleted_at=now() WHERE id=12;`)
	require.NoError(t, err)
	for i, want := range []int{625, 125, 0} {
		require.NoError(t, s.sweep(ctx))
		var due, live, turns, used int
		require.NoError(t, s.db.QueryRow(`SELECT count(*) FILTER (WHERE expires_at<=now()),count(*) FILTER (WHERE expires_at>now()),
 (SELECT count(*) FROM conversation_turns),(SELECT sum(used_bytes) FROM conversation_keys) FROM conversation_deleted_messages`).Scan(&due, &live, &turns, &used))
		require.Equal(t, want, due)
		require.Equal(t, 1, live)
		require.Equal(t, max(0, 615-(i+1)*500), turns)
		require.Equal(t, turns, used)
	}
}

type flakyCleanup struct{ *memoryStore }

func (b flakyCleanup) remove(ctx context.Context, name string) error {
	if name == "old/1" || name == "old/51" {
		return context.DeadlineExceeded
	}
	return b.memoryStore.remove(ctx, name)
}
func TestPostgresHistoryObjectCleanupBatches(t *testing.T) {
	s, m := isolated(t)
	isolatedPools(t, s)
	s.bucket = flakyCleanup{m}
	_, err := s.db.Exec(`INSERT INTO conversation_objects (object_name,purge_after)
 SELECT 'old/'||i,now()-interval '1 day'+i*interval '1 second' FROM generate_series(1,503) i;`)
	require.NoError(t, err)
	require.Error(t, s.sweep(t.Context()))
	var due, retry int
	require.NoError(t, s.db.QueryRow(`SELECT count(*) FILTER (WHERE purge_after<=now()),count(*) FILTER (WHERE purge_after>now()) FROM conversation_objects`).Scan(&due, &retry))
	require.Equal(t, 3, due)
	require.Equal(t, 2, retry)
	require.NoError(t, s.sweep(t.Context()))
	s.bucket = m
	_, err = s.db.Exec("UPDATE conversation_objects SET purge_after=now()")
	require.NoError(t, err)
	require.NoError(t, s.sweep(t.Context()))
	require.NoError(t, s.db.QueryRow("SELECT count(*) FROM conversation_objects").Scan(&due))
	require.Zero(t, due)
}

func TestPostgresHistoryReadPacing(t *testing.T) {
	s, _ := isolated(t)
	isolatedPools(t, s)
	ctx := t.Context()
	_, err := s.Search(ctx, 1, day(11))
	require.NoError(t, err)
	require.True(t, s.nextQuery.After(time.Now()))
	short, cancel := context.WithTimeout(ctx, 30*time.Millisecond)
	defer cancel()
	_, err = s.Search(short, 1, day(11))
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Empty(t, s.readers)
	require.Empty(t, s.aggregating)
	require.Zero(t, s.db.Stats().InUse)
	_, err = s.Search(ctx, 1, day(11))
	require.NoError(t, err)
}
