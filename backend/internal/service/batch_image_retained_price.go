package service

import "context"

func (*BatchImageModelPricingResolver) resolvesGroupImagePrice() {}

// retainedBatchImagePricing admits only eligible, priced image models for which
// the current catalog and the site's pre-upgrade tariff agree. Never substitute
// a token price for a different per-image quote or freeze funds on disagreement.
type retainedBatchImagePricing struct {
	*BatchImageModelPricingResolver
}

func retainBatchImagePricing(r *BatchImageModelPricingResolver) BatchImagePricingResolver {
	if r == nil {
		return nil
	}
	return retainedBatchImagePricing{r}
}

func (r retainedBatchImagePricing) BatchImageUnitPrice(ctx context.Context, job *BatchImageJob) (float64, error) {
	current, err := r.BatchImageModelPricingResolver.BatchImageUnitPrice(ctx, job)
	if err != nil {
		return 0, err
	}
	prior, err := r.previousUnitPrice(ctx, job)
	if err != nil || current != prior {
		return 0, ErrBatchImageSettlementPricingMissing
	}
	return prior, nil
}

func (r retainedBatchImagePricing) previousUnitPrice(ctx context.Context, job *BatchImageJob) (float64, error) {
	// On submit v0.2.34 gave the group's flat size tariff precedence. Older
	// unsnapshotted settlement jobs did not pass group context to the resolver.
	if job.Group != nil && job.GroupID != nil && *job.GroupID > 0 {
		if unit := job.Group.GetImagePrice(job.ImageSize); unit != nil && *unit >= 0 {
			return *unit, nil
		}
	}
	resolved := r.Resolver.Resolve(ctx, PricingInput{Model: job.Model})
	if resolved == nil {
		return 0, ErrBatchImageSettlementPricingMissing
	}
	switch resolved.Mode {
	case BillingModeImage, BillingModePerRequest:
		if resolved.DefaultPerRequestPrice > 0 {
			return resolved.DefaultPerRequestPrice, nil
		}
		if len(resolved.RequestTiers) == 1 && resolved.RequestTiers[0].PerRequestPrice != nil && *resolved.RequestTiers[0].PerRequestPrice >= 0 {
			return *resolved.RequestTiers[0].PerRequestPrice, nil
		}
	case BillingModeToken:
		if resolved.BasePricing != nil && (resolved.BasePricing.ImageOutputPriceExplicit || resolved.BasePricing.ImageOutputPricePerToken > 0) {
			return resolved.BasePricing.ImageOutputPricePerToken, nil
		}
	}
	return 0, ErrBatchImageSettlementPricingMissing
}
