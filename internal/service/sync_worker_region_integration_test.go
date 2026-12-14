//go:build integration

package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/aero/aero-id/internal/domain"
	"github.com/aero/aero-id/internal/pkg/idgen"
	"github.com/aero/aero-id/internal/repository"
	"gorm.io/gorm"
)

func TestSyncRegionalWorkerPostgresAdmission(t *testing.T) {
	h := startStandaloneHarness(t)
	repo := repository.NewSyncJobRepository(h.db, h.repo)
	regional := repo.(repository.RegionalSyncJobWorkerRepository)
	for _, lane := range []struct {
		name, leaseKind string
		status          domain.SyncJobStatus
		claim           func(context.Context, string, time.Duration, string) (*domain.SyncJob, error)
	}{
		{"pending", "execute", domain.SyncJobPending, regional.ClaimNextForRegion},
		{"recovery", "reconcile", domain.SyncJobUnknown, regional.ClaimUnknownNextForRegion},
	} {
		t.Run(lane.name, func(t *testing.T) {
			region := "sync-" + lane.name
			stale := seedStaleSyncWorkerAccount(t, h, region)
			current := seedRegionalWorkerAccount(t, h.db, h.repo, region+"-current", region, true)
			regionalWorkerSQL(t, h.db, "UPDATE region_directory SET fenced_epoch = 1 WHERE account_id = ?", current.ID)
			oldest := time.Unix(1700000000, 0).UTC()
			var staleJobs []domain.ID
			for offset := range syncWorkerClaimsPerLane + 1 {
				staleJobs = append(staleJobs, seedRegionalSyncJob(t, h.db, repo, stale, lane.status, oldest.Add(time.Duration(offset)*time.Second)))
			}
			want := seedRegionalSyncJob(t, h.db, repo, current, lane.status, oldest.Add(time.Hour))
			got, err := lane.claim(t.Context(), "sync-worker-fixture", time.Minute, region)
			if err != nil || got == nil || got.ID != want || got.LeaseKind != lane.leaseKind || got.Attempt != 1 {
				t.Fatalf("regional %s claim = %+v, %v, want current job %s with %s lease", lane.name, got, err, want, lane.leaseKind)
			}
			if err := repo.(repository.SyncJobExecutionRepository).CheckExecutionLease(t.Context(), got, region, false); err != nil {
				t.Fatalf("claimed current job did not pass the execution guard: %v", err)
			}
			for _, id := range staleJobs {
				job, err := repo.Get(t.Context(), id)
				if err != nil || job.Status != lane.status || job.Attempt != 0 || job.LeaseOwner != "" {
					t.Fatalf("stale job %s changed during admission: %+v, %v", id, job, err)
				}
			}
		})
	}
	t.Run("expired execution remains auditable", func(t *testing.T) {
		assertRegionalSyncExpiredLease(t, h, repo, regional)
	})
}

func seedStaleSyncWorkerAccount(t *testing.T, h *standaloneHarness, region string) *domain.Account {
	t.Helper()
	account := seedRegionalWorkerAccount(t, h.db, h.repo, region+"-stale", region, true)
	regionalWorkerSQL(t, h.db, "UPDATE region_epochs SET epoch = 1 WHERE region = ?", region)
	return account
}

func seedRegionalSyncJob(t *testing.T, db *gorm.DB, repo repository.SyncJobRepository, account *domain.Account,
	status domain.SyncJobStatus, createdAt time.Time) domain.ID {
	t.Helper()
	id := idgen.NewID()
	job := &domain.SyncJob{
		ID: id, AccountID: account.ID, ActorUID: account.CanonicalUID, TenantID: account.TenantID,
		JobType: domain.SyncJobSync, Status: status, IdempotencyKey: id.String(), CreatedAt: createdAt,
	}
	if err := repo.Create(t.Context(), job); err != nil {
		t.Fatal(err)
	}
	// Recovery orders by the last update, which Create intentionally sets to now.
	regionalWorkerSQL(t, db, "UPDATE sync_jobs SET updated_at = ? WHERE id = ?", createdAt, id)
	return id
}

func assertRegionalSyncExpiredLease(t *testing.T, h *standaloneHarness, repo repository.SyncJobRepository,
	regional repository.RegionalSyncJobWorkerRepository) {
	t.Helper()
	const region = "sync-expiry"
	account := seedStaleSyncWorkerAccount(t, h, region)
	id := seedRegionalSyncJob(t, h.db, repo, account, domain.SyncJobRunning, time.Unix(1700000000, 0).UTC())
	regionalWorkerSQL(t, h.db, `UPDATE sync_jobs SET attempt = 1, lease_kind = 'execute', lease_owner = 'expired-fixture',
		lease_until = clock_timestamp() - interval '1 minute' WHERE id = ?`, id)
	if got, err := regional.ClaimNextForRegion(t.Context(), "sync-worker-fixture", time.Minute, region); got != nil || !errors.Is(err, repository.ErrSyncJobUnknown) {
		t.Fatalf("expired execution = %+v, %v, want committed unknown outcome", got, err)
	}
	job, err := repo.Get(t.Context(), id)
	if err != nil || job.Status != domain.SyncJobUnknown || job.ErrorCode != "sync.unknown_outcome" || job.Attempt != 1 || job.LeaseOwner != "" {
		t.Fatalf("expired execution row = %+v, %v", job, err)
	}
	if count := standaloneFactCount(t, h, idgen.Anchor("sync.execution.expired", account.TenantID, id.String(), "1")); count != 1 {
		t.Fatalf("expired execution audit count = %d, want 1", count)
	}
}
