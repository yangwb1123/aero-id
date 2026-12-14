//go:build integration

package service

import (
	"errors"
	"net/http"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/aero/aero-id/internal/domain"
	"github.com/aero/aero-id/internal/repository"
)

func TestCallbackSubscriptionPausePostgresWorkerEnforcesCapturedRevision(t *testing.T) {
	const key = "integration-callback-subscription-pause-ledger-key"
	db, service, _ := startCallbackService(t, key)
	svc := service.(*callbackService)
	svc.cfg.AllowPrivateTarget = true
	ledger := repository.NewAuditLedgerRepository(db, repository.AuditLedgerConfig{SigningKey: key})
	repo := repository.NewCallbackRepositoryWithDeliveryControl(db, ledger, true)
	checker := repo.(repository.CallbackDeliverySendRepository)

	t.Run("paused backlog remains queued and other subscriptions can claim", func(t *testing.T) {
		old := seedCallbackSendClaim(t, db, svc, repo)
		assertCallbackPauseGate(t, checker, old, false)
		if old.SubscriptionDeliveryRevision != 1 {
			t.Fatalf("initial subscription revision = %d", old.SubscriptionDeliveryRevision)
		}
		updateCallbackPauseFixture(t, db, old.SubscriptionID, true)
		assertCallbackPauseGate(t, checker, old, true)
		seedPausedCallbackBacklog(t, db, repo, old)
		other := seedCallbackSendClaim(t, db, svc, repo)
		if other.SubscriptionID == old.SubscriptionID || other.SubscriptionDeliveryRevision != 1 {
			t.Fatal("paused prefix interfered with another subscription's first due claim")
		}
		updateCallbackPauseFixture(t, db, old.SubscriptionID, false)
		assertCallbackPauseGate(t, checker, old, true)
		resumed, err := repo.FetchDueDeliveries(t.Context(), 1, svc.worker, time.Minute)
		if err != nil || len(resumed) != 1 || resumed[0].SubscriptionID != old.SubscriptionID || resumed[0].SubscriptionDeliveryRevision != 3 {
			t.Fatalf("resumed claim did not use the current subscription revision: %v", err)
		}
		assertCallbackPauseGate(t, checker, resumed[0], false)
	})

	t.Run("a pause and resume between checks still invalidate the original claim", func(t *testing.T) {
		delivery := seedCallbackSendClaim(t, db, svc, repo)
		changing := &callbackSendChangingRepo{CallbackRepository: repo, checker: checker, after: func() error {
			updateCallbackPauseFixture(t, db, delivery.SubscriptionID, true)
			updateCallbackPauseFixture(t, db, delivery.SubscriptionID, false)
			return nil
		}}
		transport := &cannedTransport{status: http.StatusAccepted}
		svc.repo, svc.roundTripper = changing, transport
		svc.markDelivery(t.Context(), delivery)
		calls, _ := transport.snapshot()
		row, err := repo.GetDelivery(t.Context(), delivery.ID)
		if err != nil || calls != 0 || changing.calls != 2 || row.Attempt != 7 || row.Status != "delivering" {
			t.Fatalf("changed policy reached transport or consumed an attempt: calls=%d checks=%d error=%v", calls, changing.calls, err)
		}
	})

	t.Run("a send already admitted can complete and settle with its original lease", func(t *testing.T) {
		delivery := seedCallbackSendClaim(t, db, svc, repo)
		transport := &callbackPauseAfterAdmissionTransport{db: db, subscription: delivery.SubscriptionID}
		svc.repo, svc.roundTripper = repo, transport
		svc.markDelivery(t.Context(), delivery)
		row, err := repo.GetDelivery(t.Context(), delivery.ID)
		if err != nil || transport.calls != 1 || row.Attempt != 8 || row.Status != "success" || row.EventID != delivery.EventID {
			t.Fatalf("admitted delivery did not settle its original lease: calls=%d error=%v", transport.calls, err)
		}
	})
}

func updateCallbackPauseFixture(t *testing.T, db *gorm.DB, id domain.ID, paused bool) {
	t.Helper()
	result := db.WithContext(t.Context()).Exec(callbackPauseFixtureSQL, paused, id)
	if result.Error != nil || result.RowsAffected != 1 {
		t.Fatalf("change fixture subscription send policy: rows=%d error=%v", result.RowsAffected, result.Error)
	}
}

const callbackPauseFixtureSQL = "UPDATE callback_subscriptions SET delivery_paused_at = CASE WHEN ? THEN clock_timestamp() END WHERE id = ?"

type callbackPauseAfterAdmissionTransport struct {
	db           *gorm.DB
	subscription domain.ID
	calls        int
}

func (r *callbackPauseAfterAdmissionTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	r.calls++
	if err := r.db.WithContext(request.Context()).Exec(callbackPauseFixtureSQL, true, r.subscription).Error; err != nil {
		return nil, err
	}
	return (&cannedTransport{status: http.StatusAccepted}).RoundTrip(request)
}

func assertCallbackPauseGate(t *testing.T, checker repository.CallbackDeliverySendRepository, delivery *domain.CallbackDelivery, refused bool) {
	t.Helper()
	err := checker.CheckDeliverySend(t.Context(), delivery, delivery.LeaseOwner)
	if refused && !errors.Is(err, repository.ErrCallbackDeliverySendIneligible) || !refused && err != nil {
		t.Fatalf("send admission for subscription revision %d: refused=%t, error=%v", delivery.SubscriptionDeliveryRevision, refused, err)
	}
}

func seedPausedCallbackBacklog(t *testing.T, db *gorm.DB, repo repository.CallbackRepository, old *domain.CallbackDelivery) {
	t.Helper()
	parents, err := repo.ListEnabledByAction(t.Context(), old.TenantID, old.Action)
	if err != nil || len(parents) != 1 || parents[0].ID != old.SubscriptionID || !parents[0].Enabled || !parents[0].Verified {
		t.Fatalf("pause removed the verified subscription from durable fan-out: %v", err)
	}
	result := db.Exec(`INSERT INTO callback_deliveries (id,subscription_id,event_id,action,next_attempt_at)
		SELECT gen_random_uuid(), ?, gen_random_uuid(), ?, now() - g * interval '1 second' FROM generate_series(1,80) g`,
		old.SubscriptionID, old.Action)
	if result.Error != nil || result.RowsAffected != 80 {
		t.Fatalf("seed paused backlog: %d rows %v", result.RowsAffected, result.Error)
	}
}
