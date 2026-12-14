package service

import (
	"context"
	"errors"

	"github.com/aero/aero-id/internal/domain"
	apperr "github.com/aero/aero-id/internal/pkg/errors"
	"github.com/aero/aero-id/internal/repository"
)

func (s *syncJobService) writeSyncSummary(ctx context.Context, job *domain.SyncJob,
	request domain.SummaryApplicationRequest, digest string) (domain.SummaryApplyOutcome, error) {
	if !s.projectionVisibility {
		result, err := s.application.ApplySummary(ctx, request)
		return result.Outcome, err
	}
	return s.applyStoredSyncSummary(ctx, repository.SyncSummaryApplicationInput{Job: job, Source: request.Source,
		ExecutionAttempt: job.Attempt, RequestSHA256: digest, Region: s.region})
}

func (s *syncJobService) supportsStoredSyncSummary() bool {
	if s.projectionVisibility {
		_, ok := s.application.(repository.SyncSummaryApplication)
		return ok
	}
	_, ok := s.application.(repository.SummaryApplicationReconciler)
	return ok
}

func (s *syncJobService) reconcileStoredSyncSummary(ctx context.Context, job *domain.SyncJob,
	replay repository.SummaryReplay) (domain.SummaryApplyOutcome, error) {
	if s.projectionVisibility {
		return s.applyStoredSyncSummary(ctx, repository.SyncSummaryApplicationInput{Job: job, Source: replay.Source,
			ExecutionAttempt: replay.ExecutionAttempt, RequestSHA256: replay.RequestSHA256, Region: s.region, Recovering: true})
	}
	reconciler, ok := s.application.(repository.SummaryApplicationReconciler)
	if !ok {
		return "", repository.ErrSummaryApplicationUnavailable
	}
	result, err := reconciler.ReconcileSummary(ctx, replay.Request)
	return result.Outcome, err
}

func (s *syncJobService) applyStoredSyncSummary(ctx context.Context,
	input repository.SyncSummaryApplicationInput) (domain.SummaryApplyOutcome, error) {
	application, ok := s.application.(repository.SyncSummaryApplication)
	if !ok {
		return "", repository.ErrSummaryApplicationUnavailable
	}
	outcome, err := application.ApplySyncSummary(ctx, input)
	if errors.Is(err, repository.ErrSyncJobLeaseLost) {
		return "", apperr.Unavailable("sync.execution_lease_lost", "sync execution lease cannot be verified; query the original receipt")
	}
	if errors.Is(err, repository.ErrAccountErased) {
		return "", apperr.Forbidden("account.erased", "account is erased")
	}
	return outcome, err
}
