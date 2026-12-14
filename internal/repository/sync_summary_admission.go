package repository

import (
	"encoding/json"
	"errors"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/aero/aero-id/internal/domain"
)

func lockSyncSummaryWriterTx(tx *gorm.DB, input SyncSummaryApplicationInput) (int64, error) {
	job := input.Job
	var directory regionDirectoryRow
	share := clause.Locking{Strength: clause.LockingStrengthShare}
	if err := tx.Clauses(share).Where("tenant_id = ? AND account_id = ? AND home_region = ?",
		job.TenantID, job.AccountID, input.Region).Take(&directory).Error; err != nil {
		return 0, syncSummaryLeaseError(err)
	}
	var epoch regionEpochRow
	if err := tx.Clauses(share).Where("region = ?", directory.HomeRegion).Take(&epoch).Error; err != nil {
		return 0, syncSummaryLeaseError(err)
	}
	if epoch.Epoch != directory.FencedEpoch {
		return 0, ErrSyncJobLeaseLost
	}
	account, err := lockAccountDispositionTx(tx, job.AccountID)
	if err != nil {
		return 0, syncSummaryLeaseError(err)
	}
	if account.Status == string(domain.AccountErased) {
		return 0, ErrAccountErased
	}
	if account.TenantID != job.TenantID || account.HomeRegion != input.Region || account.Status != string(domain.AccountActive) {
		return 0, ErrSyncJobLeaseLost
	}
	return epoch.Epoch, nil
}

func syncSummaryLeaseError(err error) error {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ErrSyncJobLeaseLost
	}
	return err
}

func lockSyncSummaryReplayTx(tx *gorm.DB, input SyncSummaryApplicationInput) (SummaryReplay, error) {
	job, err := lockRecoveryJobTx(tx, input.Job.ID, input.Job.LeaseOwner)
	if err != nil {
		return SummaryReplay{}, err
	}
	if !sameSyncExecutionRow(job, input.Job) || job.Attempt != input.Job.Attempt {
		return SummaryReplay{}, ErrSyncJobLeaseLost
	}
	var row summaryReplayRow
	err = tx.Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).Where(
		"job_id = ? AND source = ? AND execution_attempt = ? AND request_sha256 = ?",
		input.Job.ID, input.Source, input.ExecutionAttempt, input.RequestSHA256).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return SummaryReplay{}, ErrSyncReplayStateInvalid
	}
	if err != nil {
		return SummaryReplay{}, err
	}
	replay, err := summaryReplayFromRow(&row)
	if err != nil {
		return SummaryReplay{}, err
	}
	if replay.Request.AccountID != input.Job.AccountID || replay.Request.Reconcile != (input.Job.JobType == domain.SyncJobReconcile) ||
		!syncSummaryReplayInJobScope(replay.Request, job.Request) {
		return SummaryReplay{}, ErrSyncReplayStateInvalid
	}
	return replay, nil
}

func syncSummaryReplayInJobScope(request domain.SummaryApplicationRequest, jobRequest []byte) bool {
	required := syncSummarySourceScope(jobRequest, request.Source)
	if len(required) == 0 || len(required) != len(request.RequestedDatasets) {
		return false
	}
	for _, dataset := range request.RequestedDatasets {
		if !required[dataset] {
			return false
		}
		delete(required, dataset)
	}
	return true
}

func syncSummarySourceScope(jobRequest []byte, source string) map[domain.AccountDataset]bool {
	var scope struct {
		Datasets []domain.AccountDataset `json:"datasets"`
	}
	if err := json.Unmarshal(jobRequest, &scope); err != nil {
		return nil
	}
	seen := make(map[domain.AccountDataset]bool, len(scope.Datasets))
	required := make(map[domain.AccountDataset]bool)
	for _, dataset := range scope.Datasets {
		descriptor, known := domain.DatasetDescriptorOf(dataset)
		if !known || seen[dataset] {
			return nil
		}
		seen[dataset] = true
		if descriptor.Source == source {
			required[dataset] = true
		}
	}
	return required
}
