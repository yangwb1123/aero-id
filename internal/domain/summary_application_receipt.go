package domain

import "time"

// SummaryMaterializationRef identifies a single local snapshot write. Revision
// supports equality within its writer cell and carries no ordering semantics.
type SummaryMaterializationRef struct {
	Dataset    AccountDataset `json:"dataset"`
	SnapshotID ID             `json:"snapshot_id"`
	Revision   ID             `json:"revision"`
}

// SummaryApplicationReceipt records the disposition of one original Sync or
// Reconcile replay. Refs contain only rows materialized by that transaction.
type SummaryApplicationReceipt struct {
	JobID            ID
	Source           string
	ExecutionAttempt int
	RequestSHA256    string
	HomeRegion       string
	WriterEpoch      int64
	Outcome          SummaryApplyOutcome
	Refs             []SummaryMaterializationRef
	SealedAt         time.Time
}
