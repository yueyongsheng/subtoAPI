package conversation

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

type Key struct {
	Issue      string     `json:"issue,omitempty"`
	ID         int64      `json:"id"`
	Name       string     `json:"name"`
	Allowed    bool       `json:"allowed"`
	Recording  bool       `json:"recording"`
	Viewer     int64      `json:"viewer_id"`
	Quota      int        `json:"quota_mib"`
	Used       int64      `json:"used_bytes"`
	Days       int        `json:"retention_days"`
	Owner      bool       `json:"owner"`
	Consent    *time.Time `json:"consented_at,omitempty"`
	Generation int64      `json:"generation"`
}
type Policy struct {
	User     int64   `json:"user_id"`
	Enabled  bool    `json:"enabled"`
	Revision int64   `json:"revision"`
	Quota    int     `json:"quota_mib"`
	Warn     int     `json:"warn_percent"`
	Used     int64   `json:"used_bytes"`
	Keys     []Key   `json:"keys"`
	Guard    string  `json:"guard"`
	Disk     float64 `json:"disk_percent,omitempty"`
	Dropped  int64   `json:"dropped,omitempty"`
	Failures int64   `json:"failures,omitempty"`
	Backlog  int64   `json:"queued_bytes,omitempty"`
}

func (s *Service) Policy(ctx context.Context, user int64, admin bool) (Policy, error) {
	p := Policy{User: user, Keys: []Key{}}
	if !admin && !s.Member(user) {
		return p, ErrDenied
	}
	if s == nil || s.db == nil {
		return p, errUnavailable
	}
	err := s.db.QueryRowContext(ctx, `SELECT COALESCE(a.enabled,false),COALESCE(a.revision,0),COALESCE(a.quota_mib,2048),COALESCE(a.warn_percent,70),
 (SELECT COALESCE(SUM(used_bytes),0) FROM conversation_keys WHERE user_id=$1)
 FROM users u LEFT JOIN conversation_accounts a ON a.user_id=u.id WHERE u.id=$1 AND u.deleted_at IS NULL`, user).Scan(&p.Enabled, &p.Revision, &p.Quota, &p.Warn, &p.Used)
	if errors.Is(err, sql.ErrNoRows) {
		return p, ErrDenied
	}
	if err != nil {
		return p, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT p.id,p.name,COALESCE(k.allowed,false),COALESCE(k.recording,false),COALESCE(k.viewer_id,0),COALESCE(k.quota_mib,512),COALESCE(k.retention_days,7),p.user_id=$1,k.consent_at,COALESCE(k.generation,0),
 CASE WHEN p.user_id=$1 THEN COALESCE(k.used_bytes,0) ELSE (SELECT COALESCE(sum(t.size_bytes),0) FROM conversation_turns t WHERE t.api_key_id=p.id AND t.scope=k.scope) END,COALESCE(k.scope,0)
 FROM api_keys p LEFT JOIN conversation_keys k ON k.api_key_id=p.id AND k.user_id=p.user_id LEFT JOIN conversation_accounts a ON a.user_id=p.user_id
 WHERE p.deleted_at IS NULL AND (($2 AND p.user_id=$1) OR (NOT $2 AND a.enabled AND k.allowed AND (p.user_id=$1 OR k.viewer_id=$1))) ORDER BY p.id`, user, admin)
	if err != nil {
		return p, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var k Key
		var scope int64
		if err = rows.Scan(&k.ID, &k.Name, &k.Allowed, &k.Recording, &k.Viewer, &k.Quota, &k.Days, &k.Owner, &k.Consent, &k.Generation, &k.Used, &scope); err != nil {
			return p, err
		}
		if value, ok := s.recent.Load(k.ID); ok {
			problem, valid := value.(issue)
			if valid && problem.scope == scope && time.Since(problem.at) < time.Hour {
				k.Issue = "incomplete"
			}
		}
		if !admin && !k.Owner {
			k.Viewer = 0
		}
		p.Keys = append(p.Keys, k)
	}
	if err = rows.Err(); err != nil {
		return p, err
	}
	if !admin && len(p.Keys) == 0 {
		return p, ErrDenied
	}
	if current := s.policy.Load(); current != nil {
		p.Guard = current.blocked
		if time.Since(current.at) > time.Minute {
			p.Guard = "metadata"
		}
		if admin {
			p.Disk = current.disk
		}
	} else if s.configError {
		p.Guard = "configuration"
	} else {
		p.Guard = "off"
	}
	if admin {
		p.Dropped = s.dropped.Load()
		p.Failures = s.failures.Load()
		p.Backlog = s.queued.Load()
	}
	return p, nil
}

// Configure never enables recording. An owner has to accept the notice for that key.
func (s *Service) Configure(ctx context.Context, p Policy) error {
	if s == nil || s.db == nil {
		return errUnavailable
	}
	if p.User <= 0 || p.Quota < 1 || p.Quota > 1048576 || p.Warn < 1 || p.Warn > 99 || len(p.Keys) > 500 {
		return ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if p.Revision == 0 {
		if _, err = tx.ExecContext(ctx, `INSERT INTO conversation_accounts(user_id,revision) SELECT id,0 FROM users WHERE id=$1 AND deleted_at IS NULL ON CONFLICT DO NOTHING`, p.User); err != nil {
			return err
		}
	}
	var previously bool
	err = tx.QueryRowContext(ctx, `SELECT enabled FROM conversation_accounts WHERE user_id=$1 AND revision=$2 FOR UPDATE`, p.User, p.Revision).Scan(&previously)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrInvalid
	}
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE conversation_accounts SET enabled=$2,quota_mib=$3,warn_percent=$4,revision=revision+1 WHERE user_id=$1`, p.User, p.Enabled, p.Quota, p.Warn); err != nil {
		return err
	}
	if previously && !p.Enabled {
		if _, err = tx.ExecContext(ctx, `UPDATE conversation_keys SET recording=false,generation=generation+1 WHERE user_id=$1`, p.User); err != nil {
			return err
		}
	}
	seen := map[int64]bool{}
	for _, k := range p.Keys {
		if seen[k.ID] || k.ID <= 0 || k.Quota < 1 || k.Quota > 1048576 || (k.Days != 7 && k.Days != 15 && k.Days != 30) || k.Viewer < 0 || k.Viewer == p.User {
			return ErrInvalid
		}
		seen[k.ID] = true
		// Changing a viewer or retention period requires fresh consent. Revoking a key fences out queued uploads.
		var id int64
		err = tx.QueryRowContext(ctx, `INSERT INTO conversation_keys AS c (api_key_id,user_id,allowed,quota_mib,retention_days,viewer_id)
  SELECT id,user_id,$3,$4,$5,NULLIF($6::bigint,0) FROM api_keys WHERE id=$1 AND user_id=$2 AND deleted_at IS NULL
  AND ($6=0 OR EXISTS (SELECT 1 FROM users WHERE id=$6 AND deleted_at IS NULL AND status='active'))
  ON CONFLICT(api_key_id) DO UPDATE SET allowed=excluded.allowed,quota_mib=excluded.quota_mib,retention_days=excluded.retention_days,viewer_id=excluded.viewer_id,
  recording=c.recording AND excluded.allowed AND c.viewer_id IS NOT DISTINCT FROM excluded.viewer_id AND c.retention_days=excluded.retention_days,
  scope=c.scope+CASE WHEN c.viewer_id IS DISTINCT FROM excluded.viewer_id OR c.allowed<>excluded.allowed THEN 1 ELSE 0 END,
  generation=c.generation+1 WHERE c.user_id=excluded.user_id RETURNING api_key_id`, k.ID, p.User, k.Allowed, k.Quota, k.Days, k.Viewer).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrInvalid
		}
		if err != nil {
			return err
		}
	}
	if err = tx.Commit(); err == nil {
		s.refresh()
	}
	return err
}
func (s *Service) Recording(ctx context.Context, user, key, generation int64, start, consent bool) error {
	if start && !consent {
		return ErrInvalid
	}
	if s.bucket == nil {
		return ErrDenied
	}
	if start {
		state := s.policy.Load()
		if state == nil || state.blocked != "" || time.Since(state.at) > time.Minute {
			return errUnavailable
		}
	}
	var id int64
	err := s.db.QueryRowContext(ctx, `UPDATE conversation_keys k SET recording=$4,generation=generation+1,
 consent_at=CASE WHEN $4 THEN now() ELSE consent_at END,consent_version=CASE WHEN $4 THEN $5 ELSE consent_version END
 FROM conversation_accounts a,api_keys p WHERE k.api_key_id=$1 AND k.user_id=$2 AND k.generation=$3 AND k.allowed AND a.user_id=k.user_id AND a.enabled
 AND p.id=k.api_key_id AND p.user_id=k.user_id AND p.deleted_at IS NULL AND (NOT $4 OR p.status='active') RETURNING k.api_key_id`, key, user, generation, start, noticeVersion).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrDenied
	}
	if err == nil {
		s.refresh()
	}
	return err
}
