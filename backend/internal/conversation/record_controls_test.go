package conversation

import (
	"encoding/json"
	"github.com/stretchr/testify/require"
	"testing"
	"time"
)

func TestRecordingControlsAccountIdentity(t *testing.T) {
	s, _ := isolated(t)
	ctx := t.Context()
	_, err := s.db.Exec(`UPDATE users SET email='team' || id || '@example.com'`)
	require.NoError(t, err)
	for _, user := range []int64{1, 3} {
		policy, err := s.Policy(ctx, user, false)
		require.NoError(t, err)
		body, err := json.Marshal(policy)
		require.NoError(t, err)
		require.NotContains(t, string(body), "email")
		require.NotContains(t, string(body), "@example.com")
	}
	current, err := s.Policy(ctx, 1, true)
	require.NoError(t, err)
	require.Equal(t, "team1@example.com", current.Email)
	req := RecordTarget{Scope: "platform", Action: "start"}
	denied, err := s.RecordControls(ctx, 1, req, false, "")
	require.ErrorIs(t, err, ErrDenied)
	require.Empty(t, denied.Accounts)
	result, err := s.RecordControls(ctx, testAdmin, req, false, "")
	require.NoError(t, err)
	require.Len(t, result.Accounts, 1)
	require.Equal(t, int64(1), result.Accounts[0].User)
	require.Equal(t, "team1@example.com", result.Accounts[0].Email)
	require.Equal(t, 2, result.Accounts[0].Total)
}

func TestRecordingControls(t *testing.T) {
	s, _ := isolated(t)
	ctx := t.Context()
	policy := func() Policy { p, err := s.Policy(ctx, 1, false); require.NoError(t, err); return p }
	control := func(action string, g int64) error {
		_, e := s.RecordControls(ctx, testAdmin, RecordTarget{Scope: "single", Action: action, Keys: []int64{11}, Generation: g, User: 1}, true, "")
		return e
	}
	old := collect(t, s, 11, "old", question, stream("old"), "old")
	sibling := collect(t, s, 12, "other", question, stream("other"), "other")
	require.NoError(t, s.Recording(ctx, 1, 11, 2, false, false))
	require.Equal(t, "owner", policy().Keys[0].ChangedBy)
	require.ErrorIs(t, control("start", 2), ErrScopeChanged)
	require.NoError(t, control("start", 3))
	k := policy().Keys[0]
	require.True(t, k.AdminStarted && k.Recording)
	require.NotNil(t, k.ChangedAt)
	require.Equal(t, "admin", k.ChangedBy)
	require.ErrorIs(t, s.store(ctx, old), ErrDenied)
	require.NoError(t, s.store(ctx, sibling))
	x := collect(t, s, 11, "new", question, stream("ok"), "new")
	x.started = k.Consent.Add(-time.Second)
	require.ErrorIs(t, s.store(ctx, x), ErrDenied)
	x.started = time.Now()
	require.NoError(t, s.store(ctx, x))
	require.NoError(t, s.Recording(ctx, 1, 11, 4, false, false))
	require.NoError(t, control("start", 5))
	require.NoError(t, control("close", 6))
	k = policy().Keys[0]
	require.True(t, k.AdminLocked && !k.Recording)
	require.ErrorIs(t, s.Recording(ctx, 1, 11, k.Generation, true, true), ErrDenied)
	require.ErrorIs(t, s.Recording(ctx, 1, 11, k.Generation, false, false), ErrDenied)
	p, err := s.Policy(ctx, 1, true)
	require.NoError(t, err)
	p.Keys[0].Quota++
	require.NoError(t, s.Configure(ctx, testAdmin, p))
	k = policy().Keys[0]
	require.True(t, k.AdminLocked)
	require.NoError(t, control("start", k.Generation))
	require.True(t, policy().Keys[0].Recording)
	events, err := s.RecordEvents(ctx, 1, 1, false)
	require.NoError(t, err)
	require.Equal(t, "start", events[0].Action)
	require.Equal(t, "close", events[1].Action)
	_, err = s.RecordEvents(ctx, 3, 1, false)
	require.ErrorIs(t, err, ErrDenied)
	_, err = s.RecordEvents(ctx, 1, 0, true)
	require.ErrorIs(t, err, ErrDenied)
	viewer, err := s.Policy(ctx, 3, false)
	require.NoError(t, err)
	require.Nil(t, viewer.Keys[0].ChangedAt)
}
func TestRecordingControlsReview(t *testing.T) {
	s, _ := isolated(t)
	ctx := t.Context()
	p, err := s.Policy(ctx, 2, true)
	require.NoError(t, err)
	p.Enabled = true
	p.Keys[0].Allowed = true
	require.NoError(t, s.Configure(ctx, testAdmin, p))
	run := func(req RecordTarget, token string) (RecordReview, error) {
		return s.RecordControls(ctx, testAdmin, req, token != "", token)
	}
	start := RecordTarget{Scope: "platform", Action: "start"}
	closeAll := RecordTarget{Scope: "platform", Action: "close"}
	_, err = s.RecordControls(ctx, 1, start, false, "")
	require.ErrorIs(t, err, ErrDenied)
	_, err = run(RecordTarget{Scope: "keys", Action: "close", User: 1}, "")
	require.ErrorIs(t, err, ErrInvalid)
	_, err = run(RecordTarget{Scope: "keys", Action: "close", User: 1, Keys: []int64{21}}, "")
	require.ErrorIs(t, err, ErrDenied)
	before, err := run(closeAll, "")
	require.NoError(t, err)
	require.Equal(t, 3, before.Changed)
	require.ErrorIs(t, s.PauseOwned(ctx, 3, []RecordVersion{{11, 2}}), ErrDenied)
	require.NoError(t, s.PauseOwned(ctx, 1, []RecordVersion{{11, 2}, {12, 2}}))
	_, err = run(closeAll, before.Token)
	require.ErrorIs(t, err, ErrScopeChanged)
	review, err := run(start, "")
	require.NoError(t, err)
	require.Equal(t, 2, review.Paused)
	require.Equal(t, 2, review.Affected)
	require.Equal(t, 3, review.Changed)
	_, err = run(closeAll, review.Token)
	require.ErrorIs(t, err, ErrScopeChanged)
	_, err = run(start, review.Token)
	require.NoError(t, err)
	_, err = run(start, review.Token)
	require.ErrorIs(t, err, ErrScopeChanged)
	current, err := s.Policy(ctx, 2, false)
	require.NoError(t, err)
	require.True(t, current.Keys[0].Recording)
	keys := RecordTarget{Scope: "keys", User: 1, Action: "close", Keys: []int64{11}}
	r, err := run(keys, "")
	require.NoError(t, err)
	_, err = run(keys, r.Token)
	require.NoError(t, err)
	require.ErrorIs(t, s.PauseOwned(ctx, 1, []RecordVersion{{11, 4}, {12, 4}}), ErrScopeChanged)
	closeAccount := RecordTarget{Scope: "account", User: 1, Action: "close"}
	r, err = run(closeAccount, "")
	require.NoError(t, err)
	require.Equal(t, 1, r.Changed)
	_, err = run(closeAccount, r.Token)
	require.NoError(t, err)
	current, err = s.Policy(ctx, 2, false)
	require.NoError(t, err)
	require.True(t, current.Keys[0].Recording)
	_, err = s.db.Exec(`UPDATE conversation_keys SET used_bytes=quota_mib::bigint*1048576 WHERE api_key_id=12`)
	require.NoError(t, err)
	r, err = run(start, "")
	require.NoError(t, err)
	require.Equal(t, 1, r.Skipped["quota"])
	require.Equal(t, 1, r.Changed)
	blocked := *s.policy.Load()
	blocked.blocked = "disk"
	s.policy.Store(&blocked)
	_, err = run(start, r.Token)
	require.ErrorIs(t, err, errUnavailable)
	_, err = s.db.Exec(`UPDATE conversation_keys SET allowed=false WHERE api_key_id=11`)
	require.NoError(t, err)
	_, err = run(start, r.Token)
	require.ErrorIs(t, err, ErrScopeChanged)
}
