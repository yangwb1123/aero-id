package service

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/aero/aero-id/internal/domain"
	"github.com/aero/aero-id/internal/pkg/idgen"
	"github.com/aero/aero-id/internal/repository"
)

type projectionVisibilityReaderFunc func(context.Context, repository.SyncProjectionVisibilityScope, *domain.AuditFact) (domain.SyncProjectionVisibility, error)

func (f projectionVisibilityReaderFunc) ObserveSyncProjectionVisibilityWithAudit(ctx context.Context,
	scope repository.SyncProjectionVisibilityScope, fact *domain.AuditFact) (domain.SyncProjectionVisibility, error) {
	return f(ctx, scope, fact)
}

func TestSyncProjectionVisibilityVerifiedScopeAndFreshReadAudit(t *testing.T) {
	ctx, cancel := context.WithTimeout(auditVerificationContext(t), time.Second)
	defer cancel()
	deadline, _ := ctx.Deadline()
	id := idgen.NewID()
	expectedScope := repository.SyncProjectionVisibilityScope{JobID: id, Tenant: "tenant", Actor: "actor", Issuer: "issuer", Subject: "subject", Region: "us-west"}
	var auditIDs []domain.ID
	reader := projectionVisibilityReaderFunc(func(ctx context.Context, scope repository.SyncProjectionVisibilityScope,
		fact *domain.AuditFact) (domain.SyncProjectionVisibility, error) {
		actualDeadline, _ := ctx.Deadline()
		if scope != expectedScope || !actualDeadline.Equal(deadline) || fact.TenantID != "tenant" || fact.ActorUID != "actor" ||
			fact.RequestID != "request" || fact.TraceID != "trace" || fact.Action != "sync.projection_visibility.read" ||
			fact.Source != "aero-id" || fact.SourceRegion != "us-west" || fact.ResourceType != "sync_job" || fact.ResourceID != id.String() ||
			fact.EventID != fact.ID || fact.ID == (domain.ID{}) || len(fact.Payload) != 0 {
			t.Fatalf("unexpected observation scope, budget or audit fact: %+v %+v", scope, fact)
		}
		auditIDs = append(auditIDs, fact.ID)
		return domain.SyncProjectionVisibility{JobID: id, ObservedAt: time.Now().UTC()}, nil
	})
	checker := capabilityPermissions(func(ctx context.Context, actor, permission string) (bool, error) {
		actualDeadline, _ := ctx.Deadline()
		if actor != "actor" || permission != domain.PermSourceSync || !actualDeadline.Equal(deadline) {
			t.Fatalf("unexpected authorization actor, permission or budget: %q %q %v", actor, permission, actualDeadline)
		}
		return true, nil
	})
	svc := NewSyncProjectionVisibilityService(reader, checker, "us-west", true)
	for range 2 {
		if page, err := svc.ObserveSyncProjectionVisibility(ctx, id); err != nil || page.JobID != id {
			t.Fatalf("authorized observation = %+v, %v", page, err)
		}
	}
	if len(auditIDs) != 2 || auditIDs[0] == auditIDs[1] {
		t.Fatalf("duplicate read audit IDs: %v", auditIDs)
	}
}

func TestSyncProjectionVisibilityFailsClosed(t *testing.T) {
	verified := auditVerificationContext(t)
	id := idgen.NewID()
	denied := capabilityPermissions(func(context.Context, string, string) (bool, error) { return false, nil })
	outage := capabilityPermissions(func(context.Context, string, string) (bool, error) {
		return true, errors.New("private upstream response")
	})
	tests := []struct {
		name, code string
		ctx        context.Context
		enabled    bool
		checker    PermissionChecker
		status     int
	}{
		{"uid only", "auth.claims_required", WithActor(t.Context(), "actor"), true, allowAllPermission{}, http.StatusUnauthorized},
		{"mismatched actor", "auth.claims_mismatch", WithActor(verified, "other"), true, allowAllPermission{}, http.StatusUnauthorized},
		{"disabled", "sync.projection_visibility_unavailable", verified, false, allowAllPermission{}, http.StatusServiceUnavailable},
		{"no authority", "sync.projection_visibility_authorization_unavailable", verified, true, nil, http.StatusServiceUnavailable},
		{"outage", "sync.projection_visibility_authorization_unavailable", verified, true, outage, http.StatusServiceUnavailable},
		{"denied", "auth.forbidden", verified, true, denied, http.StatusForbidden},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			reader := projectionVisibilityReaderFunc(func(context.Context, repository.SyncProjectionVisibilityScope, *domain.AuditFact) (domain.SyncProjectionVisibility, error) {
				t.Fatal("unauthorized observation reached the database")
				return domain.SyncProjectionVisibility{}, nil
			})
			svc := NewSyncProjectionVisibilityService(reader, tc.checker, "local", tc.enabled)
			page, err := svc.ObserveSyncProjectionVisibility(tc.ctx, id)
			if appErr := requireAppError(t, err); page != nil || appErr.Code != tc.code || appErr.HTTPStatus() != tc.status {
				t.Fatalf("failed observation = %+v, %v", page, err)
			}
		})
	}
}

func TestSyncProjectionVisibilitySuppressesInvalidAndFailedObservations(t *testing.T) {
	id := idgen.NewID()
	valid := domain.SyncProjectionVisibility{JobID: id, ObservedAt: time.Now().UTC()}
	tests := []struct {
		page   domain.SyncProjectionVisibility
		err    error
		cancel bool
		code   string
	}{
		{valid, repository.ErrNotFound, false, "sync.not_found"},
		{valid, errors.New("audit append failed"), false, "sync.projection_visibility_read_failed"},
		{valid, nil, true, "sync.projection_visibility_read_failed"},
		{domain.SyncProjectionVisibility{JobID: idgen.NewID(), ObservedAt: valid.ObservedAt}, nil, false, "sync.projection_visibility_read_failed"},
		{domain.SyncProjectionVisibility{JobID: id}, nil, false, "sync.projection_visibility_read_failed"},
	}
	for _, tc := range tests {
		ctx, cancel := context.WithCancel(auditVerificationContext(t))
		reader := projectionVisibilityReaderFunc(func(context.Context, repository.SyncProjectionVisibilityScope, *domain.AuditFact) (domain.SyncProjectionVisibility, error) {
			if tc.cancel {
				cancel()
			}
			return tc.page, tc.err
		})
		svc := NewSyncProjectionVisibilityService(reader, allowAllPermission{}, "local", true)
		page, err := svc.ObserveSyncProjectionVisibility(ctx, id)
		cancel()
		if page != nil || requireAppError(t, err).Code != tc.code {
			t.Fatalf("failed observation = %+v, %v, expected %s", page, err, tc.code)
		}
	}
}
