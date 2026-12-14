//go:build integration

package service

import (
	"context"
	"testing"
	"time"

	"github.com/aero/aero-id/internal/connector"
	"github.com/aero/aero-id/internal/domain"
	"github.com/aero/aero-id/internal/repository"
)

func TestSyncSummaryReplayPostgresErasureFence(t *testing.T) {
	f := newSyncProjectionReceiptFixture(t)
	historical := claimReplayDigestJob(t, f.jobs, f.account, f.actor, "historical-before-erase")
	summary := syncReceiptTestSummary(7, true)
	summary.Snapshots[0].Data = map[string]any{"display_name": "held history"}
	if _, err := f.svc.persistSyncSummary(t.Context(), historical, f.account, summary.Source,
		[]domain.AccountDataset{replayDigestDataset}, summary); err != nil {
		t.Fatal(err)
	}
	before := resolvedDigestReplay(t, f.recovery, historical)
	holds := repository.NewAuditHoldRepository(f.db, f.repo)
	hold := &repository.AuditHold{TenantID: f.account.TenantID, ScopeType: domain.AuditHoldScopeAccount,
		ScopeID: f.account.ID.String(), Reason: "fixture retention", CreatedBy: f.actor}
	if err := holds.PutHold(t.Context(), hold); err != nil {
		t.Fatal(err)
	}

	late := claimReplayDigestJob(t, f.jobs, f.account, f.actor, "late-summary-after-erase")
	completeSummaryAcrossErase(t, f, late)
	if replays, err := f.recovery.ListSummaryReplays(t.Context(), late.ID); err != nil || len(replays) != 0 {
		t.Fatalf("post-erase summary replays = %d/%v, want none", len(replays), err)
	}
	if f.receiptCount(t, late) != 0 {
		t.Fatal("post-erase summary created a projection receipt")
	}
	assertReplayErasureHistory(t, f, historical, before, holds)
}

func completeSummaryAcrossErase(t *testing.T, f syncProjectionReceiptFixture, job *domain.SyncJob) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	entered, release := make(chan struct{}), make(chan struct{})
	f.source.afterSummary = func() {
		close(entered)
		select {
		case <-release:
		case <-ctx.Done():
		}
	}
	// The replay fence also protects the legacy writer with receipt capture off.
	WithSyncProjectionVisibility(false)(f.svc)
	done := make(chan error, 1)
	go func() {
		_, err := f.svc.execute(ctx, job)
		done <- err
	}()
	select {
	case <-entered:
	case err := <-done:
		t.Fatalf("late summary did not reach the source: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := f.svc.accountRepo.EraseAccount(ctx, f.account.TenantID, f.account.ID); err != nil {
		t.Fatal(err)
	}
	close(release)
	select {
	case err := <-done:
		if requireAppError(t, err).Code != "account.erased" {
			t.Fatalf("late summary returned %v, want definite erasure rejection", err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	stored, err := f.jobs.Get(t.Context(), job.ID)
	if err != nil || stored.Status != domain.SyncJobUnknown || stored.ErrorCode != "account.erased" {
		t.Fatalf("durable job after erasure = %+v/%v", stored, err)
	}
	var factCount int64
	query := f.db.Table("audit_ledger").Where("action = ? AND resource_id = ? AND payload->>'error_code' = ?",
		"sync.execution.blocked", job.ID.String(), "account.erased")
	if err := query.Count(&factCount).Error; err != nil || factCount != 1 {
		t.Fatalf("erasure deferral facts = %d/%v, want one", factCount, err)
	}
}

func assertReplayErasureHistory(t *testing.T, f syncProjectionReceiptFixture, historical *domain.SyncJob,
	before repository.SummaryReplay, holds repository.AuditHoldRepository) {
	t.Helper()
	after := resolvedDigestReplay(t, f.recovery, historical)
	if before.RequestSHA256 != after.RequestSHA256 || after.Request.Snapshots[0].Data["display_name"] != "held history" ||
		f.receiptCount(t, historical) != 1 {
		t.Fatal("erasure changed the historical request or its receipt")
	}
	holdRows, err := holds.ListActiveHolds(t.Context(), f.account.TenantID)
	if err != nil || len(holdRows) != 1 || holdRows[0].ScopeID != f.account.ID.String() {
		t.Fatalf("historical legal hold = %+v/%v", holdRows, err)
	}
	current, err := f.svc.snapshots.GetSnapshot(t.Context(), f.account.ID, string(connector.SourceSnaplink), replayDigestDataset)
	if err != nil || current.Status != domain.SnapshotUnavailable || len(current.Data) != 0 {
		t.Fatalf("late summary restored erased projection content: %+v/%v", current, err)
	}
}
