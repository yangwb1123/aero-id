package service

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"testing"

	"github.com/aero/aero-id/internal/domain"
	apperr "github.com/aero/aero-id/internal/pkg/errors"
	"github.com/aero/aero-id/internal/pkg/idgen"
	"github.com/aero/aero-id/internal/repository"
)

type exactAuditReadRepo struct {
	repository.AuditLedgerRepository
	mu        sync.Mutex
	filters   []domain.AuditFactFilter
	appended  []*domain.AuditFact
	listErr   error
	appendErr error
}

func (r *exactAuditReadRepo) List(_ context.Context, filter domain.AuditFactFilter) ([]*domain.AuditFact, string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.filters = append(r.filters, filter)
	return []*domain.AuditFact{{ID: idgen.NewID(), TenantID: filter.TenantID,
			ActorUID: filter.ActorUID, ResourceType: filter.ResourceType, Payload: map[string]any{"status": "completed"}}},
		"opaque:next/1", r.listErr
}

func (r *exactAuditReadRepo) Append(_ context.Context, fact *domain.AuditFact) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.appended = append(r.appended, fact)
	return r.appendErr
}

func exactAuditReadContext(ctx context.Context, tenant string) context.Context {
	return WithIdentity(ctx, &domain.TokenIdentity{Verified: true, UID: "authenticated-reader",
		Subject: "authenticated-reader", TenantID: tenant, ClientID: "account-console", Issuer: "https://identity.example.test"})
}

func TestAuditExactFiltersServicePreservesValuesAndReadAuditMetadata(t *testing.T) {
	actor, resource := " Actor:操作者/part?x=1&tenant_id=other+%#@EXAMPLE,e\u0301 ", "Sync_Job.+%"
	filter := domain.AuditFactFilter{TenantID: "untrusted-tenant", ActorUID: actor, ResourceType: resource,
		Source: "aero-id", Action: "sync.completed", RequestID: "request:original?x=%+&next=1",
		AccountID: idgen.NewID(), OperationID: idgen.NewID(), Page: domain.Page{Limit: 50, Cursor: "opaque:original/1"}}
	repo := &exactAuditReadRepo{}
	ledger := NewAuditLedgerService(repo)
	facts, next, err := ledger.List(exactAuditReadContext(t.Context(), "tenant-a"), filter)
	if err != nil || next != "opaque:next/1" || len(facts) != 1 {
		t.Fatalf("List count/cursor/error = %d/%q/%v", len(facts), next, err)
	}
	want := filter
	want.TenantID = "tenant-a"
	if len(repo.filters) != 1 || !reflect.DeepEqual(repo.filters[0], want) || filter.TenantID != "untrusted-tenant" {
		t.Fatal("only the requested tenant may be replaced; opaque exact conditions and caller input must remain unchanged")
	}
	if facts[0].ActorUID != actor || facts[0].ResourceType != resource || facts[0].TenantID != "tenant-a" {
		t.Fatal("the exact query's visible fact metadata must be preserved")
	}
	assertExactAuditReadMetadata(t, repo.appended, resource)
}

func assertExactAuditReadMetadata(t *testing.T, appended []*domain.AuditFact, resource string) {
	t.Helper()
	if len(appended) != 1 {
		t.Fatalf("read audit appends = %d, want 1 before successful return", len(appended))
	}
	fact := appended[0]
	if fact.Action != "audit.viewed" || fact.ActorUID != "authenticated-reader" || fact.TenantID != "tenant-a" ||
		fact.ResourceType != "audit_ledger" || fact.ResourceID != "tenant:tenant-a" {
		t.Fatal("queried actor/resource must not become the access audit's authenticated actor/resource")
	}
	if fact.Payload["actor_filter_present"] != true || fact.Payload["resource_type_filter"] != resource ||
		fact.Payload["request_filter_present"] != true || fact.Payload["cursor_present"] != true || fact.Payload["page_limit"] != 50 {
		t.Fatal("read audit must preserve its allow-listed query metadata")
	}
	if _, exists := fact.Payload["actor_uid"]; exists {
		t.Fatal("raw actor query must not be added to the metadata-only read audit payload")
	}
}

func TestAuditExactFiltersServiceFailsClosedWithoutTenantOrDurableReadAudit(t *testing.T) {
	for _, name := range []string{"tenant_missing", "list_failed", "read_audit_failed"} {
		t.Run(name, func(t *testing.T) {
			repo := &exactAuditReadRepo{}
			ctx := exactAuditReadContext(t.Context(), "tenant-a")
			want, lists, appends := "audit.ingest_failed", 1, 1
			switch name {
			case "tenant_missing":
				ctx = exactAuditReadContext(t.Context(), "")
				want, lists, appends = "tenant.required", 0, 0
			case "list_failed":
				repo.listErr = errors.New("private repository failure")
				want, appends = "audit.list_failed", 0
			case "read_audit_failed":
				repo.appendErr = errors.New("private append failure")
			}
			facts, next, err := NewAuditLedgerService(repo).List(ctx, domain.AuditFactFilter{
				ActorUID: "queried-actor", ResourceType: "sync_job", TenantID: "untrusted-tenant"})
			var appError *apperr.AppError
			if !errors.As(err, &appError) || appError.Code != want || facts != nil || next != "" {
				t.Fatal("read failure must keep its AppError and withhold all facts and continuation")
			}
			if len(repo.filters) != lists || len(repo.appended) != appends {
				t.Fatalf("list/append calls = %d/%d, want %d/%d", len(repo.filters), len(repo.appended), lists, appends)
			}
		})
	}
}

func TestAuditExactFiltersServiceConcurrentQueriesDoNotShareTenantOrConditions(t *testing.T) {
	repo := &exactAuditReadRepo{}
	ledger := NewAuditLedgerService(repo)
	var calls sync.WaitGroup
	for _, tenant := range []string{"tenant-a", "tenant-b", "tenant-c", "tenant-d"} {
		calls.Go(func() {
			facts, _, err := ledger.List(exactAuditReadContext(t.Context(), tenant), domain.AuditFactFilter{
				ActorUID: tenant + ":opaque/%+", ResourceType: tenant + ".resource", TenantID: "untrusted-tenant"})
			if err != nil || len(facts) != 1 {
				t.Error("concurrent exact query failed")
				return
			}
			if facts[0].TenantID != tenant || facts[0].ActorUID != tenant+":opaque/%+" || facts[0].ResourceType != tenant+".resource" {
				t.Error("a query adopted another request's scope")
			}
		})
	}
	calls.Wait()
	if len(repo.filters) != 4 || len(repo.appended) != 4 {
		t.Fatal("each concurrent query needs its own durable read audit")
	}
	for _, fact := range repo.appended {
		if fact.Action != "audit.viewed" || fact.Payload["resource_type_filter"] != fact.TenantID+".resource" {
			t.Fatal("access audit metadata crossed tenant/query boundaries")
		}
	}
}
