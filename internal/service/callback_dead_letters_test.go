package service

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/aero/aero-id/internal/domain"
	apperr "github.com/aero/aero-id/internal/pkg/errors"
	"github.com/aero/aero-id/internal/pkg/idgen"
	"github.com/aero/aero-id/internal/repository"
)

type callbackDeadLetterRepoSpy struct {
	repository.CallbackRepository
	items          []*domain.CallbackDeliveryMetadata
	next           string
	err            error
	page           domain.Page
	owner, tenant  string
	facts          []*domain.AuditFact
	deadline       time.Time
	waitForTimeout bool
}

func (r *callbackDeadLetterRepoSpy) ListDeadLetterMetadataWithAudit(ctx context.Context, owner, tenant string,
	page domain.Page, fact *domain.AuditFact) ([]*domain.CallbackDeliveryMetadata, string, error) {
	r.deadline, _ = ctx.Deadline()
	r.page, r.owner, r.tenant = page, owner, tenant
	r.facts = append(r.facts, fact)
	if r.waitForTimeout {
		<-ctx.Done()
	}
	return r.items, r.next, r.err
}

func TestCallbackDeadLetterWorklistScopeBudgetAndReadFacts(t *testing.T) {
	fixture, _ := callbackReadFixture()
	fixture.item.Revision = 1
	fixture.item.ErrorCode = "private-signed-body"
	repo := &callbackDeadLetterRepoSpy{items: []*domain.CallbackDeliveryMetadata{fixture.item}}
	ctx, cancel := context.WithDeadline(WithRequestID(callbackReadContext(), "original-request"), time.Now().Add(time.Second))
	defer cancel()
	expectedDeadline, _ := ctx.Deadline()
	var checks int
	checker := &callbackReadPermission{check: func(ctx context.Context, uid, permission string) (bool, error) {
		checks++
		deadline, hasDeadline := ctx.Deadline()
		if uid != "owner" || permission != domain.PermCallbackManage || !hasDeadline || !deadline.Equal(expectedDeadline) {
			t.Fatalf("authority request=%s/%s/%s", uid, permission, deadline)
		}
		return true, nil
	}}
	svc := NewCallbackService(repo, CallbackConfig{DeliveryPaused: true}, WithCallbackDeliveryPermission(checker)).(CallbackDeadLetterService)
	items, next, err := svc.ListDeadLetterDeliveries(ctx, domain.Page{})
	if err != nil || len(items) != 1 || next != "" || items[0].ErrorCode != "callback.error_unknown" {
		t.Fatalf("worklist=%v/%s %v", items, next, err)
	}
	if repo.owner != "owner" || repo.tenant != "tenant-a" || repo.page.Limit != 50 || !repo.deadline.Equal(expectedDeadline) {
		t.Fatalf("read scope=%s/%s/%v deadline=%s", repo.owner, repo.tenant, repo.page, repo.deadline)
	}
	repo.items = nil
	cursor := idgen.NewID().String()
	items, next, err = svc.ListDeadLetterDeliveries(ctx, domain.Page{Cursor: cursor, Limit: 1})
	if err != nil || items == nil || len(items) != 0 || next != "" || checks != 2 {
		t.Fatalf("empty worklist=%v/%s %v, calls=%d", items, next, err, checks)
	}
	first, second := repo.facts[0], repo.facts[1]
	if first.EventID == second.EventID || second.ID != second.EventID || second.ActorUID != repo.owner ||
		second.TenantID != repo.tenant || second.Action != "callback.deliveries.dead_letters.read" ||
		second.ResourceType != "callback_delivery_worklist" || second.RequestID != "original-request" {
		t.Fatalf("facts=%+v / %+v", first, second)
	}
	if !reflect.DeepEqual(second.Payload, map[string]any{"status": "dead_letter", "page_limit": 1, "cursor_present": true}) {
		t.Fatalf("sensitive read audit leaked the original cursor or metadata: %+v", second.Payload)
	}
}

func TestCallbackDeadLetterWorklistFailsClosed(t *testing.T) {
	_, allowed := callbackReadFixture()
	cases := []struct {
		name    string
		ctx     context.Context
		checker PermissionChecker
		page    domain.Page
		code    string
	}{
		{"missing verified identity", WithActor(context.Background(), "owner"), allowed, domain.Page{}, "auth.claims_required"},
		{"scope mismatch", WithActor(callbackReadContext(), "different"), allowed, domain.Page{}, "auth.claims_mismatch"},
		{"denied", callbackReadContext(), &callbackReadPermission{check: func(context.Context, string, string) (bool, error) { return false, nil }}, domain.Page{}, "callback.authorization_denied"},
		{"authority error", callbackReadContext(), &callbackReadPermission{check: func(context.Context, string, string) (bool, error) {
			return true, errors.New("upstream private error")
		}}, domain.Page{}, "callback.authorization_unavailable"},
		{"missing checker", callbackReadContext(), nil, domain.Page{}, "callback.authorization_unavailable"},
		{"foreign filter", callbackReadContext(), allowed, domain.Page{Category: "owned"}, "callback.dead_letter_query_invalid"},
		{"large page", callbackReadContext(), allowed, domain.Page{Limit: 101}, "callback.dead_letter_query_invalid"},
		{"invalid cursor", callbackReadContext(), allowed, domain.Page{Cursor: "malformed"}, "callback.delivery_cursor_invalid"},
		{"nil cursor", callbackReadContext(), allowed, domain.Page{Cursor: (domain.ID{}).String()}, "callback.delivery_cursor_invalid"},
		{"noncanonical cursor", callbackReadContext(), allowed, domain.Page{Cursor: "{" + idgen.NewID().String() + "}"}, "callback.delivery_cursor_invalid"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := &callbackDeadLetterRepoSpy{}
			svc := NewCallbackService(repo, CallbackConfig{}, WithCallbackDeliveryPermission(tc.checker)).(CallbackDeadLetterService)
			items, next, err := svc.ListDeadLetterDeliveries(tc.ctx, tc.page)
			assertCallbackReadError(t, err, tc.code)
			if items != nil || next != "" || len(repo.facts) != 0 {
				t.Fatal("denied worklist reached persistence")
			}
		})
	}
}

func TestCallbackDeadLetterWorklistSuppressesFailedOrMalformedMetadata(t *testing.T) {
	fixture, allowed := callbackReadFixture()
	fixture.item.Revision = 1
	cases := []struct {
		name           string
		replace        func(*domain.CallbackDeliveryMetadata)
		next           string
		err            error
		waitForTimeout bool
	}{
		{name: "audit failure", err: errors.New("private audit failure")},
		{name: "late result", waitForTimeout: true},
		{name: "mismatched tenant", replace: func(item *domain.CallbackDeliveryMetadata) { item.TenantID = "other" }},
		{name: "wrong status", replace: func(item *domain.CallbackDeliveryMetadata) { item.Status = "delivering" }},
		{name: "bad cursor", next: "not-returned-id"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			item := *fixture.item
			if tc.replace != nil {
				tc.replace(&item)
			}
			repo := &callbackDeadLetterRepoSpy{items: []*domain.CallbackDeliveryMetadata{&item}, next: tc.next,
				err: tc.err, waitForTimeout: tc.waitForTimeout}
			svc := NewCallbackService(repo, CallbackConfig{}, WithCallbackDeliveryPermission(allowed)).(CallbackDeadLetterService)
			ctx := callbackReadContext()
			if tc.waitForTimeout {
				short, cancel := context.WithTimeout(ctx, 25*time.Millisecond)
				defer cancel()
				ctx = short
			}
			items, next, err := svc.ListDeadLetterDeliveries(ctx, domain.Page{Limit: 1})
			assertCallbackReadError(t, err, "callback.delivery_read_failed")
			var app *apperr.AppError
			if items != nil || next != "" || len(repo.facts) != 1 ||
				!errors.As(err, &app) || strings.Contains(app.Message, "private audit") {
				t.Fatalf("read exposed failed page: %v/%s %v", items, next, err)
			}
		})
	}
}
