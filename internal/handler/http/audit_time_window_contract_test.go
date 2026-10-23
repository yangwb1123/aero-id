package http_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gopkg.in/yaml.v3"

	"github.com/aero/aero-id/internal/domain"
	httpapi "github.com/aero/aero-id/internal/handler/http"
	"github.com/aero/aero-id/internal/repository"
	"github.com/aero/aero-id/internal/service"
)

const auditWindowFrom = "2026-10-21T08:00:00.123456788+08:00"
const auditWindowTo = "2026-10-21T00:00:00.123456789Z"

func TestAuditTimeWindowHTTPPreservesExactBoundsAndExistingFilters(t *testing.T) {
	for _, bounds := range []url.Values{{}, {"from": {auditWindowFrom}}, {"to": {auditWindowTo}},
		{"from": {auditWindowFrom}, "to": {auditWindowTo}}} {
		t.Run(bounds.Encode(), func(t *testing.T) {
			svc := &operationAuditReadStub{next: "opaque:next/1"}
			checker := &anchorPermissionChecker{allowed: map[string]bool{domain.PermAuditRead: true}}
			query := auditWindowQuery()
			for key, value := range bounds {
				query[key] = value
			}
			recorder := httptest.NewRecorder()
			operationAuditRouter(svc, checker).ServeHTTP(recorder,
				httptest.NewRequest(http.MethodGet, "/v1/audit/events?"+query.Encode(), nil))
			if recorder.Code != http.StatusOK || len(svc.seen) != 1 {
				t.Fatalf("status/calls = %d/%d", recorder.Code, len(svc.seen))
			}
			assertAuditWindowBounds(t, svc.seen[0], bounds)
			assertAuditWindowIdentityFilters(t, svc.seen[0], query)
			assertTaskAuditEmptyPage(t, recorder)
		})
	}
}

func auditWindowQuery() url.Values {
	return url.Values{"source": {"aero-id"}, "action": {"operation.requested"},
		"operation_id": {"01800000-0000-7000-8000-000000000003"},
		"account_id":   {"01800000-0000-7000-8000-000000000002"},
		"request_id":   {"original/request?part=1&marker=%+"},
		"cursor":       {"opaque:original/1"}, "limit": {"50"}}
}

func assertAuditWindowBounds(t *testing.T, filter domain.AuditFactFilter, bounds url.Values) {
	t.Helper()
	for field, got := range map[string]*time.Time{"from": filter.From, "to": filter.To} {
		raw := bounds.Get(field)
		if raw == "" {
			if got != nil {
				t.Fatalf("omitted %s became %v", field, got)
			}
			continue
		}
		want, err := time.Parse(time.RFC3339Nano, raw)
		if err != nil {
			t.Fatal(err)
		}
		if got == nil || !got.Equal(want) || got.Nanosecond() != want.Nanosecond() {
			t.Fatalf("%s = %v, want exact %v", field, got, want)
		}
	}
	if filter.From != nil && filter.To != nil && filter.To.Sub(*filter.From) != time.Nanosecond {
		t.Fatal("a valid one-nanosecond window must not be collapsed to milliseconds")
	}
}

func assertAuditWindowIdentityFilters(t *testing.T, filter domain.AuditFactFilter, query url.Values) {
	t.Helper()
	if filter.Source != query.Get("source") || filter.Action != query.Get("action") ||
		filter.RequestID != query.Get("request_id") || filter.OperationID != uuid.MustParse(query.Get("operation_id")) ||
		filter.AccountID != uuid.MustParse(query.Get("account_id")) ||
		filter.Page.Limit != 50 || filter.Page.Cursor != query.Get("cursor") {
		t.Fatalf("existing filters changed: %+v", filter)
	}
}

func TestAuditTimeWindowHTTPRejectsBadDatesZonesAndNonIncreasingInstants(t *testing.T) {
	for _, tc := range []struct{ from, to, code string }{
		{"2026-02-29T00:00:00Z", "", "audit.invalid_time"},
		{"2026-10-21T00:00:00", "", "audit.invalid_time"},
		{"", "2026-10-21T00:00:00+08", "audit.invalid_time"},
		{"jobs", "", "audit.invalid_time"},
		{auditWindowTo, auditWindowTo, "audit.invalid_time_range"},
		{"2026-10-21T08:00:00.123456789+08:00", auditWindowTo, "audit.invalid_time_range"},
		{auditWindowTo, auditWindowFrom, "audit.invalid_time_range"},
	} {
		t.Run(tc.from+"/"+tc.to, func(t *testing.T) {
			svc := &operationAuditReadStub{}
			checker := &anchorPermissionChecker{allowed: map[string]bool{domain.PermAuditRead: true}}
			recorder := httptest.NewRecorder()
			query := url.Values{"from": {tc.from}, "to": {tc.to}}
			operationAuditRouter(svc, checker).ServeHTTP(recorder,
				httptest.NewRequest(http.MethodGet, "/v1/audit/events?"+query.Encode(), nil))
			if recorder.Code != http.StatusBadRequest || len(svc.seen) != 0 {
				t.Fatalf("invalid input status/calls = %d/%d", recorder.Code, len(svc.seen))
			}
			assertAuditWindowError(t, recorder, tc.code)
		})
	}
}

// This in-memory persistence spy exercises the original service, not SQL or a
// source connector. It is not evidence of a live tenant, database or authority.
type auditWindowPersistenceSpy struct {
	repository.AuditLedgerRepository
	filter    domain.AuditFactFilter
	fact      *domain.AuditFact
	calls     []string
	listErr   error
	appendErr error
}

func (s *auditWindowPersistenceSpy) List(_ context.Context, filter domain.AuditFactFilter) ([]*domain.AuditFact, string, error) {
	s.calls = append(s.calls, "list")
	s.filter = filter
	if s.listErr != nil {
		return nil, "", s.listErr
	}
	return []*domain.AuditFact{{Action: "visible.only.after.read.audit"}}, "original-next", nil
}

func (s *auditWindowPersistenceSpy) Append(_ context.Context, fact *domain.AuditFact) error {
	s.calls = append(s.calls, fact.Action)
	s.fact = fact
	return s.appendErr
}

func auditWindowPolicyRouter(store *auditWindowPersistenceSpy, checker *anchorPermissionChecker, tenant string, actor bool) *gin.Engine {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(func(c *gin.Context) {
		if actor {
			c.Set("actor_uid", "operator-1")
		}
		ctx := service.WithIdentity(c.Request.Context(), &domain.TokenIdentity{UID: "operator-1", TenantID: tenant})
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	})
	httpapi.NewAuditLedgerHandler(service.NewAuditLedgerService(store), checker).
		RegisterRoutes(httpapi.Routes{Auth: engine.Group("/v1")})
	return engine
}

func TestAuditTimeWindowHTTPKeepsTenantPermissionAndReadAuditBeforeSuccess(t *testing.T) {
	for _, tc := range []struct {
		name, tenant, code string
		actor, allowed     bool
		listErr, appendErr error
		status             int
	}{
		{"allowed", "tenant-a", "", true, true, nil, nil, http.StatusOK},
		{"denied", "tenant-a", "auth.forbidden", true, false, nil, nil, http.StatusForbidden},
		{"missing actor", "tenant-a", "auth.unauthorized", false, true, nil, nil, http.StatusUnauthorized},
		{"missing tenant", "", "tenant.required", true, true, nil, nil, http.StatusForbidden},
		{"list unavailable", "tenant-a", "audit.list_failed", true, true, errors.New("private persistence diagnostic"), nil, http.StatusServiceUnavailable},
		{"read audit unavailable", "tenant-a", "audit.ingest_failed", true, true, nil, errors.New("private persistence diagnostic"), http.StatusServiceUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &auditWindowPersistenceSpy{listErr: tc.listErr, appendErr: tc.appendErr}
			checker := &anchorPermissionChecker{allowed: map[string]bool{domain.PermAuditRead: tc.allowed}}
			query := auditWindowQuery()
			query.Set("from", auditWindowFrom)
			query.Set("to", auditWindowTo)
			query.Set("tenant_id", "tenant-b")
			recorder := httptest.NewRecorder()
			auditWindowPolicyRouter(store, checker, tc.tenant, tc.actor).ServeHTTP(recorder,
				httptest.NewRequest(http.MethodGet, "/v1/audit/events?"+query.Encode(), nil))
			if recorder.Code != tc.status {
				t.Fatalf("status = %d, want %d; %s", recorder.Code, tc.status, recorder.Body.String())
			}
			if tc.listErr != nil {
				if !reflect.DeepEqual(store.calls, []string{"list"}) {
					t.Fatalf("failed query must not append a successful read audit: %v", store.calls)
				}
			} else if tc.actor && tc.allowed && tc.tenant != "" {
				assertAuditWindowAccessFact(t, store)
			} else if len(store.calls) != 0 {
				t.Fatalf("unauthorized persistence access: %v", store.calls)
			}
			if tc.code != "" {
				assertAuditWindowError(t, recorder, tc.code)
			} else if !strings.Contains(recorder.Body.String(), "visible.only.after.read.audit") {
				t.Fatal("successful read did not return the original facts")
			}
		})
	}
}

func assertAuditWindowAccessFact(t *testing.T, store *auditWindowPersistenceSpy) {
	t.Helper()
	if !reflect.DeepEqual(store.calls, []string{"list", "audit.viewed"}) {
		t.Fatalf("read/audit order = %v", store.calls)
	}
	if store.filter.TenantID != "tenant-a" || store.fact.TenantID != "tenant-a" || store.fact.ActorUID != "operator-1" {
		t.Fatal("time bounds must not change the authenticated tenant or actor")
	}
	if store.fact.Payload["from_present"] != true || store.fact.Payload["to_present"] != true ||
		store.fact.Payload["cursor_present"] != true || store.fact.Payload["page_limit"] != 50 {
		t.Fatalf("missing bounded-read audit metadata: %+v", store.fact.Payload)
	}
}

func assertAuditWindowError(t *testing.T, recorder *httptest.ResponseRecorder, code string) {
	t.Helper()
	var envelope struct {
		Data  json.RawMessage `json:"data"`
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	if envelope.Error.Code != code || len(envelope.Data) != 0 || strings.Contains(recorder.Body.String(), "private persistence diagnostic") {
		t.Fatalf("failed read must return a sanitized error, not facts: %s", recorder.Body.String())
	}
}

func TestAuditTimeWindowOpenAPIDocumentsOptionalHalfOpenBounds(t *testing.T) {
	data, err := os.ReadFile("../../../api/openapi/aero-id-account.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var spec struct {
		Paths map[string]struct {
			Get struct {
				Parameters []struct {
					Name, In, Description string
					Required              bool
					Schema                struct{ Type, Format string }
				}
				Responses map[string]any
			}
		}
	}
	if err := yaml.Unmarshal(data, &spec); err != nil {
		t.Fatal(err)
	}
	operation := spec.Paths["/audit/events"].Get
	bounds := map[string]string{}
	for _, parameter := range operation.Parameters {
		if parameter.Name != "from" && parameter.Name != "to" {
			continue
		}
		if parameter.In != "query" || parameter.Required || parameter.Schema.Type != "string" || parameter.Schema.Format != "date-time" {
			t.Fatalf("invalid optional bound contract: %+v", parameter)
		}
		bounds[parameter.Name] = parameter.Description
	}
	if !strings.Contains(bounds["from"], "inclusive") || !strings.Contains(bounds["from"], "RFC3339Nano") ||
		!strings.Contains(bounds["from"], "strictly") || !strings.Contains(bounds["to"], "exclusive") ||
		!strings.Contains(bounds["to"], "[from, to)") {
		t.Fatalf("missing exact half-open window semantics: %v", bounds)
	}
	for _, status := range []string{"200", "400", "401", "403", "503"} {
		if _, ok := operation.Responses[status]; !ok {
			t.Errorf("missing response contract %s", status)
		}
	}
	for _, code := range []string{"audit.invalid_time", "audit.invalid_time_range", "auth.forbidden",
		"tenant.required", "audit.list_failed", "audit.ingest_failed"} {
		if !strings.Contains(string(data), code) {
			t.Errorf("missing actual audit error semantics %s", code)
		}
	}
}
