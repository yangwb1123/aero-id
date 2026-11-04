package service

import (
	"context"
	"time"

	"github.com/aero/aero-id/internal/domain"
	apperr "github.com/aero/aero-id/internal/pkg/errors"
)

const auditVerificationWorkflowTimeout = 5 * time.Second

// AuditVerificationContext bounds only the new verification page workflow.
// Transports start it before coarse RBAC; VerifyPage also applies it for direct
// callers. WithTimeout preserves an existing earlier deadline, so service entry
// cannot renew the transport budget. Authorization, reads and durable audit all
// receive this context. Cancellation is not a claim of transaction rollback.
func AuditVerificationContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, auditVerificationWorkflowTimeout)
}

// CheckAuditVerificationPermission is shared by the two independent current
// audit.read checks (transport and service). It never grants on an unavailable
// dependency or adopts a result returned after cancellation. The checker must
// honor ctx for its I/O; this cannot forcibly stop an uncooperative implementation.
func CheckAuditVerificationPermission(ctx context.Context, checker PermissionChecker, actor string) error {
	if isNilExecutionDependency(checker) {
		return apperr.Unavailable("audit.authorization_unavailable", "audit permission check is unavailable")
	}
	allowed, err := checker.HasPermission(ctx, actor, domain.PermAuditRead)
	if err != nil || ctx.Err() != nil {
		return apperr.Unavailable("audit.authorization_unavailable", "audit permission check is unavailable")
	}
	if !allowed {
		return apperr.Forbidden("auth.forbidden", "insufficient permissions")
	}
	return nil
}
