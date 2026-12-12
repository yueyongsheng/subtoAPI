package service

import "strings"

const (
	openAIGPT54LongContextInputThreshold   = 272000
	openAIGPT54LongContextInputMultiplier  = 2
	openAIGPT54LongContextOutputMultiplier = 1.5
)

var yuexiangOpenAIChargedModels = [...]string{
	"gpt-6.3-astra",
	"gpt-6.2-astra",
	"gpt-6.2-sol",
	"gpt-6-astra",
	"gpt-6-sol",
	"gpt-6.1-sol",
	"gpt-6.1-terra",
	"gpt-5.6-sol",
	"gpt-5.5",
	"codex-auto-review",
	"gpt-5.6-terra",
	"gpt-5.4",
	"gpt-5.6-luna",
}

// yuexiangOpenAIModelPricing is the authoritative base card for the explicitly
// approved charged OpenAI models. Group model_pricing and channel
// overrides are applied later by ModelPricingResolver.
func yuexiangOpenAIModelPricing(model string) (*ModelPricing, bool) {
	model = canonicalizeOpenAIModelAliasSpelling(model)
	for _, allowed := range yuexiangOpenAIChargedModels {
		suffix, hasSuffix := strings.CutPrefix(model, allowed+"-")
		if model == allowed || (allowed != "gpt-6-astra" && hasSuffix &&
			(isKnownCodexModelSuffix(suffix) || suffix == "max" || suffix == "openai-compact")) {
			model = allowed
			break
		}
	}
	var input, output, cacheWrite, cacheRead float64
	var cacheWrite12h *float64
	switch model {
	// Both official Standard cards are $8/$40/$10/$0.40/$20 per million.
	case "gpt-6.3-astra", "gpt-6.2-astra":
		input, output, cacheWrite, cacheRead = 28e-6, 140e-6, 35e-6, 1.4e-6
		price := 70e-6
		cacheWrite12h = &price
	case "gpt-6.2-sol":
		input, output, cacheWrite, cacheRead = 7e-6, 35e-6, 8.75e-6, 0.35e-6
		price := 17.5e-6
		cacheWrite12h = &price
	case "gpt-6-astra":
		input, output, cacheWrite, cacheRead = 35e-6, 175e-6, 43.75e-6, 3.5e-6
	case "gpt-6.1-sol":
		input, output, cacheWrite, cacheRead = 7e-6, 35e-6, 8.75e-6, 0.35e-6
	case "gpt-6-sol":
		input, output, cacheWrite, cacheRead = 7e-6, 35e-6, 8.75e-6, 0.7e-6
	case "gpt-6.1-terra":
		input, output, cacheWrite, cacheRead = 3.5e-6, 17.5e-6, 4.375e-6, 0.175e-6
	case "gpt-5.6-sol", "gpt-5.5", "codex-auto-review":
		input, output, cacheWrite, cacheRead = 17.5e-6, 105e-6, 21.875e-6, 1.75e-6
	case "gpt-5.6-terra":
		input, output, cacheWrite, cacheRead = 7e-6, 42e-6, 8.75e-6, 0.7e-6
	case "gpt-5.4":
		input, output, cacheWrite, cacheRead = 8.75e-6, 52.5e-6, 8.75e-6, 0.875e-6
	case "gpt-5.6-luna":
		input, output, cacheWrite, cacheRead = 0.7e-6, 4.2e-6, 0.875e-6, 0.07e-6
	default:
		return nil, false
	}
	return &ModelPricing{
		InputPricePerToken:                 input,
		InputPricePerTokenPriority:         input * 2,
		OutputPricePerToken:                output,
		OutputPricePerTokenPriority:        output * 2,
		CacheCreationPricePerToken:         cacheWrite,
		CacheCreation12hPricePerToken:      cacheWrite12h,
		CacheCreationPricePerTokenPriority: cacheWrite * 2,
		CacheReadPricePerToken:             cacheRead,
		CacheReadPricePerTokenPriority:     cacheRead * 2,
		LongContextInputThreshold:          openAIGPT54LongContextInputThreshold,
		LongContextInputMultiplier:         openAIGPT54LongContextInputMultiplier,
		LongContextOutputMultiplier:        openAIGPT54LongContextOutputMultiplier,
	}, true
}
