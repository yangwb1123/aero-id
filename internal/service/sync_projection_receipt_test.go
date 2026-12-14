package service

import (
	"context"
	"errors"
	"testing"

	"github.com/aero/aero-id/internal/connector"
	"github.com/aero/aero-id/internal/domain"
	"github.com/aero/aero-id/internal/repository"
)

type syncProjectionReceiptProbe struct {
	repository.SummaryApplication
	inputs   []repository.SyncSummaryApplicationInput
	applyErr error
}

func (p *syncProjectionReceiptProbe) ApplySyncSummary(_ context.Context,
	input repository.SyncSummaryApplicationInput) (domain.SummaryApplyOutcome, error) {
	p.inputs = append(p.inputs, input)
	return domain.SummaryApplied, p.applyErr
}

func TestSyncProjectionReceiptRecoversOriginalAttempt(t *testing.T) {
	svc, job, repo, source, _, _ := syncExecutionFixture(t, domain.SyncJobSync)
	probe := &syncProjectionReceiptProbe{applyErr: &repository.SummaryApplicationError{Kind: repository.SummaryApplyCommitUnknown}}
	svc.application = probe
	WithSyncProjectionVisibility(true)(svc)
	result, err := svc.execute(t.Context(), job)
	if err != nil || result.Status != domain.SyncJobUnknown || len(probe.inputs) != 1 || len(repo.replays) != 1 {
		t.Fatalf("execution = %+v/%v, receipts = %d/%d", result, err, len(probe.inputs), len(repo.replays))
	}
	first := probe.inputs[0]
	if first.Recovering || first.Region != "local" || first.RequestSHA256 != repo.replays[0].RequestSHA256 || first.ExecutionAttempt != job.Attempt {
		t.Fatalf("execution receipt input = %+v", first)
	}
	probe.applyErr = nil
	claimed := armSyncGateJob(repo.job, "reconcile")
	result, err = svc.reconcileClaimed(t.Context(), claimed)
	if err != nil || result.Status != domain.SyncJobCompleted || len(probe.inputs) != 2 || repo.replays[0].State != "resolved" || source.summaries.Load() != 1 {
		t.Fatalf("recovering = %+v/%v, calls=%d, receipt = %s", result, err, len(probe.inputs), repo.replays[0].State)
	}
	second := probe.inputs[1]
	if !second.Recovering || second.Job.LeaseOwner != claimed.LeaseOwner || second.Job.LeaseOwner == first.Job.LeaseOwner ||
		second.ExecutionAttempt != first.ExecutionAttempt || second.RequestSHA256 != first.RequestSHA256 {
		t.Fatalf("recovery did not retain original receipt binding: %+v", second)
	}
}

func TestSyncProjectionVisibilityRequiresReceiptWriter(t *testing.T) {
	svc, job, _, _, _, _ := syncExecutionFixture(t, domain.SyncJobSync)
	legacy := &fakeSummaryApplication{}
	svc.application = legacy
	WithSyncProjectionVisibility(true)(svc)
	summary := &connector.Summary{Source: connector.SourceSnaplink}
	if _, err := svc.persistSyncSummary(t.Context(), job, nil, connector.SourceSnaplink, nil, summary); !errors.Is(err, repository.ErrSummaryApplicationUnavailable) || len(legacy.requests) != 0 {
		t.Fatalf("missing receipt writer fell back to legacy application: %v", err)
	}
}
