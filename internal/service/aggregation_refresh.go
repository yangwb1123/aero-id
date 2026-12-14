package service

import (
	"context"
	"sync"
	"time"

	"github.com/aero/aero-id/internal/connector"
	"github.com/aero/aero-id/internal/domain"
	apperr "github.com/aero/aero-id/internal/pkg/errors"
	"github.com/aero/aero-id/internal/repository"
)

type aggregationSourceRefresh uint8

const (
	aggregationRefreshSkipped aggregationSourceRefresh = iota
	aggregationRefreshCalled
	aggregationRefreshFollowed
)

type aggregationRefresh struct {
	called   bool
	followed []connector.Source
}

func (s *aggregationService) refresh(ctx context.Context, account *domain.Account,
	datasets []domain.AccountDataset, snapshots []*domain.AccountSnapshot, maxAge time.Duration,
	mode domain.ConsistencyMode, result *domain.AggregateOverview) aggregationRefresh {
	bySource := snapshotSources(snapshots)
	var wait sync.WaitGroup
	var mu sync.Mutex
	var refresh aggregationRefresh
	for source, client := range s.connectors {
		requested := datasetsForSource(datasets, string(source))
		if len(requested) == 0 || !s.needsRefresh(bySource[source], requested, result.GeneratedAt, maxAge, mode) {
			continue
		}
		wait.Go(func() {
			outcome := s.refreshSource(ctx, account, source, client, requested, mode, result, &mu)
			mu.Lock()
			defer mu.Unlock()
			switch outcome {
			case aggregationRefreshCalled:
				refresh.called = true
			case aggregationRefreshFollowed:
				refresh.followed = append(refresh.followed, source)
			}
		})
	}
	wait.Wait()
	return refresh
}

func (s *aggregationService) reloadAfterRefresh(ctx context.Context, result *domain.AggregateOverview,
	datasets []domain.AccountDataset, refresh aggregationRefresh) error {
	if !refresh.called && len(refresh.followed) == 0 {
		return nil
	}
	reloaded := false
	if len(refresh.followed) > 0 {
		defer func() {
			s.observeBoundedRefreshFollowers(refresh.followed, result.SourceErrors, reloaded && ctx.Err() == nil)
		}()
	}
	// An already canceled follower can still describe its original local read.
	// A caller that contacted a source retains the existing reload semantics.
	if ctx.Err() == nil || refresh.called {
		fresh, err := s.snapshots.ListSnapshots(ctx, result.Account.ID, datasets)
		if err == nil {
			result.Snapshots = fresh
			reloaded = true
			return nil
		}
		if refresh.called {
			return apperr.Internal("aggregation.snapshot_reload_failed", "failed to reload account projections").Wrap(err)
		}
	}
	for _, source := range refresh.followed {
		result.SourceErrors[string(source)] = boundedRefreshUnconfirmed
	}
	return nil
}

func (s *aggregationService) refreshSource(ctx context.Context, account *domain.Account, source connector.Source,
	client connector.Connector, requested []domain.AccountDataset, mode domain.ConsistencyMode,
	result *domain.AggregateOverview, mu *sync.Mutex) aggregationSourceRefresh {
	request, code := s.aggregationSummaryRequest(ctx, account, source, requested)
	if code != "" {
		setAggregationSourceError(result, mu, source, code)
		return aggregationRefreshSkipped
	}
	key, scoped := boundedSummaryKeyFor(ctx, mode, source, request)
	var flight *boundedSummaryFlight
	var leader bool
	if scoped {
		flight, leader = s.boundedRefreshes.join(key)
		if flight == nil {
			s.observeBoundedRefresh(source, "capacity_bypassed")
		} else if leader {
			s.observeBoundedRefresh(source, "leader")
		}
	}
	if flight != nil && !leader {
		if !flight.wait(ctx, boundedRefreshWait) {
			setAggregationSourceError(result, mu, source, boundedRefreshUnconfirmed)
		}
		return aggregationRefreshFollowed
	}
	confirmed := false
	if flight != nil {
		defer func() { s.boundedRefreshes.finish(key, flight, confirmed && ctx.Err() == nil) }()
	}
	confirmed = s.applySourceRefresh(ctx, source, client, request, requested, result, mu)
	return aggregationRefreshCalled
}

func (s *aggregationService) aggregationSummaryRequest(ctx context.Context, account *domain.Account, source connector.Source,
	requested []domain.AccountDataset) (connector.SummaryRequest, string) {
	var (
		request connector.SummaryRequest
		err     error
	)
	if account == nil {
		return request, "source.target_binding_invalid"
	}
	if source == connector.SourceAeroIM || source == connector.SourceAeroVault {
		if s.authoritativeAccounts == nil {
			return request, "source.target_binding_unavailable"
		}
		request, err = connector.NewTrustedSummaryRequest(ctx, s.authoritativeAccounts,
			connector.TrustedSummaryRequestInput{Source: source, TenantID: account.TenantID, AccountID: account.ID,
				ActorUID: actorFromContext(ctx), RequestID: RequestIDFrom(ctx), Datasets: requested})
	} else {
		request, err = compatibilitySummaryRequest(source, account, actorFromContext(ctx), account.TenantID,
			RequestIDFrom(ctx), "", requested, false)
	}
	if err != nil {
		return request, "source.target_binding_invalid"
	}
	return request, ""
}

func (s *aggregationService) applySourceRefresh(ctx context.Context, source connector.Source,
	client connector.Connector, request connector.SummaryRequest, requested []domain.AccountDataset,
	result *domain.AggregateOverview, mu *sync.Mutex) bool {
	summary, err := client.Summary(ctx, request)
	if err != nil {
		setAggregationSourceError(result, mu, source, sourceErrorCode(err))
		return false
	}
	if summary == nil {
		setAggregationSourceError(result, mu, source, "source.empty_summary")
		return false
	}
	outcome, err := s.persistSummary(ctx, request.AccountID, source, requested, summary)
	if err != nil {
		setAggregationSourceError(result, mu, source, "projection.write_failed")
		return false
	}
	if !summaryIsComplete(summary) {
		setAggregationSourceError(result, mu, source, "source.summary_incomplete")
		return false
	}
	return outcome == domain.SummaryApplied
}

func sourceErrorCode(err error) string {
	if remote, ok := connector.IsRemote(err); ok && remote.Code != "" {
		return remote.Code
	}
	return "source.unavailable"
}

func setAggregationSourceError(result *domain.AggregateOverview, mu *sync.Mutex, source connector.Source, code string) {
	mu.Lock()
	defer mu.Unlock()
	result.SourceErrors[string(source)] = code
}

func (s *aggregationService) persistSummary(ctx context.Context, accountID domain.ID, source connector.Source,
	requested []domain.AccountDataset, summary *connector.Summary) (domain.SummaryApplyOutcome, error) {
	if s.application == nil {
		return "", repository.ErrSummaryApplicationUnavailable
	}
	result, err := s.application.ApplySummary(ctx, domain.SummaryApplicationRequest{
		AccountID: accountID, Source: string(source), SourceRegion: summary.SourceRegion, Version: summary.Version,
		RequestedDatasets: append([]domain.AccountDataset(nil), requested...), Coverage: summary.Coverage,
		Complete: summary.Complete, SkippedDatasets: append([]string(nil), summary.SkippedDatasets...),
		Snapshots: summary.Snapshots, Sources: summary.Sources, Memberships: summary.Memberships,
	})
	return result.Outcome, err
}
