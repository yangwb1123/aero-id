package service

import (
	"context"
	"net/http"
	"testing"
	"time"

	"google.golang.org/grpc/codes"

	"github.com/aero/aero-id/internal/domain"
)

type syncDrainRepo struct {
	*syncGateRepo
	afterRead, afterClaim  func()
	reads, claims, creates int
}

func (r *syncDrainRepo) Get(ctx context.Context, id domain.ID) (*domain.SyncJob, error) {
	r.reads++
	if r.afterRead != nil {
		r.afterRead()
	}
	return r.syncGateRepo.Get(ctx, id)
}

func (r *syncDrainRepo) Create(_ context.Context, job *domain.SyncJob) error {
	r.creates++
	r.SeedJob(job)
	return nil
}

func (r *syncDrainRepo) Claim(context.Context, domain.ID, string, time.Duration) (*domain.SyncJob, error) {
	return r.claim("execute")
}

func (r *syncDrainRepo) ClaimUnknown(context.Context, domain.ID, string, time.Duration) (*domain.SyncJob, error) {
	return r.claim("reconcile")
}

func (r *syncDrainRepo) claim(kind string) (*domain.SyncJob, error) {
	r.claims++
	job := armSyncGateJob(r.job, kind)
	if r.afterClaim != nil {
		r.afterClaim()
	}
	return job, nil
}

func TestSyncInlineDrainRejectsNewAttemptsAndKeepsReadAndCreate(t *testing.T) {
	svc, job, base, source, _, _ := syncExecutionFixture(t, domain.SyncJobSync)
	repo := &syncDrainRepo{syncGateRepo: base}
	svc.repo = repo
	ctx := fingerprintContext(t, "console")
	svc.BeginDrain()
	svc.BeginDrain()
	_, err := svc.Run(ctx, job.ID, "fixture")
	assertSyncDraining(t, err)
	_, err = svc.Reconcile(ctx, job.ID, "fixture")
	assertSyncDraining(t, err)
	if repo.reads != 0 || repo.claims != 0 || source.summaries.Load() != 0 {
		t.Fatalf("draining commands attempted work: reads=%d claims=%d remote=%d", repo.reads, repo.claims, source.summaries.Load())
	}
	if got, err := svc.Get(ctx, job.ID); err != nil || got.Status != job.Status {
		t.Fatalf("existing job during drain = %+v, %v", got, err)
	}
	input := SyncJobInput{AccountID: job.AccountID, JobType: domain.SyncJobSync, IdempotencyKey: "during-drain",
		Datasets: []domain.AccountDataset{"snaplink.identity"}}
	if got, err := svc.Create(ctx, input); err != nil || got.Status != domain.SyncJobPending || repo.creates != 1 || repo.claims != 0 {
		t.Fatalf("queued job during drain = %+v, %v (creates=%d claims=%d)", got, err, repo.creates, repo.claims)
	}
}

func TestSyncInlineDrainAfterLookupPreventsClaim(t *testing.T) {
	for _, lane := range syncDrainLanes() {
		for _, jobType := range []domain.SyncJobType{domain.SyncJobSync, domain.SyncJobErase} {
			t.Run(lane.name+"/"+string(jobType), func(t *testing.T) {
				svc, job, base, source, _, _ := syncExecutionFixture(t, jobType)
				base.job.Status = lane.initialStatus
				if jobType == domain.SyncJobErase {
					base.job.Request = nil // The invalid historical row also has a dedicated claim path.
				}
				repo := &syncDrainRepo{syncGateRepo: base, afterRead: svc.BeginDrain}
				svc.repo = repo
				_, err := lane.run(svc, fingerprintContext(t, "console"), job.ID, "fixture")
				assertSyncDraining(t, err)
				if repo.reads != 1 || repo.claims != 0 || source.summaries.Load() != 0 || source.erases.Load() != 0 || source.queries.Load() != 0 {
					t.Fatalf("command took work after drain: reads=%d claims=%d", repo.reads, repo.claims)
				}
			})
		}
	}
}

func TestSyncInlineDrainAllowsAdmittedAttemptToSettle(t *testing.T) {
	for _, lane := range syncDrainLanes() {
		t.Run(lane.name, func(t *testing.T) {
			svc, job, base, source, _, _ := syncExecutionFixture(t, domain.SyncJobSync)
			base.job.Status = lane.initialStatus
			repo := &syncDrainRepo{syncGateRepo: base, afterClaim: svc.BeginDrain}
			svc.repo = repo
			got, err := lane.run(svc, fingerprintContext(t, "console"), job.ID, "fixture")
			if err != nil || got.Status != domain.SyncJobCompleted || base.job.Status != domain.SyncJobCompleted {
				t.Fatalf("admitted attempt did not settle: %+v, %v, stored status %s", got, err, base.job.Status)
			}
			if repo.claims != 1 || source.summaries.Load() != 1 {
				t.Fatalf("admitted attempt used %d claims and %d source calls", repo.claims, source.summaries.Load())
			}
		})
	}
}

type syncDrainLane struct {
	name          string
	initialStatus domain.SyncJobStatus
	run           func(*syncJobService, context.Context, domain.ID, string) (*domain.SyncJob, error)
}

func syncDrainLanes() []syncDrainLane {
	return []syncDrainLane{
		{"run", domain.SyncJobPending, (*syncJobService).Run},
		{"reconcile", domain.SyncJobUnknown, (*syncJobService).Reconcile},
	}
}

func assertSyncDraining(t *testing.T, err error) {
	t.Helper()
	if got := requireAppError(t, err); got.Code != "sync.draining" || got.HTTP != http.StatusServiceUnavailable || got.GRPC != codes.Unavailable {
		t.Fatalf("shutdown error = %+v, want sync.draining/503/Unavailable", got)
	}
}
