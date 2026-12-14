package service

import (
	"context"
	"errors"
	"time"

	"github.com/aero/aero-id/internal/domain"
	apperr "github.com/aero/aero-id/internal/pkg/errors"
	"github.com/aero/aero-id/internal/repository"
)

type SyncProjectionVisibilityReader interface {
	ObserveSyncProjectionVisibility(context.Context, domain.ID) (*domain.SyncProjectionVisibility, error)
}

type syncProjectionVisibilityService struct {
	repo       repository.SyncProjectionVisibilityRepository
	permission PermissionChecker
	region     string
	enabled    bool
}

func NewSyncProjectionVisibilityService(repo repository.SyncProjectionVisibilityRepository,
	permission PermissionChecker, region string, enabled bool) SyncProjectionVisibilityReader {
	return &syncProjectionVisibilityService{repo: repo, permission: permission, region: region, enabled: enabled}
}

func SyncProjectionVisibilityContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, 3*time.Second)
}

func (s *syncProjectionVisibilityService) ObserveSyncProjectionVisibility(ctx context.Context,
	jobID domain.ID) (*domain.SyncProjectionVisibility, error) {
	ctx, cancel := SyncProjectionVisibilityContext(ctx)
	defer cancel()
	identity, err := verifiedControlPlaneIdentity(ctx)
	if err != nil {
		return nil, err
	}
	if !s.available() {
		return nil, apperr.Unavailable("sync.projection_visibility_unavailable", "projection visibility verification is unavailable")
	}
	if jobID == (domain.ID{}) {
		return nil, apperr.BadRequest("sync.job_id_invalid", "sync job ID is invalid")
	}
	if err := s.authorize(ctx, identity.UID); err != nil {
		return nil, err
	}
	return s.observeAuthorized(ctx, identity, jobID)
}

func (s *syncProjectionVisibilityService) available() bool {
	return s.enabled && !isNilExecutionDependency(s.repo) && s.region != ""
}

func (s *syncProjectionVisibilityService) observeAuthorized(ctx context.Context,
	identity *domain.TokenIdentity, jobID domain.ID) (*domain.SyncProjectionVisibility, error) {
	fact := buildAuditFact(ctx, AuditFactInput{Source: "aero-id", SourceRegion: s.region, Action: "sync.projection_visibility.read",
		ResourceType: "sync_job", ResourceID: jobID.String()})
	fact.EventID = fact.ID
	page, err := s.repo.ObserveSyncProjectionVisibilityWithAudit(ctx, repository.SyncProjectionVisibilityScope{
		JobID: jobID, Tenant: identity.TenantID, Actor: identity.UID,
		Issuer: identity.Issuer, Subject: identity.Subject, Region: s.region,
	}, fact)
	if errors.Is(err, repository.ErrNotFound) {
		return nil, apperr.NotFound("sync.not_found", "sync job not found")
	}
	if err != nil || ctx.Err() != nil {
		failure := apperr.Unavailable("sync.projection_visibility_read_failed", "projection visibility read or audit persistence failed")
		return nil, failure.Wrap(errors.Join(err, ctx.Err()))
	}
	if page.JobID != jobID || page.ObservedAt.IsZero() {
		return nil, apperr.Unavailable("sync.projection_visibility_read_failed", "projection visibility observation is unavailable")
	}
	return &page, nil
}

func (s *syncProjectionVisibilityService) authorize(ctx context.Context, actor string) error {
	unavailable := apperr.Unavailable("sync.projection_visibility_authorization_unavailable", "current sync authorization is unavailable")
	if isNilExecutionDependency(s.permission) {
		return unavailable
	}
	allowed, err := s.permission.HasPermission(ctx, actor, domain.PermSourceSync)
	if err != nil || ctx.Err() != nil {
		return unavailable
	}
	if !allowed {
		return apperr.Forbidden("auth.forbidden", "current sync permission is required")
	}
	return nil
}
