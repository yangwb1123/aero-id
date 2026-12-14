package repository

import (
	"context"
	"time"

	"gorm.io/gorm"

	"github.com/aero/aero-id/internal/domain"
)

const syncSummaryApplicationBudget = 10 * time.Second

// SyncSummaryApplication accepts only a checked Sync or Reconcile lease and the
// identity of a persisted request. Generic projection writers cannot mint receipts.
type SyncSummaryApplication interface {
	ApplySyncSummary(context.Context, SyncSummaryApplicationInput) (domain.SummaryApplyOutcome, error)
}

type SyncSummaryApplicationInput struct {
	Job              *domain.SyncJob
	Source           string
	ExecutionAttempt int
	RequestSHA256    string
	Region           string
	Recovering       bool
}

func (r *accountSummaryApplication) ApplySyncSummary(ctx context.Context,
	input SyncSummaryApplicationInput) (domain.SummaryApplyOutcome, error) {
	if r == nil || r.db == nil {
		return "", ErrSummaryApplicationUnavailable
	}
	if !validSyncSummaryApplicationInput(input) {
		return "", ErrSyncReplayStateInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, syncSummaryApplicationBudget)
	defer cancel()
	tx := r.db.WithContext(ctx).Begin()
	if tx.Error != nil {
		return "", summaryRolledBack(tx.Error)
	}
	defer tx.Rollback()
	outcome, err := applyAdmittedSyncSummaryTx(tx, input)
	if err != nil {
		return "", summaryRolledBack(err)
	}
	if err := verifyRecoveryJobLeaseTx(tx, input.Job.ID); err != nil {
		return "", summaryRolledBack(err)
	}
	if err := tx.Commit().Error; err != nil {
		return "", summaryCommitUnknown(err)
	}
	return outcome, nil
}

func validSyncSummaryApplicationInput(input SyncSummaryApplicationInput) bool {
	job := input.Job
	if !validSyncSummaryJob(job) || input.Source == "" || input.Region == "" || len(input.RequestSHA256) != 64 {
		return false
	}
	if input.ExecutionAttempt <= 0 || input.ExecutionAttempt > job.Attempt {
		return false
	}
	if input.Recovering {
		return job.LeaseKind == "reconcile"
	}
	return input.ExecutionAttempt == job.Attempt && (job.LeaseKind == "execute" || job.LeaseKind == "reconcile")
}

func validSyncSummaryJob(job *domain.SyncJob) bool {
	return job != nil && job.ID != (domain.ID{}) && job.AccountID != (domain.ID{}) && job.ActorUID != "" &&
		job.TenantID != "" && job.LeaseOwner != "" && (job.JobType == domain.SyncJobSync || job.JobType == domain.SyncJobReconcile)
}

func applyAdmittedSyncSummaryTx(tx *gorm.DB, input SyncSummaryApplicationInput) (domain.SummaryApplyOutcome, error) {
	epoch, err := lockSyncSummaryWriterTx(tx, input)
	if err != nil {
		return "", err
	}
	replay, err := lockSyncSummaryReplayTx(tx, input)
	if err != nil {
		return "", err
	}
	sealed, err := loadSyncSummaryApplicationReceiptTx(tx, input, replay.Request)
	if err != nil {
		return "", err
	}
	if sealed != nil {
		return sealed.Outcome, nil
	}
	if replay.State == "resolved" {
		if input.Recovering {
			return "", nil // a legacy resolved replay has no sealed disposition
		}
		return "", ErrSyncReplayStateInvalid
	}
	return applyUnsealedSyncSummaryTx(tx, input, epoch, replay.Request)
}

func applyUnsealedSyncSummaryTx(tx *gorm.DB, input SyncSummaryApplicationInput, epoch int64,
	request domain.SummaryApplicationRequest) (domain.SummaryApplyOutcome, error) {
	plan, err := prepareSummaryApplication(&request)
	if err != nil {
		return "", err
	}
	if err := lockSummaryProjectionRowsTx(tx, request.AccountID, request.Source); err != nil {
		return "", err
	}
	// An unsealed original attempt may predate this feature. Reconcile it
	// through the existing projection fences without deriving provenance.
	var refs *[]domain.SummaryMaterializationRef
	if !input.Recovering {
		rows := make([]domain.SummaryMaterializationRef, 0, len(request.RequestedDatasets))
		refs = &rows
	}
	result, err := applySummaryChangesTx(tx, request, plan, refs)
	if err != nil {
		return "", err
	}
	if refs != nil {
		if err := insertSyncSummaryApplicationReceiptTx(tx, input, epoch, result.Outcome, *refs); err != nil {
			return "", err
		}
	}
	return result.Outcome, nil
}
