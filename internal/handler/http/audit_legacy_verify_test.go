package http

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/aero/aero-id/internal/domain"
	apperr "github.com/aero/aero-id/internal/pkg/errors"
	"github.com/aero/aero-id/internal/repository"
	"github.com/aero/aero-id/internal/service"
)

type legacyAuditVerifyRepo struct {
	repository.AuditLedgerRepository
	appendErr error
	appends   int
}

func (r *legacyAuditVerifyRepo) VerifyChain(context.Context, string, string) error { return nil }

func (r *legacyAuditVerifyRepo) Append(context.Context, *domain.AuditFact) error {
	r.appends++
	return r.appendErr
}

type legacyAuditVerifyStub struct {
	service.AuditLedgerService
	err error
}

func (s legacyAuditVerifyStub) VerifyChain(context.Context, string, string) error { return s.err }

func TestLegacyAuditVerifyHTTPPreservesServiceErrors(t *testing.T) {
	const privateCause = "private verification detail"
	cause := errors.New(privateCause)
	repo := &legacyAuditVerifyRepo{appendErr: cause}
	for _, tc := range []struct {
		name   string
		audit  service.AuditLedgerService
		status int
		code   string
	}{
		{"durable read audit failure", service.NewAuditLedgerService(repo), http.StatusServiceUnavailable, "audit.ingest_failed"},
		{"verification dependency failure", legacyAuditVerifyStub{err: apperr.Unavailable("audit.verify_failed", "audit chain verification failed").Wrap(cause)},
			http.StatusServiceUnavailable, "audit.verify_failed"},
		{"raw chain mismatch", legacyAuditVerifyStub{err: cause}, http.StatusConflict, "audit.chain_invalid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := service.WithIdentity(t.Context(), &domain.TokenIdentity{Verified: true, UID: "reader", TenantID: "tenant"})
			router := gin.New()
			NewAuditLedgerHandler(tc.audit, nil).RegisterRoutes(Routes{Auth: router.Group("/v1")})
			response := httptest.NewRecorder()
			request := httptest.NewRequest(http.MethodGet, "/v1/audit/verify?source=aero-id&partition=p", nil).WithContext(ctx)
			router.ServeHTTP(response, request)
			var envelope struct {
				Error struct{ Code string }
				Data  json.RawMessage
			}
			if err := json.Unmarshal(response.Body.Bytes(), &envelope); err != nil {
				t.Fatal(err)
			}
			if response.Code != tc.status || envelope.Error.Code != tc.code || envelope.Data != nil || strings.Contains(response.Body.String(), privateCause) {
				t.Fatalf("response = %d %s, want status %d and code %s", response.Code, response.Body, tc.status, tc.code)
			}
		})
	}
	if repo.appends != 1 {
		t.Fatalf("read audit append attempts = %d, want 1", repo.appends)
	}
}
