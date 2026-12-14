package app

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/redis/rueidis"
	"go.uber.org/zap"
	"gorm.io/gorm"

	"github.com/aero/aero-id/internal/config"
	httpapi "github.com/aero/aero-id/internal/handler/http"
	"github.com/aero/aero-id/internal/idempotency"
	"github.com/aero/aero-id/internal/middleware"
	"github.com/aero/aero-id/internal/outbox"
	"github.com/aero/aero-id/internal/pkg/ratelimit"
	redislib "github.com/aero/aero-id/internal/pkg/redis"
	"github.com/aero/aero-id/internal/repository"
	"github.com/aero/aero-id/internal/service"
	"github.com/aero/aero-id/internal/sso"
	"github.com/aero/aero-id/internal/storage"
)

// workerDependencies carries the shared-state and worker pieces the
// composition needs; extracted from new.go so the composition root stays
// under the file-size gate (C-7). Mirrors the outboxDependencies/
// grpcDependencies struct pattern.
type workerDependencies struct {
	cfg             *config.Config
	log             *zap.Logger
	gdb             *gorm.DB
	sqlDB           *sql.DB
	ssoClient       *sso.Client
	notifRepo       repository.NotificationRepository
	outboxRepo      *outbox.GormRepository
	holdRepo        repository.AuditHoldRepository
	auditLedger     service.AuditLedgerService
	auditLedgerRepo repository.FullAuditLedgerRepository
	store           storage.FileStorage
	billingRuntime  billingRuntime
	cutoverSvc      service.LegacyCutoverService
}

// workerBundle carries the shared state and worker-stop functions the rest
// of the composition root needs (App fields, the router, the gRPC server and
// the failure path), so builder signatures stay small.
type workerBundle struct {
	redisClient        rueidis.Client
	idemStore          idempotency.Store
	limiter            *ratelimit.Limiter
	distributedLimiter ratelimit.DistributedLimiter

	stopRateLimit   func()
	stopIdemClean   func()
	stopNotifClean  func()
	stopOutboxClean func()
	stopDegradation func()

	degradationState *middleware.DegradationState
	health           *httpapi.HealthHandler
	holdSvc          service.AuditHoldService
	anchorSvc        service.AuditAnchorService
	cutoverFacadeSvc service.LegacyCutoverService
}

// buildWorkers builds API request state and retention cleaners for their
// respective node roles. Health and dependency probes run on every role.
// The hold-aware audit TTL cleaner stays in new.go (C-6).
func buildWorkers(deps workerDependencies) (workerBundle, error) {
	var workers workerBundle
	if servesBusinessAPI(deps.cfg) {
		var err error
		workers, err = buildAPIRequestState(deps)
		if err != nil {
			return workerBundle{}, err
		}
	}
	if runsControlPlaneWorkers(deps.cfg) {
		retention := deps.cfg.DataRetention
		if retention.NotificationCleanInterval > 0 && retention.NotificationRetention > 0 {
			workers.stopNotifClean = repository.RunNotificationCleaner(
				deps.notifRepo, deps.log, retention.NotificationRetention,
				retention.NotificationUnreadRetention, retention.NotificationCleanInterval,
			)
		}
		if retention.OutboxCleanInterval > 0 && retention.OutboxDeadLetterRetention > 0 {
			workers.stopOutboxClean = buildOutboxCleaner(deps.cfg, deps.log, deps.outboxRepo)
		}
	}

	degradationState := middleware.NewDegradationState()
	degradationState.SetProber(middleware.DepDB, deps.sqlDB.PingContext)
	if deps.ssoClient != nil {
		degradationState.SetProber(middleware.DepSSO, deps.ssoClient.HealthCheck)
	}
	workers.degradationState = degradationState
	workers.stopDegradation = degradationState.StartProbing(context.Background(), 30*time.Second, 3, 2)
	workers.health = buildHealthHandler(deps.cfg, deps.sqlDB, deps.ssoClient, deps.billingRuntime.probe)
	workers.holdSvc, workers.anchorSvc, workers.cutoverFacadeSvc = buildAuditComplianceServices(
		deps.gdb, deps.auditLedger, deps.auditLedgerRepo, deps.store, deps.holdRepo)
	assertComplianceAuditWiring(workers.holdSvc, workers.anchorSvc, deps.cutoverSvc, workers.cutoverFacadeSvc)
	return workers, nil
}

func buildAPIRequestState(deps workerDependencies) (workerBundle, error) {
	// Redis is optional for request idempotency and distributed rate limits.
	redisClient, err := redislib.NewClient(&deps.cfg.Redis)
	if err != nil {
		return workerBundle{}, fmt.Errorf("redis client: %w", err)
	}
	if redisClient != nil {
		deps.log.Info("redis client enabled", zap.String("endpoint", deps.cfg.Redis.Endpoint))
	}

	// Edge rate limiter, shared by HTTP middleware and the gRPC interceptor. OPT-IN
	// and disabled by default; Redis provides the cross-instance decision while the
	// local bucket remains a bounded fallback. When on, a background cleaner evicts
	// idle local buckets to bound memory.
	var limiter *ratelimit.Limiter
	var stopRateLimit func()
	if deps.cfg.RateLimit.Enabled {
		idleTTL := deps.cfg.RateLimit.IdleTTL
		if idleTTL <= 0 {
			idleTTL = defaultRateLimitIdleTTL
		}
		cleanupEvery := deps.cfg.RateLimit.CleanupEvery
		if cleanupEvery <= 0 {
			cleanupEvery = defaultRateLimitCleanupEvery
		}
		limiter = ratelimit.New(deps.cfg.RateLimit.RPS, deps.cfg.RateLimit.Burst, idleTTL)
		stopRateLimit = limiter.RunCleaner(cleanupEvery)
		deps.log.Info("rate limiting enabled",
			zap.Float64("rps", deps.cfg.RateLimit.RPS),
			zap.Int("burst", deps.cfg.RateLimit.Burst),
			zap.Duration("idle_ttl", idleTTL))
	}
	distributedRateLimiter := buildDistributedRateLimiter(deps.cfg, redisClient, deps.log)

	// Idempotency store: use Redis when available, fall back to GORM.
	var idemStore idempotency.Store
	var stopIdemClean func()
	if redisClient != nil {
		idemStore = idempotency.NewRedisStore(redisClient)
		stopIdemClean = func() {} // Redis keys auto-expire; no background cleaner needed
		deps.log.Info("idempotency store: redis")
	} else {
		gormStore := idempotency.NewGormStore(deps.gdb)
		idemStore = gormStore
		stopIdemClean = gormStore.RunCleaner(time.Hour)
		deps.log.Info("idempotency store: gorm (no redis configured)")
	}

	return workerBundle{
		redisClient: redisClient, idemStore: idemStore,
		limiter: limiter, distributedLimiter: distributedRateLimiter,
		stopRateLimit: stopRateLimit, stopIdemClean: stopIdemClean,
	}, nil
}
