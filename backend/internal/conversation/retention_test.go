package conversation

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestHistoryStorageRejectsBackupReuse(t *testing.T) {
	t.Setenv("CONVERSATION_S3_ENDPOINT", "https://storage.example.invalid")
	t.Setenv("CONVERSATION_KEY_BASE64", base64.StdEncoding.EncodeToString(make([]byte, 32)))
	for _, field := range []string{"S3_BUCKET", "S3_ACCESS_KEY", "S3_SECRET_KEY"} {
		t.Setenv("CONVERSATION_"+field, "history-fixture-"+field)
	}
	pairs := map[string]string{"R2_BUCKET": "S3_BUCKET", "R2_ACCESS_KEY_ID": "S3_ACCESS_KEY", "R2_SECRET_ACCESS_KEY": "S3_SECRET_KEY"}
	for k := range pairs {
		t.Setenv(k, "")
	}
	_, _, e := configuredStorage()
	require.NoError(t, e)
	for k, v := range pairs {
		t.Run(k, func(t *testing.T) {
			t.Setenv(k, historyEnv(v))
			_, _, e := configuredStorage()
			require.ErrorIs(t, e, errUnavailable)
		})
	}
}

func TestHistoryLifecycleRules(t *testing.T) {
	data, err := os.ReadFile("../../../deploy/production/conversation-history-lifecycle.json")
	require.NoError(t, err)
	type transition struct {
		Condition struct {
			Type   string
			MaxAge int
		}
	}
	var config struct {
		Rules []struct {
			Enabled                                                  bool
			Conditions                                               struct{ Prefix string }
			DeleteObjectsTransition, AbortMultipartUploadsTransition *transition
		}
	}
	require.NoError(t, json.Unmarshal(data, &config))
	require.Len(t, config.Rules, 4)
	got := map[string]int{}
	for _, r := range config.Rules {
		require.True(t, r.Enabled)
		if d := r.DeleteObjectsTransition; d != nil {
			require.Equal(t, "Age", d.Condition.Type)
			require.NotContains(t, got, r.Conditions.Prefix)
			got[r.Conditions.Prefix] = d.Condition.MaxAge
		} else {
			require.NotNil(t, r.AbortMultipartUploadsTransition)
			require.Empty(t, r.Conditions.Prefix)
			require.Equal(t, "Age", r.AbortMultipartUploadsTransition.Condition.Type)
			require.Equal(t, 7*86400, r.AbortMultipartUploadsTransition.Condition.MaxAge)
		}
	}
	require.Equal(t, map[string]int{"history/v1/7d/": 7 * 86400, "history/v1/15d/": 15 * 86400, "history/v1/30d/": 30 * 86400}, got)
}

func TestPostgresRetentionStartsBeforeUpload(t *testing.T) {
	s, m := isolated(t)
	ctx := t.Context()
	for _, days := range []int{7, 15, 30} {
		p, err := s.Policy(ctx, 1, true)
		require.NoError(t, err)
		p.Keys[0].Days = days
		require.NoError(t, s.Configure(ctx, testAdmin, p))
		p, err = s.Policy(ctx, 1, true)
		require.NoError(t, err)
		require.NoError(t, s.Recording(ctx, 1, 11, p.Keys[0].Generation, true, true))
		var uploaded time.Time
		m.afterPut = func() { require.NoError(t, s.db.QueryRow("SELECT clock_timestamp()").Scan(&uploaded)) }
		id := fmt.Sprintf("retention-%d", days)
		a := collect(t, s, 11, id, question, stream("visible"), id)
		require.NoError(t, s.store(ctx, a))
		var created, expiry time.Time
		var obj string
		require.NoError(t, s.db.QueryRow("SELECT created_at,expires_at,prompt_object FROM conversation_turns WHERE thread_id=$1", a.thread).Scan(&created, &expiry, &obj))
		require.True(t, strings.HasPrefix(obj, fmt.Sprintf("history/v1/%dd/", days)))
		require.False(t, created.After(uploaded))
		require.Equal(t, time.Duration(days)*24*time.Hour, expiry.Sub(created))
	}
	s.disk = func() (float64, error) { return 85, nil }
	s.refresh()
	require.Nil(t, s.Begin(1, 11, "paused", []byte(question), time.Now()))
	page, err := s.Search(ctx, 1, day(11))
	require.NoError(t, err)
	require.Equal(t, 3, page.Turns)
	_, err = s.db.Exec("UPDATE conversation_turns SET expires_at=now()-interval '1 second'")
	require.NoError(t, err)
	require.NoError(t, s.sweep(ctx))
	require.Empty(t, m.data)
	p, err := s.Policy(ctx, 1, true)
	require.NoError(t, err)
	require.Zero(t, p.Used)
}
