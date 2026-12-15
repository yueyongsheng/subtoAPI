package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"

	"reflect"
	"strings"
)

// The optional deployment feed contains the supplier's 1x token prices. Group and
// account IDs select supplier plans. Nothing in the feed contains customer markups.
type deepseekSupplierFeed struct {
	// CatalogModels contains non-DeepSeek IDs advertised by mixed supplier plans (display only).
	CatalogModels map[int64][]string          `json:"catalog_models"`
	Groups        map[int64][]int64           `json:"groups"`
	Accounts      map[int64]int64             `json:"accounts"`
	Aliases       map[int64]map[string]string `json:"aliases"`
	Plans         map[int64]struct {
		Discount *float64                       `json:"discount"`
		Models   map[string]ChannelModelPricing `json:"models"`
	} `json:"plans"`
}
type deepseekSupplierCatalog struct {
	catalogModels map[int64]map[string]bool
	groups        map[int64]map[string]ChannelModelPricing
	accounts      map[int64]map[string]ChannelModelPricing
	discounts     map[int64]float64
}

func parseDeepseekSupplierFeed(data []byte) (*deepseekSupplierCatalog, error) {
	var f deepseekSupplierFeed
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, err
	}
	result := &deepseekSupplierCatalog{groups: make(map[int64]map[string]ChannelModelPricing), accounts: make(map[int64]map[string]ChannelModelPricing), discounts: make(map[int64]float64)}
	if len(f.Groups) == 0 || len(f.Plans) == 0 {
		return nil, errors.New("empty DeepSeek supplier feed")
	}
	for id, plan := range f.Plans {
		if id <= 0 || len(plan.Models) == 0 || plan.Discount == nil || *plan.Discount < 0 {
			return nil, fmt.Errorf("incomplete supplier plan %d", id)
		}
		for name, p := range plan.Models {
			if !isDeepSeekTextModel(name) || name != strings.ToLower(name) || p.BillingMode != BillingModeToken || p.InputPrice == nil || *p.InputPrice <= 0 || p.OutputPrice == nil || *p.OutputPrice <= 0 || p.CacheReadPrice == nil || *p.CacheReadPrice < 0 || len(p.Intervals) > 0 || p.ImageInputPrice != nil || p.ImageOutputPrice != nil || p.CacheWrite12hPrice != nil || (p.CacheWritePrice != nil && *p.CacheWritePrice < 0) || (p.CacheWrite1hPrice != nil && *p.CacheWrite1hPrice < 0) {
				return nil, fmt.Errorf("unsupported supplier rate for plan %d model %s", id, name)
			}
			if err := validateChannelTimePricing(p.TimePricing); err != nil {
				return nil, err
			}
		}
	}
	result.catalogModels = make(map[int64]map[string]bool)
	for group, ids := range f.Groups {
		names := make(map[string]bool)
		for _, name := range f.CatalogModels[group] {
			if name != "" && !isDeepSeekModel(name) {
				names[name] = true
			}
		}
		result.catalogModels[group] = names
		merged := make(map[string]ChannelModelPricing)
		for _, id := range ids {
			plan, ok := f.Plans[id]
			if !ok {
				return nil, fmt.Errorf("missing supplier plan %d", id)
			}
			for name, p := range plan.Models {
				if other, exists := merged[name]; exists && !reflect.DeepEqual(other, p) {
					return nil, fmt.Errorf("conflicting supplier rates for %s in group %d", name, group)
				}
				merged[name] = p
			}
		}
		if group <= 0 || len(merged) == 0 {
			return nil, fmt.Errorf("empty supplier group %d", group)
		}
		for alias, target := range f.Aliases[group] {
			p, ok := merged[target]
			if !ok || !isDeepSeekTextModel(alias) {
				return nil, fmt.Errorf("invalid supplier alias %s", alias)
			}
			if other, ok := merged[alias]; ok && !reflect.DeepEqual(other, p) {
				return nil, fmt.Errorf("conflicting alias %s", alias)
			}
			merged[alias] = p
		}
		result.groups[group] = merged
	}
	for account, id := range f.Accounts {
		p, ok := f.Plans[id]
		if account <= 0 || !ok {
			return nil, fmt.Errorf("invalid plan for account %d", account)
		}
		result.accounts[account] = p.Models
		result.discounts[account] = *p.Discount
	}
	return result, nil
}

func (s *PricingService) loadDeepseekSupplierFeed() error {
	if s.cfg.Pricing.DeepseekSupplierFile == "" {
		return nil
	}
	data, err := os.ReadFile(s.cfg.Pricing.DeepseekSupplierFile)
	if err != nil {
		return err
	}
	catalog, err := parseDeepseekSupplierFeed(data)
	if err != nil {
		return err
	}
	s.deepseekSupplier.Store(catalog)
	return nil
}

func (s *BillingService) supplierCatalog() *deepseekSupplierCatalog {
	if s == nil || s.pricingService == nil {
		return nil
	}
	return s.pricingService.deepseekSupplier.Load()
}

func supplierTokenPricing(p ChannelModelPricing, model string, customer bool) *ResolvedPricing {
	raw := &ModelPricing{}
	applyChannelTokenPriceOverrides(raw, &p)
	price := raw
	if customer {
		price = applyYuexiangTextBasePricePolicy(model, raw)
	}
	return &ResolvedPricing{Source: PricingSourceSupplier, Mode: BillingModeToken, BasePricing: price, SupportsCacheBreakdown: price.SupportsCacheBreakdown, channelPricing: &p}
}

// A configured group never falls back to a manufacturer price for a missing text model.
func (s *BillingService) supplierGroupPricing(group int64, model string) *ResolvedPricing {
	c := s.supplierCatalog()
	if c == nil || !isDeepSeekTextModel(model) {
		return nil
	}
	models, ok := c.groups[group]
	if !ok {
		return nil
	}
	p, ok := models[strings.ToLower(strings.TrimSpace(model))]
	if !ok {
		return &ResolvedPricing{Mode: BillingModeToken, Source: PricingSourceSupplier}
	}
	return supplierTokenPricing(p, model, true)
}
