package service

import "strings"

// knownBatchImageUnitPrice 返回目录或内置生图模型表中显式已知的单张图片价格（按 imageSize 分档）。
// 入参 bareModel 必须为已剥除资源路径的裸模型 ID；对无已知按张图片价的模型返回 (0, false) 而不回退到通用 $0.134，
// 供批量生图严格区分"已定价生图模型"与"未知/非生图模型" fail-closed 使用。
func (s *BillingService) knownBatchImageUnitPrice(bareModel string, imageSize string) (float64, bool) {
	if strings.TrimSpace(bareModel) == "" || strings.Contains(bareModel, "/") {
		return 0, false
	}
	if price, matched := getDefaultGrokImagineImagePrice(bareModel, imageSize); matched {
		return price, true
	}
	if price, matched := getDefaultGeminiNanoBanana3ImagePrice(bareModel, imageSize); matched {
		return price, true
	}
	if s == nil || s.pricingService == nil {
		return 0, false
	}
	pricing := s.pricingService.GetModelPricing(bareModel)
	if !isCatalogImageGenerationPricing(pricing) {
		return 0, false
	}
	return scaleImageBasePriceBySize(pricing.OutputCostPerImage, imageSize), true
}

func isCatalogImageGenerationPricing(pricing *LiteLLMModelPricing) bool {
	if pricing == nil || pricing.OutputCostPerImage <= 0 {
		return false
	}
	// 上游 LiteLLM 目录曾在纯文本 chat 条目（如 gemini-3.1-pro*）误填了 token 级
	// output_cost_per_image=0.00012；仅接受生图模式（image_generation）或未填 mode 的覆盖条目。
	mode := strings.TrimSpace(pricing.Mode)
	return mode == "" || strings.EqualFold(mode, "image_generation")
}

func (s *BillingService) isKnownNonImageCatalogModel(bareModel string) bool {
	if s == nil || strings.TrimSpace(bareModel) == "" {
		return false
	}
	if _, matched := getDefaultGrokImagineImagePrice(bareModel, ImageBillingSize1K); matched {
		return false
	}
	if _, matched := getDefaultGeminiNanoBanana3ImagePrice(bareModel, ImageBillingSize1K); matched {
		return false
	}
	if s.pricingService != nil {
		if pricing := s.pricingService.GetModelPricing(bareModel); pricing != nil {
			mode := strings.TrimSpace(pricing.Mode)
			return mode != "" && !strings.EqualFold(mode, "image_generation")
		}
	}
	return false
}

func scaleImageBasePriceBySize(basePrice float64, imageSize string) float64 {
	switch imageSize {
	case ImageBillingSize2K:
		return basePrice * 1.5
	case ImageBillingSize4K:
		return basePrice * 2
	case ImageBillingSize8K:
		return basePrice * 4
	default:
		return basePrice
	}
}
