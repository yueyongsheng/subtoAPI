//go:build unit

package service

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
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

const mixedSupplierTestFeed = `{
 "version":2,"groups":{"29":[60],"30":[93],"28":[42]},"accounts":{"714":60,"715":93},
 "plans":{
 "42":{"discount":0.1,"models":{"deepseek-v4-pro":{"billing_mode":"token","input_price":0.000009,"output_price":0.000027,"cache_read_price":0.0000003}}},
 "60":{"discount":0.13,"models":{"deepseek-v4-pro":{"billing_mode":"token","input_price":0.000009,"output_price":0.000027,"cache_read_price":0.0000003}},
 "mixed_models":{
 "glm-5.4":{"billing_mode":"token","input_price":0.000008,"output_price":0.000028,"cache_write_price":0.000008,"cache_write_1h_price":0.000008,"cache_read_price":0.000002},
 "minimax-m3":{"billing_mode":"token","input_price":0.0000042,"output_price":0.0000168,"cache_read_price":0.00000084,"cache_write_price":0.0000042,
 "intervals":[{"min_tokens":0,"max_tokens":512000,"input_price":0.0000042,"output_price":0.0000168,"cache_write_price":0.0000042,"cache_read_price":0.00000084},
 {"min_tokens":512000,"max_tokens":null,"input_price":0.0000084,"output_price":0.0000336,"cache_write_price":0.0000084,"cache_read_price":0.00000168}]}}},
 "93":{"discount":0.3,"models":{"deepseek-v4.1-flash":{"billing_mode":"token","input_price":0.000001,"output_price":0.000004,"cache_read_price":0.00000002}},
 "mixed_models":{"glm-5.4":{"billing_mode":"token","input_price":0.000008,"output_price":0.000028,"cache_write_price":0.000008,"cache_write_1h_price":0.000008,"cache_read_price":0.000002}}}
 }}`

func mixedSupplierService(t *testing.T) *BillingService {
	t.Helper()
	c, err := parseDeepseekSupplierFeed([]byte(mixedSupplierTestFeed))
	require.NoError(t, err)
	ps := &PricingService{pricingData: map[string]*LiteLLMModelPricing{
		"glm-5.4": {InputCostPerToken: 1.4e-6, OutputCostPerToken: 4.4e-6, CacheReadInputTokenCost: .26e-6},
	}}
	ps.deepseekSupplier.Store(c)
	return NewBillingService(&config.Config{}, ps)
}

func TestMixedSupplierSettlement(t *testing.T) {
	s := mixedSupplierService(t)
	resolver := NewModelPricingResolver(nil, s)
	ctx := context.Background()
	for _, tc := range []struct {
		group, account int64
		rate, discount float64
	}{{30, 715, 4, .3}, {29, 714, 1.4, .13}, {30, 715, .6, .3}} {
		group := &Group{ID: tc.group, Platform: PlatformDeepseek, LongContextPricingEnabled: true}
		tokens := UsageTokens{InputTokens: 47, OutputTokens: 4096}
		// Route a streaming GLM sample through the Chat Completions usage path.
		gateway := &OpenAIGatewayService{billingService: s, resolver: resolver}
		result, err := gateway.calculateOpenAIRecordUsageTokenCost(ctx, &APIKey{Group: group, GroupID: &group.ID}, "GLM-5.4", tc.rate, time.Time{}, tokens, 0, false, "", "", nil)
		require.NoError(t, err)
		require.InDelta(t, 47*28e-6, result.InputCost, 1e-12)
		require.InDelta(t, 4096*98e-6, result.OutputCost, 1e-12)
		require.InDelta(t, .402724*tc.rate, result.ActualCost, 1e-12)
		cost := resolveAccountStatsCost(ctx, nil, s, tc.account, tc.group, "glm-5.4", tokens, 1, result.TotalCost, "", time.Time{}, false, 1)
		require.NotNil(t, cost)
		require.InDelta(t, .115064*tc.discount, *cost, 1e-12)
		bd, err := s.CalculateTokenCostForRequest(TokenCostRequest{Ctx: ctx, Group: group, Model: "glm-5.4", Resolver: resolver, RateMultiplier: tc.rate, Tokens: UsageTokens{CacheReadTokens: 31, CacheCreationTokens: 17, CacheCreation1hTokens: 7}})
		require.NoError(t, err)
		require.InDelta(t, (31*7e-6+17*28e-6)*tc.rate, bd.ActualCost, 1e-12)
		sched, err := s.ResolveContextPricingSchedule(ctx, resolver, ContextPricingScheduleInput{Model: "glm-5.4", Group: group, Platform: PlatformDeepseek})
		require.NoError(t, err)
		require.Len(t, sched.Tiers, 1)
		require.InDelta(t, 28e-6, *sched.Tiers[0].Input, 1e-14)
		require.InDelta(t, 98e-6, *sched.Tiers[0].Output, 1e-14)
	}
	require.Nil(t, s.supplierGroupPricing(28, "glm-5.4").BasePricing)
	require.Nil(t, s.supplierGroupPricing(100, "glm-5.4"))
	p, err := s.GetModelPricing("glm-5.4")
	require.NoError(t, err)
	require.InDelta(t, 1.4e-6, p.InputPricePerToken, 1e-14)
}

func TestMixedSupplierIntervalPricing(t *testing.T) {
	s := mixedSupplierService(t)
	resolver := NewModelPricingResolver(nil, s)
	ctx := context.Background()
	group := &Group{ID: 29, Platform: PlatformDeepseek, LongContextPricingEnabled: true}
	for _, n := range []int{512000, 512001, 512000} {
		tokens := UsageTokens{InputTokens: n - 10, CacheReadTokens: 7, CacheCreationTokens: 3, OutputTokens: 5}
		src := float64(n-10+3)*4.2e-6 + 7*.84e-6 + 5*16.8e-6
		if n > 512000 {
			src *= 2
		}
		bd, err := s.CalculateTokenCostForRequest(TokenCostRequest{Ctx: ctx, Group: group, Model: "minimax-m3", Resolver: resolver, RateMultiplier: 1.4, Tokens: tokens})
		require.NoError(t, err)
		require.InDelta(t, src*3.5*1.4, bd.ActualCost, 1e-10)
		cost := resolveAccountStatsCost(ctx, nil, s, 714, 29, "minimax-m3", tokens, 1, bd.TotalCost, "", time.Time{}, false, 1)
		require.NotNil(t, cost)
		require.InDelta(t, src*.13, *cost, 1e-10)
	}
	schedule, err := s.ResolveContextPricingSchedule(ctx, resolver, ContextPricingScheduleInput{Model: "minimax-m3", Group: group, Platform: PlatformDeepseek})
	require.NoError(t, err)
	require.Len(t, schedule.Tiers, 2)
	require.Equal(t, 512000, *schedule.Tiers[0].MaxTokens)
	require.InDelta(t, 8.4e-6*3.5, *schedule.Tiers[1].Input, 1e-14)
}

func TestMixedSupplierMissingPricePreflight(t *testing.T) {
	s := mixedSupplierService(t)
	r := NewModelPricingResolver(nil, s)
	upstream := &httpUpstreamRecorder{err: errors.New("unpriced model reached upstream")}
	svc := &OpenAIGatewayService{resolver: r, billingService: s, httpUpstream: upstream, cfg: rawChatCompletionsTestConfig()}
	group := pricingPreflightGroup(28)
	group.Platform = PlatformDeepseek
	account := adaptiveProtocolTestAccount(PlatformDeepseek, nil)
	account.Credentials["api_protocol"] = APIProtocolChatCompletions
	body := []byte(`{"model":"glm-5.4","messages":[{"role":"user","content":"test"}],"stream":true}`)
	c, rec, ctx := pricingPreflightContext("/v1/chat/completions", body, group)
	_, err := svc.forwardAsRawChatCompletions(ctx, c, account, body, "")
	assertPricingPreflightRejected(t, c, upstream, rec, err, "glm-5.4")
	c, rec, ctx = pricingPreflightContext("/v1/messages", body, nil)
	c.Set("api_key", &APIKey{Group: group})
	err = (&GatewayService{resolver: r, billingService: s}).enforceOllamaCloudRequestPricingPreflight(ctx, c, account, body, "")
	require.Error(t, err)
	require.Equal(t, 400, rec.Code)
	group.ID = 30
	require.False(t, deepseekModelUnpriced(ctx, c, r, "glm-5.4"))
	require.True(t, deepseekModelUnpriced(ctx, c, r, "glm-5.2"))
	group.Platform = PlatformComposite
	require.False(t, deepseekModelUnpriced(ctx, c, r, "glm-5.2"))
}

func TestMixedSupplierRejectsIncompleteFeed(t *testing.T) {
	for _, bad := range [][2]string{
		{"\"min_tokens\":512000", "\"min_tokens\":512001"},
		{"\"max_tokens\":null", "\"max_tokens\":1024000"},
		{"\"input_price\":0.0000084", "\"input_price\":0"},
		{"\"cache_read_price\":0.000002", "\"cache_read_price\":null"},
		{"glm-5.4", "glm-*"},
		{"\"version\":2", "\"version\":0"},
	} {
		require.Contains(t, mixedSupplierTestFeed, bad[0])
		_, err := parseDeepseekSupplierFeed([]byte(strings.Replace(mixedSupplierTestFeed, bad[0], bad[1], 1)))
		require.Error(t, err, bad[0])
	}
}

func TestMixedSupplierPlazaAndRoutedList(t *testing.T) {
	b := mixedSupplierService(t)
	g := Group{ID: 29, Platform: PlatformDeepseek, RateMultiplier: 1.4, LongContextPricingEnabled: true}
	svc := newPlazaServiceWithBilling([]Channel{{ID: 9, Status: StatusActive, GroupIDs: []int64{29}}}, []Group{g}, map[int64]string{29: PlatformDeepseek}, b.pricingService)
	svc.gateway = &GatewayService{billingService: b, accountRepo: &modelsListAccountRepoStub{byGroup: map[int64][]Account{29: {{ID: 714, Platform: PlatformDeepseek, Credentials: map[string]any{"model_mapping": map[string]any{"glm-5.4": "glm-5.4", "glm-5.2": "glm-5.2", "minimax-m3": "minimax-m3"}}}}}}}
	ctx := context.Background()
	require.Equal(t, []string{"glm-5.4", "minimax-m3"}, svc.gateway.GetAvailableModels(ctx, &g.ID, g.Platform))
	groups, err := svc.ListGroups(ctx)
	require.NoError(t, err)
	require.Len(t, groups, 1)
	models := plazaModelsByName(groups[0].Models)
	require.Len(t, models, 2)
	require.InDelta(t, 28e-6, *models["glm-5.4"].Pricing.InputPrice, 1e-14)
	require.InDelta(t, 98e-6, *models["glm-5.4"].Pricing.OutputPrice, 1e-14)
	require.Len(t, models["minimax-m3"].Pricing.Intervals, 2)
}
