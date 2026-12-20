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
	// Version 2 covers the entire token inventory, including mixed plans.
	Version  int                         `json:"version"`
	Groups   map[int64][]int64           `json:"groups"`
	Accounts map[int64]int64             `json:"accounts"`
	Aliases  map[int64]map[string]string `json:"aliases"`
	Plans    map[int64]struct {
		Discount *float64                       `json:"discount"`
		Models   map[string]ChannelModelPricing `json:"models"`
		// Separate during rolling upgrades so previous binaries can still load DeepSeek rates.
		MixedModels map[string]ChannelModelPricing `json:"mixed_models"`
	} `json:"plans"`
}
type deepseekSupplierCatalog struct {
	fullInventory bool
	groups        map[int64]map[string]ChannelModelPricing
	accounts      map[int64]map[string]ChannelModelPricing
	discounts     map[int64]float64
}

func parseDeepseekSupplierFeed(data []byte) (*deepseekSupplierCatalog, error) {
	var f deepseekSupplierFeed
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, err
	}
	if f.Version != 0 && f.Version != 2 {
		return nil, fmt.Errorf("unsupported supplier feed version %d", f.Version)
	}
	result := &deepseekSupplierCatalog{
		fullInventory: f.Version == 2,
		groups:        make(map[int64]map[string]ChannelModelPricing),
		accounts:      make(map[int64]map[string]ChannelModelPricing),
		discounts:     make(map[int64]float64),
	}
	if len(f.Groups) == 0 || len(f.Plans) == 0 {
		return nil, errors.New("empty DeepSeek supplier feed")
	}
	for id, plan := range f.Plans {
		if id <= 0 || len(plan.Models) == 0 || plan.Discount == nil || *plan.Discount < 0 {
			return nil, fmt.Errorf("incomplete supplier plan %d", id)
		}
		for name, p := range plan.MixedModels {
			if !result.fullInventory || isDeepSeekModel(name) {
				return nil, fmt.Errorf("unexpected mixed model %s in plan %d", name, id)
			}
			if _, exists := plan.Models[name]; exists {
				return nil, fmt.Errorf("duplicate model %s in plan %d", name, id)
			}
			plan.Models[name] = p
		}
		for name, p := range plan.Models {
			_, mixed := plan.MixedModels[name]
			if (!mixed && !isDeepSeekTextModel(name)) || name == "" || strings.ContainsAny(name, "* \t\n\r") || name != strings.ToLower(name) {
				return nil, fmt.Errorf("unsupported model %s in plan %d", name, id)
			}
			if err := validateSupplierPricing(p); err != nil {
				return nil, fmt.Errorf("supplier plan %d model %s: %w", id, name, err)
			}
		}
	}
	for group, ids := range f.Groups {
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

// Accept only complete, absolute token prices. A gap would silently bill a
// long request at the base rate, so reject the update and retain the last feed.
func validateSupplierPricing(p ChannelModelPricing) error {
	valid := func(in, out, read, write, hour *float64) bool {
		return in != nil && *in > 0 && out != nil && *out > 0 && read != nil && *read >= 0 &&
			(write == nil || *write >= 0) && (hour == nil || *hour >= 0)
	}
	if p.BillingMode != BillingModeToken || !valid(p.InputPrice, p.OutputPrice, p.CacheReadPrice, p.CacheWritePrice, p.CacheWrite1hPrice) ||
		p.PerRequestPrice != nil || p.ImageInputPrice != nil || p.ImageOutputPrice != nil || p.CacheWrite12hPrice != nil ||
		p.FastMultiplier != nil || p.FlexMultiplier != nil || p.UltrafastMultiplier != nil || len(p.ReasoningEffortMultipliers) > 0 {
		return errors.New("unsupported or incomplete token rates")
	}
	if err := ValidateIntervals(p.Intervals, BillingModeToken); err != nil {
		return err
	}
	next := 0
	for i, iv := range p.Intervals {
		if iv.MinTokens != next || (iv.MaxTokens == nil) != (i == len(p.Intervals)-1) ||
			!valid(iv.InputPrice, iv.OutputPrice, iv.CacheReadPrice, iv.CacheWritePrice, iv.CacheWrite1hPrice) ||
			iv.CacheWrite12hPrice != nil || iv.PerRequestPrice != nil || iv.InputMultiplier != nil || iv.OutputMultiplier != nil ||
			iv.CacheWriteMultiplier != nil || iv.CacheReadMultiplier != nil {
			return fmt.Errorf("incomplete or unsupported rate interval %d", i)
		}
		if iv.MaxTokens != nil {
			next = *iv.MaxTokens
		}
	}
	return validateChannelTimePricing(p.TimePricing)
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
	if current := s.deepseekSupplier.Load(); current != nil && current.fullInventory && !catalog.fullInventory {
		return errors.New("refusing partial supplier feed after full inventory")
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

func markedUpSupplierRate(rate *float64) *float64 {
	if rate == nil {
		return nil
	}
	value := *rate * yuexiangTextBasePriceMultiplier
	return &value
}

func supplierTokenPricing(p ChannelModelPricing, customer bool) *ResolvedPricing {
	price := &ModelPricing{}
	applyChannelTokenPriceOverrides(price, &p)
	if customer {
		price = markedUpTokenPricing(price, true, false)
		// Interval rates are absolute overrides. Never mutate the shared cost card.
		if len(p.Intervals) > 0 {
			p = p.Clone()
			for i := range p.Intervals {
				iv := &p.Intervals[i]
				iv.InputPrice = markedUpSupplierRate(iv.InputPrice)
				iv.OutputPrice = markedUpSupplierRate(iv.OutputPrice)
				iv.CacheReadPrice = markedUpSupplierRate(iv.CacheReadPrice)
				iv.CacheWritePrice = markedUpSupplierRate(iv.CacheWritePrice)
				iv.CacheWrite1hPrice = markedUpSupplierRate(iv.CacheWrite1hPrice)
			}
		}
	}
	return &ResolvedPricing{Source: PricingSourceSupplier, Mode: BillingModeToken, BasePricing: price,
		SupportsCacheBreakdown: price.SupportsCacheBreakdown, channelPricing: &p, Intervals: p.Intervals, longContextPricingEnabled: true}
}

// A configured group never falls back to a manufacturer price for a missing text model.
func (s *BillingService) supplierGroupPricing(group int64, model string) *ResolvedPricing {
	c := s.supplierCatalog()
	if c == nil || (!c.fullInventory && !isDeepSeekTextModel(model)) {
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
	return supplierTokenPricing(p, true)
}
