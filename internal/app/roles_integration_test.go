//go:build integration

package app

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"go.uber.org/zap/zaptest"
	"golang.org/x/sync/errgroup"
	"gorm.io/gorm"

	"github.com/aero/aero-id/internal/config"
	"github.com/aero/aero-id/internal/domain"
	"github.com/aero/aero-id/internal/outbox"
	"github.com/aero/aero-id/internal/pkg/idgen"
	"github.com/aero/aero-id/internal/repository"
)

const roleFixtureRecipient = "role-fixture-recipient"

func TestNodeRolesPostgresWorkerDrainsOriginalQueueAndAPIKeepsLegacyLiveNotifications(t *testing.T) {
	cfg, db := bootConfigFromShippedFile(t)
	cfg.App.NodeRole = config.NodeRoleAPI
	unusedStorage := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(unusedStorage.Close)
	cfg.Storage = config.StorageConfig{Type: "s3", S3: config.S3StorageConfig{
		Region: "us-east-1", Bucket: "node-role-fixture", Endpoint: unusedStorage.URL,
		AccessKey: "fixture-access", SecretKey: "fixture-secret", UsePathStyle: true,
	}}
	cfg.Outbox.PollInterval = 25 * time.Millisecond
	api := openRoleFixtureApp(t, cfg)
	if api.stopCallbacks != nil || api.stopSyncJobs != nil || api.stopOperations != nil ||
		api.stopRelay == nil || api.sseHub == nil || api.grpcServer == nil {
		t.Fatal("API node did not isolate control-plane workers and retain transports")
	}
	publication := insertPendingPublication(t, db, "role-fixture-tenant")
	assertLegacyLiveNotification(t, db, api)
	assertProductionUnreadCounters(t, db)
	pollPublication(t, db, publication, "pending", time.Second)
	if got := roleFixtureStatus(api, "/v1/me"); got != http.StatusUnauthorized {
		t.Fatalf("API lost its authenticated account route: %d", got)
	}

	workerConfig := *cfg
	workerConfig.App.NodeRole = config.NodeRoleWorker
	worker := openRoleFixtureApp(t, &workerConfig)
	if worker.stopCallbacks == nil || worker.stopSyncJobs == nil || worker.stopOperations == nil ||
		worker.stopRelay != nil || worker.sseHub != nil || worker.grpcLis != nil || worker.grpcServer != nil {
		t.Fatal("worker node did not own control-plane drains independently of public routes")
	}
	pollPublication(t, db, publication, "completed", 5*time.Second)
	if got := roleFixtureStatus(worker, "/v1/me"); got != http.StatusNotFound {
		t.Fatalf("worker exposes the business route: %d", got)
	}
}

func openRoleFixtureApp(t *testing.T, cfg *config.Config) *App {
	t.Helper()
	application, err := New(t.Context(), cfg, zaptest.NewLogger(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(application.Close)
	return application
}

func roleFixtureStatus(application *App, path string) int {
	response := httptest.NewRecorder()
	application.httpServer.Handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
	return response.Code
}

func assertLegacyLiveNotification(t *testing.T, db *gorm.DB, api *App) {
	t.Helper()
	recipient := roleFixtureRecipient
	stream, unsubscribe := api.sseHub.Subscribe(recipient)
	defer unsubscribe()
	aggregate := idgen.NewID().String()
	event := outbox.NewEvent("message", aggregate, "message.sent", map[string]string{
		"message_id": aggregate, "from_uid": "role-fixture-sender", "to_uid": recipient,
	})
	event.ID = idgen.NewID()
	repo := outbox.NewGormRepository(db)
	if err := db.WithContext(t.Context()).Transaction(func(tx *gorm.DB) error {
		return repo.Append(t.Context(), tx, event)
	}); err != nil {
		t.Fatal(err)
	}
	select {
	case event := <-stream:
		if event.Type != string(domain.NotifTypeMessageReceived) || event.ID == 0 {
			t.Fatalf("unexpected live notification %s %d", event.Type, event.ID)
		}
	case <-time.After(5 * time.Second):
		var state struct {
			Published bool
			Retry     int
		}
		err := db.Raw("SELECT published_at IS NOT NULL AS published, retry_count AS retry FROM outbox_events WHERE id = ?", event.ID).Scan(&state).Error
		t.Fatalf("API did not deliver the legacy notification: outbox published=%v retry=%d query=%v", state.Published, state.Retry, err)
	}
	var persisted int64
	err := db.Raw("SELECT count(*) FROM notifications WHERE recipient_uid = ? AND subject_id = ?", recipient, aggregate).Scan(&persisted).Error
	if err != nil || persisted != 1 {
		t.Fatalf("API notification persisted = %d rows, error=%v", persisted, err)
	}
}

func assertProductionUnreadCounters(t *testing.T, db *gorm.DB) {
	t.Helper()
	counter := repository.NewUnreadCounter(db)
	ctx := t.Context()
	notifications, err := counter.ReadNotifCounter(ctx, roleFixtureRecipient)
	if err != nil || notifications != 1 {
		t.Fatalf("first notification on a new recipient counted as %d, error=%v", notifications, err)
	}
	now := time.Now().UTC()
	const recipient = "role-fixture-new-message-recipient"
	ledger := repository.NewAuditLedgerRepository(db, repository.AuditLedgerConfig{})
	messages := repository.NewMessageRepository(db, outbox.NewGormRepository(db), ledger, counter)
	if err := messages.Create(ctx, &domain.Message{ID: idgen.NewID(), FromUID: "sender", ToUID: recipient,
		Kind: domain.MessageKindText, Content: "message", CreatedAt: now}, nil); err != nil {
		t.Fatal(err)
	}
	assertUnreadCounters(t, db, recipient, 1, 0)
	group, groupContext := errgroup.WithContext(ctx)
	for range 12 {
		group.Go(func() error { return counter.IncrementMsg(groupContext, db, recipient, 1) })
		group.Go(func() error { return counter.IncrementNotif(groupContext, db, recipient, 1) })
	}
	if err := group.Wait(); err != nil {
		t.Fatal(err)
	}
	assertUnreadCounters(t, db, recipient, 13, 12)
	rollback := errors.New("fixture rollback")
	if err := db.Transaction(func(tx *gorm.DB) error {
		if err := counter.IncrementMsg(ctx, tx, recipient, 100); err != nil {
			return err
		}
		return rollback
	}); !errors.Is(err, rollback) {
		t.Fatalf("transaction did not roll back: %v", err)
	}
	if err := counter.IncrementNotif(ctx, db, recipient, -30); err != nil {
		t.Fatal(err)
	}
	assertUnreadCounters(t, db, recipient, 13, 0)
}

func assertUnreadCounters(t *testing.T, db *gorm.DB, recipient string, messages, notifications int64) {
	t.Helper()
	var got repository.UnreadCountRow
	if err := db.Where("uid = ?", recipient).Take(&got).Error; err != nil {
		t.Fatal(err)
	}
	if got.MsgCount != messages || got.NotifCount != notifications {
		t.Fatalf("unread messages=%d notifications=%d, want %d and %d", got.MsgCount, got.NotifCount, messages, notifications)
	}
}
