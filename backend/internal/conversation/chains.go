package conversation

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
)

// All continuity state is scoped to the original, unexpired grant. There is
// never a "most recent question" fallback. A durable Codex turn survives
// compaction even if all prior input and response IDs disappear.
type activeTurn struct {
	id                    int64
	object, match, status string
}

func (s *Service) lookupTurn(ctx context.Context, a candidate) (activeTurn, error) {
	var row activeTurn
	g := a.grant
	var id int64
	if a.opening != nil {
		id = a.opening.id
		if id == 0 {
			return row, ErrDenied
		}
	}
	if id == 0 && a.match == "" && a.previous == "" {
		return row, ErrDenied
	}
	rows, err := s.db.QueryContext(ctx, `SELECT t.id,t.prompt_object,t.match_id,t.status
 FROM conversation_turns t JOIN conversation_keys k ON k.api_key_id=t.api_key_id
 WHERE t.api_key_id=$1 AND t.scope=$2 AND t.thread_id=$3 AND k.user_id=$4 AND k.generation=$5
 AND k.recording AND k.allowed AND k.scope=t.scope AND k.consent_at<=t.created_at
 AND (t.status IN ('running','running_cut') OR ($7 AND $10 AND t.status='interrupted')
 OR ($11<>'' AND t.status='complete' AND EXISTS (
 SELECT 1 FROM conversation_requests prev JOIN usage_logs u ON u.api_key_id=prev.api_key_id AND u.request_id=prev.request_id
 WHERE prev.turn_id=t.id AND prev.api_key_id=$1 AND prev.response_ref=$11 AND u.user_id=$4)
 AND NOT EXISTS (SELECT 1 FROM conversation_turns newer WHERE newer.api_key_id=$1 AND newer.thread_id=$3 AND newer.id>t.id))) AND t.expires_at>now()
 AND (NOT $10 OR $8='' OR NOT EXISTS (
   SELECT 1 FROM conversation_requests conflict WHERE conflict.api_key_id=$1 AND conflict.response_ref=$8 AND conflict.turn_id<>t.id))
 AND CASE WHEN $6::bigint>0 THEN t.id=$6
          WHEN $7::boolean OR $8='' THEN t.match_id=$9
          ELSE EXISTS (SELECT 1 FROM conversation_requests r WHERE r.turn_id=t.id AND r.api_key_id=$1 AND r.response_ref=$8) END
 LIMIT 2`, g.key, g.scope, a.thread, g.owner, g.generation, id, a.stable, a.previous, a.match, a.continuation || a.status == "usage", s.racingResponse(a))
	if err != nil {
		return row, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		if row.id != 0 {
			return row, ErrDenied
		}
		if err = rows.Scan(&row.id, &row.object, &row.match, &row.status); err != nil {
			return row, err
		}
	}
	if rows.Err() != nil {
		return row, rows.Err()
	}
	if row.id == 0 {
		return row, errNoOpening
	}
	return row, nil
}

// An addition or final answer replaces the object atomically. Keep the
// old immutable snapshot available to in-flight readers until its short deletion grace
// elapses. No database transaction is open during a bucket operation.
func (s *Service) advance(ctx context.Context, a candidate) error {
	t, err := s.lookupTurn(ctx, a)
	if errors.Is(err, errNoOpening) {
		if a.status == "usage" || a.supplement != "" {
			return ErrDenied
		}
		return s.resume(ctx, a)
	}
	if err != nil {
		return err
	}
	a.match = t.match
	a.identified = false // verify this update against the existing row below
	requests := []string{}
	var delta int64
	if a.request != "" {
		requests = append(requests, a.request)
		delta = int64(256 + len(a.request))
	}
	status := t.status
	var replacement string
	switch a.status {
	case "usage":
		// Preserve the current state even if the billing callback races Close.
		if !a.stable || a.request == "" || a.answer != "" {
			return ErrDenied
		}
	case "pending":
		if status == "interrupted" || status == "complete" {
			status = "running"
		}
	case "interrupted":
		status = "interrupted"
	case "complete", "truncated":
		if a.answer == "" {
			return ErrDenied
		}
		status = a.status
		if t.status == "running_cut" {
			status = "truncated"
		}
	default:
		return ErrDenied
	}
	if a.supplement != "" || a.status == "complete" || a.status == "truncated" {
		if err = s.verify(ctx, s.db, a, requests, delta, false); err != nil {
			return err
		}
		payload, change, cut, e := s.revisedRecord(ctx, t, a)
		if e != nil {
			return e
		}
		if cut {
			switch status {
			case "running":
				status = "running_cut"
			case "complete":
				status = "truncated"
			}
		}
		if payload != nil {
			delta += change
			if err = s.verify(ctx, s.db, a, requests, delta, false); err != nil {
				return err
			}
			replacement, _, err = s.upload(ctx, a.grant, payload)
			if err != nil {
				return err
			}
		}
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err = s.verify(ctx, tx, a, requests, delta, true); err != nil {
		return err
	}
	var updated int64
	err = tx.QueryRowContext(ctx, `UPDATE conversation_turns SET size_bytes=size_bytes+$2,status=$3,prompt_object=COALESCE(NULLIF($4,''),prompt_object)
 WHERE id=$1 AND prompt_object=$5 AND status=$6 AND expires_at>clock_timestamp() RETURNING id`, t.id, delta, status, replacement, t.object, t.status).Scan(&updated)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrDenied
	}
	if err != nil {
		return err
	}
	if replacement != "" {
		if err = attachObject(ctx, tx, replacement, t.id); err != nil {
			return err
		}
		err = tx.QueryRowContext(ctx, `UPDATE conversation_objects SET turn_id=NULL,purge_after=now()+interval '30 seconds' WHERE turn_id=$1 AND object_name=$2 RETURNING 1`, t.id, t.object).Scan(&updated)
		if err != nil {
			return err
		}
	}
	if a.request != "" {
		_, err = tx.ExecContext(ctx, `INSERT INTO conversation_requests(api_key_id,request_id,turn_id,response_ref) VALUES ($1,$2,$3,NULLIF($4,''))`, a.grant.key, a.request, t.id, a.response)
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Keep the original title, expiry and text budget. A repeated user message
// with a distinct receipt contributes usage but no duplicate text or upload.
func (s *Service) revisedRecord(ctx context.Context, t activeTurn, a candidate) ([]byte, int64, bool, error) {
	plain, err := s.fetch(ctx, t.object)
	if err != nil {
		return nil, 0, false, err
	}
	var value record
	if json.Unmarshal(plain, &value) != nil || (value.Prompt == "" && !value.MissingPrompt) || (value.Answer != "") != (t.status == "complete") {
		return nil, 0, false, ErrDenied
	}
	old := value.Prompt
	cut := false
	if addition := redact(a.supplement); addition != "" {
		const separator = "\n\n【补充】\n"
		// Compare whole messages, not substrings. A resumed turn can start
		// with a supplement while keeping the missing-prompt notice.
		current := separator + old
		if value.MissingPrompt {
			current = "\n\n" + old
		}
		if !strings.Contains(current+separator, separator+addition+separator) {
			prefix := old + separator
			if old == "" {
				prefix = strings.TrimSpace(separator) + "\n"
			}
			cut = a.cut || len(prefix)+len(addition) > maxText
			if len(prefix) < maxText {
				if extra := clip(addition, maxText-len(prefix)); extra != "" {
					value.Prompt = prefix + extra
				}
			}
		}
	}
	// A replay or an addition which could not fit cannot supersede an answer.
	if t.status == "complete" && (value.Prompt == old || s.racingResponse(a) == "") {
		return nil, 0, false, ErrDenied
	}
	if a.answer == "" && value.Prompt == old {
		return nil, 0, cut, nil
	}
	value.Answer = clip(redact(a.answer), maxText)
	payload, err := json.Marshal(value)
	return payload, int64(len(payload) - len(plain)), cut, err
}

func attachObject(ctx context.Context, tx *sql.Tx, name string, id int64) error {
	var linked int64
	return tx.QueryRowContext(ctx, `UPDATE conversation_objects SET turn_id=$2,purge_after=now() WHERE object_name=$1 AND turn_id IS NULL RETURNING turn_id`, name, id).Scan(&linked)
}
