package repository

import (
	"encoding/json"
	"time"

	"github.com/google/uuid"
	"gorm.io/datatypes"

	"github.com/aero/aero-id/internal/domain"
)

// This wire projection only decodes the bounded PostgreSQL row JSON. Hashing
// and canonical payload verification remain in the original ledger helpers.
type auditVerificationWireRow struct {
	ID               uuid.UUID      `json:"id"`
	HashVersion      int            `json:"hash_version"`
	ChainSequence    int64          `json:"chain_sequence"`
	Source           string         `json:"source"`
	SourceRegion     string         `json:"source_region"`
	PartitionKey     string         `json:"partition_key"`
	EventID          *uuid.UUID     `json:"event_id"`
	OperationID      *uuid.UUID     `json:"operation_id"`
	CorrelationID    *uuid.UUID     `json:"correlation_id"`
	CausationID      *uuid.UUID     `json:"causation_id"`
	TraceID          string         `json:"trace_id"`
	RequestID        string         `json:"request_id"`
	ActorUID         string         `json:"actor_uid"`
	AccountID        *uuid.UUID     `json:"account_id"`
	TenantID         string         `json:"tenant_id"`
	Action           string         `json:"action"`
	ResourceType     string         `json:"resource_type"`
	ResourceID       string         `json:"resource_id"`
	OccurredAt       time.Time      `json:"occurred_at"`
	Payload          datatypes.JSON `json:"payload"`
	PayloadHash      string         `json:"payload_hash"`
	PreviousHash     string         `json:"previous_hash"`
	RecordHash       string         `json:"record_hash"`
	SignatureVersion int            `json:"signature_version"`
	Signature        string         `json:"signature"`
	CreatedAt        time.Time      `json:"created_at"`
}

func decodeAuditVerificationRows(bounded []auditVerificationBoundedRow) ([]auditLedgerRow, error) {
	result := make([]auditLedgerRow, 0, len(bounded))
	var total int64
	for _, row := range bounded {
		total += row.RowBytes
		if row.RowBytes > auditVerificationMaxRowBytes || row.PayloadBytes > auditVerificationMaxPayloadBytes ||
			total > auditVerificationMaxPageBytes || len(row.RowData) == 0 {
			return nil, ErrAuditVerificationBudget
		}
		var wire auditVerificationWireRow
		if err := json.Unmarshal(row.RowData, &wire); err != nil {
			return nil, ErrAuditVerificationIntegrity
		}
		result = append(result, auditVerificationLedgerRow(wire))
	}
	return result, nil
}

func auditVerificationLedgerRow(w auditVerificationWireRow) auditLedgerRow {
	return auditLedgerRow{ID: w.ID, HashVersion: w.HashVersion, ChainSequence: w.ChainSequence, Source: w.Source,
		SourceRegion: w.SourceRegion, PartitionKey: w.PartitionKey, EventID: w.EventID, OperationID: w.OperationID,
		CorrelationID: w.CorrelationID, CausationID: w.CausationID, TraceID: w.TraceID, RequestID: w.RequestID, ActorUID: w.ActorUID,
		AccountID: w.AccountID, TenantID: w.TenantID, Action: w.Action, ResourceType: w.ResourceType, ResourceID: w.ResourceID,
		OccurredAt: w.OccurredAt, Payload: w.Payload, PayloadHash: w.PayloadHash, PreviousHash: w.PreviousHash, RecordHash: w.RecordHash,
		SignatureVersion: w.SignatureVersion, Signature: w.Signature, CreatedAt: w.CreatedAt}
}

func verifyAuditVerificationRow(key []byte, previous string, signatureVersion int, sequence int64, row *auditLedgerRow) (string, int, error) {
	if row.ChainSequence != sequence || row.HashVersion < 0 || row.HashVersion > 2 {
		return "", 0, ErrAuditVerificationIntegrity
	}
	if row.SignatureVersion < 0 || row.SignatureVersion > 1 {
		return "", 0, ErrAuditVerificationIntegrity
	}
	hash, version, err := verifyAuditRow(key, previous, signatureVersion, row)
	if err != nil {
		return "", 0, ErrAuditVerificationIntegrity
	}
	return hash, version, nil
}

func auditVerificationHeadOf(row *auditLedgerRow) domain.AuditVerificationHead {
	return domain.AuditVerificationHead{ID: row.ID.String(), ChainSequence: row.ChainSequence,
		RecordHash: row.RecordHash, SignatureVersion: row.SignatureVersion}
}
