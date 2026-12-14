package http_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/aero/aero-id/internal/domain"
	httpapi "github.com/aero/aero-id/internal/handler/http"
	"github.com/aero/aero-id/internal/service"
)

const auditContinuationParent = "01800000-0000-7000-8000-0000000000aa"
const auditContinuationChild = "01800000-0000-7000-8000-0000000000ab"
const auditContinuationKey = "audit-export-continuation:" + auditContinuationParent

type auditContinuationHTTPStub struct {
	service.SyncJobService
	job    *domain.SyncJob
	inputs []service.SyncJobInput
	pages  []domain.Page
	ids    []domain.ID
}

func (s *auditContinuationHTTPStub) Create(_ context.Context, input service.SyncJobInput) (*domain.SyncJob, error) {
	s.inputs = append(s.inputs, input)
	return s.job, nil
}

func (s *auditContinuationHTTPStub) Get(_ context.Context, id domain.ID) (*domain.SyncJob, error) {
	s.ids = append(s.ids, id)
	return s.job, nil
}

func (s *auditContinuationHTTPStub) List(_ context.Context, page domain.Page) ([]*domain.SyncJob, string, error) {
	s.pages = append(s.pages, page)
	return []*domain.SyncJob{s.job}, "original/+?%&cursor", nil
}

func auditContinuationHTTPJob() *domain.SyncJob {
	return &domain.SyncJob{
		ID: uuid.MustParse(auditContinuationChild), AccountID: uuid.MustParse("01800000-0000-7000-8000-000000000002"),
		ActorUID: "operator-1", TenantID: "tenant-a", JobType: domain.SyncJobAuditExport,
		Status: domain.SyncJobPending, IdempotencyKey: auditContinuationKey,
		Request: map[string]any{"audit_export_continuation_job_id": auditContinuationParent},
		Result: map[string]any{"truncated": true, "continuation_job_id": auditContinuationChild,
			"_audit_export_next_cursor": "private-must-not-be-public"},
		CreatedAt: time.Date(2026, 10, 16, 9, 0, 0, 123456000, time.UTC),
	}
}

func TestAuditExportContinuationHTTPUsesOriginalPostAndParent(t *testing.T) {
	svc := &auditContinuationHTTPStub{job: auditContinuationHTTPJob()}
	checker := &anchorPermissionChecker{allowed: map[string]bool{domain.PermAuditExport: true}}
	engine := auditExportCreationRouter(svc, checker)
	body := `{"idempotency_key":"` + auditContinuationKey + `","continuation_job_id":"` + auditContinuationParent + `"}`
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/v1/audit/export", strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Idempotency-Key", auditContinuationKey)
	engine.ServeHTTP(recorder, request)
	assertAuditExportCreationReceipt(t, recorder, auditContinuationChild)
	if len(svc.inputs) != 1 {
		t.Fatal("one explicit original audit-export command only")
	}
	input := svc.inputs[0]
	if input.JobType != domain.SyncJobAuditExport || input.AuditExportContinuationID.String() != auditContinuationParent ||
		input.IdempotencyKey != auditContinuationKey || input.AccountID != (domain.ID{}) || len(input.Datasets) != 0 {
		t.Fatal("delegate parent UUID/key; self-account, private cursor and durable dedup remain service responsibilities")
	}
}

func TestAuditExportContinuationHTTPRejectsInvalidParentBeforeCreate(t *testing.T) {
	svc := &auditContinuationHTTPStub{job: auditContinuationHTTPJob()}
	checker := &anchorPermissionChecker{allowed: map[string]bool{domain.PermAuditExport: true}}
	recorder := httptest.NewRecorder()
	body := `{"idempotency_key":"original-key","continuation_job_id":"not-a-uuid"}`
	request := httptest.NewRequest(http.MethodPost, "/v1/audit/export", strings.NewReader(body))
	auditExportCreationRouter(svc, checker).ServeHTTP(recorder, request)
	if recorder.Code != http.StatusBadRequest || len(svc.inputs) != 0 {
		t.Fatal("invalid parent cannot become an initial export or a continuation")
	}
}

func TestAuditExportContinuationHTTPGetAndListPublishExactBindingWithoutPrivateCursor(t *testing.T) {
	gin.SetMode(gin.TestMode)
	svc := &auditContinuationHTTPStub{job: auditContinuationHTTPJob()}
	engine := gin.New()
	httpapi.NewSyncJobHandler(svc, nil).RegisterRoutes(httpapi.Routes{ControlPlaneTasks: engine.Group("/v1")})
	for _, path := range []string{"/v1/sync/jobs/" + auditContinuationChild,
		"/v1/sync/jobs?limit=50&cursor=" + url.QueryEscape("original/+?%&cursor")} {
		recorder := httptest.NewRecorder()
		engine.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, path, nil))
		assertAuditContinuationPublicBinding(t, recorder)
	}
	if !slices.Equal(svc.ids, []domain.ID{uuid.MustParse(auditContinuationChild)}) ||
		!slices.Equal(svc.pages, []domain.Page{{Cursor: "original/+?%&cursor", Limit: 50}}) || len(svc.inputs) != 0 {
		t.Fatal("known child GET and original actor keyset reads must remain read-only")
	}
}

func assertAuditContinuationPublicBinding(t *testing.T, recorder *httptest.ResponseRecorder) {
	t.Helper()
	if recorder.Code != http.StatusOK || strings.Contains(recorder.Body.String(), "private-must-not-be-public") ||
		strings.Contains(recorder.Body.String(), "_audit_export_next_cursor") {
		t.Fatal("private source continuation cursor must never reach the browser")
	}
	var envelope struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	data := envelope.Data
	if rows, ok := data["jobs"].([]any); ok {
		if len(rows) != 1 || data["next_cursor"] != "original/+?%&cursor" {
			t.Fatal("original bounded list and opaque cursor changed")
		}
		data = rows[0].(map[string]any)
	}
	for field, want := range map[string]string{"job_id": auditContinuationChild, "job_type": "audit_export",
		"account_id": "01800000-0000-7000-8000-000000000002", "tenant_id": "tenant-a", "actor_uid": "operator-1",
		"status": "pending", "idempotency_key": auditContinuationKey, "created_at": "2026-10-16T09:00:00.123456Z"} {
		if data[field] != want {
			t.Errorf("public binding %s = %v, want %s", field, data[field], want)
		}
	}
	request, ok := data["request"].(map[string]any)
	if !ok || request["audit_export_continuation_job_id"] != auditContinuationParent {
		t.Fatal("public request must retain the original parent reference")
	}
}

func TestOpenAPIAuditExportContinuationDescribesExistingRequestAndJobStatus(t *testing.T) {
	spec := loadOpenAPISpec(t)
	var request auditContractSchema
	decodeAuditContract(t, spec.Components.Schemas["AuditExportRequest"], &request)
	if request.Properties["idempotency_key"].Type != "string" ||
		request.Properties["continuation_job_id"].Format != "uuid" {
		t.Fatal("document original key and parent UUID, not a browser source cursor")
	}
	var envelope struct {
		Properties map[string]struct {
			Required   []string `yaml:"required"`
			Properties map[string]struct {
				Enum []string `yaml:"enum"`
			} `yaml:"properties"`
		} `yaml:"properties"`
	}
	decodeAuditContract(t, spec.Components.Schemas["AuditExportEnvelope"], &envelope)
	data := envelope.Properties["data"]
	if !slices.Contains(data.Required, "status") || !slices.Equal(data.Properties["status"].Enum,
		[]string{"pending", "running", "completed", "partially_completed", "failed", "unknown"}) {
		t.Fatal("creation returns an exact SyncJob family status, not an Operation or nested alias")
	}
}
