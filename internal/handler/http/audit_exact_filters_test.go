package http_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"gopkg.in/yaml.v3"

	"github.com/aero/aero-id/internal/domain"
	httpapi "github.com/aero/aero-id/internal/handler/http"
	"github.com/aero/aero-id/internal/pkg/idgen"
	"github.com/aero/aero-id/internal/repository"
	"github.com/aero/aero-id/internal/service"
)

// Only persistence is substituted: the published route, permission middleware,
// filter decoder and tenant-bound, fail-closed ledger service all run normally.
type exactAuditHTTPRepo struct {
	repository.AuditLedgerRepository
	filters   []domain.AuditFactFilter
	appended  []*domain.AuditFact
	appendErr error
}

func (r *exactAuditHTTPRepo) List(_ context.Context, filter domain.AuditFactFilter) ([]*domain.AuditFact, string, error) {
	r.filters = append(r.filters, filter)
	return []*domain.AuditFact{{ID: idgen.NewID(), ActorUID: filter.ActorUID,
		ResourceType: filter.ResourceType, TenantID: filter.TenantID, Action: "sync.completed"}}, "opaque:next/1", nil
}

func (r *exactAuditHTTPRepo) Append(_ context.Context, fact *domain.AuditFact) error {
	r.appended = append(r.appended, fact)
	return r.appendErr
}

func exactAuditHTTPRouter(repo *exactAuditHTTPRepo, allowed bool) (*gin.Engine, *anchorPermissionChecker) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(func(c *gin.Context) {
		c.Set("actor_uid", "authenticated-reader")
		// Test-only authenticated middleware context, not a minted token.
		ctx := service.WithIdentity(c.Request.Context(), &domain.TokenIdentity{
			Verified: true, UID: "authenticated-reader", Subject: "authenticated-reader",
			Issuer: "https://identity.example.test", TenantID: "tenant-a", ClientID: "account-console",
		})
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	})
	checker := &anchorPermissionChecker{allowed: map[string]bool{domain.PermAuditRead: allowed}}
	httpapi.NewAuditLedgerHandler(service.NewAuditLedgerService(repo), checker).
		RegisterRoutes(httpapi.Routes{Auth: engine.Group("/v1")})
	return engine, checker
}

func TestAuditExactFiltersHTTPPreservesOpaqueValuesAndAuthenticatedTenant(t *testing.T) {
	actor, resource := " Actor:操作者/part?x=1&tenant_id=other+%#@EXAMPLE,e\u0301 ", "Sync_Job.+%"
	for _, values := range []struct{ actor, resource string }{{actor, resource}, {actor, ""}, {"", resource}, {"", ""}} {
		t.Run(values.actor+"/"+values.resource, func(t *testing.T) {
			repo := &exactAuditHTTPRepo{}
			engine, checker := exactAuditHTTPRouter(repo, true)
			query := url.Values{"actor_uid": {values.actor}, "resource_type": {values.resource},
				"tenant_id": {"untrusted-tenant"}, "cursor": {"opaque:original/part?x=%+&next=1"}, "limit": {"50"}}
			recorder := httptest.NewRecorder()
			engine.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/v1/audit/events?"+query.Encode(), nil))
			if recorder.Code != http.StatusOK || len(repo.filters) != 1 || len(repo.appended) != 1 {
				t.Fatalf("status/list/append = %d/%d/%d", recorder.Code, len(repo.filters), len(repo.appended))
			}
			filter := repo.filters[0]
			if filter.ActorUID != values.actor || filter.ResourceType != values.resource || filter.TenantID != "tenant-a" ||
				filter.Page.Cursor != query.Get("cursor") || filter.Page.Limit != 50 {
				t.Fatalf("exact authenticated query changed: %+v", filter)
			}
			assertExactAuditHTTPPage(t, recorder, values.actor, values.resource)
			fact := repo.appended[0]
			if fact.ActorUID != "authenticated-reader" || fact.TenantID != "tenant-a" || fact.Action != "audit.viewed" {
				t.Fatal("the filter must not replace the durable read's authenticated caller/tenant")
			}
			if !slices.Equal(checker.seen, []string{domain.PermAuditRead}) {
				t.Fatalf("permissions = %v", checker.seen)
			}
		})
	}
}

func assertExactAuditHTTPPage(t *testing.T, recorder *httptest.ResponseRecorder, actor, resource string) {
	t.Helper()
	var envelope struct {
		Data struct {
			Events []map[string]any `json:"events"`
			Next   string           `json:"next_cursor"`
		} `json:"data"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	if len(envelope.Data.Events) != 1 || envelope.Data.Next != "opaque:next/1" {
		t.Fatal("exact query must preserve the original paged data envelope")
	}
	fact := envelope.Data.Events[0]
	if fact["tenant_id"] != "tenant-a" || (actor != "" && fact["actor_uid"] != actor) ||
		(resource != "" && fact["resource_type"] != resource) {
		t.Fatal("exact query response mapping drifted")
	}
}

func TestAuditExactFiltersHTTPReadAuditFailureAndDenialNeverReturnFacts(t *testing.T) {
	for _, allowed := range []bool{true, false} {
		t.Run(map[bool]string{true: "read_audit_failed", false: "permission_denied"}[allowed], func(t *testing.T) {
			repo := &exactAuditHTTPRepo{appendErr: errors.New("private dependency detail must not escape")}
			engine, _ := exactAuditHTTPRouter(repo, allowed)
			recorder := httptest.NewRecorder()
			engine.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet,
				"/v1/audit/events?actor_uid=original&resource_type=sync_job", nil))
			want, calls := http.StatusForbidden, 0
			if allowed {
				want, calls = http.StatusServiceUnavailable, 1
			}
			var envelope map[string]any
			if err := json.Unmarshal(recorder.Body.Bytes(), &envelope); err != nil {
				t.Fatal(err)
			}
			if recorder.Code != want || len(repo.filters) != calls || len(repo.appended) != calls ||
				envelope["data"] != nil || envelope["error"] == nil {
				t.Fatal("denial/read audit failure must propagate without facts or successful empty results")
			}
			if allowed && envelope["error"].(map[string]any)["code"] != "audit.ingest_failed" {
				t.Fatal("durable read audit failure must retain its shared AppError code")
			}
			if strings.Contains(recorder.Body.String(), "private dependency") {
				t.Fatal("raw append errors must not escape")
			}
		})
	}
}

func TestAuditExactFiltersOpenAPIPublishesExistingExactQueryParameters(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "api", "openapi", "aero-id-account.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var spec struct {
		Paths map[string]map[string]struct {
			Parameters []struct {
				Name, In, Description string
				Required              bool
				Schema                struct{ Type, Format string }
			}
			Responses map[string]any
		}
	}
	if err := yaml.Unmarshal(data, &spec); err != nil {
		t.Fatal(err)
	}
	operation := spec.Paths["/audit/events"]["get"]
	for _, name := range []string{"actor_uid", "resource_type"} {
		found := 0
		for _, param := range operation.Parameters {
			if param.Name != name {
				continue
			}
			found++
			if param.In != "query" || param.Required || param.Schema.Type != "string" || param.Schema.Format != "" ||
				!strings.Contains(strings.ToLower(param.Description), "exact") {
				t.Fatalf("%s must be an optional exact string, not a UUID, resource path or fuzzy search", name)
			}
		}
		if found != 1 {
			t.Fatalf("published %s parameter count = %d, want 1", name, found)
		}
	}
	if operation.Responses["503"] == nil {
		t.Fatal("the published GET must describe fail-closed query/read audit failure")
	}
}
