package service

import (
	"context"
	"testing"

	"github.com/aero/aero-id/internal/domain"
	"github.com/aero/aero-id/internal/repository"
)

type erasedSummaryReplayRepo struct{ *syncGateRepo }

func (erasedSummaryReplayRepo) SaveSummaryReplay(context.Context, repository.SummaryReplayInput) error {
	return repository.ErrAccountErased
}

func TestSyncSummaryReplayErasureDefersWithoutApplying(t *testing.T) {
	svc, job, repo, source, _, _ := syncExecutionFixture(t, domain.SyncJobSync)
	svc.repo = erasedSummaryReplayRepo{repo}
	result, err := svc.execute(t.Context(), job)
	if err == nil || requireAppError(t, err).Code != "account.erased" || result != nil || repo.job.Status != domain.SyncJobUnknown {
		t.Fatalf("erasure deferral = %+v/%v, job = %s", result, err, repo.job.Status)
	}
	if source.summaries.Load() != 1 || svc.application.(*syncGateApplication).applied != 0 || len(repo.replays) != 0 {
		t.Fatal("erasure after the source read allowed replay storage or projection application")
	}
	if len(repo.facts) != 1 || repo.facts[0].Action != "sync.execution.blocked" || repo.facts[0].Payload["error_code"] != "account.erased" {
		t.Fatal("erasure was not recorded as a definite execution block")
	}
}
