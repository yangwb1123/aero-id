package http

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"go.uber.org/zap"

	"github.com/aero/aero-id/internal/domain"
	"github.com/aero/aero-id/internal/repository"
	"github.com/aero/aero-id/internal/service"
)

type auditVerificationHTTPIdentity struct{}

func (auditVerificationHTTPIdentity) ValidateToken(context.Context, string) (string, error) {
	return "actor", nil
}
func (auditVerificationHTTPIdentity) ValidateControlPlaneIdentity(context.Context, string) (*domain.TokenIdentity, error) {
	return &domain.TokenIdentity{Verified: true, UID: "actor", Subject: "subject", TenantID: "tenant", ClientID: "console", Issuer: "issuer"}, nil
}

type auditVerificationHTTPPermission struct {
	allow    bool
	calls    int
	err      error
	contexts []context.Context
}

func (p *auditVerificationHTTPPermission) HasPermission(ctx context.Context, actor, perm string) (bool, error) {
	p.calls++
	p.contexts = append(p.contexts, ctx)
	return p.allow && actor == "actor" && perm == domain.PermAuditRead, p.err
}

type auditVerificationHTTPReader struct {
	calls int
	err   error
}

func (r *auditVerificationHTTPReader) VerifyPage(_ context.Context, scope domain.AuditVerificationScope, req domain.AuditVerificationRequest) (*domain.AuditVerificationPage, error) {
	r.calls++
	if scope.Tenant != "tenant" || req.Source != "aero-id" || req.Partition != "p" {
		return nil, errors.New("wrong exact scope")
	}
	return &domain.AuditVerificationPage{Source: req.Source, Partition: "tenant:p", Head: domain.AuditVerificationHead{ChainSequence: 9007199254740993}, VerifiedCount: 9007199254740993, PageCount: 50, Status: "in_progress"}, r.err
}

type auditVerificationHTTPAudit struct {
	service.AuditLedgerService
	err   error
	calls int
}

func (a *auditVerificationHTTPAudit) Record(context.Context, service.AuditFactInput) error {
	a.calls++
	return a.err
}

type auditVerificationHTTPServiceSpy struct {
	service.AuditVerificationService
	calls int
}

func (s *auditVerificationHTTPServiceSpy) VerifyPage(ctx context.Context, req domain.AuditVerificationRequest) (*domain.AuditVerificationPage, error) {
	s.calls++
	return s.AuditVerificationService.VerifyPage(ctx, req)
}

func TestAuditVerificationHTTPPermissionDependencyUnavailable(t *testing.T) {
	reader := &auditVerificationHTTPReader{}
	audit := &auditVerificationHTTPAudit{}
	permission := &auditVerificationHTTPPermission{allow: true, err: errors.New("SELECT secret_password FROM private_endpoint")}
	svc, err := service.NewAuditVerificationService(reader, audit, permission)
	if err != nil {
		t.Fatal(err)
	}
	spy := &auditVerificationHTTPServiceSpy{AuditVerificationService: svc}
	handler := NewAuditLedgerHandlerWithVerification(nil, nil, nil, nil, spy, permission)
	router := NewRouter(zap.NewNop(), RouterConfig{}, auditVerificationHTTPIdentity{}, NewHealthHandler(), handler)
	for _, tc := range []struct {
		path string
		code int
		app  string
	}{
		{"/v1/audit/events", http.StatusInternalServerError, "auth.permission_check_failed"},
		{"/v1/audit/verify-page?source=aero-id&partition=p", http.StatusServiceUnavailable, "audit.authorization_unavailable"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, tc.path, nil)
			req.Header.Set("Authorization", "Bearer fixture")
			router.ServeHTTP(rec, req)
			if rec.Code != tc.code || !strings.Contains(rec.Body.String(), tc.app) {
				t.Fatalf("permission dependency: %d %s", rec.Code, rec.Body.String())
			}
			for _, sensitive := range []string{"SELECT", "secret_password", "private_endpoint", `"data"`} {
				if strings.Contains(rec.Body.String(), sensitive) {
					t.Fatalf("dependency/page leaked: %s", rec.Body.String())
				}
			}
		})
	}
	if spy.calls != 0 || reader.calls != 0 || audit.calls != 0 || permission.calls != 2 {
		t.Fatalf("coarse RBAC bypassed: service=%d repo=%d audit=%d checker=%d", spy.calls, reader.calls, audit.calls, permission.calls)
	}
}

func TestAuditVerificationHTTPWorkflowDeadline(t *testing.T) {
	for _, early := range []bool{false, true} {
		permission := &auditVerificationHTTPPermission{allow: true}
		reader := &auditVerificationHTTPReader{}
		svc, err := service.NewAuditVerificationService(reader, &auditVerificationHTTPAudit{}, permission)
		if err != nil {
			t.Fatal(err)
		}
		handler := NewAuditLedgerHandlerWithVerification(nil, nil, nil, nil, svc, permission)
		router := NewRouter(zap.NewNop(), RouterConfig{}, auditVerificationHTTPIdentity{}, NewHealthHandler(), handler)
		req := httptest.NewRequest(http.MethodGet, "/v1/audit/verify-page?source=aero-id&partition=p", nil)
		upper := time.Now().Add(5 * time.Second)
		if early {
			upper = time.Now().Add(time.Second)
			ctx, cancel := context.WithDeadline(req.Context(), upper)
			defer cancel()
			req = req.WithContext(ctx)
		}
		req.Header.Set("Authorization", "Bearer fixture")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || len(permission.contexts) != 2 {
			t.Fatalf("normal page/RBAC: %d %s", rec.Code, rec.Body.String())
		}
		first, ok := permission.contexts[0].Deadline()
		if !ok || first.After(upper.Add(100*time.Millisecond)) || (early && !first.Equal(upper)) {
			t.Fatalf("transport deadline missing/extended: %v early=%v", first, early)
		}
		second, ok := permission.contexts[1].Deadline()
		if !ok || !second.Equal(first) {
			t.Fatalf("service renewed workflow: %v != %v", second, first)
		}
	}
}

func TestAuditVerificationHTTPExactIntegersAndErrors(t *testing.T) {
	reader := &auditVerificationHTTPReader{}
	audit := &auditVerificationHTTPAudit{}
	permission := &auditVerificationHTTPPermission{allow: true}
	svc, err := service.NewAuditVerificationService(reader, audit, permission)
	if err != nil {
		t.Fatal(err)
	}
	handler := NewAuditLedgerHandlerWithVerification(nil, nil, nil, nil, svc, permission)
	router := NewRouter(zap.NewNop(), RouterConfig{}, auditVerificationHTTPIdentity{}, NewHealthHandler(), handler)
	request := func(query string) *httptest.ResponseRecorder {
		t.Helper()
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/v1/audit/verify-page?"+query, nil)
		req.Header.Set("Authorization", "Bearer fixture")
		router.ServeHTTP(rec, req)
		return rec
	}
	rec := request("source=aero-id&partition=p&limit=50")
	if rec.Code != 200 || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Data struct {
			Head struct {
				Sequence string `json:"chain_sequence"`
			} `json:"head"`
			VerifiedCount string `json:"verified_count"`
			Verified      bool   `json:"verified"`
		}
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Data.Head.Sequence != "9007199254740993" || body.Data.VerifiedCount != "9007199254740993" || body.Data.Verified {
		t.Fatalf("inexact/false integrity: %s", rec.Body.String())
	}
	if permission.calls != 2 || audit.calls != 1 {
		t.Fatalf("transport+service RBAC/audit: %d/%d", permission.calls, audit.calls)
	}
	for _, query := range []string{"source=aero-id&partition=p&tenant=foreign", "source=aero-id&source=other&partition=p", "source=aero-id&partition=p&limit=01", "source=aero-id&partition=p&limit=0", "source=aero-id&partition=p&limit=101", "source=aero-id&partition=p&cursor=", "source=%zz&partition=p", "source=aero-id;partition=p", "source=aero-id&partition=%20p", "cursor=x&head=1"} {
		if rec := request(query); rec.Code != 400 {
			t.Fatalf("query %q: %d %s", query, rec.Code, rec.Body.String())
		}
	}
	if reader.calls != 1 {
		t.Fatal("invalid query reached service repository")
	}
	reader.err = repository.ErrAuditVerificationIntegrity
	if rec := request("source=aero-id&partition=p"); rec.Code != 409 || strings.Contains(rec.Body.String(), "data") {
		t.Fatalf("integrity: %d %s", rec.Code, rec.Body.String())
	}
	reader.err = errors.New("SQL secret_url")
	if rec := request("source=aero-id&partition=p"); rec.Code != 503 || strings.Contains(rec.Body.String(), "secret_url") {
		t.Fatalf("dependency: %d %s", rec.Code, rec.Body.String())
	}
	reader.err = nil
	audit.err = errors.New("append failed")
	if rec := request("source=aero-id&partition=p"); rec.Code != 503 || !strings.Contains(rec.Body.String(), "audit.ingest_failed") {
		t.Fatalf("audit: %d %s", rec.Code, rec.Body.String())
	}
	permission.allow = false
	if rec := request("source=aero-id&partition=p"); rec.Code != 403 {
		t.Fatal(rec.Code)
	}
	uidOnlyRouter := NewRouter(zap.NewNop(), RouterConfig{}, nil, NewHealthHandler(), handler)
	rec = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/v1/audit/verify-page?source=aero-id&partition=p", nil)
	req.Header.Set("Authorization", "Bearer fixture")
	uidOnlyRouter.ServeHTTP(rec, req)
	if rec.Code != 401 {
		t.Fatal("missing verified validator accepted")
	}
}
