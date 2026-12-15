//go:build unit

package service

import (
	"context"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
	"testing"
	"time"
)

func TestDeepSeekSupplierSettlement(t *testing.T) {
	const feed = `{"groups":{"7":[41],"8":[93]},"accounts":{"3":41,"4":93},"aliases":{"7":{"deepseek-flash":"deepseek-v4.1-flash"}},"plans":{"41":{"discount":0.045,"models":{"deepseek-v4.1-flash":{"billing_mode":"token","input_price":0.000002,"output_price":0.000008,"cache_read_price":0.00000004}}},"93":{"discount":0.3,"models":{"deepseek-v4.1-flash":{"billing_mode":"token","input_price":0.000001,"output_price":0.000004,"cache_read_price":0.00000002,"time_pricing":{"timezone":"Asia/Shanghai","weekdays_only":true,"periods":[{"start_time":"09:00","end_time":"12:00","multiplier":2}]}}}}}}`
	c, err := parseDeepseekSupplierFeed([]byte(feed))
	require.NoError(t, err)
	ps := &PricingService{}
	ps.deepseekSupplier.Store(c)
	s := NewBillingService(&config.Config{}, ps)
	resolver := NewModelPricingResolver(nil, s)
	ctx := context.Background()
	for _, tc := range []struct {
		group, account int64
		model          string
		hour           int
		base, cost     float64
	}{{7, 3, "deepseek-flash", 1, .103915, .00133605}, {8, 4, "deepseek-v4.1-flash", 1, .103915, .008907}, {8, 4, "deepseek-v4.1-flash", 4, .0519575, .0044535}} {
		at := time.Date(2026, 12, 15, tc.hour, 0, 0, 0, time.UTC)
		tokens := UsageTokens{InputTokens: 9621, OutputTokens: 1306}
		g := &Group{ID: tc.group}
		bd, err := s.CalculateTokenCostForRequest(TokenCostRequest{Ctx: ctx, Group: g, Model: tc.model, Resolver: resolver, PricingAt: at, Tokens: tokens, RateMultiplier: .5})
		require.NoError(t, err)
		require.InDelta(t, tc.base, bd.TotalCost, 1e-12)
		require.InDelta(t, tc.base*.5, bd.ActualCost, 1e-12)
		cost := resolveAccountStatsCost(ctx, nil, s, tc.account, tc.group, "deepseek-v4.1-flash", tokens, 1, bd.TotalCost, "", at, false, 1)
		require.NotNil(t, cost)
		require.InDelta(t, tc.cost, *cost, 1e-12)
	}
	gid := int64(7)
	require.Nil(t, resolver.Resolve(ctx, PricingInput{GroupID: &gid, Model: "deepseek-unknown"}).BasePricing)
	require.Nil(t, s.supplierGroupPricing(99, "deepseek-flash"))
	require.Nil(t, s.supplierGroupPricing(7, "claude-opus-4-6"))
}
