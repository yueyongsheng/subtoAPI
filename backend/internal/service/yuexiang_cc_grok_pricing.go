package service

import "strings"

const yuexiangTextBasePriceMultiplier = 3.5

// applyYuexiangTextBasePricePolicy applies the public markup after the normal
// dynamic/fallback token price has resolved. Explicit channel and group prices
// are layered later and therefore remain authoritative.
func applyYuexiangTextBasePricePolicy(model string, pricing *ModelPricing) *ModelPricing {
	if pricing == nil {
		return nil
	}
	deepseek := isDeepSeekTextModel(model)
	keepSource := deepseek || isGeminiTextPricingModel(model)
	if !keepSource && !isYuexiangCCGrokTokenModel(model) {
		return pricing
	}

	return markedUpTokenPricing(pricing, keepSource, deepseek)
}

// Supplier cards have already been identified by group and exact model ID.
// They share the text markup without enabling a global markup for that family.
func markedUpTokenPricing(pricing *ModelPricing, keepSource, respectOverrides bool) *ModelPricing {
	cloned := *pricing
	if keepSource {
		cloned.sourceTokenPricing = pricing
	}
	cloned.InputPricePerToken *= yuexiangTextBasePriceMultiplier
	cloned.InputPricePerTokenPriority *= yuexiangTextBasePriceMultiplier
	cloned.OutputPricePerToken *= yuexiangTextBasePriceMultiplier
	cloned.OutputPricePerTokenPriority *= yuexiangTextBasePriceMultiplier
	cloned.CacheCreationPricePerToken *= yuexiangTextBasePriceMultiplier
	cloned.CacheCreationPricePerTokenPriority *= yuexiangTextBasePriceMultiplier
	cloned.CacheReadPricePerToken *= yuexiangTextBasePriceMultiplier
	cloned.CacheReadPricePerTokenPriority *= yuexiangTextBasePriceMultiplier
	cloned.CacheCreation5mPrice *= yuexiangTextBasePriceMultiplier
	cloned.CacheCreation1hPrice *= yuexiangTextBasePriceMultiplier
	// Explicit override-file prices for DeepSeek are final operator rates.
	if respectOverrides {
		if pricing.priceOverrides.input {
			cloned.InputPricePerToken = pricing.InputPricePerToken
		}
		if pricing.priceOverrides.output {
			cloned.OutputPricePerToken = pricing.OutputPricePerToken
		}
		if pricing.priceOverrides.cacheRead {
			cloned.CacheReadPricePerToken = pricing.CacheReadPricePerToken
		}
	}
	return &cloned
}

func isYuexiangCCGrokTokenModel(model string) bool {
	normalized := strings.ToLower(strings.TrimSpace(model))
	return strings.Contains(normalized, "claude") || isGrokUnknownTextFamilyModel(normalized)
}

// Gemini text generators can accept multimodal inputs. Products with their own
// output or non-generation pricing stay on their original price cards.
func isGeminiTextPricingModel(model string) bool {
	name := lastSegment(strings.ToLower(strings.TrimSpace(model)))
	if !strings.HasPrefix(name, "gemini-") || isGeminiImageOutputModel(name) {
		return false
	}
	for _, part := range strings.FieldsFunc(name, func(r rune) bool { return r == '-' || r == '_' || r == ':' }) {
		switch part {
		case "embedding", "embeddings", "audio", "tts", "voice", "live", "image", "video", "robotics", "computer", "search", "music", "transcription", "transcribe":
			return false
		}
	}
	return true
}

// Only documented aliases inherit a fallback. An unknown Gemini variant must
// have its own catalog price before it can use token billing.
func geminiTextFallbackModel(model string) string {
	name := lastSegment(strings.ToLower(strings.TrimSpace(model)))
	for _, minor := range []string{"1", "6", "7", "8"} {
		if rest, ok := strings.CutPrefix(name, "gemini-3-"+minor+"-"); ok {
			name = "gemini-3." + minor + "-" + rest
			break
		}
	}
	switch name {
	case "gemini-4-argon-cyber":
		return "gemini-4-argon-cyber-permissive"
	case "gemini-3.1-pro-preview", "gemini-3.1-pro-preview-customtools", "gemini-3.1-pro-high", "gemini-3.1-pro-medium", "gemini-3.1-pro-low":
		return "gemini-3.1-pro"
	case "gemini-4-hydrogen-high", "gemini-4-hydrogen-medium", "gemini-4-hydrogen-low":
		return "gemini-4-hydrogen"
	}
	name = normalizeGeminiThinkingTierAlias(name)
	if base := geminiRoutePriceModel(name); base != "" {
		return base
	}
	return name
}

func completeTextTokenPricing(price *LiteLLMModelPricing) bool {
	return price.InputCostPerToken > 0 && price.OutputCostPerToken > 0 &&
		(!price.SupportsPromptCaching || price.CacheReadInputTokenCost > 0)
}

func isDeepSeekTextModel(model string) bool {
	if !isDeepSeekModel(model) {
		return false
	}
	for _, part := range strings.FieldsFunc(strings.ToLower(model), func(r rune) bool { return r == '-' || r == '_' || r == ':' }) {
		switch part {
		case "asr", "tts", "ocr", "speech", "audio", "video", "image", "embedding", "embeddings", "search", "fetch", "rerank":
			return false
		}
	}
	return true
}
