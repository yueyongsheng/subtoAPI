//go:build unit

package service

import (
	"context"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestRetainedBatchImagePricing(t *testing.T) {
	ctx := context.Background()
	catalog := loadBundledPricingServiceForBatchImageTest(t)
	model := "gemini-2.5-flash-image"
	price := 0.039
	id := int64(17)
	group := &Group{ID: id, Platform: PlatformGemini, RateMultiplier: 1, AllowBatchImageGeneration: true}
	upstream := newRealBatchImagePricingResolverForTest(t, catalog, map[int64]*Group{id: group}, nil, nil)
	public := NewBatchImagePublicService(nil, nil, nil, nil, nil, upstream, nil, nil, nil)
	job := &BatchImageJob{Model: model, Group: group, GroupID: &id, ImageSize: "1K"}
	_, err := public.Pricing.BatchImageUnitPrice(ctx, job)
	require.ErrorIs(t, err, ErrBatchImageSettlementPricingMissing)
	group.ImagePrice1K = &price
	unit, err := public.Pricing.BatchImageUnitPrice(ctx, job)
	require.NoError(t, err)
	require.Equal(t, price, unit)
	// Even a configured flat price cannot admit a non-image model.
	job.Model = "gemini-2.5-pro"
	_, err = public.Pricing.BatchImageUnitPrice(ctx, job)
	require.ErrorIs(t, err, ErrBatchImageSettlementPricingMissing)
}
