//go:build integration

package service

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"testing"

	"gorm.io/datatypes"

	"github.com/aero/aero-id/internal/domain"
	"github.com/aero/aero-id/internal/pkg/idgen"
	"github.com/aero/aero-id/internal/repository"
)

func TestCallbackDeliveryControlPostgresScopeCASAndAudit(t *testing.T) {
	h := startStandaloneHarness(t)
	ctx := callbackReadContext()
	legacyRepo := repository.NewCallbackRepository(h.db, h.repo)
	owned := seedCallbackDeliveryControlSubscription(t, legacyRepo, "owner", "tenant-a")
	foreignTenant := seedCallbackDeliveryControlSubscription(t, legacyRepo, "owner", "tenant-b")
	foreignOwner := seedCallbackDeliveryControlSubscription(t, legacyRepo, "other", "tenant-a")
	svc := NewCallbackDeliveryControlService(repository.NewCallbackDeliveryControlRepository(h.db, h.repo), allowAllPermissions{}, "local", true)
	assertCallbackDeliveryControlState(t, svc, ctx, owned.ID, false, 1)
	for _, id := range []domain.ID{foreignTenant.ID, foreignOwner.ID} {
		_, readErr := svc.GetDeliveryState(ctx, id)
		_, writeErr := svc.SetDeliveryState(ctx, id, true, 1)
		if requireAppError(t, readErr).HTTPStatus() != http.StatusNotFound || requireAppError(t, writeErr).HTTPStatus() != http.StatusNotFound {
			t.Fatalf("foreign read/write = %v/%v", readErr, writeErr)
		}
		assertCallbackDeliveryControlAudit(t, h, id, nil)
	}

	assertCallbackDeliveryControlUpdate(t, svc, ctx, owned.ID, true, 1, 2)
	if _, err := svc.SetDeliveryState(ctx, owned.ID, true, 1); requireAppError(t, err).Code != "callback.delivery_control_conflict" {
		t.Fatalf("stale matching-state PATCH = %v", err)
	}
	assertCallbackDeliveryControlUpdate(t, svc, ctx, owned.ID, true, 2, 2)
	assertCallbackDeliveryControlUpdate(t, svc, ctx, owned.ID, false, 2, 3)
	stored, err := legacyRepo.GetSubscription(t.Context(), owned.ID)
	if err != nil || !reflect.DeepEqual(stored, owned) {
		t.Fatalf("delivery controls changed legacy subscription flags, metadata or timestamp: %+v/%v", stored, err)
	}

	brokenLedger := repository.NewAuditLedgerRepository(h.db, repository.AuditLedgerConfig{})
	broken := NewCallbackDeliveryControlService(repository.NewCallbackDeliveryControlRepository(h.db, brokenLedger), allowAllPermissions{}, "local", true)
	_, readErr := broken.GetDeliveryState(ctx, owned.ID)
	_, writeErr := broken.SetDeliveryState(ctx, owned.ID, true, 3)
	if requireAppError(t, readErr).HTTPStatus() != http.StatusServiceUnavailable || requireAppError(t, writeErr).HTTPStatus() != http.StatusServiceUnavailable {
		t.Fatalf("audit failure read/write = %v/%v", readErr, writeErr)
	}
	assertConcurrentCallbackDeliveryControlCAS(t, svc, ctx, owned.ID)
	assertCallbackDeliveryControlAudit(t, h, owned.ID, []string{
		`{"paused":false,"revision":"1"}`,
		`{"paused":true,"revision":"2","expected_revision":"1","changed":true}`,
		`{"paused":true,"revision":"2","expected_revision":"2","changed":false}`,
		`{"paused":false,"revision":"3","expected_revision":"2","changed":true}`,
		`{"paused":true,"revision":"4","expected_revision":"3","changed":true}`,
	})
}

func seedCallbackDeliveryControlSubscription(t *testing.T, repo repository.CallbackRepository, owner, tenant string) *domain.CallbackSubscription {
	t.Helper()
	value := &domain.CallbackSubscription{ID: idgen.NewID(), OwnerUID: owner, TenantID: tenant,
		Endpoint: "https://callback.invalid/fixture-private-path", EventTypes: []string{},
		SecretCiphertext: "fixture-private-ciphertext", Enabled: true, Verified: true}
	if err := repo.CreateSubscription(t.Context(), value); err != nil {
		t.Fatal(err)
	}
	stored, err := repo.GetSubscription(t.Context(), value.ID)
	if err != nil {
		t.Fatal(err)
	}
	return stored
}

func assertCallbackDeliveryControlState(t *testing.T, svc CallbackDeliveryControlService, ctx context.Context,
	id domain.ID, paused bool, revision int64) {
	t.Helper()
	got, err := svc.GetDeliveryState(ctx, id)
	if err != nil || got != (domain.CallbackDeliveryControlState{SubscriptionID: id, Paused: paused, Revision: revision}) {
		t.Fatalf("state = %+v/%v, want %t/%d", got, err, paused, revision)
	}
}

func assertCallbackDeliveryControlUpdate(t *testing.T, svc CallbackDeliveryControlService, ctx context.Context,
	id domain.ID, paused bool, expected, revision int64) {
	t.Helper()
	got, err := svc.SetDeliveryState(ctx, id, paused, expected)
	if err != nil || got != (domain.CallbackDeliveryControlState{SubscriptionID: id, Paused: paused, Revision: revision}) {
		t.Fatalf("set state = %+v/%v, want %t/%d", got, err, paused, revision)
	}
}

func assertConcurrentCallbackDeliveryControlCAS(t *testing.T, svc CallbackDeliveryControlService, ctx context.Context, id domain.ID) {
	t.Helper()
	type result struct {
		state domain.CallbackDeliveryControlState
		err   error
	}
	start := make(chan struct{})
	results := make(chan result, 2)
	for range 2 {
		go func() {
			<-start
			state, err := svc.SetDeliveryState(ctx, id, true, 3)
			results <- result{state: state, err: err}
		}()
	}
	close(start)
	var successful, conflicts int
	for range 2 {
		result := <-results
		if result.err == nil && result.state == (domain.CallbackDeliveryControlState{SubscriptionID: id, Paused: true, Revision: 4}) {
			successful++
		} else if requireAppError(t, result.err).HTTPStatus() == http.StatusConflict {
			conflicts++
		}
	}
	if successful != 1 || conflicts != 1 {
		t.Fatalf("CAS winners/conflicts = %d/%d, want 1/1", successful, conflicts)
	}
}

func assertCallbackDeliveryControlAudit(t *testing.T, h *standaloneHarness, id domain.ID, expected []string) {
	t.Helper()
	var facts []struct {
		Action  string
		EventID domain.ID
		Payload datatypes.JSON
	}
	if err := h.db.Raw(`SELECT l.action, l.event_id, l.payload FROM audit_ledger l
JOIN audit_publications p ON p.fact_id = l.id WHERE l.resource_type = 'callback_subscription' AND l.resource_id = ?
ORDER BY l.chain_sequence`, id.String()).Scan(&facts).Error; err != nil || len(facts) != len(expected) {
		t.Fatalf("audit facts and publications = %d/%v, want %d", len(facts), err, len(expected))
	}
	seen := make(map[domain.ID]bool)
	for i, row := range facts {
		var actual, want map[string]any
		if json.Unmarshal(row.Payload, &actual) != nil || json.Unmarshal([]byte(expected[i]), &want) != nil || !reflect.DeepEqual(actual, want) {
			t.Fatalf("audit payload = %s, want %s", row.Payload, expected[i])
		}
		action := repository.CallbackDeliveryControlUpdateAction
		if i == 0 {
			action = repository.CallbackDeliveryControlReadAction
		}
		if row.Action != action || seen[row.EventID] || row.EventID == (domain.ID{}) {
			t.Fatalf("invalid audit event: %+v", row)
		}
		seen[row.EventID] = true
	}
}
