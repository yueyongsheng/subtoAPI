//go:build history_load

package conversation

import (
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lib/pq"
	"github.com/stretchr/testify/require"
	"golang.org/x/sync/errgroup"
)

// Explicit opt-in. Use an empty disposable loopback instance, never an application DB.
func historyLoadFixture(t *testing.T) (*Service, *sql.DB, Filter) {
	t.Helper()
	if os.Getenv("HISTORY_LOAD_TEST") != "1" {
		t.Skip("requires HISTORY_LOAD_TEST=1 and HISTORY_TEST_PORT")
	}
	s, _ := isolated(t)
	db := s.db
	f := day(11)
	f.To = time.Now().In(beijing).AddDate(0, 0, -1).Format(time.DateOnly)
	f.From = f.To
	_, end, err := f.bounds()
	require.NoError(t, err)
	first := end.AddDate(0, 0, -30)
	_, err = db.Exec(`INSERT INTO usage_logs(api_key_id,user_id,request_id,actual_cost,requested_model,model,created_at)
 SELECT CASE WHEN i<=100000 THEN 11 ELSE 100+i%250 END,CASE WHEN i<=100000 THEN 1 ELSE 5+i%250 END,'synthetic-'||i,0.0125,'sample','sample', $1::timestamptz + ((i-1)%30)*interval '1 day' + (i%84000)*interval '1 second' FROM generate_series(1,1600000) i`, first)
	require.NoError(t, err)
	_, err = db.Exec(`CREATE UNIQUE INDEX history_fixture_ledger_req ON usage_logs(request_id,api_key_id);
 CREATE INDEX history_fixture_ledger_day ON usage_logs(api_key_id,created_at) INCLUDE(actual_cost);
 ALTER TABLE conversation_turns DISABLE TRIGGER conversation_quota_usage;`)
	require.NoError(t, err)
	// Build simulated historical metadata in one batch, then restore quota enforcement.
	threads := 10000
	if os.Getenv("HISTORY_LOAD_SINGLE_THREAD") == "1" {
		threads = 1
	}
	t.Logf("synthetic threads=%d", threads)
	_, err = db.Exec("CREATE TABLE fixture_threads (n int primary key, thread_id text, title bytea)")
	require.NoError(t, err)
	tx, err := db.Begin()
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	copyStmt, err := tx.Prepare(pq.CopyIn("fixture_threads", "n", "thread_id", "title"))
	require.NoError(t, err)
	for i := range threads {
		thread := s.digest("bulk-thread", i)
		_, err = copyStmt.Exec(i, thread, s.seal(titleAAD(11, thread), []byte("测试对话")))
		require.NoError(t, err)
	}
	_, err = copyStmt.Exec()
	require.NoError(t, err)
	require.NoError(t, copyStmt.Close())
	require.NoError(t, tx.Commit())
	_, err = db.Exec(`INSERT INTO conversation_turns(api_key_id,scope,thread_id,match_id,prompt_object,title,status,ungrouped,size_bytes,created_at,expires_at)
 SELECT 11,1,x.thread_id,lpad(i::text,64,'0'),'synthetic/'||i,x.title,'complete',false,768, $1::timestamptz + ((i-1)%30)*interval '1 day'+(i%84000)*interval '1 second', now()+interval '1 day'
 FROM generate_series(1,100000) i JOIN fixture_threads x ON x.n=(i-1)%$2::int ORDER BY i`, first, threads)
	require.NoError(t, err)
	_, err = db.Exec(`ALTER TABLE conversation_turns ENABLE TRIGGER conversation_quota_usage;
 UPDATE conversation_keys SET used_bytes=76800000 WHERE api_key_id=11;
 INSERT INTO conversation_requests(api_key_id,request_id,turn_id) SELECT 11,'synthetic-'||id,id FROM conversation_turns;
 INSERT INTO conversation_objects(object_name,turn_id,purge_after) SELECT prompt_object,id,now() FROM conversation_turns;
 ANALYZE usage_logs; ANALYZE conversation_turns; ANALYZE conversation_requests; ANALYZE conversation_objects; ANALYZE conversation_keys;`)
	require.NoError(t, err)
	gateway := isolatedPools(t, s)
	s.refresh()
	return s, gateway, f
}
func TestHistoryLoad(t *testing.T) {
	s, gateway, f := historyLoadFixture(t)
	single := f
	ctx := t.Context()
	for i := 0; i < 3; i++ {
		require.NoError(t, waitUntil(ctx, s.nextQuery)) // Measure execution separately from pacing.
		now := time.Now()
		p, err := s.Search(ctx, 1, f)
		require.NoError(t, err)
		require.Equal(t, 3333, p.Turns)
		require.Equal(t, 3333, p.Requests)
		require.InDelta(t, 41.6625, p.Cost, 1e-6)
		t.Logf("day %d %s", i, time.Since(now))
	}
	from, to, _ := f.bounds()
	rows, err := s.db.Query(`EXPLAIN (ANALYZE, BUFFERS, TIMING OFF) `+matching+` SELECT COUNT(*),SUM(cost) FROM per_turn`, f.Key, 1, 0, from, to, "", "", nil)
	require.NoError(t, err)
	for rows.Next() {
		var line string
		require.NoError(t, rows.Scan(&line))
		t.Log(line)
	}
	require.NoError(t, rows.Err())
	require.NoError(t, rows.Close())
	f.From = to.AddDate(0, 0, -30).In(beijing).Format(time.DateOnly)
	require.NoError(t, waitUntil(ctx, s.nextQuery))
	now := time.Now()
	p, err := s.Search(ctx, 1, f)
	require.NoError(t, err)
	if os.Getenv("HISTORY_LOAD_SINGLE_THREAD") == "1" {
		require.Equal(t, 1, p.Total)
	} else {
		require.Equal(t, 10000, p.Total)
		require.Len(t, p.Items, 20)
	}
	require.Equal(t, 100000, p.Turns)
	require.Equal(t, 100000, p.Requests)
	require.InDelta(t, 1250, p.Cost, 1e-6)
	t.Logf("monthly %s", time.Since(now))
	now = time.Now()
	require.NoError(t, s.sweep(ctx))
	t.Logf("sweep %s", time.Since(now))
	compareGatewayLoad(t, s, gateway, single)
}

// A timing comparison, not a production SLO. Use identical database work and a
// deterministic loopback SSE server, changing only the optional history path.
func compareGatewayLoad(t *testing.T, s *Service, main *sql.DB, f Filter) {
	t.Helper()
	const workers, iterations = 8, 60
	ctx := t.Context()
	body := []byte(`{"input":[{"role":"developer","content":"` + strings.Repeat("a", 128<<10) + `"},{"role":"user","content":"测试当日导出"}]}`)
	data := stream("模拟回复")
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		time.Sleep(50 * time.Millisecond)
		_, _ = io.WriteString(w, data)
	}))
	defer upstream.Close()
	client := upstream.Client()
	client.Timeout = 5 * time.Second
	main.SetMaxOpenConns(20)
	for i := range 8 {
		_, err := main.Exec("SELECT $1::integer", i)
		require.NoError(t, err)
	}
	type result struct{ first, ledger, parse, auth, upstream time.Duration }
	percentile := func(v []time.Duration) time.Duration { slices.Sort(v); return v[(95*len(v)+99)/100-1] }
	run := func(label string, service *Service) {
		values := make([][]result, workers)
		var group errgroup.Group
		for i := range workers {
			values[i] = make([]result, iterations)
			group.Go(func() error {
				key, owner := int64(11), int64(1)
				if i%2 == 1 {
					key, owner = 21, 2
				}
				for j := range iterations {
					id := fmt.Sprintf("probe-%s-%d-%d", label, i, j)
					start := time.Now()
					var active bool
					err := main.QueryRowContext(ctx, `SELECT u.status='active' AND a.status='active' FROM users u JOIN api_keys a ON a.user_id=u.id WHERE u.id=$1 AND a.id=$2`, owner, key).Scan(&active)
					if err != nil || !active {
						return fmt.Errorf("authorization check: %v", err)
					}
					before := time.Now()
					var exchange *Exchange
					if service.Member(owner) {
						exchange = service.BeginLive(owner, key, "session-"+strconv.Itoa(i), "", body, start)
					}
					tap := exchange.Attempt()
					elapsed := time.Since(before)
					if tap != nil && key == 21 {
						return errors.New("non-pilot captured")
					}
					sent := time.Now()
					resp, err := client.Get(upstream.URL)
					if err != nil {
						return err
					}
					var head [1]byte
					_, err = io.ReadFull(resp.Body, head[:])
					first := time.Since(start)
					network := time.Since(sent)
					if err != nil {
						_ = resp.Body.Close()
						return err
					}
					rest, err := io.ReadAll(resp.Body)
					_ = resp.Body.Close()
					if err != nil {
						return err
					}
					payload := append(head[:], rest...)
					if string(payload) != data {
						return errors.New("stream changed")
					}
					if tap != nil {
						tap.Observe(payload)
					}
					enqueue := tap.Finish()
					exchange.Close()
					billing := time.Now()
					_, err = main.ExecContext(ctx, `INSERT INTO usage_logs(api_key_id,user_id,request_id,actual_cost,model) VALUES($1,$2,$3,0.0125,'sample')`, key, owner, id)
					if err != nil {
						return err
					}
					values[i][j] = result{first, time.Since(billing), elapsed, before.Sub(start), network}
					if enqueue != nil {
						enqueue(id)
					}
				}
				return nil
			})
		}
		require.NoError(t, group.Wait())
		for k := range 2 {
			var first, ledger, parse, auth, network []time.Duration
			for i := k; i < workers; i += 2 {
				for _, v := range values[i] {
					first = append(first, v.first)
					ledger = append(ledger, v.ledger)
					parse = append(parse, v.parse)
					auth = append(auth, v.auth)
					network = append(network, v.upstream)
				}
			}
			t.Logf("%s key=%d n=%d first_byte_p95=%v ledger_p95=%v capture_p95=%v auth_p95=%v http_p95=%v", label, []int{11, 21}[k], len(first), percentile(first), percentile(ledger), percentile(parse), percentile(auth), percentile(network))
		}
	}
	// Measure with the same concurrency in both phases.
	run("off", &Service{})
	_, err := main.Exec(`INSERT INTO conversation_deleted_messages SELECT 11,i::text,now()-interval '1 minute' FROM generate_series(1,1200) i;
 INSERT INTO conversation_turns(api_key_id,scope,thread_id,match_id,prompt_object,title,status,ungrouped,size_bytes,created_at,expires_at)
 SELECT 12,1,'old',i::text,'synthetic/old/'||i,'','complete',false,1,now()-interval '8 days',now()-interval '1 minute' FROM generate_series(1,600) i;`)
	require.NoError(t, err)
	s.start()
	defer s.Close()
	var readers errgroup.Group
	var queries atomic.Int64
	stop := make(chan struct{})
	for range 3 {
		readers.Go(func() error {
			for {
				select {
				case <-stop:
					return nil
				default:
				}
				page, err := s.Search(ctx, 1, f)
				if err != nil {
					return err
				}
				if page.Requests != 3333 {
					return errors.New("incorrect day count")
				}
				queries.Add(1)
			}
		})
	}
	func() { defer close(stop); run("on", s) }()
	require.NoError(t, readers.Wait())
	require.Positive(t, queries.Load())
	// Check the first sweep before the next minute tick. A slow disk may
	// drain the archive queue over multiple cleanup intervals.
	var due, old int
	require.Eventually(t, func() bool {
		return main.QueryRow(`SELECT (SELECT count(*) FROM conversation_deleted_messages),(SELECT count(*) FROM conversation_turns WHERE api_key_id=12)`).Scan(&due, &old) == nil && due == 700 && old == 100
	}, 5*time.Second, 50*time.Millisecond)
	require.Eventually(t, func() bool { return s.queued.Load() == 0 }, 150*time.Second, 20*time.Millisecond)
	s.Close()
	// Bracket the test with a second control after writes drain, so a busy
	// checkpoint during fixture creation cannot masquerade as a speed-up.
	run("off-after", &Service{})
	var n, archived int
	var sum float64
	require.NoError(t, main.QueryRow(`SELECT count(*),sum(actual_cost) FROM usage_logs WHERE request_id LIKE 'probe-%'`).Scan(&n, &sum))
	require.Equal(t, workers*iterations*3, n)
	require.InDelta(t, 18, sum, 1e-6)
	require.NoError(t, main.QueryRow(`SELECT count(*) FROM conversation_requests WHERE request_id LIKE 'probe-%'`).Scan(&archived))
	require.Equal(t, workers*iterations/2, archived)
	require.Zero(t, main.Stats().WaitCount)
	require.Zero(t, s.failures.Load())
	require.Zero(t, s.dropped.Load())
	t.Logf("concurrent queries=%d usage_rows=%d usage_sum=%.2f archived=%d gateway_waits=%d", queries.Load(), n, sum, archived, main.Stats().WaitCount)
}
