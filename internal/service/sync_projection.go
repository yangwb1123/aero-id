package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"

	"github.com/aero/aero-id/internal/connector"
	"github.com/aero/aero-id/internal/domain"
	apperr "github.com/aero/aero-id/internal/pkg/errors"
	"github.com/aero/aero-id/internal/repository"
)

func summaryIsComplete(summary *connector.Summary) bool {
	return summary != nil && summary.Complete && len(summary.SkippedDatasets) == 0
}

func syncSummaryStatus(summary *connector.Summary) (string, bool) {
	if !summaryIsComplete(summary) {
		return "partial", true
	}
	return "synced", false
}

func syncSummarySourceResult(summary *connector.Summary, outcome domain.SummaryApplyOutcome) (map[string]any, bool) {
	status, partial := syncSummaryStatus(summary)
	result := map[string]any{"status": status, "count": len(summary.Snapshots), "complete": !partial}
	switch outcome {
	case domain.SummaryApplied, domain.SummaryStaleIgnored, domain.SummaryReconciled, domain.SummaryIncomplete:
		result["application_outcome"] = string(outcome)
	}
	if partial {
		result["error_code"] = "source.summary_incomplete"
	}
	if len(summary.SkippedDatasets) > 0 {
		result["skipped_datasets"] = summary.SkippedDatasets
	}
	return result, partial
}

func summaryPersistenceStatus(err error) (string, string, bool) {
	if errors.Is(err, repository.ErrAccountErased) {
		return "erased", "account.erased", false
	}
	var summaryErr *repository.SummaryApplicationError
	if errors.As(err, &summaryErr) && summaryErr.Kind == repository.SummaryApplyCommitUnknown {
		return "unknown", "projection.commit_unknown", true
	}
	return "projection_error", "projection.write_failed", false
}

//nolint:cyclop // persistence capability, ambiguity classification, and replay resolution are one atomic protocol.
func (s *syncJobService) persistSyncSummary(ctx context.Context, job *domain.SyncJob, account *domain.Account,
	source connector.Source, requested []domain.AccountDataset, summary *connector.Summary) (domain.SummaryApplyOutcome, error) {
	if summary == nil {
		return "", &connector.RemoteError{Source: source, Kind: connector.ErrorInvalid, Code: "source.empty_summary"}
	}
	recovery, hasRecovery := s.repo.(repository.SyncJobRecoveryRepository)
	if s.application == nil || (s.projectionVisibility && !hasRecovery) {
		return "", repository.ErrSummaryApplicationUnavailable
	}
	request := redactSummaryRequest(summaryApplicationRequest(job, account, source, requested, summary))
	var digest string
	if hasRecovery {
		savedDigest, err := saveSyncSummaryReplay(ctx, recovery, job, request)
		if err != nil {
			return "", err
		}
		digest = savedDigest
	}
	if err := s.checkSyncExecution(ctx, job, false); err != nil {
		return "", err
	}
	outcome, err := s.applySyncSummary(ctx, job, request, digest, hasRecovery)
	if err != nil {
		return "", err
	}
	if hasRecovery {
		if err := recovery.ResolveSummaryReplay(repository.WithSyncJobWorker(ctx, job.LeaseOwner), job.ID,
			string(source), job.Attempt, digest); err != nil {
			// Projection application already returned success, but the durable
			// replay receipt is unresolved. Treat the combined outcome as unknown
			// so the recovery worker, not a fresh source read, resolves it.
			return "", &repository.SummaryApplicationError{Kind: repository.SummaryApplyCommitUnknown, Cause: err}
		}
	}
	return outcome, nil
}

func saveSyncSummaryReplay(ctx context.Context, recovery repository.SyncJobRecoveryRepository,
	job *domain.SyncJob, request domain.SummaryApplicationRequest) (string, error) {
	persistCtx := repository.WithSyncJobWorker(ctx, job.LeaseOwner)
	err := recovery.SaveSummaryReplay(persistCtx, repository.SummaryReplayInput{JobID: job.ID,
		Source: request.Source, ExecutionAttempt: job.Attempt, Request: request})
	switch {
	case errors.Is(err, repository.ErrAccountErased):
		return "", apperr.Forbidden("account.erased", "account is erased")
	case errors.Is(err, repository.ErrSyncReplayConflict), errors.Is(err, repository.ErrSyncReplayStateInvalid):
		return "", err
	case err != nil:
		// A transaction error may have happened after the insert committed.
		// Recover from the durable row before applying its projection.
		return "", &repository.SummaryApplicationError{Kind: repository.SummaryApplyCommitUnknown, Cause: err}
	}
	// Projection application can fill nested rows in place. Keep the digest
	// of the original request that was saved for recovery.
	_, digest, err := summaryRequestDigest(request)
	return digest, err
}

func (s *syncJobService) applySyncSummary(ctx context.Context, job *domain.SyncJob,
	request domain.SummaryApplicationRequest, digest string, hasRecovery bool) (domain.SummaryApplyOutcome, error) {
	outcome, err := s.writeSyncSummary(ctx, job, request, digest)
	if err == nil {
		return outcome, nil
	}
	var applyErr *repository.SummaryApplicationError
	if hasRecovery && errors.As(err, &applyErr) && applyErr.Kind == repository.SummaryApplyCommitUnknown {
		if stateRepo, ok := s.repo.(repository.SummaryReplayStateRepository); ok {
			markCtx := syncRecoveryContext(ctx, job.LeaseOwner)
			if stateErr := stateRepo.MarkSummaryReplayUnknown(markCtx, job.ID, request.Source, job.Attempt); stateErr != nil {
				return "", errors.Join(err, stateErr)
			}
		}
	}
	return "", err
}

func summaryApplicationRequest(job *domain.SyncJob, account *domain.Account, source connector.Source,
	requested []domain.AccountDataset, summary *connector.Summary) domain.SummaryApplicationRequest {
	accountID := job.AccountID
	if accountID == (domain.ID{}) && account != nil {
		accountID = account.ID
	}
	return domain.SummaryApplicationRequest{AccountID: accountID, Source: string(source), SourceRegion: summary.SourceRegion,
		Version: summary.Version, RequestedDatasets: append([]domain.AccountDataset(nil), requested...), Coverage: summary.Coverage,
		Complete: summary.Complete, SkippedDatasets: append([]string(nil), summary.SkippedDatasets...),
		Reconcile: job.JobType == domain.SyncJobReconcile, Snapshots: summary.Snapshots, Sources: summary.Sources, Memberships: summary.Memberships}
}

func summaryRequestDigest(request domain.SummaryApplicationRequest) ([]byte, string, error) {
	data, err := json.Marshal(request)
	if err != nil {
		return nil, "", err
	}
	sum := sha256.Sum256(data)
	return data, hex.EncodeToString(sum[:]), nil
}
