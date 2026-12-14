package app

import (
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"go.uber.org/zap"
	"gorm.io/gorm"

	"github.com/aero/aero-id/internal/config"
	"github.com/aero/aero-id/internal/domain"
	"github.com/aero/aero-id/internal/outbox"
	apperr "github.com/aero/aero-id/internal/pkg/errors"
	"github.com/aero/aero-id/internal/repository"
	"github.com/aero/aero-id/internal/service"
)

func TestAPIRoleKeepsInlineServicesWithoutStartingControlPlaneWorkers(t *testing.T) {
	cfg := &config.Config{}
	cfg.App.NodeRole = config.NodeRoleAPI
	cfg.AuditLedger.SigningKey = "test-audit-key"
	// These configurations fail before any network connection if the
	// respective worker is constructed.
	cfg.EventBus.NATS.Enabled = true
	cfg.Replication.Enabled = true
	db := &gorm.DB{}
	ledger := repository.NewAuditLedgerRepository(db, repository.AuditLedgerConfig{SigningKey: cfg.AuditLedger.SigningKey})
	deps := serviceDependencies{workerContext: t.Context(), cfg: cfg, log: zap.NewNop(), gdb: db,
		auditLedgerRepo: ledger, auditLedger: service.NewAuditLedgerService(ledger)}

	bundle, err := buildServices(deps)
	if err != nil {
		t.Fatal(err)
	}
	if bundle.stopEventBus != nil || bundle.stopReplication != nil || bundle.replicationSvc != nil ||
		bundle.stopOperations != nil || bundle.stopSyncJobs != nil || bundle.stopQuotaSaga != nil {
		t.Fatal("API role started a control-plane worker")
	}
	if bundle.operationSvc == nil || bundle.syncJobSvc == nil || bundle.eventIngestSvc == nil || bundle.drainOperations == nil || bundle.drainSyncJobs == nil {
		t.Fatal("API role is missing an inline service or its shutdown drain")
	}
	_, err = bundle.operationSvc.Run(t.Context(), domain.ID{}, "inline")
	assertRoleAppError(t, err, "auth.unauthorized")
	_, err = bundle.syncJobSvc.Reconcile(t.Context(), domain.ID{}, "inline")
	assertRoleAppError(t, err, "auth.unauthorized")
	application := &App{drainOperations: bundle.drainOperations, drainSyncJobs: bundle.drainSyncJobs}
	application.beginShutdown()
	_, err = bundle.operationSvc.Run(t.Context(), domain.ID{}, "inline")
	assertRoleAppError(t, err, "operation.draining")
	_, err = bundle.syncJobSvc.Run(t.Context(), domain.ID{}, "inline")
	assertRoleAppError(t, err, "sync.draining")
	_, err = bundle.syncJobSvc.Reconcile(t.Context(), domain.ID{}, "inline")
	assertRoleAppError(t, err, "sync.draining")

	cfg.App.NodeRole = config.NodeRoleWorker
	if _, err := buildServices(deps); err == nil || !strings.Contains(err.Error(), "nats url is required") {
		t.Fatalf("worker role did not attempt to construct its JetStream consumer: %v", err)
	}
	cfg.EventBus.NATS.Enabled = false
	if _, err := buildServices(deps); err == nil || !strings.Contains(err.Error(), "replication transport") {
		t.Fatalf("worker role did not attempt to construct its replication publisher: %v", err)
	}
}

func assertRoleAppError(t *testing.T, err error, want string) {
	t.Helper()
	var appErr *apperr.AppError
	if !errors.As(err, &appErr) || appErr.Code != want {
		t.Fatalf("error = %v, want %s", err, want)
	}
}

func TestNodeRoleWiresRequestStateAndRetentionIndependently(t *testing.T) {
	for _, tc := range []struct {
		label     string
		role      config.NodeRole
		request   bool
		retention bool
	}{
		{label: "default combined", request: true, retention: true},
		{label: "API", role: config.NodeRoleAPI, request: true},
		{label: "worker", role: config.NodeRoleWorker, retention: true},
	} {
		t.Run(tc.label, func(t *testing.T) {
			cfg := &config.Config{}
			cfg.App.NodeRole = tc.role
			cfg.RateLimit.Enabled = true
			cfg.RateLimit.RPS, cfg.RateLimit.Burst = 1, 1
			cfg.DataRetention.NotificationCleanInterval, cfg.DataRetention.NotificationRetention = time.Hour, time.Hour
			cfg.DataRetention.OutboxCleanInterval, cfg.DataRetention.OutboxDeadLetterRetention = time.Hour, time.Hour
			if !tc.request {
				cfg.Redis.Endpoint = "invalid-address-without-port"
			}
			sqlDB := sql.OpenDB(databasePoolTestConnector{})
			t.Cleanup(func() { _ = sqlDB.Close() })
			db := &gorm.DB{}
			ledgerRepo := repository.NewAuditLedgerRepository(db, repository.AuditLedgerConfig{})
			ledger := service.NewAuditLedgerService(ledgerRepo)
			bundle, err := buildWorkers(workerDependencies{cfg: cfg, log: zap.NewNop(), gdb: db, sqlDB: sqlDB,
				notifRepo: repository.NewNotificationRepository(db), outboxRepo: outbox.NewGormRepository(db),
				holdRepo: repository.NewAuditHoldRepository(db, ledgerRepo), auditLedger: ledger, auditLedgerRepo: ledgerRepo,
				cutoverSvc: service.NewLegacyCutoverService(nil, nil, ledger)})
			if err != nil {
				t.Fatal(err)
			}
			for _, stop := range []func(){bundle.stopRateLimit, bundle.stopIdemClean, bundle.stopNotifClean, bundle.stopOutboxClean, bundle.stopDegradation} {
				if stop != nil {
					t.Cleanup(stop)
				}
			}
			if (bundle.idemStore != nil) != tc.request || (bundle.limiter != nil) != tc.request ||
				(bundle.stopRateLimit != nil) != tc.request || (bundle.stopIdemClean != nil) != tc.request ||
				bundle.redisClient != nil || bundle.distributedLimiter != nil {
				t.Fatal("unexpected API request state for node role")
			}
			if (bundle.stopNotifClean != nil) != tc.retention || (bundle.stopOutboxClean != nil) != tc.retention {
				t.Fatal("unexpected retention cleaners for node role")
			}
			if bundle.health == nil || bundle.degradationState == nil || bundle.stopDegradation == nil {
				t.Fatal("node role lost health or degradation probes")
			}
		})
	}
}
