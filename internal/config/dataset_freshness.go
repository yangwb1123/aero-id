package config

import (
	"errors"
	"time"

	"github.com/aero/aero-id/internal/domain"
)

const (
	datasetFreshnessBudgetField = "dataset_freshness_budgets"
	datasetFreshnessBudgetKey   = "account." + datasetFreshnessBudgetField
	maxDatasetFreshnessBudget   = 24 * time.Hour
)

func decodeDatasetFreshnessBudgets(document map[string]any) (map[domain.AccountDataset]time.Duration, error) {
	account, _ := document["account"].(map[string]any)
	raw, present := account[datasetFreshnessBudgetField]
	if !present {
		return nil, nil
	}
	values, ok := raw.(map[string]any)
	if !ok {
		return nil, errors.New(datasetFreshnessBudgetKey + " must be a mapping of registered dataset IDs to durations")
	}
	budgets := make(map[domain.AccountDataset]time.Duration, len(values))
	for key, value := range values {
		text, ok := value.(string)
		if !ok {
			return nil, invalidDatasetFreshnessDuration()
		}
		duration, err := time.ParseDuration(text)
		if err != nil {
			return nil, invalidDatasetFreshnessDuration()
		}
		budgets[domain.AccountDataset(key)] = duration
	}
	return budgets, nil
}

func validateDatasetFreshnessBudgets(budgets map[domain.AccountDataset]time.Duration) error {
	for dataset, age := range budgets {
		if _, ok := domain.DatasetDescriptorOf(dataset); !ok {
			return errors.New(datasetFreshnessBudgetKey + " contains an unregistered dataset ID")
		}
		if age < time.Second || age > maxDatasetFreshnessBudget {
			return invalidDatasetFreshnessDuration()
		}
	}
	return nil
}

func invalidDatasetFreshnessDuration() error {
	return errors.New(datasetFreshnessBudgetKey + " values must be duration strings between 1s and 24h")
}
