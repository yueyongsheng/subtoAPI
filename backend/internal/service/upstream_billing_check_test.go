package service

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestCheckBillingRatesReadOnly(t *testing.T) {
	initial := 0.029
	account := &Account{ID: 553, Name: "example", GroupIDs: []int64{2, 3}, RateMultiplier: &initial,
		Type: AccountTypeAPIKey, Platform: PlatformOpenAI, Status: StatusActive, Schedulable: true,
		Credentials: map[string]any{"base_url": "https://example.test", "api_key": "test-only"},
		Extra: map[string]any{UpstreamBillingProbeEnabledExtraKey: true, UpstreamBillingRateSyncEnabledExtraKey: true,
			UpstreamBillingGroupSyncEnabledExtraKey: true, UpstreamBillingProbeExtraKey: map[string]any{
				"status": "ok", "data": map[string]any{"effective_rate_multiplier": 0.12}}}}
	repo := &upstreamBillingProbeAccountRepo{accounts: map[int64]*Account{553: account}}
	for _, tc := range []struct {
		name, body, status string
		code               int
	}{
		{"valid peak", `{"object":"sub2api.key_billing","schema_version":1,"billing_scope":"token","group_rate_multiplier":0.2,"user_rate_multiplier":0.08,"resolved_rate_multiplier":0.08,"peak_rate_enabled":true,"peak_start":"09:00","peak_end":"18:00","peak_rate_multiplier":2,"applied_peak_multiplier":2,"effective_rate_multiplier":0.16,"timezone":"Asia/Shanghai","observed_at":"2026-07-13T01:00:00Z"}`, "ok", 200},
		{"invalid", `{}`, "failed", 200},
		{"unavailable", "", "failed", 503},
		{"unsupported", "", "unsupported", 404},
	} {
		t.Run(tc.name, func(t *testing.T) {
			up := &httpUpstreamRecorder{resp: &http.Response{StatusCode: tc.code, Body: io.NopCloser(strings.NewReader(tc.body))}}
			svc := newUpstreamBillingProbeTestService(repo, up, nil)
			svc.now = func() time.Time { return time.Date(2026, 7, 13, 2, 0, 0, 0, time.UTC) }
			rows, err := svc.CheckBillingRates(context.Background(), []int64{553})
			require.NoError(t, err)
			require.Len(t, rows, 1)
			require.Equal(t, tc.status, rows[0].Status)
			require.Equal(t, account.GroupIDs, rows[0].GroupIDs)
			if tc.status == "ok" {
				require.NotNil(t, rows[0].Rate)
				require.Equal(t, 0.16, *rows[0].Rate)
			} else {
				require.Nil(t, rows[0].Rate)
			}
			data, err := json.Marshal(rows)
			require.NoError(t, err)
			require.NotContains(t, string(data), "test-only")
			require.Empty(t, repo.updates)
			require.Equal(t, 0.029, *account.RateMultiplier)
			require.Equal(t, "example", account.Name)
		})
	}
}

func TestCheckBillingRatesSkipsIneligibleAndLimitsBatch(t *testing.T) {
	repo := &upstreamBillingProbeAccountRepo{accounts: map[int64]*Account{}}
	for i := int64(1); i <= 5; i++ {
		repo.accounts[i] = &Account{ID: i, Type: AccountTypeAPIKey, Platform: PlatformOpenAI, Status: StatusActive,
			Schedulable: true, Credentials: map[string]any{"base_url": "https://example.test", "api_key": "test-only"}}
	}
	repo.accounts[1].Extra = map[string]any{UpstreamBillingProbeExtraKey: map[string]any{"status": "unsupported"}}
	repo.accounts[2].Schedulable = false
	repo.accounts[3].Type = AccountTypeOAuth
	repo.accounts[4].Status = "disabled"
	up := &upstreamBillingProbeHTTPStub{}
	svc := newUpstreamBillingProbeTestService(repo, up, nil)
	_, err := svc.CheckBillingRates(context.Background(), make([]int64, UpstreamBillingProbeMaxBatchSize+1))
	require.Error(t, err)
	rows, err := svc.CheckBillingRates(context.Background(), []int64{1, 2, 3, 4, 5})
	require.NoError(t, err)
	require.Len(t, rows, 5)
	require.Equal(t, "unsupported", rows[0].Status)
	for _, row := range rows[1:4] {
		require.Equal(t, "skipped", row.Status)
	}
	require.Equal(t, "ok", rows[4].Status)
	require.EqualValues(t, 1, up.calls.Load())
}
