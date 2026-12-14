package http_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"go.uber.org/zap"

	"github.com/aero/aero-id/internal/domain"
	httpapi "github.com/aero/aero-id/internal/handler/http"
	"github.com/aero/aero-id/internal/middleware"
	"github.com/aero/aero-id/internal/service"
)

func TestTaskRoutesRequireCompleteClaimsAtRegistration(t *testing.T) {
	validator, key := realJWKSValidator(t)
	token := realSignedJWT(t, key, map[string]any{
		"iss": "snaplink", "sub": "user-1", "aud": "aero-id", "tenant_id": "tenant-1",
		"exp": time.Now().Add(time.Minute).Unix(),
	})
	id := "/01800000-0000-7000-8000-000000000003"
	routes := []struct{ method, path string }{
		{http.MethodGet, "/v1/operations"},
		{http.MethodPost, "/v1/operations"},
		{http.MethodGet, "/v1/operations" + id},
		{http.MethodPost, "/v1/operations" + id + "/run"},
		{http.MethodPost, "/v1/operations" + id + "/reconcile"},
		{http.MethodPost, "/v1/me/sync"},
		{http.MethodPost, "/v1/me/export"},
		{http.MethodPost, "/v1/me/erase"},
		{http.MethodGet, "/v1/sync/jobs"},
		{http.MethodGet, "/v1/sync/jobs" + id},
		{http.MethodPost, "/v1/sync/jobs" + id + "/reconcile"},
		{http.MethodGet, "/v1/sync/jobs" + id + "/export/download?one_time=true"},
		{http.MethodPost, "/v1/admin/accounts" + id + "/sync"},
		{http.MethodPost, "/v1/admin/accounts" + id + "/export"},
		{http.MethodPost, "/v1/admin/accounts" + id + "/erase"},
	}
	for _, fixture := range []struct {
		name      string
		validator middleware.TokenValidator
		token     string
	}{
		{"uid-only", okValidator{}, "opaque"},
		{"signed-without-client", validator, token},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			router := httpapi.NewRouter(zap.NewNop(), httpapi.RouterConfig{}, fixture.validator,
				httpapi.NewHealthHandler(),
				httpapi.NewOperationHandler(nil),
				httpapi.NewSyncJobHandler(nil, nil),
			)
			for _, route := range routes {
				req := httptest.NewRequest(route.method, route.path, strings.NewReader("{}"))
				req.Header.Set("Authorization", "Bearer "+fixture.token)
				rec := httptest.NewRecorder()
				router.ServeHTTP(rec, req)
				if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), "auth.invalid_token") {
					t.Errorf("%s %s status=%d body=%s, want 401 at authentication", route.method, route.path, rec.Code, rec.Body.String())
				}
			}
		})
	}
}

type taskEpochProvider struct{}

func (taskEpochProvider) RegionEpoch(context.Context, string) (int64, error) { return 7, nil }

type taskOperationAuthRecorder struct {
	service.OperationService
	identity *domain.TokenIdentity
}

func (r *taskOperationAuthRecorder) List(ctx context.Context, _ domain.Page) ([]*domain.Operation, string, error) {
	r.identity, _ = service.IdentityFrom(ctx)
	return nil, "", nil
}

type taskSyncAuthRecorder struct {
	service.SyncJobService
	identity *domain.TokenIdentity
}

func (r *taskSyncAuthRecorder) Create(ctx context.Context, input service.SyncJobInput) (*domain.SyncJob, error) {
	r.identity, _ = service.IdentityFrom(ctx)
	return &domain.SyncJob{JobType: input.JobType, Status: domain.SyncJobPending}, nil
}

func TestVerifiedTaskRoutesRetainRegionEpochGuidance(t *testing.T) {
	validator, key := realJWKSValidator(t)
	token := realSignedJWT(t, key, map[string]any{
		"iss": "snaplink", "sub": "user-1", "aud": "aero-id", "tenant_id": "tenant-1", "client_id": "console",
		"exp": time.Now().Add(time.Minute).Unix(),
	})
	operations, jobs := &taskOperationAuthRecorder{}, &taskSyncAuthRecorder{}
	router := httpapi.NewRouter(zap.NewNop(), httpapi.RouterConfig{RegionEpoch: middleware.NewRegionEpochHeader(taskEpochProvider{}, "local")},
		validator, httpapi.NewHealthHandler(), httpapi.NewOperationHandler(operations), httpapi.NewSyncJobHandler(jobs, nil),
		splitRouteRegistrar{})
	for _, fixture := range []struct {
		method, path, pin, writeEpoch, staleRead string
		code                                     int
	}{
		{http.MethodGet, "/v1/operations", "local:6", "", "true", http.StatusOK},
		{http.MethodPost, "/v1/me/sync", "", "local:7", "", http.StatusCreated},
		{http.MethodGet, "/v1/control-plane", "local:6", "", "", http.StatusOK},
	} {
		req := httptest.NewRequest(fixture.method, fixture.path, strings.NewReader("{}"))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("X-Aero-Write-Epoch", fixture.pin)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		writeEpoch, staleRead := rec.Header().Get("X-Aero-Write-Epoch"), rec.Header().Get("X-Aero-Stale-Read")
		if rec.Code != fixture.code || writeEpoch != fixture.writeEpoch || staleRead != fixture.staleRead {
			t.Errorf("%s status=%d write epoch=%q stale read=%q, want %d, %q, %q", fixture.path, rec.Code, writeEpoch,
				staleRead, fixture.code, fixture.writeEpoch, fixture.staleRead)
		}
	}
	for _, identity := range []*domain.TokenIdentity{operations.identity, jobs.identity} {
		if identity == nil || !identity.Verified || identity.UID != "user-1" || identity.Subject != "user-1" ||
			identity.Issuer != "snaplink" || identity.TenantID != "tenant-1" || identity.ClientID != "console" {
			t.Fatalf("service identity = %+v, want full verified claims", identity)
		}
	}
}
