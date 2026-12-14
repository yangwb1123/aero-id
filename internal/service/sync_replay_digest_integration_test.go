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

const replayDigestDataset domain.AccountDataset = "snaplink.identity"

type replayDigestSource struct{ *syncGateSource }

func (s replayDigestSource) Summary(ctx context.Context, request connector.SummaryRequest) (*connector.Summary, error) {
	summary, err := s.syncGateSource.Summary(ctx, request)
	summary.Snapshots = []*domain.AccountSnapshot{{Dataset: replayDigestDataset, Status: domain.SnapshotFresh}}
	return summary, err
}

func TestSyncReplayDigestSurvivesRealProjectionNormalization(t *testing.T) {
	h := startStandaloneHarness(t)
	ctx := t.Context()
	accounts := repository.NewAccountRepository(h.db, h.repo)
	const actor = "sync-digest-user"
	account, err := accounts.EnsureByIdentity(ctx, "sync-digest-tenant", "snaplink", actor, actor, "local")
	if err != nil {
		t.Fatal(err)
	}
	directory := repository.NewRegionDirectoryRepository(h.db, h.repo)
	if err := directory.EnsureDirectory(ctx, account.TenantID, account.ID, "local", "fixture"); err != nil {
		t.Fatal(err)
	}
	jobs := repository.NewSyncJobRepository(h.db, h.repo)
	recovery := jobs.(repository.SyncJobRecoveryRepository)
	snapshots := repository.NewAccountSnapshotRepository(h.db)
	source := replayDigestSource{&syncGateSource{}}
	svc := NewSyncJobServiceWithOptions(jobs, nil, accounts, snapshots, repository.NewAccountSummaryApplication(h.db), nil,
		[]connector.Connector{source}, WithSyncJobExecutionPermission(allowAllPermissions{}), WithSyncJobAudit(h.ledger)).(*syncJobService)

	job := claimReplayDigestJob(t, jobs, account, actor, "initial")
	result, err := svc.execute(ctx, job)
	if err != nil || result.Status != domain.SyncJobCompleted {
		t.Fatalf("initial projection = %+v/%v, want completed", result, err)
	}
	replay := resolvedDigestReplay(t, recovery, job)
	projected, err := snapshots.GetSnapshot(ctx, account.ID, replay.Source, replayDigestDataset)
	if err != nil || projected == nil || projected.ID == (domain.ID{}) || projected.AccountID != account.ID || projected.UpdatedAt.IsZero() {
		t.Fatalf("materialized snapshot = %+v/%v", projected, err)
	}

	recoveryJob := claimReplayDigestJob(t, jobs, account, actor, "lost-resolution")
	if err := recovery.SaveSummaryReplay(repository.WithSyncJobWorker(ctx, recoveryJob.LeaseOwner), repository.SummaryReplayInput{
		JobID: recoveryJob.ID, Source: replay.Source, ExecutionAttempt: recoveryJob.Attempt, Request: replay.Request}); err != nil {
		t.Fatal(err)
	}
	// Model an earlier commit whose receipt was never resolved. Recovery verifies
	// the already committed summary fence using the original request.
	if err := svc.finishJob(ctx, recoveryJob, domain.SyncJobUnknown, "projection.commit_unknown", "fixture", nil); err != nil {
		t.Fatal(err)
	}
	claimed, err := jobs.ClaimUnknown(ctx, recoveryJob.ID, "replay-recovery", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	result, err = svc.reconcileClaimed(ctx, claimed)
	if err != nil || result.Status != domain.SyncJobCompleted || source.summaries.Load() != 1 {
		t.Fatalf("reconciled projection = %+v/%v, want completed without a source read", result, err)
	}
	if resolved := resolvedDigestReplay(t, recovery, recoveryJob); resolved.RequestSHA256 != replay.RequestSHA256 {
		t.Fatal("reconciliation changed the original digest")
	}
	after, err := snapshots.GetSnapshot(ctx, account.ID, replay.Source, replayDigestDataset)
	if err != nil || after == nil || after.ID != projected.ID || !after.UpdatedAt.Equal(projected.UpdatedAt) {
		t.Fatalf("receipt-only reconciliation rewrote the snapshot: %+v/%v", after, err)
	}
}

func claimReplayDigestJob(t *testing.T, jobs repository.SyncJobRepository, account *domain.Account, actor, key string) *domain.SyncJob {
	t.Helper()
	job := &domain.SyncJob{AccountID: account.ID, TenantID: account.TenantID, ActorUID: actor,
		JobType: domain.SyncJobSync, Status: domain.SyncJobPending, IdempotencyKey: key,
		Request: map[string]any{"datasets": []domain.AccountDataset{replayDigestDataset}}}
	if err := jobs.Create(t.Context(), job); err != nil {
		t.Fatal(err)
	}
	claimed, err := jobs.Claim(t.Context(), job.ID, "replay-execution", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	return claimed
}

func resolvedDigestReplay(t *testing.T, recovery repository.SyncJobRecoveryRepository, job *domain.SyncJob) repository.SummaryReplay {
	t.Helper()
	replays, err := recovery.ListSummaryReplays(t.Context(), job.ID)
	if err != nil || len(replays) != 1 {
		t.Fatalf("replay count = %d/%v, want one", len(replays), err)
	}
	replay := replays[0]
	if replay.State != "resolved" || replay.ExecutionAttempt != job.Attempt || len(replay.Request.Snapshots) != 1 {
		t.Fatalf("receipt state/attempt/snapshots = %q/%d/%d", replay.State, replay.ExecutionAttempt, len(replay.Request.Snapshots))
	}
	original := replay.Request.Snapshots[0]
	if original.AccountID != (domain.ID{}) || original.ID != (domain.ID{}) || !original.UpdatedAt.IsZero() {
		t.Fatal("persisted replay request contains fields assigned by projection application")
	}
	return replay
}
