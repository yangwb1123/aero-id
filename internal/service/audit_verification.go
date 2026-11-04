package service

import (
	"context"
	"errors"
	"fmt"

	"google.golang.org/grpc/codes"

	"github.com/aero/aero-id/internal/domain"
	apperr "github.com/aero/aero-id/internal/pkg/errors"
	"github.com/aero/aero-id/internal/repository"
)

// AuditVerificationService deliberately does not extend AuditLedgerService.
type AuditVerificationService interface {
	VerifyPage(context.Context, domain.AuditVerificationRequest) (*domain.AuditVerificationPage, error)
}

type auditVerificationService struct {
	repo       repository.AuditVerificationRepository
	audit      AuditLedgerService
	permission PermissionChecker
}

func NewAuditVerificationService(repo repository.AuditVerificationRepository, audit AuditLedgerService,
	permission PermissionChecker) (AuditVerificationService, error) {
	for _, dependency := range []any{repo, audit, permission} {
		if isNilExecutionDependency(dependency) {
			return nil, fmt.Errorf("audit verification dependency is unavailable")
		}
	}
	return &auditVerificationService{repo: repo, audit: audit, permission: permission}, nil
}

func (s *auditVerificationService) VerifyPage(ctx context.Context, req domain.AuditVerificationRequest) (*domain.AuditVerificationPage, error) {
	ctx, cancel := AuditVerificationContext(ctx)
	defer cancel()
	identity, err := verifiedControlPlaneIdentity(ctx)
	if err != nil {
		return nil, err
	}
	scope := domain.AuditVerificationScope{Tenant: identity.TenantID, Actor: identity.UID, Client: identity.ClientID, Issuer: identity.Issuer}
	if !scope.Valid() || !domain.AuditVerificationText(identity.Subject, 256) {
		return nil, apperr.Unauthorized("auth.claims_required", "verified identity claims are required")
	}
	if err := s.authorizePage(ctx, scope.Actor); err != nil {
		return nil, err
	}
	if !req.Valid() {
		return nil, apperr.BadRequest("audit.verification_input_invalid", "invalid verification page input")
	}
	page, readErr := s.repo.VerifyPage(ctx, scope, req)
	resultErr := auditVerificationError(readErr)
	if err := s.auditVerificationPageFact(ctx, scope, req, auditVerificationFactProgress(page, readErr), resultErr); err != nil {
		return nil, err
	}
	if resultErr != nil {
		return nil, resultErr
	}
	if page == nil {
		return nil, apperr.Unavailable("audit.verification_unavailable", "audit verification is unavailable")
	}
	return page, nil
}

func (s *auditVerificationService) authorizePage(ctx context.Context, actor string) error {
	return CheckAuditVerificationPermission(ctx, s.permission, actor)
}

func auditVerificationFactProgress(page *domain.AuditVerificationPage, err error) *domain.AuditVerificationPage {
	var failure *repository.AuditVerificationFailure
	if errors.As(err, &failure) {
		return &failure.Progress
	}
	return page
}

// No raw repository details (SQL, hashes, topology) cross the service boundary.
func auditVerificationError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, repository.ErrAuditVerificationInput):
		return apperr.BadRequest("audit.verification_input_invalid", "invalid verification page input")
	case errors.Is(err, repository.ErrAuditVerificationCursor):
		return apperr.BadRequest("audit.verification_cursor_invalid", "invalid or expired verification continuation")
	case errors.Is(err, repository.ErrAuditVerificationIntegrity):
		return &apperr.AppError{Code: "audit.chain_invalid", Message: "audit chain is incomplete or invalid", HTTP: 409, GRPC: codes.FailedPrecondition}
	case errors.Is(err, repository.ErrAuditVerificationBudget):
		return &apperr.AppError{Code: "audit.verification_budget_exceeded", Message: "audit verification byte budget exceeded",
			HTTP: 503, GRPC: codes.ResourceExhausted}
	default:
		return apperr.Unavailable("audit.verification_unavailable", "audit verification is unavailable")
	}
}
