package conversation

import (
	"context"
	"crypto/cipher"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/lib/pq"
)

const mib = 1 << 20
const queueLimit = 32 * mib
const legacyNoticeVersion = "history-v1"
const noticeVersion = "history-v2-owner"
const adminNoticeVersion = "history-v2-admin"
const managedNoticeVersion = "history-v3-managed"

// Pace this pilot even when the bucket is unusually fast. The minimum gaps
// apply only to background work and history reads, never to a gateway worker.
const writeGap = 200 * time.Millisecond
const queryGap = 500 * time.Millisecond

func waitUntil(ctx context.Context, next time.Time) error {
	if delay := time.Until(next); delay > 0 {
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
		}
	}
	return ctx.Err()
}

var (
	ErrDenied      = errors.New("history not available for this account or key")
	ErrInvalid     = errors.New("invalid history options")
	ErrNarrow      = errors.New("narrow history search")
	errUnavailable = errors.New("history temporarily unavailable")
	errQuota       = errors.New("history quota reached")
)

type grant struct {
	sinceMS                       int64 // Recording boundary for diagnostics only.
	owner, key, generation, scope int64
	days                          int
}
type snapshot struct {
	grants  map[int64]grant
	members map[int64]bool
	at      time.Time
	disk    float64
	blocked string
}
type issue struct {
	scope int64
	at    time.Time
}
type Service struct {
	summaryCtx        context.Context
	summarySlots      chan struct{}
	finals            map[string]finalReceipt // owned exclusively by the serial archive worker
	observed          sync.Map
	handovers         []handover
	recent            sync.Map // key ID -> issue; no user text, errors or object names
	db                *sql.DB
	closeDB           func() error
	bucket            bucket
	cipher            cipher.AEAD
	matchKey          []byte
	configError       bool
	disk              func() (float64, error)
	policy            atomic.Pointer[snapshot]
	refreshMu         sync.Mutex
	guard             diskGuard // guarded by refreshMu
	queue             chan candidate
	slots, readers    chan struct{}
	aggregating       chan struct{}
	nextQuery         time.Time // guarded by aggregating
	largeFrames       atomic.Int64
	queued, parsing   atomic.Int64
	dropped, failures atomic.Int64
	lastFailure       atomic.Int64
	stop              context.CancelFunc
	workers           sync.WaitGroup
}

func (s *Service) init(b bucket, key []byte, disk func() (float64, error)) {
	s.bucket = b
	s.setKey(key)
	s.disk = disk
	s.summaryCtx = context.Background()
	s.summarySlots = make(chan struct{}, 2)
	s.queue = make(chan candidate, 512)
	s.slots = make(chan struct{}, 32)
	s.readers = make(chan struct{}, 3)
	s.aggregating = make(chan struct{}, 1)
}
func (s *Service) start() {
	ctx, cancel := context.WithCancel(context.Background())
	s.summaryCtx = ctx
	s.stop = cancel
	s.workers.Go(func() {
		ticker := time.NewTicker(15 * time.Second)
		defer ticker.Stop()
		for {
			s.refresh()
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	})
	s.workers.Go(func() {
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			op, done := context.WithTimeout(ctx, 45*time.Second)
			err := s.sweep(op)
			done()
			if err != nil && ctx.Err() == nil {
				s.failed("cleanup")
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	})
	// A single FIFO preserves tool chains within the pilot. Remote latency never holds a billing worker.
	s.workers.Go(func() {
		var next time.Time
		for {
			select {
			case <-ctx.Done():
				return
			case a := <-s.queue:
				// Drain revoked work immediately. Recheck again in store after pacing.
				if p := s.policy.Load(); p == nil || p.blocked != "" || p.grants[a.grant.key] != a.grant || time.Since(p.at) > time.Minute {
					s.queued.Add(-a.weight())
					s.dropped.Add(1)
					continue
				}
				if waitUntil(ctx, next) != nil {
					s.queued.Add(-a.weight())
					return
				}
				next = time.Now().Add(writeGap)
				s.process(ctx, a)
			}
		}
	})
}
func (s *Service) Close() {
	if s == nil {
		return
	}
	if s.stop != nil {
		s.stop()
		s.workers.Wait()
	}
	if s.closeDB != nil {
		_ = s.closeDB()
	}
}
func (s *Service) failed(stage string) {
	s.failures.Add(1)
	now := time.Now().Unix()
	prev := s.lastFailure.Load()
	if now-prev > 60 && s.lastFailure.CompareAndSwap(prev, now) {
		slog.Warn("conversation history operation failed", "stage", stage)
	}
}
func (s *Service) markIssue(g grant) {
	if g.key > 0 {
		s.recent.Store(g.key, issue{g.scope, time.Now()})
	}
}
func (s *Service) refresh() {
	if s == nil || s.bucket == nil {
		return
	}
	s.refreshMu.Lock()
	defer s.refreshMu.Unlock()
	s.observed.Range(func(k, v any) bool {
		if o, ok := v.(observation); !ok || time.Since(o.at) >= time.Hour {
			s.observed.CompareAndDelete(k, v)
		}
		return true
	})
	s.recent.Range(func(id, value any) bool {
		if problem, ok := value.(issue); ok && time.Since(problem.at) > time.Hour {
			s.recent.CompareAndDelete(id, value)
		}
		return true
	})
	state := &snapshot{grants: make(map[int64]grant), members: make(map[int64]bool), at: time.Now()}
	defer func() {
		s.policy.Store(state)
	}()
	state.disk, state.blocked = s.guard.sample(s.disk())
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	rows, err := s.db.QueryContext(ctx, `SELECT k.user_id,k.api_key_id,k.generation,k.scope,k.retention_days,k.recording,COALESCE(k.viewer_id,0),k.consent_at
 FROM conversation_keys k JOIN conversation_accounts a ON a.user_id=k.user_id JOIN api_keys p ON p.id=k.api_key_id AND p.user_id=k.user_id
 JOIN users u ON u.id=k.user_id WHERE a.enabled AND k.allowed AND p.deleted_at IS NULL AND u.deleted_at IS NULL AND u.status='active'`)
	if err != nil {
		state.blocked = "metadata"
		return
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var g grant
		var recording bool
		var since sql.NullTime
		var viewer int64
		if err = rows.Scan(&g.owner, &g.key, &g.generation, &g.scope, &g.days, &recording, &viewer, &since); err != nil {
			state.blocked = "metadata"
			return
		}
		state.members[g.owner] = true
		if viewer > 0 {
			state.members[viewer] = true
		}
		if recording && state.blocked == "" {
			if since.Valid {
				g.sinceMS = since.Time.UnixMilli()
			}
			state.grants[g.key] = g
		}
	}
	if rows.Err() != nil {
		state.blocked = "metadata"
	}
}
func (s *Service) Member(user int64) bool {
	if s == nil {
		return false
	}
	p := s.policy.Load()
	return p != nil && p.members[user] && time.Since(p.at) < time.Minute
}
func (s *Service) Begin(owner, key int64, session string, body []byte, started time.Time) *Tap {
	return s.begin(owner, key, session, "", body, started, false)
}
func (s *Service) begin(owner, key int64, session, metadata string, body []byte, started time.Time, hasState bool) *Tap {
	if s == nil {
		return nil
	}
	p := s.policy.Load()
	if p == nil || p.blocked != "" || time.Since(p.at) > time.Minute {
		return nil
	}
	g, ok := p.grants[key]
	if !ok || g.owner != owner {
		return nil
	}
	// Shed archival work before parsing a large prompt when storage is backed up.
	if len(s.queue) == cap(s.queue) || s.queued.Load() >= queueLimit {
		s.dropped.Add(1)
		s.markIssue(g)
		s.note(g, "busy")
		return nil
	}
	select {
	case s.slots <- struct{}{}:
	default:
		s.dropped.Add(1)
		s.markIssue(g)
		s.note(g, "busy")
		return nil
	}
	// Bound aggregate raw input examined at once independently of queued text.
	size := int64(len(body))
	if s.parsing.Add(size) > queueLimit || len(body) > maxInput {
		s.parsing.Add(-size)
		s.dropped.Add(1)
		s.markIssue(g)
		if len(body) > maxInput {
			s.note(g, "too_large")
		} else {
			s.note(g, "busy")
		}
		<-s.slots
		return nil
	}
	a, ok := s.input(g, session, metadata, body, started, hasState)
	s.parsing.Add(-size)
	if !ok {
		<-s.slots
		return nil
	}
	return &Tap{s: s, item: a}
}
func (a candidate) weight() int64 {
	return int64(len(a.prompt) + len(a.supplement) + len(a.answer) + len(a.request) + 1024)
}
func (s *Service) enqueue(a candidate) {
	if s.queued.Add(a.weight()) <= queueLimit {
		select {
		case s.queue <- a:
			return
		default:
		}
	}
	s.queued.Add(-a.weight())
	s.dropped.Add(1)
	s.markIssue(a.grant)
	s.note(a.grant, "busy")
}
func (s *Service) process(ctx context.Context, a candidate) {
	defer s.queued.Add(-a.weight())
	defer func() {
		if recover() != nil {
			s.failed("worker")
			s.markIssue(a.grant)
		}
	}()
	op, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	err := s.store(op, a)
	s.noteResult(a, err)
	if err != nil {
		if !errors.Is(err, ErrDenied) {
			s.markIssue(a.grant)
		}
		if errors.Is(err, ErrDenied) || errors.Is(err, errQuota) {
			s.dropped.Add(1)
		} else {
			s.failed("write")
		}
	}
}

type record struct {
	MissingPrompt bool   `json:"missing_prompt,omitempty"`
	Prompt        string `json:"prompt"`
	Answer        string `json:"answer"`
}
type rowQuery interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// Check before sending data outside the host and again under an account-wide quota lock.
func (s *Service) verify(ctx context.Context, q rowQuery, a candidate, requests []string, bytes int64, locked bool) error {
	g := a.grant
	p := s.policy.Load()
	if p == nil || p.blocked != "" || time.Since(p.at) > time.Minute || p.grants[g.key] != g {
		return ErrDenied
	}
	if locked {
		var id int64
		if err := q.QueryRowContext(ctx, `SELECT user_id FROM conversation_accounts WHERE user_id=$1 FOR UPDATE`, g.owner).Scan(&id); err != nil {
			return err
		}
	}
	var total, key int64
	query := `SELECT a.quota_mib::bigint*1048576,k.quota_mib::bigint*1048576
 FROM conversation_accounts a JOIN conversation_keys k ON a.user_id=k.user_id JOIN api_keys p ON p.id=k.api_key_id AND p.user_id=k.user_id JOIN users u ON u.id=k.user_id
 WHERE a.user_id=$1 AND a.enabled AND k.api_key_id=$2 AND k.generation=$3 AND k.scope=$4 AND k.allowed AND k.recording AND k.consent_at<=$5 AND k.consent_version IN ($6,$10,$11,$14) AND NOT k.admin_locked
 AND p.deleted_at IS NULL AND p.status='active' AND u.deleted_at IS NULL AND u.status='active' AND NOT EXISTS (SELECT 1 FROM conversation_requests WHERE api_key_id=$2 AND request_id=ANY($7::text[]))
 AND ($12='' OR NOT EXISTS (SELECT 1 FROM conversation_requests r JOIN conversation_turns t ON t.id=r.turn_id
   WHERE r.api_key_id=$2 AND r.response_ref=$12 AND t.thread_id=$13 AND t.match_id=$8))
 AND NOT EXISTS (SELECT 1 FROM conversation_deleted_messages WHERE api_key_id=$2 AND match_id=$8 AND expires_at>now())
 AND (NOT $9 OR NOT EXISTS (SELECT 1 FROM conversation_turns WHERE api_key_id=$2 AND match_id=$8))`
	if locked {
		query += " FOR UPDATE OF k"
	}
	err := q.QueryRowContext(ctx, query,
		g.owner, g.key, g.generation, g.scope, a.started, noticeVersion, pq.Array(requests), a.match, a.identified, legacyNoticeVersion, adminNoticeVersion, a.response, a.thread, managedNoticeVersion).Scan(&total, &key)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrDenied
	}
	if err != nil {
		return err
	}
	if a.supplement != "" {
		// Check the gateway's actual receipt before reading an existing object
		// and again under the write lock. A replay of an old bill is not consent.
		if !a.stable || !a.continuation || a.ungrouped || a.opening != nil || a.request == "" {
			return ErrDenied
		}
		var billed bool
		err = q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM usage_logs
 WHERE api_key_id=$1 AND user_id=$2 AND request_id=$3 AND created_at>=$4)`,
			g.key, g.owner, a.request, a.started).Scan(&billed)
		if err != nil {
			return err
		}
		if !billed {
			return ErrDenied
		}
	}
	if a.missingPrompt {
		var conflict bool
		err = q.QueryRowContext(ctx, `SELECT $2::timestamptz <= clock_timestamp() OR EXISTS (SELECT 1 FROM conversation_requests WHERE api_key_id=$1 AND response_ref IN (NULLIF($3,''),NULLIF($4,'')))`, g.key, a.started.Add(time.Duration(g.days)*24*time.Hour), a.previous, a.response).Scan(&conflict)
		if err != nil {
			return err
		}
		if conflict {
			return ErrDenied
		}
	}
	var used, keyUsed int64
	err = q.QueryRowContext(ctx, `SELECT COALESCE(SUM(used_bytes),0),COALESCE(SUM(used_bytes) FILTER(WHERE api_key_id=$2),0)
 FROM conversation_keys WHERE user_id=$1`, g.owner, g.key).Scan(&used, &keyUsed)
	if err != nil {
		return err
	}
	if used+bytes > total || keyUsed+bytes > key {
		return errQuota
	}
	return nil
}
func (s *Service) store(ctx context.Context, a candidate) error {
	g := a.grant
	if p := s.policy.Load(); p == nil || p.blocked != "" || p.grants[g.key] != g || time.Since(p.at) > time.Minute {
		return ErrDenied
	}
	if a.status == "running" {
		return s.insert(ctx, a, []string{})
	}
	if a.opening != nil || a.continuation {
		err := s.advance(ctx, a)
		if err == nil {
			s.rememberFinal(a)
		}
		return err
	}
	if a.prompt == "" || a.request == "" {
		return ErrDenied
	}
	if a.status == "pending" {
		a.status = "running"
	} else if (a.status != "complete" && a.status != "truncated") || a.answer == "" {
		return ErrDenied
	}
	return s.insert(ctx, a, []string{a.request})
}
func (s *Service) insert(ctx context.Context, a candidate, requests []string) error {
	g := a.grant
	if a.status == "running" && a.cut {
		a.status = "running_cut"
	}
	value := record{Prompt: clip(redact(a.prompt), maxText), Answer: clip(redact(a.answer), maxText), MissingPrompt: a.missingPrompt}
	payload, err := json.Marshal(value)
	if err != nil {
		return err
	}
	title := s.seal(titleAAD(g.key, a.thread), []byte(shortTitle(value.Prompt)))
	size := int64(len(title) + len(payload) + s.cipher.Overhead())
	for _, id := range requests {
		size += int64(256 + len(id))
	}
	if err = s.verify(ctx, s.db, a, requests, size, false); err != nil {
		return err
	}
	obj, leasedAt, err := s.upload(ctx, g, payload)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err = s.verify(ctx, tx, a, requests, size, true); err != nil {
		return err
	}
	expires := leasedAt.Add(time.Duration(g.days) * 24 * time.Hour)
	if a.missingPrompt {
		expires = a.started.Add(time.Duration(g.days) * 24 * time.Hour)
	}
	var turnID int64
	err = tx.QueryRowContext(ctx, `INSERT INTO conversation_turns(api_key_id,scope,thread_id,match_id,prompt_object,title,status,ungrouped,size_bytes,created_at,expires_at,custom_title)
 VALUES($1,$2,$3::varchar,$4,$5,$6,$7,$8,$9,$10::timestamptz,$11::timestamptz,
 (SELECT custom_title FROM conversation_turns WHERE api_key_id=$1 AND thread_id=$3 AND expires_at>now() AND custom_title IS NOT NULL AND prompt_object LIKE 'history/v1/%/qa/%' ORDER BY id DESC LIMIT 1)) RETURNING id`, g.key, g.scope, a.thread, a.match, obj, title, a.status, a.ungrouped, size, leasedAt, expires).Scan(&turnID)
	if err != nil {
		return err
	}
	if err = attachObject(ctx, tx, obj, turnID); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO conversation_requests(api_key_id,request_id,turn_id,response_ref)
 SELECT $1,id,$3,CASE WHEN id=$4 THEN NULLIF($5,'') END FROM unnest($2::text[]) AS requests(id)`, g.key, pq.Array(requests), turnID, a.request, a.response)
	if err != nil {
		return err
	}
	if err = tx.Commit(); err == nil && a.opening != nil {
		a.opening.id = turnID
	}
	return err
}
