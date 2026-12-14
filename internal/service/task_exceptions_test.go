package service

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/aero/aero-id/internal/domain"
	"github.com/aero/aero-id/internal/pkg/idgen"
)

func taskExceptionTestContext(ctx context.Context, actor, tenant string) context.Context {
	return WithIdentity(ctx, &domain.TokenIdentity{Verified: true, UID: actor, Subject: actor,
		Issuer: "https://snaplink.example", ClientID: "console", TenantID: tenant})
}

func taskExceptionTestQuery() domain.TaskExceptionQuery {
	from := time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)
	return domain.TaskExceptionQuery{Kind: domain.TaskExceptionOperation, From: from, To: from.Add(time.Hour), Limit: 2}
}

type taskExceptionRepoSpy struct {
	page       domain.TaskExceptionPage
	err        error
	actor      string
	tenant     string
	query      domain.TaskExceptionQuery
	deadline   time.Time
	facts      []*domain.AuditFact
	waitCancel bool
}

func (r *taskExceptionRepoSpy) ListTaskExceptionsWithAudit(ctx context.Context, actor, tenant string,
	query domain.TaskExceptionQuery, fact *domain.AuditFact) (domain.TaskExceptionPage, error) {
	r.deadline, _ = ctx.Deadline()
	r.actor, r.tenant, r.query = actor, tenant, query
	r.facts = append(r.facts, fact)
	if r.waitCancel {
		<-ctx.Done()
	}
	return r.page, r.err
}

func TestTaskExceptionsScopeAndFreshRedactedReadFact(t *testing.T) {
	query := taskExceptionTestQuery()
	query.Cursor = idgen.NewID()
	ctx, cancel := context.WithTimeout(taskExceptionTestContext(t.Context(), "owner", "tenant-a"), time.Second)
	defer cancel()
	spy := &taskExceptionRepoSpy{}
	svc := NewTaskExceptionService(spy, "local")
	for i := 0; i < 2; i++ {
		if page, err := svc.ListTaskExceptions(ctx, query); err != nil || page.Dense || len(page.Items) != 0 {
			t.Fatalf("empty page = %+v, %v", page, err)
		}
	}
	deadline, _ := ctx.Deadline()
	if len(spy.facts) != 2 || spy.actor != "owner" || spy.tenant != "tenant-a" || !query.From.Equal(spy.query.From) || !spy.deadline.Equal(deadline) {
		t.Fatalf("worklist scope or budget changed: %+v", spy)
	}
	fact := spy.facts[1]
	if fact.ID == spy.facts[0].ID || fact.EventID != fact.ID || fact.ActorUID != spy.actor || fact.TenantID != spy.tenant || fact.Action != "task_exceptions.read" {
		t.Fatalf("audit fact not fresh and bound: %+v", fact)
	}
	if !reflect.DeepEqual(fact.Payload, map[string]any{"status": "unknown", "kind": query.Kind, "page_limit": query.Limit,
		"from_present": true, "to_present": true, "cursor_present": true}) {
		t.Fatalf("audit payload = %#v", fact.Payload)
	}
}

func TestTaskExceptionsSuppressesUnauthorizedUnknownAndMalformedPages(t *testing.T) {
	query := taskExceptionTestQuery()
	verified := taskExceptionTestContext(t.Context(), "owner", "tenant-a")
	spy := &taskExceptionRepoSpy{}
	svc := NewTaskExceptionService(spy, "local")
	for _, tc := range []struct {
		context context.Context
		code    string
	}{
		{WithActor(t.Context(), "owner"), "auth.claims_required"},
		{WithActor(verified, "other"), "auth.claims_mismatch"},
	} {
		_, err := svc.ListTaskExceptions(tc.context, query)
		if requireAppError(t, err).Code != tc.code || len(spy.facts) != 0 {
			t.Fatalf("invalid identity reached repository: %v", err)
		}
	}
	valid := domain.TaskException{ID: idgen.NewID(), Kind: query.Kind, Status: "unknown", CreatedAt: query.From, UpdatedAt: query.From}
	for _, tc := range []struct {
		page domain.TaskExceptionPage
		err  error
		code string
	}{
		{domain.TaskExceptionPage{Dense: true}, nil, "task_exceptions.window_too_dense"},
		{domain.TaskExceptionPage{Items: []domain.TaskException{valid}}, errors.New("private DB message"), "task_exceptions.read_failed"},
		{domain.TaskExceptionPage{Items: []domain.TaskException{valid, valid}}, nil, "task_exceptions.read_failed"},
		{domain.TaskExceptionPage{Items: []domain.TaskException{valid}, NextCursor: valid.ID}, nil, "task_exceptions.read_failed"},
	} {
		spy.page, spy.err = tc.page, tc.err
		page, err := svc.ListTaskExceptions(verified, query)
		if requireAppError(t, err).Code != tc.code || page.Dense || page.Items != nil || page.NextCursor != (domain.ID{}) {
			t.Fatalf("failed worklist leaked a page: %+v, %v", page, err)
		}
	}
	spy.page, spy.err, spy.waitCancel = domain.TaskExceptionPage{Items: []domain.TaskException{valid}}, nil, true
	canceled, cancel := context.WithCancel(verified)
	cancel()
	if page, err := svc.ListTaskExceptions(canceled, query); requireAppError(t, err).Code != "task_exceptions.read_failed" || page.Items != nil {
		t.Fatalf("late worklist response = %+v %v", page, err)
	}
}

func TestTaskExceptionsAuthorizationBlockedAcceptsOnlyApprovedOperationRows(t *testing.T) {
	query := taskExceptionTestQuery()
	query.Class = domain.TaskExceptionAuthorizationBlocked
	ctx := taskExceptionTestContext(t.Context(), "owner", "tenant-a")
	denied := domain.TaskException{ID: idgen.NewID(), Kind: query.Kind, Status: "requested",
		ErrorCode: domain.TaskExceptionAuthorizationDeniedCode, CreatedAt: query.From, UpdatedAt: query.From}
	unavailable := denied
	unavailable.Status, unavailable.ErrorCode = "waiting", domain.TaskExceptionAuthorizationUnavailableCode
	spy := &taskExceptionRepoSpy{}
	svc := NewTaskExceptionService(spy, "local")
	for _, item := range []domain.TaskException{denied, unavailable} {
		spy.page = domain.TaskExceptionPage{Items: []domain.TaskException{item}}
		page, err := svc.ListTaskExceptions(ctx, query)
		if err != nil || len(page.Items) != 1 || page.Items[0] != item {
			t.Fatalf("blocked page = %+v / %v", page, err)
		}
	}
	fact := spy.facts[1]
	if fact.ID == spy.facts[0].ID || fact.EventID != fact.ID || fact.ActorUID != "owner" || fact.TenantID != "tenant-a" ||
		!reflect.DeepEqual(fact.Payload, map[string]any{"mode": "authorization_blocked", "kind": query.Kind, "page_limit": query.Limit,
			"from_present": true, "to_present": true, "cursor_present": false}) {
		t.Fatalf("blocked read audit = %+v", fact)
	}
	for _, tc := range []struct{ status, code string }{
		{"requested", "operation.execution_lease_lost"},
		{"unknown", domain.TaskExceptionAuthorizationDeniedCode},
		{"running", domain.TaskExceptionAuthorizationUnavailableCode},
		{"completed", domain.TaskExceptionAuthorizationDeniedCode},
	} {
		item := denied
		item.Status, item.ErrorCode = tc.status, tc.code
		spy.page = domain.TaskExceptionPage{Items: []domain.TaskException{item}}
		page, err := svc.ListTaskExceptions(ctx, query)
		if requireAppError(t, err).Code != "task_exceptions.read_failed" || page.Items != nil {
			t.Fatalf("ineligible row leaked: %+v / %v", page, err)
		}
	}
	query.Kind = domain.TaskExceptionSyncJob
	calls := len(spy.facts)
	if _, err := svc.ListTaskExceptions(ctx, query); requireAppError(t, err).Code != "task_exceptions.query_invalid" || len(spy.facts) != calls {
		t.Fatalf("blocked sync job query reached the repository: %v", err)
	}
}
