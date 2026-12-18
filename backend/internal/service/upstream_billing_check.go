package service

import (
	"context"
	"errors"

	"golang.org/x/sync/errgroup"
)

// UpstreamBillingCheck is a read-only observation. Never expose upstream payloads or credentials.
type UpstreamBillingCheck struct {
	AccountID int64    `json:"account_id"`
	Name      string   `json:"name"`
	GroupIDs  []int64  `json:"group_ids"`
	Status    string   `json:"status"`
	Rate      *float64 `json:"rate,omitempty"`
}

// CheckBillingRates shares the probe concurrency budget, but deliberately skips
// probe persistence, rate/group synchronization and changes to the probe schedule.
func (s *UpstreamBillingProbeService) CheckBillingRates(ctx context.Context, ids []int64) ([]UpstreamBillingCheck, error) {
	if s == nil || s.accountRepo == nil {
		return nil, ErrUpstreamBillingProbeUnavailable
	}
	if len(ids) == 0 || len(ids) > UpstreamBillingProbeMaxBatchSize {
		return nil, ErrUpstreamBillingProbeAccountInvalid
	}
	accounts, err := s.accountRepo.GetByIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	results := make([]UpstreamBillingCheck, len(accounts))
	var tasks errgroup.Group
	for i, account := range accounts {
		row := &results[i]
		row.AccountID, row.Name, row.GroupIDs = account.ID, account.Name, account.GroupIDs
		if !isUpstreamBillingProbeAccount(account) || !account.IsSchedulable() {
			row.Status = "skipped"
			continue
		}
		if snap := decodeUpstreamBillingProbeSnapshot(account.Extra); snap != nil && snap.Status == UpstreamBillingProbeStatusUnsupported {
			row.Status = UpstreamBillingProbeStatusUnsupported
			continue
		}
		tasks.Go(func() error {
			select {
			case s.probeSlots <- struct{}{}:
				defer func() { <-s.probeSlots }()
			case <-ctx.Done():
				return ctx.Err()
			}
			row.Status = UpstreamBillingProbeStatusFailed
			reply, err := s.fetchBilling(ctx, account, false, s.currentTime())
			if errors.Is(err, errBillingUnsupported) {
				row.Status = UpstreamBillingProbeStatusUnsupported
				return nil
			}
			if err != nil {
				return ctx.Err()
			}
			data, err := parseUpstreamBillingProbeResponse(reply.body)
			if err != nil {
				return nil
			}
			if rate, ok := upstreamBillingRateAt(data, s.currentTime()); ok {
				row.Status, row.Rate = UpstreamBillingProbeStatusOK, &rate
			}
			return nil
		})
	}
	if err := tasks.Wait(); err != nil {
		return nil, err
	}
	return results, nil
}
