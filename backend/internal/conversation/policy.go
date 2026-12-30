package conversation

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

type Key struct {
	AdminLocked bool        `json:"admin_locked,omitempty"`
	Inactive    bool        `json:"inactive,omitempty"`
	ChangedBy   string      `json:"changed_by,omitempty"`
	ChangedAt   *time.Time  `json:"changed_at,omitempty"`
	Diagnostic  *Diagnostic `json:"diagnostic,omitempty"`
	// Only an explicit, per-key attestation on the authenticated admin route can start a new grant.
	AuthorizedStart  bool       `json:"authorized_start,omitempty"`
	AuthorizedResume bool       `json:"authorized_resume,omitempty"`
	AdminStarted     bool       `json:"admin_started,omitempty"`
	Retired          bool       `json:"retired,omitempty"`
	Issue            string     `json:"issue,omitempty"`
	ID               int64      `json:"id"`
	Name             string     `json:"name"`
	Allowed          bool       `json:"allowed"`
	Recording        bool       `json:"recording"`
	Viewer           int64      `json:"viewer_id"`
	Quota            int        `json:"quota_mib"`
	Used             int64      `json:"used_bytes"`
	Days             int        `json:"retention_days"`
	Owner            bool       `json:"owner"`
	Consent          *time.Time `json:"consented_at,omitempty"`
	Generation       int64      `json:"generation"`
}
type Policy struct {
	Email          string  `json:"email,omitempty"`
	SummaryEnabled *bool   `json:"summary_enabled,omitempty"`
	User           int64   `json:"user_id"`
	Enabled        bool    `json:"enabled"`
	Revision       int64   `json:"revision"`
	Quota          int     `json:"quota_mib"`
	Warn           int     `json:"warn_percent"`
	Used           int64   `json:"used_bytes"`
	Keys           []Key   `json:"keys"`
	Guard          string  `json:"guard"`
	Disk           float64 `json:"disk_percent,omitempty"`
	Dropped        int64   `json:"dropped,omitempty"`
	Failures       int64   `json:"failures,omitempty"`
	Backlog        int64   `json:"queued_bytes,omitempty"`
}

func (s *Service) Policy(ctx context.Context, user int64, admin bool) (Policy, error) {
	p := Policy{User: user, Keys: []Key{}}
	if !admin && !s.Member(user) {
		return p, ErrDenied
	}
	if s == nil || s.db == nil {
		return p, errUnavailable
	}
	err := s.db.QueryRowContext(ctx, `SELECT COALESCE(a.enabled,false),COALESCE(a.summary_enabled,false) AND COALESCE(a.enabled,false),COALESCE(a.revision,0),COALESCE(a.quota_mib,2048),COALESCE(a.warn_percent,70),
 (SELECT COALESCE(SUM(used_bytes),0) FROM conversation_keys WHERE user_id=$1), CASE WHEN $2 THEN COALESCE(u.email,'') ELSE '' END
 FROM users u LEFT JOIN conversation_accounts a ON a.user_id=u.id WHERE u.id=$1 AND u.deleted_at IS NULL`, user, admin).Scan(&p.Enabled, &p.SummaryEnabled, &p.Revision, &p.Quota, &p.Warn, &p.Used, &p.Email)
	if errors.Is(err, sql.ErrNoRows) {
		return p, ErrDenied
	}
	if err != nil {
		return p, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT p.id,p.name,COALESCE(k.allowed,false),COALESCE(k.recording,false),COALESCE(k.viewer_id,0),COALESCE(k.quota_mib,512),COALESCE(k.retention_days,7),p.user_id=$1,k.consent_at,COALESCE(k.generation,0),
 CASE WHEN p.user_id=$1 THEN COALESCE(k.used_bytes,0) ELSE (SELECT COALESCE(sum(t.size_bytes),0) FROM conversation_turns t WHERE t.api_key_id=p.id AND t.scope=k.scope) END,COALESCE(k.scope,0),
 COALESCE(k.consent_version IN ($3,$4),false),p.deleted_at IS NOT NULL,COALESCE(k.admin_locked,false),
 (p.status<>'active' OR NOT EXISTS (SELECT 1 FROM users u WHERE u.id=p.user_id AND u.status='active' AND u.deleted_at IS NULL)
 OR (k.viewer_id IS NOT NULL AND NOT EXISTS (SELECT 1 FROM users v WHERE v.id=k.viewer_id AND v.status='active' AND v.deleted_at IS NULL))),
 COALESCE(e.actor_kind,''),e.created_at
 FROM api_keys p LEFT JOIN conversation_keys k ON k.api_key_id=p.id AND k.user_id=p.user_id LEFT JOIN conversation_accounts a ON a.user_id=p.user_id
 LEFT JOIN LATERAL (SELECT actor_kind,created_at FROM conversation_record_events WHERE api_key_id=k.api_key_id AND user_id=p.user_id
 AND (p.user_id=$1 OR $2) AND ((k.recording AND action='start') OR (NOT k.recording AND action IN ('close','pause')))
 AND generation=(SELECT max(generation) FROM conversation_record_events WHERE api_key_id=k.api_key_id)) e ON true
 WHERE ($2 AND p.user_id=$1 AND (p.deleted_at IS NULL OR k.used_bytes>0))
 OR (NOT $2 AND p.deleted_at IS NULL AND a.enabled AND k.allowed AND (p.user_id=$1 OR k.viewer_id=$1)) ORDER BY p.id`, user, admin, adminNoticeVersion, managedNoticeVersion)
	if err != nil {
		return p, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var k Key
		var scope int64
		if err = rows.Scan(&k.ID, &k.Name, &k.Allowed, &k.Recording, &k.Viewer, &k.Quota, &k.Days, &k.Owner, &k.Consent, &k.Generation, &k.Used, &scope, &k.AdminStarted, &k.Retired, &k.AdminLocked, &k.Inactive, &k.ChangedBy, &k.ChangedAt); err != nil {
			return p, err
		}
		if k.Retired {
			k.Allowed, k.Recording = false, false
		}
		if value, ok := s.recent.Load(k.ID); ok {
			problem, valid := value.(issue)
			if valid && problem.scope == scope && time.Since(problem.at) < time.Hour {
				k.Issue = "incomplete"
			}
		}
		if k.Owner && k.Recording {
			k.Diagnostic = s.diagnostic(k.ID, scope, k.Generation, time.Time{}, time.Time{})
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

// Confirm administrator status at the point of use, including for callers outside HTTP.
func requireAdmin(ctx context.Context, q rowQuery, actor int64) error {
	if actor <= 0 {
		return ErrDenied
	}
	var active bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM users WHERE id=$1 AND role='admin' AND status='active' AND deleted_at IS NULL)`, actor).Scan(&active)
	if err != nil {
		return err
	}
	if !active {
		return ErrDenied
	}
	return nil
}

func (s *Service) canStart() error {
	if s == nil || s.bucket == nil {
		return ErrDenied
	}
	state := s.policy.Load()
	if state == nil || state.blocked != "" || time.Since(state.at) > time.Minute {
		return errUnavailable
	}
	return nil
}

// Configure never infers a grant from enrollment. After a stop only an explicit
// new authorization against the current, already enrolled scope can resume it.
func (s *Service) Configure(ctx context.Context, actor int64, p Policy) error {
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
	if err = requireAdmin(ctx, tx, actor); err != nil {
		return err
	}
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
	if _, err = tx.ExecContext(ctx, `UPDATE conversation_accounts SET enabled=$2,quota_mib=$3,warn_percent=$4,summary_enabled=($2 AND COALESCE($5,summary_enabled)),revision=revision+1 WHERE user_id=$1`, p.User, p.Enabled, p.Quota, p.Warn, p.SummaryEnabled); err != nil {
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
		// An explicit start is conditional on the exact key version the admin saw.
		// Ignore all client-supplied read fields (recording, consent, owner, etc.).
		if k.AuthorizedStart || k.AuthorizedResume {
			if !p.Enabled || !k.Allowed || k.Generation < 0 {
				return ErrInvalid
			}
			if err = s.canStart(); err != nil {
				return err
			}
		}
		if k.AuthorizedResume {
			if !previously || k.AuthorizedStart || k.Generation == 0 {
				return ErrInvalid
			}
			if err = resumeRecording(ctx, tx, p.User, k); err != nil {
				return err
			}
			continue
		}
		var id int64
		err = tx.QueryRowContext(ctx, `INSERT INTO conversation_keys AS c
 (api_key_id,user_id,allowed,quota_mib,retention_days,viewer_id,recording,consent_at,consent_version)
 SELECT p.id,p.user_id,$3,$4,$5,NULLIF($6::bigint,0),$7::boolean,
 CASE WHEN $7 THEN clock_timestamp() END,CASE WHEN $7 THEN $8::text END
 FROM api_keys p JOIN users u ON u.id=p.user_id
 WHERE p.id=$1 AND p.user_id=$2 AND p.deleted_at IS NULL AND u.deleted_at IS NULL
 AND (NOT $7 OR (p.status='active' AND u.status='active'
      AND ($9::bigint=0 OR EXISTS (SELECT FROM conversation_keys WHERE api_key_id=$1 AND generation=$9))))
 AND ($6=0 OR EXISTS (SELECT 1 FROM users WHERE id=$6 AND deleted_at IS NULL AND status='active'))
 ON CONFLICT(api_key_id) DO UPDATE SET allowed=excluded.allowed,quota_mib=excluded.quota_mib,retention_days=excluded.retention_days,viewer_id=excluded.viewer_id,
 recording=excluded.recording OR (c.recording AND excluded.allowed AND c.viewer_id IS NOT DISTINCT FROM excluded.viewer_id AND c.retention_days=excluded.retention_days),
 consent_at=COALESCE(excluded.consent_at,c.consent_at),consent_version=COALESCE(excluded.consent_version,c.consent_version),
 scope=c.scope+CASE WHEN c.viewer_id IS DISTINCT FROM excluded.viewer_id OR c.allowed<>excluded.allowed THEN 1 ELSE 0 END,
 generation=c.generation+CASE WHEN excluded.recording OR c.allowed<>excluded.allowed OR c.quota_mib<>excluded.quota_mib
   OR c.retention_days<>excluded.retention_days OR c.viewer_id IS DISTINCT FROM excluded.viewer_id THEN 1 ELSE 0 END
 WHERE c.user_id=excluded.user_id AND (NOT $7 OR (c.consent_at IS NULL AND NOT c.recording AND NOT c.admin_locked AND c.generation=$9))
 RETURNING api_key_id`, k.ID, p.User, k.Allowed, k.Quota, k.Days, k.Viewer, k.AuthorizedStart, adminNoticeVersion, k.Generation).Scan(&id)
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

// Stop and resume each advance generation. A stale form cannot override a later
// owner decision, and a new timestamp excludes work begun during the pause.
func resumeRecording(ctx context.Context, tx *sql.Tx, owner int64, k Key) error {
	var id int64
	err := tx.QueryRowContext(ctx, `UPDATE conversation_keys c
 SET recording=true, generation=c.generation+1, consent_at=clock_timestamp(), consent_version=$7, quota_mib=$6
 FROM api_keys p JOIN users u ON u.id=p.user_id
 WHERE c.api_key_id=$1 AND c.user_id=$2 AND c.generation=$3 AND c.allowed AND NOT c.recording AND NOT c.admin_locked AND c.consent_at IS NOT NULL
 AND c.retention_days=$4 AND COALESCE(c.viewer_id,0)=$5
 AND (c.viewer_id IS NULL OR EXISTS (SELECT 1 FROM users WHERE id=c.viewer_id AND deleted_at IS NULL AND status='active'))
 AND p.id=c.api_key_id AND p.user_id=c.user_id AND p.deleted_at IS NULL AND p.status='active'
 AND u.deleted_at IS NULL AND u.status='active' RETURNING c.api_key_id`,
		k.ID, owner, k.Generation, k.Days, k.Viewer, k.Quota, adminNoticeVersion).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrInvalid
	}
	return err
}

func (s *Service) Recording(ctx context.Context, user, key, generation int64, start, consent bool) error {
	if start && !consent {
		return ErrInvalid
	}
	if s == nil || s.db == nil {
		return ErrDenied
	}
	if start {
		if err := s.canStart(); err != nil {
			return err
		}
	}
	var id int64
	err := s.db.QueryRowContext(ctx, `WITH changed AS (UPDATE conversation_keys k SET recording=$4,generation=generation+1,
 consent_at=CASE WHEN $4 THEN clock_timestamp() ELSE consent_at END,consent_version=CASE WHEN $4 THEN $5 ELSE consent_version END
 FROM conversation_accounts a,api_keys p WHERE k.api_key_id=$1 AND k.user_id=$2 AND k.generation=$3 AND k.allowed AND NOT k.admin_locked AND a.user_id=k.user_id AND a.enabled
 AND p.id=k.api_key_id AND p.user_id=k.user_id AND p.deleted_at IS NULL AND (NOT $4 OR (p.status='active' AND k.used_bytes<k.quota_mib::bigint*1048576
 AND (SELECT COALESCE(sum(used_bytes),0) FROM conversation_keys WHERE user_id=$2)<a.quota_mib::bigint*1048576
 AND EXISTS (SELECT FROM users WHERE id=k.user_id AND status='active' AND deleted_at IS NULL)
 AND (k.viewer_id IS NULL OR EXISTS (SELECT FROM users WHERE id=k.viewer_id AND status='active' AND deleted_at IS NULL))))
 RETURNING k.api_key_id,k.user_id,k.generation)
 INSERT INTO conversation_record_events(api_key_id,user_id,generation,actor_id,actor_kind,action,source)
 SELECT api_key_id,user_id,generation,$2,'owner',CASE WHEN $4 THEN 'start' ELSE 'pause' END,'single' FROM changed RETURNING api_key_id`, key, user, generation, start, noticeVersion).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrDenied
	}
	if err == nil {
		s.refresh()
	}
	return err
}
