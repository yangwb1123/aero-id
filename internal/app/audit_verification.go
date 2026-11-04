package app

import (
	"github.com/aero/aero-id/internal/middleware"
	"github.com/aero/aero-id/internal/repository"
	"github.com/aero/aero-id/internal/service"
)

func buildAuditVerificationService(deps serviceDependencies, permission middleware.PermissionChecker) (service.AuditVerificationService, error) {
	repo, err := repository.NewAuditVerificationRepository(deps.gdb,
		repository.AuditLedgerConfig{SigningKey: deps.cfg.AuditLedger.SigningKey})
	if err != nil {
		return nil, err
	}
	return service.NewAuditVerificationService(repo, deps.auditLedger, permission)
}
