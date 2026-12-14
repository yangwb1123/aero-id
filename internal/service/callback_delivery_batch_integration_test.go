//go:build integration

package service

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/aero/aero-id/internal/domain"
	"github.com/aero/aero-id/internal/pkg/idgen"
	"github.com/aero/aero-id/internal/repository"
	"github.com/aero/aero-id/internal/repository/testpg"
)

func TestCallbackDeliveryPostgresBatchClaimRetainsScopeAndFences(t *testing.T) {
	db := testpg.Start(t)
	testpg.Migrate(t, db, filepath.Join(testpg.RepoRoot(t), "migrations"))
	ledger := repository.NewAuditLedgerRepository(db, repository.AuditLedgerConfig{SigningKey: deadLetterWorklistTestKey})
	repo := repository.NewCallbackRepository(db, ledger)
	items := seedCallbackBatchClaimDeliveries(t, repo)
	trace := &deadLetterWorklistTrace{Interface: logger.Default.LogMode(logger.Silent)}
	claimRepo := repository.NewCallbackRepository(db.Session(&gorm.Session{Logger: trace}), ledger)
	claimed, err := claimRepo.FetchDueDeliveries(t.Context(), len(items), "batch-worker", time.Minute)
	if err != nil || len(claimed) != 50 {
		t.Fatalf("batch claim = %d deliveries, %v", len(claimed), err)
	}
	for i, result := range claimed {
		want := items[i]
		if result.ID != want.ID || result.SubscriptionID != want.SubscriptionID || result.TenantID != want.TenantID ||
			result.OwnerUID != want.OwnerUID || result.Endpoint != want.Endpoint || result.SecretCiphertext != want.SecretCiphertext {
			t.Fatalf("row %d: batched delivery did not preserve its parent or due order", i)
		}
		if result.Status != "delivering" || result.LeaseOwner != "batch-worker" || result.LeaseGeneration != 1 || result.LeaseUntil == nil {
			t.Fatalf("row %d: batched delivery did not advance the lease", i)
		}
	}
	assertCallbackBatchSQL(t, trace)
	assertCallbackBatchRollback(t, db, repo, items[50:])
}

func seedCallbackBatchClaimDeliveries(t *testing.T, repo repository.CallbackRepository) []*domain.CallbackDelivery {
	t.Helper()
	parents := []*domain.CallbackSubscription{
		{Enabled: true, Verified: true, OwnerUID: "owner-1", TenantID: "tenant-1", Endpoint: "https://receiver-1.example",
			EventTypes: []string{"test.claim"}, SecretCiphertext: "fake-ciphertext-1"},
		{Enabled: true, Verified: true, OwnerUID: "owner-2", TenantID: "tenant-2", Endpoint: "https://receiver-2.example",
			EventTypes: []string{"test.claim"}, SecretCiphertext: "fake-ciphertext-2"},
	}
	for _, parent := range parents {
		if err := repo.CreateSubscription(t.Context(), parent); err != nil {
			t.Fatal(err)
		}
	}
	start := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	items := make([]*domain.CallbackDelivery, 52)
	for i := range items {
		parent := parents[i%len(parents)]
		item := &domain.CallbackDelivery{
			SubscriptionID: parent.ID, EventID: idgen.NewID(), Action: "test.claim",
			OwnerUID: parent.OwnerUID, TenantID: parent.TenantID, Endpoint: parent.Endpoint, SecretCiphertext: parent.SecretCiphertext,
			NextAttemptAt: start.Add(time.Duration(i) * time.Second),
		}
		if err := repo.EnqueueDelivery(t.Context(), item); err != nil {
			t.Fatal(err)
		}
		items[i] = item
	}
	return items
}

func assertCallbackBatchSQL(t *testing.T, trace *deadLetterWorklistTrace) {
	t.Helper()
	if len(trace.statements) != 2 {
		t.Fatalf("claim touched the database with %d statements, want 2", len(trace.statements))
	}
	queries := strings.Join(trace.statements, "\n")
	if !strings.Contains(queries, `for update of "d" skip locked`) || strings.Count(queries, `update "callback_deliveries"`) != 1 {
		t.Fatal("claim did not keep skip-locked selection and one batch update")
	}
}

func assertCallbackBatchRollback(t *testing.T, db *gorm.DB, repo repository.CallbackRepository, pending []*domain.CallbackDelivery) {
	t.Helper()
	if err := db.Exec(`CREATE FUNCTION reject_callback_batch_claim() RETURNS trigger LANGUAGE plpgsql AS $$
	  BEGIN IF NEW.action = 'test.reject' THEN RAISE EXCEPTION 'fixture rejects lease'; END IF; RETURN NEW; END $$;
	  CREATE TRIGGER reject_callback_batch_claim BEFORE UPDATE OF lease_generation ON callback_deliveries
	    FOR EACH ROW EXECUTE FUNCTION reject_callback_batch_claim()`).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("UPDATE callback_deliveries SET action = 'test.reject' WHERE id = ?", pending[1].ID).Error; err != nil {
		t.Fatal(err)
	}
	claimed, err := repo.FetchDueDeliveries(t.Context(), 2, "rejected-worker", time.Minute)
	if err == nil || len(claimed) != 0 {
		t.Fatalf("rejected claim = %d deliveries, %v", len(claimed), err)
	}
	for _, target := range pending {
		row, err := repo.GetDelivery(t.Context(), target.ID)
		if err != nil || row.Status != "pending" || row.LeaseGeneration != 0 || row.LeaseOwner != "" {
			t.Fatalf("batch rejection did not roll back lease for %s: %v", target.ID, err)
		}
	}
}
