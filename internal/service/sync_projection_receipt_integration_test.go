//go:build integration

package service

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/aero/aero-id/internal/connector"
	"github.com/aero/aero-id/internal/domain"
	"github.com/aero/aero-id/internal/repository"
)

type lostSyncProjectionAcknowledgement struct {
	repository.SummaryApplication
	repository.SyncSummaryApplication
}

func (r lostSyncProjectionAcknowledgement) ApplySyncSummary(ctx context.Context,
	input repository.SyncSummaryApplicationInput) (domain.SummaryApplyOutcome, error) {
	if _, err := r.SyncSummaryApplication.ApplySyncSummary(ctx, input); err != nil {
		return "", err
	}
	return "", &repository.SummaryApplicationError{Kind: repository.SummaryApplyCommitUnknown, Cause: errors.New("fixture lost commit acknowledgement")}
}

type syncProjectionReceiptFixture struct {
	*standaloneHarness
	jobs     repository.SyncJobRepository
	recovery repository.SyncJobRecoveryRepository
	account  *domain.Account
	actor    string
	svc      *syncJobService
	source   replayDigestSource
}

func newSyncProjectionReceiptFixture(t *testing.T) syncProjectionReceiptFixture {
	t.Helper()
	h := startStandaloneHarness(t)
	accounts := repository.NewAccountRepository(h.db, h.repo)
	const actor = "projection-receipt-user"
	account, err := accounts.EnsureByIdentity(t.Context(), "projection-receipt-tenant", "snaplink", actor, actor, "local")
	if err != nil {
		t.Fatal(err)
	}
	directory := repository.NewRegionDirectoryRepository(h.db, h.repo)
	if err := directory.EnsureDirectory(t.Context(), account.TenantID, account.ID, "local", "fixture"); err != nil {
		t.Fatal(err)
	}
	jobs := repository.NewSyncJobRepository(h.db, h.repo)
	source := replayDigestSource{&syncGateSource{}}
	snapshots := repository.NewAccountSnapshotRepository(h.db)
	svc := NewSyncJobServiceWithOptions(jobs, nil, accounts, snapshots, repository.NewAccountSummaryApplication(h.db), nil,
		[]connector.Connector{source}, WithSyncProjectionVisibility(true), WithSyncJobExecutionPermission(allowAllPermissions{}),
		WithSyncJobAudit(h.ledger)).(*syncJobService)
	return syncProjectionReceiptFixture{h, jobs, jobs.(repository.SyncJobRecoveryRepository), account, actor, svc, source}
}

func TestSyncProjectionReceiptPostgres(t *testing.T) {
	f := newSyncProjectionReceiptFixture(t)
	f.checkCommitAcknowledgement(t)
	f.checkLeaseAndDigest(t)
	f.checkZeroAndLegacyReceipts(t)
	f.checkOmissionReceipt(t)
	f.checkSealRollback(t)
}

func (f syncProjectionReceiptFixture) checkCommitAcknowledgement(t *testing.T) {
	t.Helper()
	job := claimReplayDigestJob(t, f.jobs, f.account, f.actor, "lost-commit-acknowledgement")
	app := f.svc.application
	f.svc.application = lostSyncProjectionAcknowledgement{app, app.(repository.SyncSummaryApplication)}
	result, err := f.svc.execute(t.Context(), job)
	f.svc.application = app
	if err != nil || result.Status != domain.SyncJobUnknown {
		t.Fatalf("original job = %+v/%v, want unknown", result, err)
	}
	receipt := f.receipt(t, job)
	if receipt.Outcome != domain.SummaryApplied || receipt.HomeRegion != "local" || receipt.WriterEpoch != 0 || len(receipt.Refs) != 1 {
		t.Fatalf("sealed receipt = %+v", receipt)
	}
	if got := f.currentRef(t); got != receipt.Refs[0] {
		t.Fatalf("captured ref = %+v, current PostgreSQL row = %+v", receipt.Refs[0], got)
	}
	replacement := claimReplayDigestJob(t, f.jobs, f.account, f.actor, "already-newer")
	if outcome, err := f.applyVersion(t, replacement, 10, true); outcome != domain.SummaryApplied || err != nil {
		t.Fatalf("newer summary = %q/%v", outcome, err)
	}
	newRef := f.currentRef(t)
	if newRef.SnapshotID != receipt.Refs[0].SnapshotID || newRef.Revision == receipt.Refs[0].Revision {
		t.Fatalf("newer write did not remint revision: %+v", newRef)
	}
	claimed, err := f.jobs.ClaimUnknown(t.Context(), job.ID, "reconcile", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	result, err = f.svc.reconcileClaimed(t.Context(), claimed)
	if err != nil || result.Status != domain.SyncJobCompleted || f.source.summaries.Load() != 1 {
		t.Fatalf("recovered job = %+v/%v", result, err)
	}
	sources := result.Result["sources"].(map[string]any)
	if state := sources[receipt.Source].(map[string]any); state["outcome"] != string(domain.SummaryApplied) {
		t.Fatalf("recovery did not adopt sealed outcome: %#v", state)
	}
	if got := f.currentRef(t); got != newRef || f.receipt(t, job).Refs[0] != receipt.Refs[0] {
		t.Fatal("recovery changed a snapshot or its sealed historical ref")
	}
	if replay := resolvedDigestReplay(t, f.recovery, job); replay.RequestSHA256 != receipt.RequestSHA256 {
		t.Fatal("receipt SHA-256 differs from the original resolved replay")
	}
	f.checkUnfinishedResolvedJob(t, replacement, newRef)
}

func (f syncProjectionReceiptFixture) checkUnfinishedResolvedJob(t *testing.T, job *domain.SyncJob, expected domain.SummaryMaterializationRef) {
	t.Helper()
	original := resolvedDigestReplay(t, f.recovery, job)
	if err := f.svc.finishJob(t.Context(), job, domain.SyncJobUnknown, "projection.commit_unknown", "fixture", nil); err != nil {
		t.Fatal(err)
	}
	claimed, err := f.jobs.ClaimUnknown(t.Context(), job.ID, "reconcile", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	result, err := f.svc.reconcileClaimed(t.Context(), claimed)
	if err != nil || result.Status != domain.SyncJobCompleted || f.source.summaries.Load() != 1 {
		t.Fatalf("recovered resolved job = %+v/%v", result, err)
	}
	sources := result.Result["sources"].(map[string]any)
	if state := sources[original.Source].(map[string]any); state["outcome"] != string(domain.SummaryApplied) {
		t.Fatalf("resolved recovery lost sealed disposition: %#v", state)
	}
	if got := resolvedDigestReplay(t, f.recovery, job); !got.ResolvedAt.Equal(*original.ResolvedAt) || f.currentRef(t) != expected {
		t.Fatal("recovery rewrote an already resolved replay or snapshot")
	}
}

func (f syncProjectionReceiptFixture) checkLeaseAndDigest(t *testing.T) {
	t.Helper()
	job := claimReplayDigestJob(t, f.jobs, f.account, f.actor, "lease-admission")
	input := f.saveVersion(t, job, 11)
	app := f.svc.application.(repository.SyncSummaryApplication)
	for _, tc := range []struct {
		name   string
		change func(*repository.SyncSummaryApplicationInput)
		want   error
	}{
		{"lease owner", func(i *repository.SyncSummaryApplicationInput) { i.Job.LeaseOwner = "expired-worker" }, repository.ErrSyncJobLeaseLost},
		{"tenant scope", func(i *repository.SyncSummaryApplicationInput) { i.Job.TenantID = "other-tenant" }, repository.ErrSyncJobLeaseLost},
		{"request digest", func(i *repository.SyncSummaryApplicationInput) { i.RequestSHA256 = strings.Repeat("1", 64) }, repository.ErrSyncReplayStateInvalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			changedJob, changedInput := *job, input
			changedInput.Job = &changedJob
			tc.change(&changedInput)
			if _, err := app.ApplySyncSummary(t.Context(), changedInput); !errors.Is(err, tc.want) {
				t.Fatalf("apply denied = %v, want %v", err, tc.want)
			}
		})
	}
	if f.receiptCount(t, job) != 0 {
		t.Fatal("denied apply created a receipt")
	}
}

func (f syncProjectionReceiptFixture) checkZeroAndLegacyReceipts(t *testing.T) {
	t.Helper()
	for _, tc := range []struct {
		name     string
		version  int64
		complete bool
		outcome  domain.SummaryApplyOutcome
	}{
		{"stale", 9, true, domain.SummaryStaleIgnored},
		{"equal", 10, true, domain.SummaryApplied},
		{"incomplete", 11, false, domain.SummaryIncomplete},
	} {
		job := claimReplayDigestJob(t, f.jobs, f.account, f.actor, tc.name)
		before := f.currentRef(t)
		if outcome, err := f.applyVersion(t, job, tc.version, tc.complete); outcome != tc.outcome || err != nil {
			t.Fatalf("%s summary = %q/%v", tc.name, outcome, err)
		}
		if receipt := f.receipt(t, job); receipt.Outcome != tc.outcome || receipt.Refs == nil || len(receipt.Refs) != 0 || f.currentRef(t) != before {
			t.Fatalf("%s should seal a disposition with an empty row set: %+v", tc.name, receipt)
		}
	}
	legacy := claimReplayDigestJob(t, f.jobs, f.account, f.actor, "unsealed-legacy")
	f.saveVersion(t, legacy, 12)
	if err := f.svc.finishJob(t.Context(), legacy, domain.SyncJobUnknown, "projection.commit_unknown", "fixture", nil); err != nil {
		t.Fatal(err)
	}
	claimed, err := f.jobs.ClaimUnknown(t.Context(), legacy.ID, "reconcile", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	before := f.currentRef(t)
	result, err := f.svc.reconcileClaimed(t.Context(), claimed)
	if err != nil || result.Status != domain.SyncJobCompleted || f.receiptCount(t, legacy) != 0 || f.currentRef(t) == before {
		t.Fatalf("legacy recovery should apply without an exact receipt: %+v/%v", result, err)
	}
}

func (f syncProjectionReceiptFixture) checkOmissionReceipt(t *testing.T) {
	t.Helper()
	job := &domain.SyncJob{AccountID: f.account.ID, TenantID: f.account.TenantID, ActorUID: f.actor,
		JobType: domain.SyncJobReconcile, Status: domain.SyncJobPending, IdempotencyKey: "omission-only",
		Request: map[string]any{"datasets": []domain.AccountDataset{replayDigestDataset}}}
	if err := f.jobs.Create(t.Context(), job); err != nil {
		t.Fatal(err)
	}
	claimed, err := f.jobs.Claim(t.Context(), job.ID, "worker", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	before := f.currentRef(t)
	summary := syncReceiptTestSummary(13, true)
	summary.Snapshots = nil
	outcome, err := f.svc.persistSyncSummary(t.Context(), claimed, f.account, summary.Source, []domain.AccountDataset{replayDigestDataset}, summary)
	if err != nil || outcome != domain.SummaryReconciled || f.currentRef(t) == before {
		t.Fatalf("omission-only reconcile = %q/%v", outcome, err)
	}
	if receipt := f.receipt(t, claimed); receipt.Outcome != domain.SummaryReconciled || receipt.Refs == nil || len(receipt.Refs) != 0 {
		t.Fatalf("omission-only reconcile created row references: %+v", receipt)
	}
}

func (f syncProjectionReceiptFixture) checkSealRollback(t *testing.T) {
	t.Helper()
	job := claimReplayDigestJob(t, f.jobs, f.account, f.actor, "seal-rollback")
	before := f.currentRef(t)
	if err := f.db.Exec(`ALTER TABLE sync_job_summary_application_receipts
ADD CONSTRAINT fixture_reject_receipt CHECK (false) NOT VALID`).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := f.applyVersion(t, job, 14, true); err == nil {
		t.Fatal("fixture failed to reject receipt insertion")
	}
	if f.receiptCount(t, job) != 0 || f.currentRef(t) != before {
		t.Fatal("failed receipt insertion committed a projection change")
	}
	if err := f.db.Exec(`ALTER TABLE sync_job_summary_application_receipts DROP CONSTRAINT fixture_reject_receipt`).Error; err != nil {
		t.Fatal(err)
	}
	if outcome, err := f.applyVersion(t, job, 14, true); outcome != domain.SummaryApplied || err != nil || f.currentRef(t) == before {
		t.Fatalf("retry after receipt rollback = %q/%v", outcome, err)
	}
}

func (f syncProjectionReceiptFixture) applyVersion(t *testing.T, job *domain.SyncJob, version int64, complete bool) (domain.SummaryApplyOutcome, error) {
	t.Helper()
	return f.svc.persistSyncSummary(t.Context(), job, f.account, connector.SourceSnaplink,
		[]domain.AccountDataset{replayDigestDataset}, syncReceiptTestSummary(version, complete))
}

func (f syncProjectionReceiptFixture) saveVersion(t *testing.T, job *domain.SyncJob, version int64) repository.SyncSummaryApplicationInput {
	t.Helper()
	const source = connector.SourceSnaplink
	request := redactSummaryRequest(summaryApplicationRequest(job, f.account, source,
		[]domain.AccountDataset{replayDigestDataset}, syncReceiptTestSummary(version, true)))
	_, digest, err := summaryRequestDigest(request)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.recovery.SaveSummaryReplay(repository.WithSyncJobWorker(t.Context(), job.LeaseOwner), repository.SummaryReplayInput{
		JobID: job.ID, Source: string(source), ExecutionAttempt: job.Attempt, Request: request}); err != nil {
		t.Fatal(err)
	}
	return repository.SyncSummaryApplicationInput{Job: job, Source: string(source), ExecutionAttempt: job.Attempt, RequestSHA256: digest, Region: "local"}
}

func syncReceiptTestSummary(version int64, complete bool) *connector.Summary {
	return &connector.Summary{Source: connector.SourceSnaplink, SourceRegion: "local", Version: version, Complete: complete,
		Coverage:  domain.SummaryCoverage{Explicit: true, Datasets: []domain.AccountDataset{replayDigestDataset}},
		Snapshots: []*domain.AccountSnapshot{{Dataset: replayDigestDataset, Status: domain.SnapshotFresh}}}
}

func (f syncProjectionReceiptFixture) currentRef(t *testing.T) domain.SummaryMaterializationRef {
	t.Helper()
	ref := domain.SummaryMaterializationRef{Dataset: replayDigestDataset}
	if err := f.db.Raw(`SELECT id, local_revision FROM account_snapshots WHERE account_id = ? AND dataset = ?`,
		f.account.ID, replayDigestDataset).Row().Scan(&ref.SnapshotID, &ref.Revision); err != nil {
		t.Fatal(err)
	}
	return ref
}

func (f syncProjectionReceiptFixture) receipt(t *testing.T, job *domain.SyncJob) domain.SummaryApplicationReceipt {
	t.Helper()
	var result domain.SummaryApplicationReceipt
	var refs []byte
	err := f.db.Raw(`SELECT source, request_sha256, home_region, writer_epoch, outcome, refs, sealed_at
FROM sync_job_summary_application_receipts WHERE job_id = ? AND execution_attempt = ?`, job.ID, job.Attempt).
		Row().Scan(&result.Source, &result.RequestSHA256, &result.HomeRegion, &result.WriterEpoch, &result.Outcome, &refs, &result.SealedAt)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(refs, &result.Refs); err != nil {
		t.Fatal(err)
	}
	return result
}

func (f syncProjectionReceiptFixture) receiptCount(t *testing.T, job *domain.SyncJob) int {
	t.Helper()
	var count int
	if err := f.db.Raw(`SELECT count(*) FROM sync_job_summary_application_receipts WHERE job_id = ?`, job.ID).Row().Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}
