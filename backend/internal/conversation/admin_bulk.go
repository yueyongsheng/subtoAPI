package conversation

import (
	"context"
	"crypto/hmac"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/lib/pq"
)

type BulkThread struct {
	Thread string `json:"thread"`
	LastID int64  `json:"last_id"`
	Turns  int    `json:"turns"`
}

type BulkTarget struct {
	Scope   string       `json:"scope"`
	Keys    []int64      `json:"key_ids,omitempty"`
	Threads []BulkThread `json:"threads,omitempty"`
}

type BulkReview struct {
	Keys    int    `json:"keys"`
	Threads int    `json:"threads"`
	Turns   int    `json:"turns"`
	Reports int    `json:"reports"`
	Token   string `json:"token,omitempty"`
}

func (b BulkTarget) valid() bool {
	switch b.Scope {
	case "account":
		return b.Keys == nil && b.Threads == nil
	case "keys":
		if len(b.Keys) == 0 || len(b.Keys) > 1000 || b.Threads != nil {
			return false
		}
	case "threads":
		if len(b.Keys) != 1 || len(b.Threads) == 0 || len(b.Threads) > 1000 {
			return false
		}
	default:
		return false
	}
	keys := make(map[int64]bool)
	for _, k := range b.Keys {
		if k <= 0 || keys[k] {
			return false
		}
		keys[k] = true
	}
	refs := make(map[string]bool)
	for _, v := range b.Threads {
		if !threadPattern.MatchString(v.Thread) || refs[v.Thread] || v.LastID <= 0 || v.Turns <= 0 {
			return false
		}
		refs[v.Thread] = true
	}
	return true
}

func (s *Service) AdminBulkPreview(ctx context.Context, actor, owner int64, b BulkTarget) (BulkReview, error) {
	return s.reviewBulk(ctx, actor, owner, b, "")
}
func (s *Service) AdminBulkDelete(ctx context.Context, actor, owner int64, b BulkTarget, token string) (BulkReview, error) {
	if token == "" {
		return BulkReview{}, ErrInvalid
	}
	return s.reviewBulk(ctx, actor, owner, b, token)
}

// Bind the review to the exact rows (including in-place reply updates), operator,
// account and dependent reports. No encrypted message or title is read. Whole-key
// and account operations include retained rows awaiting the expiry sweep.
const bulkSnapshot = `WITH owned AS (
 SELECT k.api_key_id FROM conversation_keys k JOIN api_keys p ON p.id=k.api_key_id AND p.user_id=k.user_id
 WHERE k.user_id=$1 AND ($2='account' OR k.api_key_id=ANY($3::bigint[]))
), requested AS (
 SELECT * FROM jsonb_to_recordset($4::jsonb) AS x(thread text,last_id bigint,turns bigint)
), matched AS (
 SELECT t.id,t.api_key_id,t.thread_id,t.xmin AS version,t.expires_at>now() AS live
 FROM conversation_turns t JOIN owned o USING(api_key_id)
 WHERE $2<>'threads' OR t.thread_id IN (SELECT thread FROM requested)
 `
const bulkStats = `), groups AS (
 SELECT api_key_id,thread_id,max(id) FILTER(WHERE live) AS last_id,count(*) FILTER(WHERE live) AS turns
 FROM matched GROUP BY api_key_id,thread_id
), affected AS (
 SELECT r.id,r.state FROM conversation_reports r WHERE r.user_id=$1 AND EXISTS (
 SELECT 1 FROM conversation_report_sources src JOIN matched m ON m.id=src.turn_id WHERE src.report_id=r.id)
)
SELECT (SELECT count(*) FROM owned),ARRAY(SELECT DISTINCT api_key_id FROM groups ORDER BY api_key_id),
 (SELECT count(*) FROM groups),(SELECT count(*) FROM requested JOIN groups ON thread_id=thread AND groups.last_id=requested.last_id AND groups.turns=requested.turns),
 count(*),COALESCE(encode(sha256(convert_to(string_agg(id::text||':'||version::text,',' ORDER BY id),'UTF8')),'hex'),''),
 ARRAY(SELECT id FROM affected ORDER BY id),EXISTS(SELECT 1 FROM affected WHERE state='running') FROM matched`

func (s *Service) reviewBulk(ctx context.Context, actor, owner int64, b BulkTarget, token string) (BulkReview, error) {
	var empty, review BulkReview
	if owner <= 0 || !b.valid() {
		return empty, ErrInvalid
	}
	if s == nil || s.db == nil || s.bucket == nil || len(s.matchKey) == 0 {
		return empty, errUnavailable
	}
	apply := token != ""
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: !apply})
	if err != nil {
		return empty, err
	}
	defer func() { _ = tx.Rollback() }()
	if err = requireAdmin(ctx, tx, actor); err != nil {
		return empty, err
	}
	lock, rowsLock := "", ""
	if apply {
		lock = " FOR UPDATE OF a"
		rowsLock = " FOR UPDATE OF t"
	}
	var id int64
	err = tx.QueryRowContext(ctx, `SELECT a.user_id FROM conversation_accounts a JOIN users u ON u.id=a.user_id WHERE a.user_id=$1 AND u.deleted_at IS NULL`+lock, owner).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return empty, ErrDenied
	}
	if err != nil {
		return empty, err
	}
	threads := []byte("[]")
	if len(b.Threads) > 0 {
		threads, err = json.Marshal(b.Threads)
		if err != nil {
			return empty, err
		}
	}
	var owned, verified int
	var keys pq.Int64Array
	var reports pq.StringArray
	var busy bool
	var version string
	err = tx.QueryRowContext(ctx, bulkSnapshot+rowsLock+bulkStats, owner, b.Scope, pq.Array(b.Keys), string(threads)).Scan(&owned, &keys, &review.Threads, &verified, &review.Turns, &version, &reports, &busy)
	if err != nil {
		return empty, err
	}
	if b.Scope != "account" && owned != len(b.Keys) {
		return empty, ErrDenied
	}
	if verified != len(b.Threads) {
		return empty, ErrScopeChanged
	}
	if busy {
		return empty, ErrSummaryBusy
	}
	review.Keys = len(keys)
	review.Reports = len(reports)
	if review.Turns == 0 {
		if apply {
			return empty, ErrScopeChanged
		}
		return review, nil
	}
	expires := time.Now().Add(5 * time.Minute).Unix()
	if apply {
		stamp, _, ok := strings.Cut(token, ".")
		expires, err = strconv.ParseInt(stamp, 10, 64)
		if !ok || err != nil || expires <= time.Now().Unix() {
			return empty, ErrScopeChanged
		}
	}
	prefix := strconv.FormatInt(expires, 10)
	expected := prefix + "." + s.digest("admin-bulk-v1", actor, owner, b.Scope, b.Keys, string(threads), version, reports, prefix)
	if !apply {
		review.Token = expected
		return review, nil
	}
	if !hmac.Equal([]byte(token), []byte(expected)) {
		return empty, ErrScopeChanged
	}
	if err = deleteReviewed(ctx, tx, owner, b, keys, reports, review.Turns); err != nil {
		return empty, err
	}
	if err = tx.Commit(); err != nil {
		return empty, err
	}
	s.refresh()
	return review, nil
}

func deleteReviewed(ctx context.Context, tx *sql.Tx, owner int64, b BulkTarget, keys pq.Int64Array, reports pq.StringArray, turns int) error {
	result, err := tx.ExecContext(ctx, `UPDATE conversation_keys k SET generation=generation+1 FROM api_keys p
 WHERE k.user_id=$1 AND k.api_key_id=ANY($2) AND p.id=k.api_key_id AND p.user_id=k.user_id`, owner, keys)
	if err != nil {
		return err
	}
	if n, e := result.RowsAffected(); e != nil || n != int64(len(keys)) {
		return ErrScopeChanged
	}
	if len(reports) > 0 {
		result, err = tx.ExecContext(ctx, `DELETE FROM conversation_reports WHERE user_id=$1 AND id=ANY($2::uuid[]) AND state<>'running'`, owner, reports)
		if err != nil {
			return err
		}
		if n, e := result.RowsAffected(); e != nil || n != int64(len(reports)) {
			return ErrScopeChanged
		}
	}
	refs := make([]string, 0, len(b.Threads))
	for _, item := range b.Threads {
		refs = append(refs, item.Thread)
	}
	var removed int
	err = tx.QueryRowContext(ctx, `WITH removed AS (
 DELETE FROM conversation_turns WHERE api_key_id=ANY($1) AND ($2<>'threads' OR thread_id=ANY($3::text[])) RETURNING api_key_id,match_id
 ), fenced AS (INSERT INTO conversation_deleted_messages(api_key_id,match_id,expires_at)
 SELECT api_key_id,match_id,now()+interval '30 days' FROM removed GROUP BY api_key_id,match_id
 ON CONFLICT (api_key_id,match_id) DO UPDATE SET expires_at=excluded.expires_at)
 SELECT count(*) FROM removed`, keys, b.Scope, pq.Array(refs)).Scan(&removed)
	if err != nil {
		return err
	}
	if removed != turns {
		return ErrScopeChanged
	}
	return nil
}
