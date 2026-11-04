package repository

import (
	"errors"

	"github.com/aero/aero-id/internal/domain"
)

var (
	ErrAuditVerificationInput       = errors.New("audit verification input invalid")
	ErrAuditVerificationCursor      = errors.New("audit verification continuation invalid")
	ErrAuditVerificationIntegrity   = errors.New("audit verification chain invalid")
	ErrAuditVerificationBudget      = errors.New("audit verification byte budget exceeded")
	ErrAuditVerificationUnavailable = errors.New("audit verification unavailable")
)

// AuditVerificationFailure preserves only authenticated, redacted progress for
// the service's failure fact. It is never a transport response or raw proof.
type AuditVerificationFailure struct {
	Cause    error
	Progress domain.AuditVerificationPage
}

func (e *AuditVerificationFailure) Error() string { return "audit verification page failed" }
func (e *AuditVerificationFailure) Unwrap() error { return e.Cause }

func auditVerificationFailure(state auditVerificationCursor, cause error) error {
	return &AuditVerificationFailure{Cause: cause, Progress: domain.AuditVerificationPage{
		Source: state.Source, Partition: state.Partition, Head: state.Head, Last: state.Last,
		Limit: state.Limit, VerifiedCount: state.Last.ChainSequence, Status: "failed",
	}}
}
