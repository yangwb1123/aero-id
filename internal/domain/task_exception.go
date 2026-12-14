package domain

import "time"

type TaskExceptionKind string

const (
	TaskExceptionOperation TaskExceptionKind = "operation"
	TaskExceptionSyncJob   TaskExceptionKind = "sync_job"
)

type TaskExceptionClass string

const (
	TaskExceptionUnknown              TaskExceptionClass = "unknown"
	TaskExceptionAuthorizationBlocked TaskExceptionClass = "authorization_blocked"
)

const (
	TaskExceptionAuthorizationDeniedCode      = "operation.authorization_denied"
	TaskExceptionAuthorizationUnavailableCode = "operation.authorization_unavailable"
)

type TaskExceptionQuery struct {
	Kind     TaskExceptionKind
	Class    TaskExceptionClass
	From, To time.Time
	Limit    int
	Cursor   ID
}

func (q TaskExceptionQuery) Valid() bool {
	kindValid := q.Kind == TaskExceptionOperation || q.Kind == TaskExceptionSyncJob
	classValid := q.Class == "" || q.Class == TaskExceptionUnknown ||
		(q.Class == TaskExceptionAuthorizationBlocked && q.Kind == TaskExceptionOperation)
	return kindValid && classValid &&
		q.From.Before(q.To) && q.To.Sub(q.From) <= 24*time.Hour &&
		q.Limit >= 1 && q.Limit <= MaxPageLimit
}

type TaskException struct {
	ID        ID                `json:"id"`
	Kind      TaskExceptionKind `json:"kind"`
	Status    string            `json:"status"`
	ErrorCode string            `json:"error_code,omitempty"`
	CreatedAt time.Time         `json:"created_at"`
	UpdatedAt time.Time         `json:"updated_at"`
}

type TaskExceptionPage struct {
	Items      []TaskException
	NextCursor ID
	Dense      bool
}
