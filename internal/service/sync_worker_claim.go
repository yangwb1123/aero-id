package service

import (
	"context"
	"errors"
	"time"

	"github.com/aero/aero-id/internal/domain"
	"github.com/aero/aero-id/internal/repository"
)

// Source calls are bounded at five minutes by the connector contract. Keep a
// finish/persistence margin in the durable job lease so a healthy worker is
// not reclaimed while recording the source outcome.
const (
	syncRemoteTimeout       = 5 * time.Minute
	syncLeaseDuration       = 6 * time.Minute
	syncWorkerClaimsPerLane = 4
)

// runSyncWorkerTick alternates pending work and recovery without starting
// overlapping jobs. An exhausted or failed lane stays closed for this tick.
func (s *syncJobService) runSyncWorkerTick(ctx context.Context) {
	pending, recovery := true, true
	for range syncWorkerClaimsPerLane {
		if ctx.Err() != nil || (!pending && !recovery) {
			return
		}
		if pending {
			pending = s.runNextSyncJob(ctx)
		}
		if ctx.Err() != nil {
			return
		}
		if recovery {
			recovery = s.runNextSyncRecovery(ctx)
		}
	}
}

func (s *syncJobService) runNextSyncJob(ctx context.Context) bool {
	job, err := s.claimNext(ctx, "sync-worker", syncLeaseDuration)
	if err != nil {
		// A committed expired execution consumed a pending claim attempt.
		return errors.Is(err, repository.ErrSyncJobUnknown)
	}
	_, err = s.execute(ctx, job)
	return err == nil || isSyncExecutionBlocked(err)
}

func (s *syncJobService) runNextSyncRecovery(ctx context.Context) bool {
	job, err := s.claimUnknownNext(ctx, "sync-reconciler", syncLeaseDuration)
	if err != nil {
		return false
	}
	_, err = s.reconcileClaimed(ctx, job)
	return err == nil || isSyncExecutionBlocked(err)
}

func syncRemoteContext(parent context.Context) (context.Context, context.CancelFunc) {
	if parent == nil {
		parent = context.Background()
	}
	return context.WithTimeout(parent, syncRemoteTimeout)
}

func (s *syncJobService) claimNext(ctx context.Context, worker string, lease time.Duration) (*domain.SyncJob, error) {
	if regional, ok := s.repo.(repository.RegionalSyncJobWorkerRepository); ok {
		return regional.ClaimNextForRegion(ctx, worker, lease, s.region)
	}
	return s.repo.ClaimNext(ctx, worker, lease)
}

func (s *syncJobService) claimUnknown(ctx context.Context, worker string, lease time.Duration) (*domain.SyncJob, error) {
	if regional, ok := s.repo.(repository.RegionalSyncJobWorkerRepository); ok {
		return regional.ClaimUnknownNextForRegion(ctx, worker, lease, s.region)
	}
	return s.repo.ClaimUnknownNext(ctx, worker, lease)
}

func (s *syncJobService) claimUnknownNext(ctx context.Context, worker string, lease time.Duration) (*domain.SyncJob, error) {
	return s.claimUnknown(ctx, worker, lease)
}

func syncRecoveryContext(ctx context.Context, worker string) context.Context {
	return repository.WithSyncJobWorker(ctx, worker)
}
