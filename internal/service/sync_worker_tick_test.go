package service

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/aero/aero-id/internal/domain"
	"github.com/aero/aero-id/internal/pkg/idgen"
	"github.com/aero/aero-id/internal/repository"
)

type syncWorkerTickRepo struct {
	*minimalSyncJobRepo
	repository.SyncJobRecoveryRepository
	t           *testing.T
	pending     []error
	recoverable []error
	trace       []string
	failFinish  string
	afterFinish func(string)
}

func (r *syncWorkerTickRepo) ClaimNext(_ context.Context, worker string, lease time.Duration) (*domain.SyncJob, error) {
	if worker != "sync-worker" || lease != syncLeaseDuration {
		r.t.Fatalf("pending claim = %q/%s", worker, lease)
	}
	return r.claim(&r.pending, "execute")
}

func (r *syncWorkerTickRepo) ClaimUnknownNext(_ context.Context, worker string, lease time.Duration) (*domain.SyncJob, error) {
	if worker != "sync-reconciler" || lease != syncLeaseDuration {
		r.t.Fatalf("recovery claim = %q/%s", worker, lease)
	}
	return r.claim(&r.recoverable, "reconcile")
}

func (r *syncWorkerTickRepo) claim(queue *[]error, leaseKind string) (*domain.SyncJob, error) {
	r.trace = append(r.trace, leaseKind+" claim")
	if len(*queue) == 0 {
		return nil, gorm.ErrRecordNotFound
	}
	err := (*queue)[0]
	*queue = (*queue)[1:]
	if err != nil {
		return nil, err
	}
	job := &domain.SyncJob{ID: idgen.NewID(), AccountID: idgen.NewID(), ActorUID: "actor", TenantID: "tenant",
		JobType: domain.SyncJobSync, Status: domain.SyncJobRunning, LeaseOwner: "lease", LeaseKind: leaseKind,
		Request: map[string]any{"datasets": []domain.AccountDataset{"snaplink.identity"}}}
	r.SeedJob(job)
	return job, nil
}

func (r *syncWorkerTickRepo) ListSummaryReplays(_ context.Context, id domain.ID) ([]repository.SummaryReplay, error) {
	job := r.finished[id]
	return []repository.SummaryReplay{{JobID: job.ID, State: "resolved", Source: "snaplink",
		Request: domain.SummaryApplicationRequest{AccountID: job.AccountID, Source: "snaplink",
			RequestedDatasets: []domain.AccountDataset{"snaplink.identity"}}}}, nil
}

func (r *syncWorkerTickRepo) Finish(ctx context.Context, id domain.ID, worker string,
	status domain.SyncJobStatus, code, message string, result map[string]any) error {
	lane := r.finished[id].LeaseKind
	r.trace = append(r.trace, lane+" finish")
	if lane == r.failFinish {
		return errors.New("fixture finish failed")
	}
	if r.afterFinish != nil {
		r.afterFinish(lane)
	}
	return r.minimalSyncJobRepo.Finish(ctx, id, worker, status, code, message, result)
}

func syncWorkerTickService(repo *syncWorkerTickRepo) *syncJobService {
	return &syncJobService{repo: repo, accountRepo: syncFixtureAccount{region: "local"},
		executionPermission: allowAllPermissions{}, region: "local"}
}

func TestSyncWorkerTickAlternatesFourClaimsPerLane(t *testing.T) {
	repo := &syncWorkerTickRepo{t: t, minimalSyncJobRepo: &minimalSyncJobRepo{}, pending: make([]error, 5), recoverable: make([]error, 5)}
	svc := syncWorkerTickService(repo)
	svc.runSyncWorkerTick(t.Context())
	var want []string
	for range 4 {
		want = append(want, "execute claim", "execute finish", "reconcile claim", "reconcile finish")
	}
	if !slices.Equal(repo.trace, want) || len(repo.pending) != 1 || len(repo.recoverable) != 1 {
		t.Fatalf("worker tick = %v, want %v with one job left in each lane", repo.trace, want)
	}
}

func TestSyncWorkerTickContinuesOtherLaneAfterExhaustionOrError(t *testing.T) {
	for _, tc := range []struct {
		name        string
		pending     []error
		recoverable []error
		failFinish  string
		want        []string
	}{
		{"pending empty", []error{gorm.ErrRecordNotFound, nil}, []error{nil, nil}, "",
			[]string{"execute claim", "reconcile claim", "reconcile finish", "reconcile claim", "reconcile finish", "reconcile claim"}},
		{"recovery empty", []error{nil, nil}, []error{gorm.ErrRecordNotFound, nil}, "",
			[]string{"execute claim", "execute finish", "reconcile claim", "execute claim", "execute finish", "execute claim"}},
		{"pending claim error", []error{errors.New("claim failed"), nil}, []error{nil}, "",
			[]string{"execute claim", "reconcile claim", "reconcile finish", "reconcile claim"}},
		{"recovery claim error", []error{nil, nil}, []error{repository.ErrSyncJobUnknown, nil}, "",
			[]string{"execute claim", "execute finish", "reconcile claim", "execute claim", "execute finish", "execute claim"}},
		{"pending finish error", []error{nil, nil}, []error{nil}, "execute",
			[]string{"execute claim", "execute finish", "reconcile claim", "reconcile finish", "reconcile claim"}},
		{"recovery finish error", []error{nil, nil}, []error{nil, nil}, "reconcile",
			[]string{"execute claim", "execute finish", "reconcile claim", "reconcile finish", "execute claim", "execute finish", "execute claim"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := &syncWorkerTickRepo{t: t, minimalSyncJobRepo: &minimalSyncJobRepo{},
				pending: tc.pending, recoverable: tc.recoverable, failFinish: tc.failFinish}
			syncWorkerTickService(repo).runSyncWorkerTick(t.Context())
			if !slices.Equal(repo.trace, tc.want) {
				t.Fatalf("worker tick = %v, want %v", repo.trace, tc.want)
			}
		})
	}
}

func TestSyncWorkerTickContinuesAfterExpiringPendingClaim(t *testing.T) {
	expired := fmt.Errorf("expired claim committed: %w", repository.ErrSyncJobUnknown)
	repo := &syncWorkerTickRepo{t: t, minimalSyncJobRepo: &minimalSyncJobRepo{},
		pending: []error{expired, nil, nil, nil, nil}, recoverable: []error{nil, nil, nil, nil}}
	syncWorkerTickService(repo).runSyncWorkerTick(t.Context())
	want := []string{"execute claim", "reconcile claim", "reconcile finish"}
	for range 3 {
		want = append(want, "execute claim", "execute finish", "reconcile claim", "reconcile finish")
	}
	if !slices.Equal(repo.trace, want) || len(repo.pending) != 1 {
		t.Fatalf("expiry tick = %v, want %v with one pending job left", repo.trace, want)
	}
}

func TestSyncWorkerTickStopsOnCancellationBetweenLanes(t *testing.T) {
	for _, lane := range []string{"execute", "reconcile"} {
		t.Run(lane, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			repo := &syncWorkerTickRepo{t: t, minimalSyncJobRepo: &minimalSyncJobRepo{},
				pending: make([]error, 2), recoverable: make([]error, 2), afterFinish: func(finished string) {
					if finished == lane {
						cancel()
					}
				}}
			syncWorkerTickService(repo).runSyncWorkerTick(ctx)
			want := []string{"execute claim", "execute finish"}
			if lane == "reconcile" {
				want = append(want, "reconcile claim", "reconcile finish")
			}
			if !slices.Equal(repo.trace, want) {
				t.Fatalf("canceled tick = %v, want %v", repo.trace, want)
			}
		})
	}
}
