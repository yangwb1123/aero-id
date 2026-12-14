package service

import (
	"context"
	"testing"
	"time"

	"github.com/aero/aero-id/internal/connector"
	"github.com/aero/aero-id/internal/domain"
	"github.com/aero/aero-id/internal/pkg/idgen"
	"github.com/aero/aero-id/internal/repository"
)

type normalizingSummaryApplication struct {
	snapshot *domain.AccountSnapshot
	calls    int
}

func (a *normalizingSummaryApplication) ApplySummary(_ context.Context, request domain.SummaryApplicationRequest) (domain.SummaryApplicationResult, error) {
	a.calls++
	a.snapshot = request.Snapshots[0]
	// The PostgreSQL writer fills account and row fields on the request's
	// nested snapshot when it validates and materializes the row.
	a.snapshot.AccountID = request.AccountID
	a.snapshot.ID = idgen.NewID()
	a.snapshot.UpdatedAt = time.Unix(900, 0).UTC()
	return domain.SummaryApplicationResult{Applied: true, Outcome: domain.SummaryApplied}, nil
}

func (a *normalizingSummaryApplication) ReconcileSummary(ctx context.Context, request domain.SummaryApplicationRequest) (domain.SummaryApplicationResult, error) {
	return a.ApplySummary(ctx, request)
}

func TestPersistSyncSummaryResolvesOriginalDigestAfterSnapshotMutation(t *testing.T) {
	svc, job, repo, _, _, _ := syncExecutionFixture(t, domain.SyncJobSync)
	application := &normalizingSummaryApplication{}
	svc.application = application
	const dataset domain.AccountDataset = "snaplink.identity"
	summary := &connector.Summary{Source: connector.SourceSnaplink, SourceRegion: "local", Version: 9, Complete: true,
		Snapshots: []*domain.AccountSnapshot{{Dataset: dataset}}}
	outcome, err := svc.persistSyncSummary(t.Context(), job, nil, connector.SourceSnaplink, []domain.AccountDataset{dataset}, summary)
	if err != nil || outcome != domain.SummaryApplied {
		t.Fatalf("summary = %s/%v, want applied", outcome, err)
	}
	if application.calls != 1 || application.snapshot.AccountID != job.AccountID || application.snapshot.ID == (domain.ID{}) {
		t.Fatal("application did not mutate the nested snapshot")
	}
	if len(repo.replays) != 1 || repo.replays[0].State != "resolved" || repo.replays[0].ExecutionAttempt != job.Attempt ||
		repo.replays[0].Request.Snapshots[0].ID != (domain.ID{}) || summary.Snapshots[0].ID != (domain.ID{}) {
		t.Fatal("receipt did not resolve the original request and execution attempt")
	}
}

func TestReconcileSyncPreservesOriginalReplayDigest(t *testing.T) {
	for _, name := range []string{"snapshot mutation", "digest mismatch", "resolution acknowledgement lost"} {
		t.Run(name, func(t *testing.T) {
			svc, job, repo, source, _, _ := syncExecutionFixture(t, domain.SyncJobSync)
			application := &normalizingSummaryApplication{}
			svc.application = application
			const dataset domain.AccountDataset = "snaplink.identity"
			request := domain.SummaryApplicationRequest{AccountID: job.AccountID, Source: string(connector.SourceSnaplink),
				Version: 9, RequestedDatasets: []domain.AccountDataset{dataset}, Snapshots: []*domain.AccountSnapshot{{Dataset: dataset}}}
			if err := repo.SaveSummaryReplay(t.Context(), repository.SummaryReplayInput{JobID: job.ID, Source: request.Source,
				ExecutionAttempt: job.Attempt, Request: request}); err != nil {
				t.Fatal(err)
			}
			recoveryJob := armSyncGateJob(repo.job, "reconcile")
			if name == "digest mismatch" {
				repo.replays[0].Request.Snapshots[0].Version++
			}
			if name == "resolution acknowledgement lost" {
				svc.repo = unresolvedSummaryReplayRepo{repo}
			}
			result, err := svc.reconcileSync(t.Context(), recoveryJob)
			switch name {
			case "digest mismatch":
				if requireAppError(t, err).Code != "sync.replay_state_invalid" || application.calls != 0 || repo.job.Status != domain.SyncJobFailed || repo.replays[0].State != "pending" {
					t.Fatalf("mismatched digest remained eligible for application: %v", err)
				}
			case "resolution acknowledgement lost":
				if err != nil || result.Status != domain.SyncJobUnknown || result.ErrorCode != "projection.commit_unknown" || application.calls != 1 || repo.replays[0].State != "pending" {
					t.Fatalf("unconfirmed resolution = %+v/%v, want unknown", result, err)
				}
			default:
				if err != nil || result.Status != domain.SyncJobCompleted || application.calls != 1 || repo.replays[0].State != "resolved" ||
					repo.replays[0].ExecutionAttempt != job.Attempt || repo.replays[0].Request.Snapshots[0].ID != (domain.ID{}) {
					t.Fatalf("reconciliation = %+v/%v, want completed original receipt", result, err)
				}
			}
			if source.summaries.Load() != 0 {
				t.Fatal("reconciliation read the source again")
			}
		})
	}
}
