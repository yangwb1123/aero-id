package domain

import "time"

type SyncProjectionVisibilityState string

const (
	SyncProjectionCurrent SyncProjectionVisibilityState = "current"
	SyncProjectionChanged SyncProjectionVisibilityState = "changed"
	SyncProjectionMissing SyncProjectionVisibilityState = "missing"
)

type SyncProjectionVisibilityItem struct {
	Source           string
	Dataset          AccountDataset
	ExecutionAttempt int
	State            SyncProjectionVisibilityState
}

// SyncProjectionVisibility describes an observation of recorded local writes.
// It carries neither a freshness watermark nor a remote operation outcome.
type SyncProjectionVisibility struct {
	JobID      ID
	ObservedAt time.Time
	Items      []SyncProjectionVisibilityItem
}
