package conversation

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestPostgresAdminResume(t *testing.T) {
	s, _ := isolated(t)
	ctx := t.Context()
	get := func() Policy {
		p, err := s.Policy(ctx, 1, true)
		require.NoError(t, err)
		return p
	}
	p := get()
	before := collect(t, s, 11, "before", question, stream("old"), "before")
	other := collect(t, s, 12, "other", question, stream("ok"), "other")
	require.NoError(t, s.Recording(ctx, 1, 11, p.Keys[0].Generation, false, false))
	require.Nil(t, s.Begin(1, 11, "paused", []byte(question), time.Now()))
	p = get()
	p.Keys[0].Quota++
	p.Keys[0].Recording = true // read fields cannot start recording
	require.NoError(t, s.Configure(ctx, testAdmin, p))
	p = get()
	require.False(t, p.Keys[0].Recording)
	stopped := p.Keys[0]
	p.Keys[0].AuthorizedResume = true
	require.ErrorIs(t, s.Configure(ctx, 1, p), ErrDenied)
	require.ErrorIs(t, s.Configure(ctx, 3, p), ErrDenied)
	require.NoError(t, s.Configure(ctx, testAdmin, p))
	require.ErrorIs(t, s.Configure(ctx, testAdmin, p), ErrInvalid)
	applied := get()
	key := applied.Keys[0]
	require.True(t, key.Recording && key.AdminStarted)
	require.False(t, key.AuthorizedResume)
	require.Equal(t, stopped.Generation+1, key.Generation)
	require.True(t, key.Consent.After(*stopped.Consent))
	require.Equal(t, stopped.Viewer, key.Viewer)
	require.Equal(t, stopped.Days, key.Days)
	require.Equal(t, other.grant.generation, applied.Keys[1].Generation)
	require.NoError(t, s.store(ctx, other))
	require.ErrorIs(t, s.store(ctx, before), ErrDenied)
	after := collect(t, s, 11, "after", question, stream("new"), "after")
	after.started = key.Consent.Add(-time.Microsecond)
	require.ErrorIs(t, s.store(ctx, after), ErrDenied)
	after.started = time.Now()
	require.NoError(t, s.store(ctx, after))
	owner, err := s.Policy(ctx, 1, false)
	require.NoError(t, err)
	require.True(t, owner.Keys[0].AdminStarted)
	require.NoError(t, s.Recording(ctx, 1, 11, key.Generation, false, false))
	require.False(t, get().Keys[0].Recording)
	// Even a second stop following a fresh owner grant invalidates the old form.
	stale := get()
	stale.Keys[0].AuthorizedResume = true
	require.NoError(t, s.Recording(ctx, 1, 11, stale.Keys[0].Generation, true, true))
	require.NoError(t, s.Recording(ctx, 1, 11, get().Keys[0].Generation, false, false))
	require.ErrorIs(t, s.Configure(ctx, testAdmin, stale), ErrInvalid)
	require.False(t, get().Keys[0].Recording)
}

func TestPostgresAdminResumeRequiresCurrentScope(t *testing.T) {
	s, _ := isolated(t)
	ctx := t.Context()
	get := func() Policy {
		p, err := s.Policy(ctx, 1, true)
		require.NoError(t, err)
		return p
	}
	p := get()
	require.NoError(t, s.Recording(ctx, 1, 11, p.Keys[0].Generation, false, false))
	p = get()
	for name, change := range map[string]func(*Policy){
		"account disabled":                 func(p *Policy) { p.Enabled = false },
		"key disabled":                     func(p *Policy) { p.Keys[0].Allowed = false },
		"first and resume":                 func(p *Policy) { p.Keys[0].AuthorizedStart = true },
		"viewer":                           func(p *Policy) { p.Keys[0].Viewer = 4 },
		"retention":                        func(p *Policy) { p.Keys[0].Days = 15 },
		"missing generation":               func(p *Policy) { p.Keys[0].Generation = 0 },
		"another owner":                    func(p *Policy) { p.Keys[0].ID = 21 },
		"already recording rolls back all": func(p *Policy) { p.Keys[1].AuthorizedResume = true },
	} {
		t.Run(name, func(t *testing.T) {
			q := get()
			q.Keys[0].AuthorizedResume = true
			change(&q)
			require.ErrorIs(t, s.Configure(ctx, testAdmin, q), ErrInvalid)
			require.Equal(t, p.Revision, get().Revision)
			require.False(t, get().Keys[0].Recording)
		})
	}
	p.Keys[0].AuthorizedResume = true
	for _, stmt := range []string{
		"UPDATE users SET status='disabled' WHERE id=3",
		"UPDATE users SET status='disabled' WHERE id=1",
		"UPDATE api_keys SET status='disabled' WHERE id=11",
		"UPDATE api_keys SET deleted_at=now() WHERE id=11",
		"UPDATE conversation_keys SET allowed=false WHERE api_key_id=11",
		"UPDATE conversation_accounts SET enabled=false WHERE user_id=1",
		"UPDATE conversation_keys SET consent_at=NULL WHERE api_key_id=11",
	} {
		_, err := s.db.Exec(stmt)
		require.NoError(t, err)
		require.ErrorIs(t, s.Configure(ctx, testAdmin, p), ErrInvalid, stmt)
		_, err = s.db.Exec("UPDATE users SET status='active'; UPDATE api_keys SET status='active',deleted_at=NULL; UPDATE conversation_keys SET allowed=true,consent_at=now() WHERE api_key_id=11; UPDATE conversation_accounts SET enabled=true WHERE user_id=1")
		require.NoError(t, err)
	}
	blocked := *s.policy.Load()
	blocked.blocked = "disk"
	s.policy.Store(&blocked)
	require.ErrorIs(t, s.Configure(ctx, testAdmin, p), errUnavailable)
	require.False(t, get().Keys[0].Recording)
}
