package service

import (
	"maps"
	"time"

	"github.com/aero/aero-id/internal/domain"
)

const defaultAggregationMaxAge = 5 * time.Minute

// DatasetFreshnessBudgets holds validated local projection age policy. Its
// zero value preserves the historical default and explicit request overrides.
type DatasetFreshnessBudgets struct {
	ages map[domain.AccountDataset]time.Duration
}

func NewDatasetFreshnessBudgets(ages map[domain.AccountDataset]time.Duration) DatasetFreshnessBudgets {
	return DatasetFreshnessBudgets{ages: maps.Clone(ages)}
}

func (b DatasetFreshnessBudgets) maxAge(dataset domain.AccountDataset, requested time.Duration) time.Duration {
	configured := b.ages[dataset]
	if requested <= 0 {
		if configured > 0 {
			return configured
		}
		return defaultAggregationMaxAge
	}
	if configured > 0 {
		return min(configured, requested)
	}
	return requested
}

func (b DatasetFreshnessBudgets) snapshotFreshWithin(snapshot *domain.AccountSnapshot, now time.Time, requested time.Duration) bool {
	if snapshot == nil || !snapshot.Fresh(now) || snapshot.LastSyncedAt == nil {
		return false
	}
	return !snapshot.LastSyncedAt.Before(now.Add(-b.maxAge(snapshot.Dataset, requested)))
}
