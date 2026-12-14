package service

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/aero/aero-id/internal/connector"
	"github.com/aero/aero-id/internal/domain"
	"github.com/aero/aero-id/internal/pkg/metrics"
	"github.com/aero/aero-id/internal/repository"
)

type syncDispositionConnector struct {
	*syncGateSource
	complete  bool
	snapshots []*domain.AccountSnapshot
}

func (c syncDispositionConnector) Summary(ctx context.Context, request connector.SummaryRequest) (*connector.Summary, error) {
	summary, err := c.syncGateSource.Summary(ctx, request)
	summary.Complete = c.complete
	summary.Snapshots = c.snapshots
	return summary, err
}

type syncDispositionApplication struct {
	outcome  domain.SummaryApplyOutcome
	applyErr error
	requests []domain.SummaryApplicationRequest
}

func (a *syncDispositionApplication) ApplySummary(_ context.Context, request domain.SummaryApplicationRequest) (domain.SummaryApplicationResult, error) {
	a.requests = append(a.requests, request)
	return domain.SummaryApplicationResult{Outcome: a.outcome}, a.applyErr
}

type unresolvedSummaryReplayRepo struct{ *syncGateRepo }

func (r unresolvedSummaryReplayRepo) ResolveSummaryReplay(context.Context, domain.ID, string, int, string) error {
	return errors.New("resolve summary acknowledgement lost")
}

func TestSyncExecutionPersistsSummaryApplicationDisposition(t *testing.T) {
	for _, tc := range []struct {
		name       string
		kind       domain.SyncJobType
		complete   bool
		applied    domain.SummaryApplyOutcome
		want       string
		wantStatus string
		wantJob    domain.SyncJobStatus
	}{
		{"stale summary", domain.SyncJobSync, true, domain.SummaryStaleIgnored, "stale_ignored", "synced", domain.SyncJobCompleted},
		{"incomplete summary", domain.SyncJobSync, false, domain.SummaryIncomplete, "incomplete", "partial", domain.SyncJobPartiallyComplete},
		{"equal summary disposition", domain.SyncJobSync, true, domain.SummaryApplied, "applied", "synced", domain.SyncJobCompleted},
		{"reconcile summary", domain.SyncJobReconcile, true, domain.SummaryReconciled, "reconciled", "synced", domain.SyncJobCompleted},
		{"legacy empty", domain.SyncJobSync, true, "", "", "synced", domain.SyncJobCompleted},
		{"unsupported disposition", domain.SyncJobSync, true, "unknown-repository-value", "", "synced", domain.SyncJobCompleted},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, job, repo, source, _, _ := syncExecutionFixture(t, tc.kind)
			application := &syncDispositionApplication{outcome: tc.applied}
			svc.application = application
			svc.connectors[connector.SourceSnaplink] = syncDispositionConnector{syncGateSource: source, complete: tc.complete}
			result, err := svc.execute(t.Context(), job)
			if err != nil || result.Status != tc.wantJob {
				t.Fatalf("job = %+v: %v, want %s", result, err, tc.wantJob)
			}
			entry := result.Result["sources"].(map[string]any)[string(connector.SourceSnaplink)].(map[string]any)
			if entry["status"] != tc.wantStatus || entry["complete"] != tc.complete || entry["count"] != 0 {
				t.Fatalf("source result = %#v, want unchanged status/completeness/count", entry)
			}
			if value, present := entry["application_outcome"]; present != (tc.want != "") || present && value != tc.want {
				t.Fatalf("source application outcome = %v/%v, want %q", value, present, tc.want)
			}
			if len(application.requests) != 1 || application.requests[0].AccountID != job.AccountID || source.summaries.Load() != 1 ||
				len(repo.replays) != 1 || repo.replays[0].State != "resolved" {
				t.Fatal("source binding or durable replay resolution changed")
			}
		})
	}
}

func TestSyncReconciliationReportsDriftWithoutInventingRepairs(t *testing.T) {
	for _, tc := range []struct {
		name       string
		complete   bool
		outcome    domain.SummaryApplyOutcome
		wantRepair bool
		wantJob    domain.SyncJobStatus
	}{
		{"complete stale summary", true, domain.SummaryStaleIgnored, true, domain.SyncJobCompleted},
		{"incomplete summary", false, domain.SummaryIncomplete, true, domain.SyncJobPartiallyComplete},
		{"applied summary", true, domain.SummaryApplied, false, domain.SyncJobCompleted},
		{"reconciled summary", true, domain.SummaryReconciled, false, domain.SyncJobCompleted},
		{"legacy result without outcome", true, "", false, domain.SyncJobCompleted},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, job, repo, source, _, _ := syncExecutionFixture(t, domain.SyncJobReconcile)
			registry := metrics.NewRegistry()
			svc.metrics = NewRegistryControlPlaneMetrics(registry)
			application := &syncDispositionApplication{outcome: tc.outcome}
			svc.application = application
			svc.snapshots = &freshnessSnapshotsFixture{initial: []*domain.AccountSnapshot{
				{Source: "snaplink", Dataset: "snaplink.identity", Version: 11, Status: domain.SnapshotFresh},
				{Source: "aero-id", Dataset: "snaplink.identity", Version: 12, Status: domain.SnapshotFresh},
				{Source: "snaplink", Dataset: "snaplink.permissions", Version: 11, Status: domain.SnapshotFresh},
			}}
			svc.connectors[connector.SourceSnaplink] = syncDispositionConnector{
				syncGateSource: source, complete: tc.complete,
				snapshots: []*domain.AccountSnapshot{{Source: "snaplink", Dataset: "snaplink.identity", Version: 9, Status: domain.SnapshotFresh}},
			}

			result, err := svc.execute(t.Context(), job)
			if err != nil || result.ID != job.ID || result.Status != tc.wantJob {
				t.Fatalf("job = %+v/%v, want same job with status %s", result, err, tc.wantJob)
			}
			entry := result.Result["sources"].(map[string]any)["snaplink"].(map[string]any)
			repair, present := entry["repaired_count"]
			if entry["drift_count"] != 1 || present != tc.wantRepair || present && repair != 0 {
				t.Fatalf("source result = %#v, want one observation and repaired_count present=%t", entry, tc.wantRepair)
			}
			if entry["complete"] != tc.complete || entry["count"] != 1 ||
				tc.outcome != "" && entry["application_outcome"] != string(tc.outcome) {
				t.Fatalf("source summary disposition changed: %#v", entry)
			}
			if len(application.requests) != 1 || application.requests[0].Version != 9 || source.summaries.Load() != 1 ||
				len(repo.replays) != 1 || repo.replays[0].State != "resolved" {
				t.Fatal("source read or original replay resolution changed")
			}
			var gauge strings.Builder
			registry.WriteText(&gauge)
			if !strings.Contains(gauge.String(), `aero_control_reconcile_drift_total{source="snaplink"} 1`) {
				t.Fatal("known source drift was not counted independently of projection repair")
			}
		})
	}
}

func TestSyncReconciliationCountsOmissionsOnlyWithinCompleteCoverage(t *testing.T) {
	requested := []domain.AccountDataset{"snaplink.identity", "snaplink.permissions"}
	before := []*domain.AccountSnapshot{
		{Source: "snaplink", Dataset: requested[0], Version: 4},
		{Source: "snaplink", Dataset: requested[1], Version: 4},
	}
	summary := &connector.Summary{Coverage: domain.SummaryCoverage{
		Datasets: []domain.AccountDataset{requested[0]}, Explicit: true,
	}}
	if drift := snapshotDrift(before, summary, connector.SourceSnaplink, requested); drift != 0 {
		t.Fatalf("incomplete reply reported %d omissions", drift)
	}
	summary.Complete = true
	if drift := snapshotDrift(before, summary, connector.SourceSnaplink, requested); drift != 1 {
		t.Fatalf("complete reply reported %d omissions, want one covered omission", drift)
	}
}

func TestSyncExecutionOmitsDispositionWhenSummaryCommitUnresolved(t *testing.T) {
	for _, failResolution := range []bool{false, true} {
		name := "application commit unknown"
		if failResolution {
			name = "replay resolution unknown"
		}
		t.Run(name, func(t *testing.T) {
			svc, job, repo, source, _, _ := syncExecutionFixture(t, domain.SyncJobSync)
			application := &syncDispositionApplication{outcome: domain.SummaryApplied}
			if failResolution {
				svc.repo = unresolvedSummaryReplayRepo{repo}
			} else {
				application.applyErr = &repository.SummaryApplicationError{Kind: repository.SummaryApplyCommitUnknown, Cause: errors.New("commit acknowledgement lost")}
			}
			svc.application = application
			result, err := svc.execute(t.Context(), job)
			if err != nil || result.Status != domain.SyncJobUnknown {
				t.Fatalf("job = %+v: %v, want unknown", result, err)
			}
			entry := result.Result["sources"].(map[string]any)[string(connector.SourceSnaplink)].(map[string]any)
			if _, present := entry["application_outcome"]; present || entry["status"] != "unknown" || entry["error_code"] != "projection.commit_unknown" {
				t.Fatalf("source result = %#v, want original unknown without application outcome", entry)
			}
			if len(application.requests) != 1 || source.summaries.Load() != 1 || len(repo.replays) != 1 || repo.replays[0].State != "pending" {
				t.Fatal("unresolved application did not preserve the original replay")
			}
		})
	}
}
