package repository

import (
	"bytes"
	"encoding/json"
	"errors"
	"time"

	"gorm.io/datatypes"
	"gorm.io/gorm"

	"github.com/aero/aero-id/internal/domain"
)

type summarySnapshotMaterialization struct {
	Snapshot accountSnapshotRow `gorm:"embedded"`
	Revision *domain.ID         `gorm:"column:local_revision;->"`
}

func createSummarySnapshotRow(tx *gorm.DB, row *accountSnapshotRow, ref *domain.SummaryMaterializationRef) *gorm.DB {
	if ref == nil {
		return tx.Create(row)
	}
	materialized := summarySnapshotMaterialization{Snapshot: *row}
	result := tx.Table(row.TableName()).Create(&materialized)
	if result.Error == nil && result.RowsAffected > 0 {
		if materialized.Snapshot.ID == (domain.ID{}) || materialized.Revision == nil || *materialized.Revision == (domain.ID{}) {
			result.AddError(ErrSyncReplayStateInvalid)
			return result
		}
		*row = materialized.Snapshot
		ref.SnapshotID, ref.Revision = row.ID, *materialized.Revision
	}
	return result
}

type syncSummaryApplicationReceiptRow struct {
	JobID            domain.ID      `gorm:"column:job_id;primaryKey"`
	Source           string         `gorm:"column:source;primaryKey"`
	ExecutionAttempt int            `gorm:"column:execution_attempt;primaryKey"`
	RequestSHA256    string         `gorm:"column:request_sha256"`
	HomeRegion       string         `gorm:"column:home_region"`
	WriterEpoch      int64          `gorm:"column:writer_epoch"`
	Outcome          string         `gorm:"column:outcome"`
	Refs             datatypes.JSON `gorm:"column:refs"`
	SealedAt         time.Time      `gorm:"column:sealed_at;default:(-)"`
}

func (syncSummaryApplicationReceiptRow) TableName() string {
	return "sync_job_summary_application_receipts"
}

func loadSyncSummaryApplicationReceiptTx(tx *gorm.DB, input SyncSummaryApplicationInput,
	request domain.SummaryApplicationRequest) (*domain.SummaryApplicationReceipt, error) {
	var row syncSummaryApplicationReceiptRow
	err := tx.Where("job_id = ? AND source = ? AND execution_attempt = ?",
		input.Job.ID, input.Source, input.ExecutionAttempt).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return syncSummaryApplicationReceiptFromRow(row, input.RequestSHA256, request)
}

func syncSummaryApplicationReceiptFromRow(row syncSummaryApplicationReceiptRow, digest string,
	request domain.SummaryApplicationRequest) (*domain.SummaryApplicationReceipt, error) {
	receipt := &domain.SummaryApplicationReceipt{JobID: row.JobID, Source: row.Source, ExecutionAttempt: row.ExecutionAttempt,
		RequestSHA256: row.RequestSHA256, HomeRegion: row.HomeRegion, WriterEpoch: row.WriterEpoch,
		Outcome: domain.SummaryApplyOutcome(row.Outcome), SealedAt: row.SealedAt}
	decoder := json.NewDecoder(bytes.NewReader(row.Refs))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&receipt.Refs); err != nil {
		return nil, ErrSyncReplayStateInvalid
	}
	if !validSyncSummaryApplicationReceipt(receipt, digest, request) {
		return nil, ErrSyncReplayStateInvalid
	}
	return receipt, nil
}

func validSyncSummaryApplicationReceipt(receipt *domain.SummaryApplicationReceipt, digest string, request domain.SummaryApplicationRequest) bool {
	if receipt.RequestSHA256 != digest || receipt.HomeRegion == "" || receipt.WriterEpoch < 0 ||
		receipt.SealedAt.IsZero() || receipt.Refs == nil || len(receipt.Refs) > len(request.RequestedDatasets) {
		return false
	}
	return validSyncSummaryReceiptOutcome(receipt, request)
}

func validSyncSummaryReceiptOutcome(receipt *domain.SummaryApplicationReceipt, request domain.SummaryApplicationRequest) bool {
	switch receipt.Outcome {
	case domain.SummaryStaleIgnored:
		return len(receipt.Refs) == 0
	case domain.SummaryIncomplete:
		return !summaryApplicationComplete(request) && len(receipt.Refs) == 0
	case domain.SummaryApplied:
		return summaryApplicationComplete(request) && validSyncSummaryMaterializationRefs(receipt.Refs, request.RequestedDatasets)
	case domain.SummaryReconciled:
		return request.Reconcile && summaryApplicationComplete(request) && validSyncSummaryMaterializationRefs(receipt.Refs, request.RequestedDatasets)
	default:
		return false
	}
}

func validSyncSummaryMaterializationRefs(refs []domain.SummaryMaterializationRef, requested []domain.AccountDataset) bool {
	var previous domain.AccountDataset
	for _, ref := range refs {
		if ref.Dataset <= previous || !containsDataset(requested, ref.Dataset) ||
			ref.SnapshotID == (domain.ID{}) || ref.Revision == (domain.ID{}) {
			return false
		}
		previous = ref.Dataset
	}
	return true
}

func insertSyncSummaryApplicationReceiptTx(tx *gorm.DB, input SyncSummaryApplicationInput, epoch int64,
	outcome domain.SummaryApplyOutcome, refs []domain.SummaryMaterializationRef) error {
	encoded, err := json.Marshal(refs)
	if err != nil {
		return err
	}
	row := syncSummaryApplicationReceiptRow{JobID: input.Job.ID, Source: input.Source,
		ExecutionAttempt: input.ExecutionAttempt, RequestSHA256: input.RequestSHA256,
		HomeRegion: input.Region, WriterEpoch: epoch, Outcome: string(outcome), Refs: datatypes.JSON(encoded)}
	return tx.Omit("SealedAt").Create(&row).Error
}
