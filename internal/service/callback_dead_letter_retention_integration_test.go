//go:build integration

package service

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"

	"github.com/aero/aero-id/internal/domain"
	"github.com/aero/aero-id/internal/pkg/idgen"
	"github.com/aero/aero-id/internal/repository"
	"github.com/aero/aero-id/internal/repository/testpg"
)

func TestCallbackHeldDeadLetterPurgeScopeAndProgressPostgres(t *testing.T) {
	f := newHeldCallbackPurgeFixture(t)
	now := time.Now().UTC()
	cutoff := now.Add(-time.Hour)
	held := f.subscription(t, "held-tenant")
	other := f.subscription(t, "other-tenant")
	expired := f.subscription(t, "expired-tenant")
	future := f.subscription(t, "future-tenant")
	oldest := f.delivery(t, held, "dead_letter", now.Add(-8*time.Hour))
	secondHeld := f.delivery(t, held, "dead_letter", now.Add(-7*time.Hour))
	otherOld := f.delivery(t, other, "dead_letter", now.Add(-6*time.Hour))
	expiredOld := f.delivery(t, expired, "dead_letter", now.Add(-5*time.Hour))
	futureOld := f.delivery(t, future, "dead_letter", now.Add(-4*time.Hour))
	leased := f.delivery(t, other, "dead_letter", now.Add(-3*time.Hour))
	recent := f.delivery(t, other, "dead_letter", now.Add(-time.Minute))
	pending := f.delivery(t, held, "pending", now.Add(-2*time.Hour))
	if err := f.db.Exec("UPDATE callback_deliveries SET lease_owner = 'leased-fixture', lease_until = ? WHERE id = ?", now.Add(time.Hour), leased).Error; err != nil {
		t.Fatal(err)
	}
	f.putHold(t, held.TenantID, held.TenantID, domain.AuditHoldScopeTenant, nil)
	f.putHold(t, held.TenantID, other.TenantID, domain.AuditHoldScopeTenant, nil)
	f.putHold(t, other.TenantID, expired.TenantID, domain.AuditHoldScopeTenant, nil)
	f.putHold(t, other.TenantID, other.TenantID, domain.AuditHoldScopeActor, nil)
	f.putHold(t, other.TenantID, other.TenantID, domain.AuditHoldScopeAccount, nil)
	past, later := now.Add(-time.Minute), now.Add(time.Hour)
	f.putHold(t, expired.TenantID, expired.TenantID, domain.AuditHoldScopeTenant, &past)
	f.putHold(t, future.TenantID, future.TenantID, domain.AuditHoldScopeTenant, &later)

	f.purge(t, cutoff, 1, 1)
	f.assertDelivery(t, otherOld, "")
	f.assertDelivery(t, expiredOld, "dead_letter")
	f.purge(t, cutoff, 1, 1)
	f.assertDelivery(t, expiredOld, "")
	f.purge(t, cutoff, 10, 0)
	for _, id := range []domain.ID{oldest, secondHeld, futureOld, leased, recent} {
		f.assertDelivery(t, id, "dead_letter")
	}
	due, err := f.callbacks.FetchDueDeliveries(t.Context(), 1, "fixture-active-worker", time.Minute)
	if err != nil || len(due) != 1 || due[0].ID != pending {
		t.Fatalf("tenant hold changed active delivery claim: %v/%v", due, err)
	}

	legacy := repository.NewCallbackRepository(f.db, f.ledger)
	if n, err := legacy.PurgeDeadLetterDeliveries(t.Context(), cutoff, 1); err != nil || n != 1 {
		t.Fatalf("disabled policy changed existing cleanup: %d/%v", n, err)
	}
	f.assertDelivery(t, oldest, "")
	if err := f.holds.RemoveHold(t.Context(), held.TenantID, domain.AuditHoldScopeTenant, held.TenantID); err != nil {
		t.Fatal(err)
	}
	f.purge(t, cutoff, 1, 1)
	f.assertDelivery(t, secondHeld, "")
	deleteFact := heldPurgeAuditFact(future.TenantID, "callback.deleted", "callback_subscription", future.ID.String())
	audited := f.callbacks.(repository.CallbackAuditRepository)
	if err := audited.DeleteSubscriptionWithAudit(t.Context(), future.OwnerUID, future.TenantID, future.ID, deleteFact); err != nil {
		t.Fatal(err)
	}
	f.assertDelivery(t, futureOld, "")
}

func TestCallbackHeldDeadLetterPurgeDefersForInFlightHoldPostgres(t *testing.T) {
	f := newHeldCallbackPurgeFixture(t)
	now := time.Now().UTC()
	cutoff := now.Add(-time.Hour)
	for _, commit := range []bool{true, false} {
		t.Run(fmt.Sprintf("commit=%t", commit), func(t *testing.T) {
			sub := f.subscription(t, fmt.Sprintf("tenant-commit-%t", commit))
			id := f.delivery(t, sub, "dead_letter", now.Add(-2*time.Hour))
			tx := f.db.WithContext(t.Context()).Begin()
			if tx.Error != nil {
				t.Fatal(tx.Error)
			}
			t.Cleanup(func() { _ = tx.Rollback().Error })
			hold := &repository.AuditHold{TenantID: sub.TenantID, ScopeType: domain.AuditHoldScopeTenant, ScopeID: sub.TenantID, CreatedBy: "fixture-admin"}
			fact := heldPurgeAuditFact(sub.TenantID, "audit_hold.set", "tenant", sub.TenantID)
			repo := repository.NewAuditHoldRepository(tx, f.ledger).(repository.AuditHoldAuditRepository)
			if err := repo.PutHoldWithAudit(t.Context(), hold, fact); err != nil {
				t.Fatal(err)
			}
			if n, err := f.callbacks.PurgeDeadLetterDeliveries(t.Context(), cutoff, 1); n != 0 || err != repository.ErrCallbackDeadLetterPurgeDeferred {
				t.Fatalf("in-flight hold did not defer with fixed error: %d/%v", n, err)
			}
			f.assertDelivery(t, id, "dead_letter")
			if commit {
				if err := tx.Commit().Error; err != nil {
					t.Fatal(err)
				}
				f.purge(t, cutoff, 1, 0)
				f.assertDelivery(t, id, "dead_letter")
				return
			}
			if err := tx.Rollback().Error; err != nil {
				t.Fatal(err)
			}
			f.purge(t, cutoff, 1, 1)
			f.assertDelivery(t, id, "")
		})
	}
}

func TestCallbackHeldDeadLetterPurgeSerializesLaterHoldAndSkipsReplayPostgres(t *testing.T) {
	f := newHeldCallbackPurgeFixture(t)
	now := time.Now().UTC()
	cutoff := now.Add(-time.Hour)
	sub := f.subscription(t, "test-tenant")
	replayed := f.delivery(t, sub, "dead_letter", now.Add(-5*time.Hour))
	purgeable := f.delivery(t, sub, "dead_letter", now.Add(-4*time.Hour))
	stillPresent := f.delivery(t, sub, "dead_letter", now.Add(-3*time.Hour))
	replayTx := f.db.WithContext(t.Context()).Begin()
	t.Cleanup(func() { _ = replayTx.Rollback().Error })
	if err := replayTx.Exec("UPDATE callback_deliveries SET status = 'pending' WHERE id = ?", replayed).Error; err != nil {
		t.Fatal(err)
	}
	const callbackName = "held_purge_test_barrier"
	entered, resume := make(chan struct{}, 1), make(chan struct{})
	if err := f.db.Callback().Delete().Before("gorm:delete").Register(callbackName, func(tx *gorm.DB) {
		if tx.Statement.Table != "callback_deliveries" {
			return
		}
		entered <- struct{}{}
		select {
		case <-resume:
		case <-tx.Statement.Context.Done():
		}
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.db.Callback().Delete().Remove(callbackName) })
	result := make(chan error, 1)
	go func() {
		n, err := f.callbacks.PurgeDeadLetterDeliveries(t.Context(), cutoff, 1)
		if err == nil && n != 1 {
			err = fmt.Errorf("purged %d rows, want one unlocked row", n)
		}
		result <- err
	}()
	waitForHeldCallbackPurge(t, entered)
	// A real Hold INSERT needs this same relation lock. Prove that it cannot
	// begin while the protected purge is poised to execute its DELETE.
	lateHoldTx := f.db.WithContext(t.Context()).Begin()
	lockErr := lateHoldTx.Exec("LOCK TABLE audit_holds IN ROW EXCLUSIVE MODE NOWAIT").Error
	_ = lateHoldTx.Rollback().Error
	close(resume)
	var pgErr *pgconn.PgError
	if !errors.As(lockErr, &pgErr) || pgErr.Code != "55P03" {
		t.Fatalf("purge did not exclude a newer hold writer: %v", lockErr)
	}
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("purge paused on the concurrent replay row")
	}
	if err := f.db.Callback().Delete().Remove(callbackName); err != nil {
		t.Fatal(err)
	}
	if err := replayTx.Commit().Error; err != nil {
		t.Fatal(err)
	}
	f.assertDelivery(t, purgeable, "")
	f.assertDelivery(t, replayed, "pending")
	f.putHold(t, sub.TenantID, sub.TenantID, domain.AuditHoldScopeTenant, nil)
	f.purge(t, cutoff, 1, 0)
	f.assertDelivery(t, stillPresent, "dead_letter")
}

func TestCallbackHeldDeadLetterPurgeHoldLockFailureNeverFallsBackPostgres(t *testing.T) {
	f := newHeldCallbackPurgeFixture(t)
	now := time.Now().UTC()
	sub := f.subscription(t, "test-tenant")
	id := f.delivery(t, sub, "dead_letter", now.Add(-2*time.Hour))
	const callbackName = "held_purge_test_lock_failure"
	denied := &pgconn.PgError{Code: "42501", Message: "synthetic hold lock privilege refusal"}
	if err := f.db.Callback().Raw().Before("gorm:raw").Register(callbackName, func(tx *gorm.DB) {
		if tx.Statement.SQL.String() == "LOCK TABLE audit_holds IN SHARE MODE NOWAIT" {
			_ = tx.AddError(denied)
		}
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.db.Callback().Raw().Remove(callbackName) })
	if n, err := f.callbacks.PurgeDeadLetterDeliveries(t.Context(), now.Add(-time.Hour), 1); n != 0 || !errors.Is(err, denied) {
		t.Fatalf("lock refusal fell back to deletion or lost its failure: %d/%v", n, err)
	}
	f.assertDelivery(t, id, "dead_letter")
}

type heldCallbackPurgeFixture struct {
	db        *gorm.DB
	callbacks repository.CallbackRepository
	holds     repository.AuditHoldRepository
	ledger    repository.FullAuditLedgerRepository
}

func newHeldCallbackPurgeFixture(t *testing.T) heldCallbackPurgeFixture {
	t.Helper()
	db := testpg.Start(t)
	testpg.Migrate(t, db, filepath.Join(testpg.RepoRoot(t), "migrations"))
	ledger := repository.NewAuditLedgerRepository(db, repository.AuditLedgerConfig{SigningKey: "synthetic-held-dead-letter-test-key"})
	callbacks := repository.NewCallbackRepositoryWithOptions(db, ledger, repository.CallbackRepositoryOptions{ProtectHeldDeadLetters: true})
	return heldCallbackPurgeFixture{db: db, callbacks: callbacks, holds: repository.NewAuditHoldRepository(db, ledger), ledger: ledger}
}

func (f heldCallbackPurgeFixture) subscription(t *testing.T, tenant string) *domain.CallbackSubscription {
	t.Helper()
	sub := &domain.CallbackSubscription{ID: idgen.NewID(), OwnerUID: "fixture-owner", TenantID: tenant,
		Endpoint: "https://callback.example.test", SecretCiphertext: "synthetic-ciphertext", Enabled: true, Verified: true}
	if err := f.callbacks.CreateSubscription(t.Context(), sub); err != nil {
		t.Fatal(err)
	}
	return sub
}

func (f heldCallbackPurgeFixture) delivery(t *testing.T, sub *domain.CallbackSubscription, status string, updated time.Time) domain.ID {
	t.Helper()
	delivery := &domain.CallbackDelivery{SubscriptionID: sub.ID, EventID: idgen.NewID(), Action: "account.provisioned", Payload: map[string]any{}}
	if err := f.callbacks.EnqueueDelivery(t.Context(), delivery); err != nil {
		t.Fatal(err)
	}
	if err := f.db.Exec("UPDATE callback_deliveries SET status = ?, updated_at = ? WHERE id = ?", status, updated, delivery.ID).Error; err != nil {
		t.Fatal(err)
	}
	return delivery.ID
}

func (f heldCallbackPurgeFixture) putHold(t *testing.T, tenant, scopeID string, scope domain.AuditHoldScope, expiry *time.Time) {
	t.Helper()
	hold := &repository.AuditHold{TenantID: tenant, ScopeType: scope, ScopeID: scopeID, ExpiresAt: expiry, CreatedBy: "fixture-admin"}
	if err := f.holds.PutHold(t.Context(), hold); err != nil {
		t.Fatal(err)
	}
}

func (f heldCallbackPurgeFixture) purge(t *testing.T, cutoff time.Time, limit int, want int64) {
	t.Helper()
	if n, err := f.callbacks.PurgeDeadLetterDeliveries(t.Context(), cutoff, limit); n != want || err != nil {
		t.Fatalf("protected purge = %d/%v, want %d", n, err, want)
	}
}

func (f heldCallbackPurgeFixture) assertDelivery(t *testing.T, id domain.ID, status string) {
	t.Helper()
	delivery, err := f.callbacks.GetDelivery(t.Context(), id)
	if status == "" {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			t.Fatalf("delivery %s should be deleted: %v/%v", id, delivery, err)
		}
		return
	}
	if err != nil || delivery.Status != status {
		t.Fatalf("delivery %s = %v/%v, want %s", id, delivery, err, status)
	}
}

func heldPurgeAuditFact(tenant, action, resourceType, resourceID string) *domain.AuditFact {
	return &domain.AuditFact{Source: "aero-id", SourceRegion: "local", PartitionKey: tenant + ":retention",
		EventID: idgen.NewID(), TenantID: tenant, ActorUID: "fixture-admin", Action: action,
		ResourceType: resourceType, ResourceID: resourceID, OccurredAt: time.Now().UTC(), Payload: map[string]any{}}
}

func waitForHeldCallbackPurge(t *testing.T, entered <-chan struct{}) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("purge did not reach delivery deletion after locking holds")
	}
}
