package conversation

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// Administration deliberately has no access to titles, message text, object
// names, usage or search. The owner sees the same shortened thread reference.
type ThreadSummary struct {
	Thread string    `json:"thread"`
	At     time.Time `json:"at"`
	LastID int64     `json:"last_id"`
	Turns  int       `json:"turns"`
}

type ThreadPage struct {
	Items []ThreadSummary `json:"items"`
	More  bool            `json:"more"`
}

func (s *Service) AdminThreads(ctx context.Context, actor, owner, key int64, page int) (ThreadPage, error) {
	result := ThreadPage{Items: []ThreadSummary{}}
	if s == nil || s.db == nil {
		return result, errUnavailable
	}
	if owner <= 0 || key <= 0 || page < 1 || page > 100000 {
		return result, ErrInvalid
	}
	if err := requireAdmin(ctx, s.db, actor); err != nil {
		return result, err
	}
	var exists bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM api_keys p JOIN users u ON u.id=p.user_id
        WHERE p.id=$1 AND p.user_id=$2 AND u.deleted_at IS NULL)`, key, owner).Scan(&exists)
	if err != nil {
		return result, err
	}
	if !exists {
		return result, ErrDenied
	}
	err = s.scanMatches(ctx, `SELECT t.thread_id,max(t.created_at),max(t.id),count(*)
        FROM conversation_turns t JOIN conversation_keys k ON k.api_key_id=t.api_key_id
        WHERE k.api_key_id=$1 AND k.user_id=$2 AND t.expires_at>now()
        GROUP BY t.thread_id ORDER BY max(t.id) DESC LIMIT $3 OFFSET $4`,
		[]any{key, owner, pageSize + 1, (page - 1) * pageSize}, func(rows *sql.Rows) error {
			var row ThreadSummary
			if err := rows.Scan(&row.Thread, &row.At, &row.LastID, &row.Turns); err != nil {
				return err
			}
			if len(result.Items) < pageSize {
				result.Items = append(result.Items, row)
			} else {
				result.More = true
			}
			return nil
		})
	if err != nil {
		return ThreadPage{}, err
	}
	return result, nil
}

// AdminDelete removes exactly one reviewed conversation. Lock in the same order
// as store and Configure. Reject a changed preview, including a newly added turn.
func (s *Service) AdminDelete(ctx context.Context, actor, owner, key int64, preview ThreadSummary) error {
	if s == nil || s.db == nil || s.bucket == nil {
		return errUnavailable
	}
	if owner <= 0 || key <= 0 || !threadPattern.MatchString(preview.Thread) || preview.LastID <= 0 || preview.Turns <= 0 {
		return ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err = requireAdmin(ctx, tx, actor); err != nil {
		return err
	}
	var id int64
	err = tx.QueryRowContext(ctx, `SELECT a.user_id FROM conversation_accounts a JOIN users u ON u.id=a.user_id
        WHERE a.user_id=$1 AND u.deleted_at IS NULL FOR UPDATE OF a`, owner).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrDenied
	}
	if err != nil {
		return err
	}
	// Invalidate in-flight reads and queued uploads. Stopped, withdrawn and
	// retired keys can be purged without restoring a grant or viewer access.
	err = tx.QueryRowContext(ctx, `UPDATE conversation_keys k SET generation=generation+1
        FROM api_keys p WHERE k.user_id=$1 AND k.api_key_id=$2 AND p.id=k.api_key_id AND p.user_id=k.user_id
        RETURNING k.api_key_id`, owner, key).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrDenied
	}
	if err != nil {
		return err
	}
	var last int64
	var turns int
	err = tx.QueryRowContext(ctx, `SELECT COALESCE(max(id),0),count(*) FROM conversation_turns
        WHERE api_key_id=$1 AND thread_id=$2 AND expires_at>now()`, key, preview.Thread).Scan(&last, &turns)
	if err != nil {
		return err
	}
	if turns == 0 {
		return ErrDenied
	}
	if last != preview.LastID || turns != preview.Turns {
		return ErrInvalid
	}
	// A single statement retains the replay fence, releases the quota, and
	// queues remote objects for the usual retryable cleanup. Never touch usage_logs.
	_, err = tx.ExecContext(ctx, `WITH removed AS (
        DELETE FROM conversation_turns WHERE api_key_id=$1 AND thread_id=$2 RETURNING api_key_id,match_id
    ) INSERT INTO conversation_deleted_messages(api_key_id,match_id,expires_at)
        SELECT api_key_id,match_id,now()+interval '30 days' FROM removed GROUP BY api_key_id,match_id
        ON CONFLICT (api_key_id,match_id) DO UPDATE SET expires_at=excluded.expires_at`, key, preview.Thread)
	if err != nil {
		return err
	}
	if err = tx.Commit(); err == nil {
		s.refresh()
	}
	return err
}
