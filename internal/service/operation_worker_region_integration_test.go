//go:build integration

package service

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/aero/aero-id/internal/domain"
	"github.com/aero/aero-id/internal/repository"
)

func TestOperationRegionalWorkerPostgresAdmission(t *testing.T) {
	h := startStandaloneHarness(t)
	db, ledger := h.db, h.repo
	repo := repository.NewOperationRepository(db, ledger)
	regional, ok := repo.(repository.OperationRegionalWorkerRepository)
	if !ok {
		t.Fatal("production operation repository is missing regional worker lists")
	}
	local := seedRegionalWorkerAccount(t, db, ledger, "local-ready", "local", true)
	remote := seedRegionalWorkerAccount(t, db, ledger, "remote", "other", true)
	stale := seedRegionalWorkerAccount(t, db, ledger, "stale-epoch", "local", true)
	regionalWorkerSQL(t, db, "UPDATE region_directory SET fenced_epoch = fenced_epoch + 1 WHERE account_id = ?", stale.ID)
	noDirectory := seedRegionalWorkerAccount(t, db, ledger, "missing-directory", "local", false)
	wrongDirectory := seedRegionalWorkerAccount(t, db, ledger, "wrong-directory-tenant", "local", false)
	if err := repository.NewRegionDirectoryRepository(db, ledger).EnsureDirectory(t.Context(), "another-tenant", wrongDirectory.ID, "local", "v1"); err != nil {
		t.Fatal(err)
	}
	erased := seedRegionalWorkerAccount(t, db, ledger, "erased", "local", true)
	regionalWorkerSQL(t, db, "UPDATE accounts SET status = 'erased' WHERE id = ?", erased.ID)

	for _, lane := range []struct {
		name    string
		start   int
		status  domain.OperationStatus
		step    domain.OperationStepStatus
		legacy  func(context.Context, int) ([]domain.ID, error)
		regions func(context.Context, int, string) ([]domain.ID, error)
	}{
		{"forward", 1000, domain.OperationWaiting, domain.StepPending, repo.ListRunnable, regional.ListRunnableForRegion},
		{"reconcile", 2000, domain.OperationUnknown, domain.StepUnknown, repo.ListReconcileRunnable, regional.ListReconcileRunnableForRegion},
	} {
		t.Run(lane.name, func(t *testing.T) {
			seed := func(offset int, account *domain.Account, tenant, region string) *domain.Operation {
				t.Helper()
				return seedRegionalWorkerOperation(t, repo, lane.start+offset, account, tenant, region, lane.status, lane.step)
			}
			var prefix []domain.ID
			for offset := range 16 {
				prefix = append(prefix, seed(offset, remote, remote.TenantID, remote.HomeRegion).ID)
				seed(16+offset, stale, stale.TenantID, "local")
			}
			seed(32, local, "another-tenant", "local")
			seed(33, remote, remote.TenantID, "local")
			seed(34, local, local.TenantID, "other")
			seed(35, noDirectory, noDirectory.TenantID, "local")
			seed(37, wrongDirectory, wrongDirectory.TenantID, "local")
			recentlyBlocked := seed(36, local, local.TenantID, "local")
			regionalWorkerSQL(t, db, "UPDATE operations SET error_code = 'operation.authorization_denied', updated_at = now() WHERE id = ?", recentlyBlocked.ID)

			// Insert the latest operation first so the list must order by ID.
			latest := seed(42, local, local.TenantID, "local")
			first := seed(40, local, local.TenantID, "local")
			erasedOperation := seed(41, erased, erased.TenantID, "local")
			legacy, err := lane.legacy(t.Context(), 16)
			if err != nil || !slices.Equal(legacy, prefix) {
				t.Fatalf("legacy batch = %v/%v, want the 16 older remote jobs", legacy, err)
			}
			assertRegionalWorkerIDs(t, lane.regions, 0, "local", first.ID, erasedOperation.ID, latest.ID)
			assertRegionalWorkerIDs(t, lane.regions, 1, "local", first.ID)
			assertRegionalWorkerIDs(t, lane.regions, 0, "")
		})
	}

	// Directory assignments alone carry no authority without the epoch row.
	regionalWorkerSQL(t, db, "DELETE FROM region_epochs WHERE region = 'local'")
	assertRegionalWorkerIDs(t, regional.ListRunnableForRegion, 16, "local")
	assertRegionalWorkerIDs(t, regional.ListReconcileRunnableForRegion, 16, "local")
}

func regionalWorkerSQL(t *testing.T, db *gorm.DB, query string, args ...any) {
	t.Helper()
	if err := db.WithContext(t.Context()).Exec(query, args...).Error; err != nil {
		t.Fatal(err)
	}
}

func seedRegionalWorkerAccount(t *testing.T, db *gorm.DB, ledger repository.FullAuditLedgerRepository,
	subject, region string, directory bool) *domain.Account {
	t.Helper()
	account, err := repository.NewAccountRepository(db, ledger).EnsureByIdentity(t.Context(), "tenant", "snaplink", subject, subject, region)
	if err != nil {
		t.Fatal(err)
	}
	if directory {
		if err := repository.NewRegionDirectoryRepository(db, ledger).EnsureDirectory(t.Context(), account.TenantID, account.ID, region, "v1"); err != nil {
			t.Fatal(err)
		}
	}
	return account
}

func seedRegionalWorkerOperation(t *testing.T, repo repository.OperationRepository, sequence int, account *domain.Account,
	tenant, region string, status domain.OperationStatus, stepStatus domain.OperationStepStatus) *domain.Operation {
	t.Helper()
	id := uuid.MustParse(fmt.Sprintf("00000000-0000-7000-8000-%012x", sequence))
	operation := &domain.Operation{ID: id, AccountID: account.ID, ActorUID: "actor", TenantID: tenant,
		HomeRegion: region, OperationType: "sync", IdempotencyKey: id.String(), Status: status,
		Steps: []*domain.OperationStep{{StepKey: "first", Source: "aero-vault", Action: "summary", Status: stepStatus}}}
	if err := repo.Create(t.Context(), operation); err != nil {
		t.Fatal(err)
	}
	return operation
}

func assertRegionalWorkerIDs(t *testing.T, list func(context.Context, int, string) ([]domain.ID, error),
	limit int, region string, want ...domain.ID) {
	t.Helper()
	got, err := list(t.Context(), limit, region)
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("regional list %q limit %d = %v/%v, want %v", region, limit, got, err, want)
	}
}
