//go:build unit

package service

import (
	"context"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/stretchr/testify/require"
	"os"
	"testing"
)

func TestGPT63AstraPricingAndRouting(t *testing.T) {
	const model = "gpt-6.3-astra"
	require.True(t, openai.IsPublicOpenAIModelID(model))
	require.Equal(t, model, normalizeCodexModel(model))
	require.False(t, openai.IsPublicOpenAIModelID(model+"-preview"))
	require.False(t, openAIModelSupportsUltrafast(model))
	raw, err := os.ReadFile("../../resources/model-pricing/model_prices_and_context_window.json")
	require.NoError(t, err)
	source := newStubPricingServiceFromJSON(t, string(raw))
	require.InDelta(t, 28e-6, source.GetModelPricing(model).InputCostPerToken, 1e-14)
	for _, src := range []*PricingService{nil, source, {pricingData: map[string]*LiteLLMModelPricing{model: {InputCostPerToken: 8e-6, OutputCostPerToken: 40e-6}}}} {
		b := NewBillingService(nil, src)
		card, err := b.GetPublishedModelPricing(model)
		require.NoError(t, err)
		require.InDelta(t, 28e-6, card.Standard.Input, 1e-14)
		require.InDelta(t, 140e-6, card.Standard.Output, 1e-14)
		require.InDelta(t, 35e-6, card.Standard.CacheWrite, 1e-14)
		require.InDelta(t, 1.4e-6, card.Standard.CacheRead, 1e-14)
		for _, n := range []int{272000, 272001} {
			in, out := 1., 1.
			if n == 272001 {
				in, out = 2, 1.5
			}
			for tier, rate := range map[string]float64{"default": 1, "priority": 2} {
				usage := UsageTokens{InputTokens: n - 1300, CacheReadTokens: 300, CacheCreationTokens: 1000, CacheCreation30mTokens: 400, CacheCreation12hTokens: 600, OutputTokens: 57}
				expected := ((float64(n-1300)*28+300*1.4+400*35+600*70)*in + 57*140*out) * rate / 1e6
				bill, err := b.CalculateCostWithServiceTier(model, usage, 1.18, tier)
				require.NoError(t, err)
				require.InDelta(t, expected, bill.TotalCost, 1e-9)
				require.InDelta(t, expected*1.18, bill.ActualCost, 1e-9)
			}
		}
		_, err = b.GetModelPricing(model + "-preview")
		require.ErrorIs(t, err, ErrModelPricingUnavailable)
	}
	var g OpenAIGatewayService
	for _, tier := range []string{"flex", "ultrafast"} {
		_, err := g.applyOpenAIFastPolicyToBody(context.Background(), nil, model, []byte(`{"service_tier":"`+tier+`"}`))
		require.ErrorContains(t, err, "does not support")
	}
	require.NoError(t, openai.ValidateGPT61ReasoningEffort(model, "max"))
	require.Error(t, openai.ValidateGPT61ReasoningEffort(model, "none"))
	manifest, err := BuildCodexModelsManifest([]string{model})
	require.NoError(t, err)
	models := decodeCodexManifestModels(t, manifest)
	require.Equal(t, model, models[0]["slug"])
	require.EqualValues(t, 272000, models[0]["context_window"])
	require.EqualValues(t, 872000, models[0]["max_context_window"])
}
