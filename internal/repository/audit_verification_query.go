package repository

import (
	"errors"

	"gorm.io/datatypes"
	"gorm.io/gorm"

	"github.com/aero/aero-id/internal/domain"
)

const (
	auditVerificationMaxPayloadBytes = 64 * 1024
	auditVerificationMaxRowBytes     = 80 * 1024
	auditVerificationMaxPageBytes    = 8 * 1024 * 1024
)

func auditVerificationBase(tx *gorm.DB, state auditVerificationCursor) *gorm.DB {
	return tx.Model(&auditLedgerRow{}).Where("tenant_id = ? AND source = ? AND partition_key = ?", state.Scope.Tenant, state.Source, state.Partition)
}

func loadAuditVerificationEndpoint(tx *gorm.DB, state auditVerificationCursor, sequence int64) (*domain.AuditVerificationHead, error) {
	q := auditVerificationBase(tx, state).Select("id, chain_sequence, " +
		"CASE WHEN octet_length(record_hash) = 64 THEN record_hash ELSE '' END AS record_hash, signature_version")
	if sequence > 0 {
		q = q.Where("chain_sequence = ?", sequence)
	}
	var row auditLedgerRow
	err := q.Order("chain_sequence DESC").Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	head := auditVerificationHeadOf(&row)
	if !validAuditVerificationHead(head) {
		return nil, ErrAuditVerificationIntegrity
	}
	return &head, nil
}

func auditVerificationEndpoints(tx *gorm.DB, state *auditVerificationCursor) error {
	head, err := loadAuditVerificationEndpoint(tx, *state, state.Head.ChainSequence)
	if err != nil {
		return err
	}
	if state.Head.ChainSequence == 0 {
		if head != nil {
			state.Head = *head
		}
		return nil
	}
	if head == nil || *head != state.Head {
		return ErrAuditVerificationIntegrity
	}
	last, err := loadAuditVerificationEndpoint(tx, *state, state.Last.ChainSequence)
	if err != nil {
		return err
	}
	if last == nil || *last != state.Last {
		return ErrAuditVerificationIntegrity
	}
	return nil
}

type auditVerificationBoundedRow struct {
	RowData      datatypes.JSON `gorm:"column:row_data"`
	RowBytes     int64          `gorm:"column:row_bytes"`
	PayloadBytes int64          `gorm:"column:payload_bytes"`
}

// CASE bounds the entire serialized row BEFORE it crosses the database driver.
// A giant payload or another giant text column produces NULL, never a loaded
// unbounded fact. Limit * max row bytes fits the independent total page budget.
func readAuditVerificationRows(tx *gorm.DB, state auditVerificationCursor) ([]auditLedgerRow, error) {
	var bounded []auditVerificationBoundedRow
	err := tx.Raw(`SELECT
 CASE WHEN octet_length(to_jsonb(a)::text) <= ? AND octet_length(payload::text) <= ?
 THEN to_jsonb(a) ELSE NULL END AS row_data,
 octet_length(to_jsonb(a)::text) AS row_bytes, octet_length(payload::text) AS payload_bytes
 FROM audit_ledger a WHERE tenant_id = ? AND source = ? AND partition_key = ?
 AND chain_sequence > ? AND chain_sequence <= ? ORDER BY chain_sequence ASC LIMIT ?`,
		auditVerificationMaxRowBytes, auditVerificationMaxPayloadBytes, state.Scope.Tenant, state.Source, state.Partition,
		state.Last.ChainSequence, state.Head.ChainSequence, state.Limit).Scan(&bounded).Error
	if err != nil {
		return nil, err
	}
	return decodeAuditVerificationRows(bounded)
}
