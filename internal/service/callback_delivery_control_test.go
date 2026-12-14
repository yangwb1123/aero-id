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

type callbackDeliveryControlSpy struct {
	read  func(context.Context, repository.CallbackDeliveryControlScope, *domain.AuditFact) (domain.CallbackDeliveryControlState, error)
	write func(context.Context, repository.CallbackDeliveryControlScope, bool, int64, *domain.AuditFact) (domain.CallbackDeliveryControlState, error)
}

func (s callbackDeliveryControlSpy) GetDeliveryStateWithAudit(ctx context.Context, scope repository.CallbackDeliveryControlScope,
	fact *domain.AuditFact) (domain.CallbackDeliveryControlState, error) {
	return s.read(ctx, scope, fact)
}

func (s callbackDeliveryControlSpy) SetDeliveryStateWithAudit(ctx context.Context, scope repository.CallbackDeliveryControlScope,
	paused bool, expected int64, fact *domain.AuditFact) (domain.CallbackDeliveryControlState, error) {
	return s.write(ctx, scope, paused, expected, fact)
}

func TestCallbackDeliveryControlUsesCurrentAuthorityScopeAndFreshFacts(t *testing.T) {
	ctx, cancel := context.WithTimeout(WithRequestID(callbackReadContext(), "delivery-control-request"), time.Second)
	defer cancel()
	id, expected := idgen.NewID(), int64(9)
	deadline, _ := ctx.Deadline()
	scope := repository.CallbackDeliveryControlScope{SubscriptionID: id, TenantID: "tenant-a", OwnerUID: "owner", Region: "local"}
	var authChecks int
	seen := map[domain.ID]bool{}
	checker := capabilityPermissions(func(ctx context.Context, uid, permission string) (bool, error) {
		authChecks++
		if actual, _ := ctx.Deadline(); uid != "owner" || permission != domain.PermCallbackManage || !actual.Equal(deadline) {
			t.Fatalf("authority = %q %q %s", uid, permission, actual)
		}
		return true, nil
	})
	checkFact := func(ctx context.Context, actual repository.CallbackDeliveryControlScope, fact *domain.AuditFact, action string) {
		if got, _ := ctx.Deadline(); actual != scope || !got.Equal(deadline) || fact.ID != fact.EventID || fact.ID == (domain.ID{}) || seen[fact.ID] {
			t.Fatalf("scope, deadline or audit ID = %+v / %s / %s", actual, got, fact.ID)
		}
		if fact.Action != action || fact.Source != "aero-id" || fact.SourceRegion != scope.Region || fact.ActorUID != scope.OwnerUID ||
			fact.TenantID != scope.TenantID || fact.ResourceType != "callback_subscription" || fact.ResourceID != id.String() ||
			fact.RequestID != "delivery-control-request" || len(fact.Payload) != 0 {
			t.Fatalf("invalid audit fact = %+v", fact)
		}
		seen[fact.ID] = true
	}
	repo := callbackDeliveryControlSpy{
		read: func(ctx context.Context, scope repository.CallbackDeliveryControlScope, fact *domain.AuditFact) (domain.CallbackDeliveryControlState, error) {
			checkFact(ctx, scope, fact, repository.CallbackDeliveryControlReadAction)
			return domain.CallbackDeliveryControlState{SubscriptionID: id, Revision: expected}, nil
		},
		write: func(ctx context.Context, scope repository.CallbackDeliveryControlScope, paused bool, revision int64,
			fact *domain.AuditFact) (domain.CallbackDeliveryControlState, error) {
			checkFact(ctx, scope, fact, repository.CallbackDeliveryControlUpdateAction)
			if !paused || revision != expected {
				t.Fatalf("CAS input = %t/%d", paused, revision)
			}
			return domain.CallbackDeliveryControlState{SubscriptionID: id, Paused: true, Revision: expected + 1}, nil
		},
	}
	svc := NewCallbackDeliveryControlService(repo, checker, scope.Region, true)
	if state, err := svc.GetDeliveryState(ctx, id); err != nil || state.Paused || state.Revision != expected {
		t.Fatalf("read = %+v/%v", state, err)
	}
	if state, err := svc.SetDeliveryState(ctx, id, true, expected); err != nil || !state.Paused || state.Revision != expected+1 {
		t.Fatalf("set = %+v/%v", state, err)
	}
	if len(seen) != 2 || authChecks != 2 {
		t.Fatalf("facts/checks = %d/%d, want two of each", len(seen), authChecks)
	}
}

func TestCallbackDeliveryControlFailsClosedBeforeReadAndWrite(t *testing.T) {
	verified := callbackReadContext()
	id := idgen.NewID()
	denied := capabilityPermissions(func(context.Context, string, string) (bool, error) { return false, nil })
	failure := capabilityPermissions(func(context.Context, string, string) (bool, error) { return true, errors.New("authority down") })
	for _, tc := range []struct {
		name, code string
		ctx        context.Context
		permission PermissionChecker
		enabled    bool
	}{
		{"uid-only", "auth.claims_required", WithActor(t.Context(), "owner"), allowAllPermissions{}, true},
		{"claims mismatch", "auth.claims_mismatch", WithActor(verified, "other"), allowAllPermissions{}, true},
		{"disabled", "callback.delivery_control_unavailable", verified, allowAllPermissions{}, false},
		{"denied", "callback.authorization_denied", verified, denied, true},
		{"outage", "callback.authorization_unavailable", verified, failure, true},
		{"missing authority", "callback.authorization_unavailable", verified, nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Both methods of the uninitialized spy would panic if reached.
			svc := NewCallbackDeliveryControlService(callbackDeliveryControlSpy{}, tc.permission, "local", tc.enabled)
			_, readErr := svc.GetDeliveryState(tc.ctx, id)
			_, writeErr := svc.SetDeliveryState(tc.ctx, id, true, 1)
			if requireAppError(t, readErr).Code != tc.code || requireAppError(t, writeErr).Code != tc.code {
				t.Fatalf("read/write returned %v/%v, want %s", readErr, writeErr, tc.code)
			}
		})
	}
}

func TestCallbackDeliveryControlRejectsConflictAndFailedOrInvalidResults(t *testing.T) {
	id := idgen.NewID()
	for _, tc := range []struct {
		name, code string
		state      domain.CallbackDeliveryControlState
		err        error
		status     int
	}{
		{"hidden", "callback.not_found", domain.CallbackDeliveryControlState{}, repository.ErrNotFound, http.StatusNotFound},
		{"stale", "callback.delivery_control_conflict", domain.CallbackDeliveryControlState{}, repository.ErrCallbackDeliveryControlConflict, http.StatusConflict},
		{"audit failure", "callback.delivery_control_failed", domain.CallbackDeliveryControlState{SubscriptionID: id, Paused: true, Revision: 2},
			errors.New("fixture private audit failure"), http.StatusServiceUnavailable},
		{"wrong subscription", "callback.delivery_control_failed", domain.CallbackDeliveryControlState{SubscriptionID: idgen.NewID(), Paused: true, Revision: 2},
			nil, http.StatusServiceUnavailable},
		{"wrong revision", "callback.delivery_control_failed", domain.CallbackDeliveryControlState{SubscriptionID: id, Paused: true, Revision: 4},
			nil, http.StatusServiceUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := callbackDeliveryControlSpy{write: func(context.Context, repository.CallbackDeliveryControlScope, bool, int64, *domain.AuditFact) (domain.CallbackDeliveryControlState, error) {
				return tc.state, tc.err
			}}
			svc := NewCallbackDeliveryControlService(repo, allowAllPermissions{}, "local", true)
			state, err := svc.SetDeliveryState(callbackReadContext(), id, true, 1)
			if got := requireAppError(t, err); got.Code != tc.code || got.HTTPStatus() != tc.status || state != (domain.CallbackDeliveryControlState{}) {
				t.Fatalf("rejected set = %+v/%+v", state, got)
			}
		})
	}
}
