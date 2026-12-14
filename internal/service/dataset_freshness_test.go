package service

import (
	"testing"
	"time"

	"github.com/aero/aero-id/internal/connector"
	"github.com/aero/aero-id/internal/domain"
)

func TestDatasetFreshnessBudgetsCopyValidatedConfiguration(t *testing.T) {
	configured, unconfigured := domain.AccountDataset("snaplink.identity"), domain.AccountDataset("snaplink.tenants")
	config := map[domain.AccountDataset]time.Duration{configured: 2 * time.Minute}
	budgets := NewDatasetFreshnessBudgets(config)
	config[configured] = 12 * time.Hour
	config[unconfigured] = time.Second
	for _, tc := range []struct {
		dataset   domain.AccountDataset
		requested time.Duration
		want      time.Duration
	}{
		{configured, 0, 2 * time.Minute},
		{configured, -time.Second, 2 * time.Minute},
		{configured, time.Hour, 2 * time.Minute},
		{configured, 30 * time.Second, 30 * time.Second},
		{unconfigured, 0, 5 * time.Minute},
		{unconfigured, time.Hour, time.Hour},
		{unconfigured, time.Second, time.Second},
	} {
		if got := budgets.maxAge(tc.dataset, tc.requested); got != tc.want {
			t.Fatalf("dataset %q requested %s: got %s, want %s", tc.dataset, tc.requested, got, tc.want)
		}
	}
}

func TestDatasetFreshnessBudgetsControlBoundedAdmissionAndReadStatus(t *testing.T) {
	now := time.Now().UTC()
	account := bindingAccount(20, "tenant", "subject", "west-1")
	dataset := domain.AccountDataset("snaplink.identity")
	for _, tc := range []struct {
		name                string
		age, budget, maxAge time.Duration
		refresh             bool
	}{
		{name: "configured stricter default", age: 3 * time.Minute, budget: 2 * time.Minute, refresh: true},
		{name: "configured longer default", age: 8 * time.Minute, budget: 15 * time.Minute},
		{name: "explicit looser threshold is capped", age: 3 * time.Minute, budget: 2 * time.Minute, maxAge: time.Hour, refresh: true},
		{name: "explicit stricter threshold remains effective", age: 8 * time.Minute, budget: 15 * time.Minute, maxAge: 4 * time.Minute, refresh: true},
		{name: "unconfigured legacy default", age: 8 * time.Minute, refresh: true},
		{name: "unconfigured explicit override", age: 8 * time.Minute, maxAge: time.Hour},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lastSync := now.Add(-tc.age)
			repo := &freshnessSnapshotsFixture{
				initial: []*domain.AccountSnapshot{freshnessSnapshot(connector.SourceSnaplink, dataset, lastSync, nil)},
				loaded:  []*domain.AccountSnapshot{freshnessSnapshot(connector.SourceSnaplink, dataset, lastSync, nil)},
			}
			client := &bindingConnector{source: connector.SourceSnaplink}
			config := map[domain.AccountDataset]time.Duration{}
			if tc.budget > 0 {
				config[dataset] = tc.budget
			}
			svc := NewAggregationServiceWithFreshnessBudgets(freshnessAccountFixture{account: account},
				nil, repo, &bindingApplication{}, NewDatasetFreshnessBudgets(config), client)
			view, err := svc.GetMeOverview(t.Context(), AggregationInput{
				Consistency: domain.ConsistencyBounded, Datasets: []domain.AccountDataset{dataset}, MaxAge: tc.maxAge,
			})
			if err != nil {
				t.Fatal(err)
			}
			stale := view.Snapshots[0].Status == domain.SnapshotStale
			if stale != tc.refresh || (client.calls.Load() == 1) != tc.refresh || (repo.reads == 2) != tc.refresh {
				t.Fatalf("status=%s source calls=%d projection reads=%d", view.Snapshots[0].Status, client.calls.Load(), repo.reads)
			}
		})
	}
}

func TestDatasetFreshnessBudgetsApplyToCapabilityProjectionGuidance(t *testing.T) {
	accounts, repo, cfg := capabilityFixture()
	now := time.Now().UTC()
	short, long, legacy := domain.AccountDataset("aero-vault.usage"), domain.AccountDataset("aero-vault.tenants"), domain.AccountDataset("aero-vault.buckets")
	cfg.FreshnessBudgets = NewDatasetFreshnessBudgets(map[domain.AccountDataset]time.Duration{
		short: time.Minute,
		long:  15 * time.Minute,
	})
	for _, item := range []struct {
		dataset domain.AccountDataset
		age     time.Duration
	}{
		{short, 3 * time.Minute}, {long, 8 * time.Minute}, {legacy, 8 * time.Minute},
	} {
		snapshot := freshnessSnapshot(connector.SourceAeroVault, item.dataset, now.Add(-item.age), nil)
		snapshot.AccountID = accounts.account.ID
		repo.values = append(repo.values, snapshot)
	}
	report, err := NewCapabilityService(accounts, repo, allowAllChecker{}, cfg).GetMeCapabilities(capabilityContext(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, dataset := range []domain.AccountDataset{short, legacy} {
		item := datasetCapabilityByName(report, dataset)
		if item.Status != domain.SnapshotStale || item.Fresh || item.ReasonCode != "projection.not_fresh" {
			t.Fatalf("dataset %q: %+v", dataset, item)
		}
		if item.ResourceAuthorization != domain.AccessUnknown || !item.Enabled {
			t.Fatalf("freshness changed separate capability facts: %+v", item)
		}
	}
	if item := datasetCapabilityByName(report, long); item.Status != domain.SnapshotFresh || !item.Fresh || item.ReasonCode != "" {
		t.Fatalf("long configured budget reported stale: %+v", item)
	}
}
