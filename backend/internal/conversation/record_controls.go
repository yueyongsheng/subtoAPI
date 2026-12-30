package conversation

import (
	"context"
	"crypto/hmac"
	"database/sql"
	"strconv"
	"strings"
	"time"

	"github.com/lib/pq"
)

// Eligibility (enabled, allowed) is configured separately. A switch can never
// enroll a customer, share history, or change quotas/retention/summary settings.
type RecordTarget struct {
	Scope      string  `json:"scope"`
	Action     string  `json:"action"`
	User       int64   `json:"user_id,omitempty"`
	Keys       []int64 `json:"key_ids,omitempty"`
	Generation int64   `json:"generation,omitempty"`
}
type RecordAccount struct {
	Email     string `json:"email,omitempty"`
	User      int64  `json:"user_id"`
	Total     int    `json:"total"`
	Recording int    `json:"recording"`
	Paused    int    `json:"paused"`
	Startable int    `json:"startable"`
	Closable  int    `json:"closable"`
}
type RecordReview struct {
	Accounts []RecordAccount `json:"accounts,omitempty"`
	Affected int             `json:"affected"`
	Changed  int             `json:"changed"`
	Paused   int             `json:"paused"`
	Skipped  map[string]int  `json:"skipped"`
	KeyIDs   []int64         `json:"key_ids,omitempty"`
	Token    string          `json:"token,omitempty"`
}

func (v RecordTarget) valid() bool {
	if v.Action != "start" && v.Action != "close" {
		return false
	}
	if v.Scope == "platform" {
		return v.User == 0 && v.Keys == nil && v.Generation == 0
	}
	if v.User <= 0 {
		return false
	}
	switch v.Scope {
	case "account":
		return v.Keys == nil && v.Generation == 0
	case "single":
		return len(v.Keys) == 1 && v.Keys[0] > 0 && v.Generation > 0
	case "keys":
		return v.Generation == 0 && (BulkTarget{Scope: "keys", Keys: v.Keys}).valid()
	}
	return false
}

// The owner and key rows are locked in the same order as quota admission. The
// version includes all managed keys (even skipped ones), without tying ordinary
// incoming traffic to a review until a quota boundary is crossed.
const recordRows = `SELECT k.user_id,k.api_key_id,a.revision,k.generation,k.scope,k.retention_days,COALESCE(k.viewer_id,0),
 k.recording,k.admin_locked,COALESCE(last_event.action='pause',false),
 (p.status='active' AND u.status='active' AND (k.viewer_id IS NULL OR EXISTS
 (SELECT FROM users v WHERE v.id=k.viewer_id AND v.status='active' AND v.deleted_at IS NULL))),
 (k.used_bytes>=k.quota_mib::bigint*1048576 OR usage.total>=a.quota_mib::bigint*1048576),
 CASE WHEN $1::bigint=0 THEN COALESCE(u.email,'') ELSE '' END
 FROM conversation_accounts a JOIN conversation_keys k ON k.user_id=a.user_id
 JOIN users u ON u.id=a.user_id JOIN api_keys p ON p.id=k.api_key_id AND p.user_id=k.user_id
 JOIN (SELECT user_id,sum(used_bytes) total FROM conversation_keys WHERE ($1::bigint=0 OR user_id=$1) GROUP BY user_id) usage ON usage.user_id=k.user_id
 LEFT JOIN LATERAL (SELECT action FROM conversation_record_events e WHERE e.api_key_id=k.api_key_id AND e.user_id=k.user_id ORDER BY generation DESC LIMIT 1) last_event ON true
 WHERE ($1::bigint=0 OR a.user_id=$1) AND ($2::bigint[] IS NULL OR k.api_key_id=ANY($2))
 AND a.enabled AND k.allowed AND u.deleted_at IS NULL AND p.deleted_at IS NULL ORDER BY a.user_id,k.api_key_id`

type recordRow struct {
	user, key, revision, generation, scope, days, viewer int64
	recording, locked, paused, active, full              bool
}

func (r recordRow) skip(start bool) string {
	if !start {
		if r.locked {
			return "closed"
		}
		return ""
	}
	switch {
	case r.recording:
		return "recording"
	case !r.active:
		return "inactive"
	case r.full:
		return "quota"
	default:
		return ""
	}
}
func reviewRecords(ctx context.Context, tx *sql.Tx, t RecordTarget, lock bool) (RecordReview, []recordRow, error) {
	review := RecordReview{Skipped: map[string]int{}}
	query := recordRows
	if lock {
		query += " FOR UPDATE OF a,k FOR SHARE OF u,p"
	}
	rows, err := tx.QueryContext(ctx, query, t.User, pq.Array(t.Keys))
	if err != nil {
		return review, nil, err
	}
	defer func() { _ = rows.Close() }()
	var versions []recordRow
	var account *RecordAccount
	var affected int64
	for rows.Next() {
		var r recordRow
		var email string
		if err = rows.Scan(&r.user, &r.key, &r.revision, &r.generation, &r.scope, &r.days, &r.viewer, &r.recording, &r.locked, &r.paused, &r.active, &r.full, &email); err != nil {
			return review, nil, err
		}
		if t.Scope == "single" && r.generation != t.Generation {
			return review, nil, ErrScopeChanged
		}
		versions = append(versions, r)
		if account == nil || account.User != r.user {
			review.Accounts = append(review.Accounts, RecordAccount{User: r.user, Email: email})
			account = &review.Accounts[len(review.Accounts)-1]
		}
		account.Total++
		if r.recording {
			account.Recording++
		}
		if r.paused && !r.recording && !r.locked {
			account.Paused++
		}
		if r.skip(true) == "" {
			account.Startable++
		}
		if r.skip(false) == "" {
			account.Closable++
		}
		if reason := r.skip(t.Action == "start"); reason != "" {
			review.Skipped[reason]++
			continue
		}
		if affected != r.user {
			review.Affected++
			affected = r.user
		}
		if r.paused && !r.recording && !r.locked {
			review.Paused++
		}
		review.Changed++
		review.KeyIDs = append(review.KeyIDs, r.key)
	}
	if err = rows.Err(); err != nil {
		return review, nil, err
	}
	if len(t.Keys) > 0 && len(t.Keys) != len(versions) {
		return review, nil, ErrDenied
	}
	return review, versions, nil
}

func (s *Service) RecordControls(ctx context.Context, actor int64, t RecordTarget, apply bool, token string) (RecordReview, error) {
	var empty RecordReview
	if !t.valid() || (t.Scope == "single" && (!apply || token != "")) || (t.Scope != "single" && apply != (token != "")) {
		return empty, ErrInvalid
	}
	if s == nil || s.db == nil || len(s.matchKey) == 0 {
		return empty, errUnavailable
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: !apply, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return empty, err
	}
	defer func() { _ = tx.Rollback() }()
	if err = requireAdmin(ctx, tx, actor); err != nil {
		return empty, err
	}
	review, versions, err := reviewRecords(ctx, tx, t, apply)
	if err != nil {
		return empty, err
	}
	if review.Changed == 0 {
		if apply {
			return empty, ErrScopeChanged
		}
		return review, nil
	}
	if t.Scope != "single" {
		stamp := strconv.FormatInt(time.Now().Add(5*time.Minute).Unix(), 10)
		if apply {
			var ok bool
			stamp, _, ok = strings.Cut(token, ".")
			exp, e := strconv.ParseInt(stamp, 10, 64)
			if !ok || e != nil || exp <= time.Now().Unix() {
				return empty, ErrScopeChanged
			}
		}
		expected := stamp + "." + s.digest("record-controls-v1", actor, t.User, t.Scope, t.Action, t.Keys, versions, stamp)
		if !apply {
			review.Token = expected
			return review, nil
		}
		if !hmac.Equal([]byte(token), []byte(expected)) {
			return empty, ErrScopeChanged
		}
	}
	if t.Action == "start" {
		if err = s.canStart(); err != nil {
			return empty, err
		}
	}
	err = changeRecords(ctx, tx, actor, "admin", t.Action, t.Scope, review.KeyIDs)
	if err != nil {
		return empty, err
	}
	if err = tx.Commit(); err != nil {
		return empty, err
	}
	s.refresh()
	return review, nil
}

// The switch, the recording window and its user-visible audit entry are atomic.
func changeRecords(ctx context.Context, tx *sql.Tx, actor int64, kind, action, scope string, ids []int64) error {
	res, err := tx.ExecContext(ctx, `WITH changed AS (
 UPDATE conversation_keys SET recording=($2='start'),admin_locked=($2='close'),generation=generation+1,
 consent_at=CASE WHEN $2='start' THEN clock_timestamp() ELSE consent_at END,
 consent_version=CASE WHEN $2='start' THEN $3 ELSE consent_version END
 WHERE api_key_id=ANY($1::bigint[]) AND allowed AND ($4::text='admin' OR (user_id=$5 AND recording AND NOT admin_locked AND $2='pause'))
 RETURNING api_key_id,user_id,generation)
 INSERT INTO conversation_record_events(api_key_id,user_id,generation,actor_id,actor_kind,action,source)
 SELECT api_key_id,user_id,generation,$5,$4,$2,$6 FROM changed`, pq.Array(ids), action, managedNoticeVersion, kind, actor, scope)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != int64(len(ids)) {
		return ErrScopeChanged
	}
	return nil
}

type RecordVersion struct {
	ID         int64 `json:"id"`
	Generation int64 `json:"generation"`
}

func (s *Service) PauseOwned(ctx context.Context, user int64, keys []RecordVersion) error {
	if len(keys) == 0 || len(keys) > 1000 || user <= 0 {
		return ErrInvalid
	}
	if s == nil || s.db == nil {
		return errUnavailable
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	ids := make([]int64, 0, len(keys))
	gens := map[int64]int64{}
	for _, k := range keys {
		if k.ID <= 0 || k.Generation <= 0 || gens[k.ID] != 0 {
			return ErrInvalid
		}
		ids = append(ids, k.ID)
		gens[k.ID] = k.Generation
	}
	_, rows, err := reviewRecords(ctx, tx, RecordTarget{User: user, Scope: "keys", Keys: ids}, true)
	if err != nil {
		return err
	}
	for _, k := range rows {
		if !k.recording || k.generation != gens[k.key] {
			return ErrScopeChanged
		}
	}
	if err = changeRecords(ctx, tx, user, "owner", "pause", "account", ids); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	s.refresh()
	return nil
}

type RecordEvent struct {
	User   int64     `json:"user_id"`
	Key    int64     `json:"key_id"`
	By     string    `json:"by"`
	Action string    `json:"action"`
	Source string    `json:"source"`
	At     time.Time `json:"at"`
}

func (s *Service) RecordEvents(ctx context.Context, actor, owner int64, admin bool) ([]RecordEvent, error) {
	if actor <= 0 || owner < 0 || (!admin && owner != actor) {
		return nil, ErrDenied
	}
	if s == nil || s.db == nil {
		return nil, errUnavailable
	}
	if admin {
		if err := requireAdmin(ctx, s.db, actor); err != nil {
			return nil, err
		}
	} else if !s.Member(actor) {
		return nil, ErrDenied
	}
	rows, err := s.db.QueryContext(ctx, `SELECT e.user_id,e.api_key_id,e.actor_kind,e.action,e.source,e.created_at FROM conversation_record_events e
 JOIN conversation_keys k ON k.api_key_id=e.api_key_id AND k.user_id=e.user_id JOIN conversation_accounts a ON a.user_id=k.user_id
 JOIN api_keys p ON p.id=k.api_key_id AND p.user_id=k.user_id
 WHERE ($1::bigint=0 OR e.user_id=$1) AND ($2 OR (p.deleted_at IS NULL AND k.allowed AND a.enabled)) ORDER BY e.id DESC LIMIT 100`, owner, admin)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	result := []RecordEvent{}
	for rows.Next() {
		var v RecordEvent
		if err = rows.Scan(&v.User, &v.Key, &v.By, &v.Action, &v.Source, &v.At); err != nil {
			return nil, err
		}
		result = append(result, v)
	}
	return result, rows.Err()
}
