package service

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/aero/aero-id/internal/connector"
	"github.com/aero/aero-id/internal/domain"
	"github.com/aero/aero-id/internal/repository"
)

type freshnessAccountFixture struct {
	AccountService
	account *domain.Account
	err     error
}

func (f freshnessAccountFixture) GetMe(context.Context) (*AccountView, error) {
	if f.err != nil {
		return nil, f.err
	}
	return &AccountView{Account: f.account}, nil
}

type freshnessSnapshotsFixture struct {
	repository.SnapshotRepository
	initial, loaded []*domain.AccountSnapshot
	reads           int
}

func (f *freshnessSnapshotsFixture) ListSnapshots(context.Context, domain.ID, []domain.AccountDataset) ([]*domain.AccountSnapshot, error) {
	f.reads++
	if f.reads > 1 {
		return f.loaded, nil
	}
	return f.initial, nil
}

func freshnessSnapshot(source connector.Source, dataset domain.AccountDataset, synced time.Time, expires *time.Time) *domain.AccountSnapshot {
	return &domain.AccountSnapshot{Source: string(source), Dataset: dataset, Status: domain.SnapshotFresh,
		LastSyncedAt: &synced, ExpiresAt: expires}
}

func TestBoundedAggregationRefreshDecisionUsesProjectionFreshness(t *testing.T) {
	now := time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)
	maxAge := time.Minute
	dataset := domain.AccountDataset("snaplink.identity")
	cutoff, tooOld, future := now.Add(-maxAge), now.Add(-maxAge-time.Nanosecond), now.Add(time.Second)
	past, atExpiry, beforeExpiry := now.Add(-time.Nanosecond), now, now.Add(time.Nanosecond)
	svc := &aggregationService{}
	for _, tc := range []struct {
		name    string
		status  domain.SnapshotStatus
		synced  *time.Time
		expires *time.Time
		want    bool
	}{
		{"fresh at exact age boundary", domain.SnapshotFresh, &cutoff, nil, false},
		{"old by one tick", domain.SnapshotFresh, &tooOld, nil, true},
		{"fresh before expiry", domain.SnapshotFresh, &now, &beforeExpiry, false},
		{"expiry equality is stale", domain.SnapshotFresh, &now, &atExpiry, true},
		{"recent projection with elapsed expiry", domain.SnapshotFresh, &now, &past, true},
		{"no sync timestamp", domain.SnapshotFresh, nil, nil, true},
		{"stale status despite fresh clock", domain.SnapshotStale, &now, nil, true},
		{"unavailable status despite fresh clock", domain.SnapshotUnavailable, &now, nil, true},
		{"future sync retains existing wall clock behavior", domain.SnapshotFresh, &future, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			snapshot := &domain.AccountSnapshot{Dataset: dataset, Status: tc.status, LastSyncedAt: tc.synced, ExpiresAt: tc.expires}
			got := svc.needsRefresh([]*domain.AccountSnapshot{snapshot}, []domain.AccountDataset{dataset}, now, maxAge, domain.ConsistencyBounded)
			if got != tc.want || got == svc.freshness.snapshotFreshWithin(snapshot, now, maxAge) {
				t.Fatalf("refresh=%t, want %t", got, tc.want)
			}
		})
	}
}

func TestBoundedAggregationRefreshesExpiredProjectionWithoutExpandingScope(t *testing.T) {
	now := time.Now().UTC()
	expired, future := now.Add(-time.Second), now.Add(time.Hour)
	expiredDataset := domain.AccountDataset("snaplink.identity")
	freshDataset := domain.AccountDataset("snaplink.permissions")
	otherDataset := domain.AccountDataset("aero-vault.tenants")
	account := bindingAccount(20, "tenant", "subject", "west-1")
	snaplink := &bindingConnector{source: connector.SourceSnaplink}
	vault := &bindingConnector{source: connector.SourceAeroVault}
	app := &bindingApplication{}
	freshSnaplink := freshnessSnapshot(connector.SourceSnaplink, freshDataset, now, &future)
	freshVault := freshnessSnapshot(connector.SourceAeroVault, otherDataset, now, &future)
	repo := &freshnessSnapshotsFixture{
		initial: []*domain.AccountSnapshot{
			freshnessSnapshot(connector.SourceSnaplink, expiredDataset, now, &expired), freshSnaplink, freshVault,
		},
		loaded: []*domain.AccountSnapshot{
			freshnessSnapshot(connector.SourceSnaplink, expiredDataset, now, &future), freshSnaplink, freshVault,
		},
	}
	svc := NewAggregationServiceWithAuthoritativeAccounts(freshnessAccountFixture{account: account}, &bindingLoader{account: account},
		repo, app, snaplink, vault)
	view, err := svc.GetMeOverview(t.Context(), AggregationInput{Consistency: domain.ConsistencyBounded,
		Datasets: []domain.AccountDataset{expiredDataset, freshDataset, otherDataset}})
	if err != nil || view.Partial || repo.reads != 2 {
		t.Fatalf("expired projection refresh = %+v, %v, reads=%d", view, err, repo.reads)
	}
	if snaplink.calls.Load() != 1 || vault.calls.Load() != 0 || app.calls.Load() != 1 {
		t.Fatalf("source calls: snaplink=%d, vault=%d, writes=%d", snaplink.calls.Load(), vault.calls.Load(), app.calls.Load())
	}
	expectedDatasets := []domain.AccountDataset{expiredDataset, freshDataset}
	if !reflect.DeepEqual(snaplink.request().Datasets, expectedDatasets) ||
		!reflect.DeepEqual(app.request().RequestedDatasets, expectedDatasets) {
		t.Fatal("refresh changed requested per-source dataset coverage")
	}
}

func TestAggregationReloadsOnlyAfterAConnectorAttempt(t *testing.T) {
	now := time.Now().UTC()
	expired, future := now.Add(-time.Second), now.Add(time.Hour)
	account := bindingAccount(20, "tenant", "subject", "west-1")
	dataset := domain.AccountDataset("aero-vault.tenants")
	for _, tc := range []struct {
		name       string
		mode       domain.ConsistencyMode
		expires    *time.Time
		configured bool
		bindErr    error
		sourceErr  error
		wantCalls  int32
		wantReads  int
		wantError  string
	}{
		{name: "eventual expired stays local", mode: domain.ConsistencyEventual, expires: &expired, configured: true, wantReads: 1},
		{name: "bounded fresh stays local", mode: domain.ConsistencyBounded, expires: &future, configured: true, wantReads: 1},
		{name: "bounded unavailable connector", mode: domain.ConsistencyBounded, expires: &expired, wantReads: 1},
		{name: "bounded binding rejection is local", mode: domain.ConsistencyBounded, expires: &expired, configured: true,
			bindErr: errors.New("account no longer available"), wantReads: 1, wantError: "source.target_binding_invalid"},
		{name: "strong still attempts fresh source", mode: domain.ConsistencyStrong, expires: &future, configured: true, wantCalls: 1, wantReads: 2},
		{name: "failed source attempt still reloads", mode: domain.ConsistencyBounded, expires: &expired, configured: true,
			sourceErr: errors.New("fixture source outage"), wantCalls: 1, wantReads: 2, wantError: "source.unavailable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := &freshnessSnapshotsFixture{
				initial: []*domain.AccountSnapshot{freshnessSnapshot(connector.SourceAeroVault, dataset, now, tc.expires)},
				loaded:  []*domain.AccountSnapshot{freshnessSnapshot(connector.SourceAeroVault, dataset, now, tc.expires)},
			}
			client := &bindingConnector{source: connector.SourceAeroVault, err: tc.sourceErr}
			var connectors []connector.Connector
			if tc.configured {
				connectors = append(connectors, client)
			}
			svc := NewAggregationServiceWithAuthoritativeAccounts(freshnessAccountFixture{account: account},
				&bindingLoader{account: account, err: tc.bindErr}, repo, &bindingApplication{}, connectors...)
			view, err := svc.GetMeOverview(t.Context(), AggregationInput{Consistency: tc.mode, Datasets: []domain.AccountDataset{dataset}})
			if err != nil {
				t.Fatal(err)
			}
			if repo.reads != tc.wantReads || client.calls.Load() != tc.wantCalls || view.SourceErrors["aero-vault"] != tc.wantError {
				t.Fatalf("projection reads=%d source calls=%d errors=%v", repo.reads, client.calls.Load(), view.SourceErrors)
			}
			if tc.expires == &expired && view.Snapshots[0].Status != domain.SnapshotStale {
				t.Fatal("expired local projection was not surfaced as stale")
			}
		})
	}
}

func TestBoundedAggregationDeniedAccountNeverReadsOrRefreshes(t *testing.T) {
	denied := errors.New("account access was not granted")
	client := &bindingConnector{source: connector.SourceSnaplink}
	repo := &freshnessSnapshotsFixture{}
	svc := NewAggregationService(freshnessAccountFixture{err: denied}, repo, nil, client)
	view, err := svc.GetMeOverview(t.Context(), AggregationInput{
		Consistency: domain.ConsistencyBounded, Datasets: []domain.AccountDataset{"snaplink.identity"},
	})
	if !errors.Is(err, denied) || view != nil || repo.reads != 0 || client.calls.Load() != 0 {
		t.Fatalf("denied aggregate reached data: %+v, %v, reads=%d, calls=%d", view, err, repo.reads, client.calls.Load())
	}
}
