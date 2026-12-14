// Package app is aero-id's composition root: it wires config + logger into the
// repository, storage, SSO, service, and transport layers, then runs both the
// HTTP and gRPC servers with graceful shutdown.
package app

import (
	"context"
	"database/sql"
	stderrors "errors"
	"fmt"
	"net"
	"net/http"
	"sync"
	"time"

	"go.uber.org/zap"
	grpclib "google.golang.org/grpc"

	"github.com/aero/aero-id/internal/config"
	grpcsrv "github.com/aero/aero-id/internal/handler/grpc"
	"github.com/aero/aero-id/internal/hub"
	"github.com/aero/aero-id/internal/sso"
	"github.com/redis/rueidis"
)

// presignTTL is how long a generated download URL stays valid.
const presignTTL = 5 * time.Minute

type App struct {
	cfg             *config.Config
	log             *zap.Logger
	sqlDB           *sql.DB
	healthSQLDB     *sql.DB
	sso             *sso.Client
	redisClient     rueidis.Client
	httpServer      *http.Server
	grpcServer      *grpclib.Server
	grpcHealth      *grpcsrv.HealthServer
	httpHealth      interface{ SetReady(bool) }
	httpLis         net.Listener
	grpcLis         net.Listener
	sseHub          *hub.Hub
	cancelWorkers   context.CancelFunc
	stopRelay       func()
	stopGC          func()
	stopRateLimit   func()
	stopIdemClean   func()
	stopAuditClean  func()
	stopNotifClean  func()
	stopOutboxClean func()
	stopCallbacks   func()
	drainOperations func()
	drainSyncJobs   func()
	stopOperations  func()
	stopSyncJobs    func()
	stopQuotaSaga   func()
	stopEventBus    func()
	stopReplication func()
	stopDegradation func()
	traceShutdown   func(context.Context) error
	shutdownOnce    sync.Once
	closeOnce       sync.Once
}

// rateLimitDefaults fill in sane values when an operator enables limiting but
// leaves the tuning knobs at zero.
const (
	defaultRateLimitIdleTTL      = 10 * time.Minute
	defaultRateLimitCleanupEvery = time.Minute
)

// Run starts the reserved transports and shuts down on cancellation or a server failure.
func (a *App) Run(ctx context.Context) error {
	// SSO cold-start warmup: probe the SSO connection before serving real
	// requests so the circuit breaker starts from a known-good state rather
	// than fast-failing the first request while the connection is idle.
	probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	if err := a.sso.HealthCheck(probeCtx); err != nil {
		a.log.Warn("sso warmup probe failed (requests will fall back to stale cache or breaker)", zap.String("endpoint", a.cfg.SSO.Endpoint), zap.Error(err))
	} else {
		a.log.Info("sso warmup probe ok")
	}
	cancel()

	errCh := make(chan error, 2)
	if a.grpcServer != nil {
		go func() {
			a.log.Info("grpc server starting", zap.String("addr", a.grpcLis.Addr().String()))
			if err := a.grpcServer.Serve(a.grpcLis); err != nil {
				errCh <- fmt.Errorf("grpc serve: %w", err)
			}
		}()
	}
	go func() {
		a.log.Info("http server starting", zap.String("addr", a.httpLis.Addr().String()))
		if err := a.httpServer.Serve(a.httpLis); err != nil && !stderrors.Is(err, http.ErrServerClosed) {
			errCh <- fmt.Errorf("http serve: %w", err)
		}
	}()

	// Cold-start warmup: run lightweight probes in the background so the first
	// real requests don't pay the connection-establishment latency on every
	// dependency. This runs AFTER servers start listening so health checks and
	// early traffic are not delayed.
	a.warmup(ctx)

	select {
	case <-ctx.Done():
		a.log.Info("shutdown signal received")
	case err := <-errCh:
		a.log.Error("server error, shutting down", zap.Error(err))
		a.shutdown()
		return err
	}
	a.shutdown()
	return nil
}

func (a *App) shutdown() {
	a.shutdownOnce.Do(func() {
		a.beginShutdown()
		for _, stop := range []func(){
			a.stopRelay, a.stopGC, a.stopRateLimit, a.stopIdemClean,
			a.stopAuditClean, a.stopNotifClean, a.stopOutboxClean, a.stopCallbacks,
			a.stopOperations, a.stopSyncJobs, a.stopQuotaSaga, a.stopEventBus,
			a.stopReplication, a.stopDegradation,
		} {
			if stop != nil {
				stop()
			}
		}
		shCtx, cancel := context.WithTimeout(context.Background(), a.cfg.Server.HTTP.ShutdownTimeout)
		defer cancel()
		a.shutdownHTTP(shCtx)
		if a.grpcServer != nil {
			done := make(chan struct{})
			go func() {
				defer close(done)
				a.grpcServer.GracefulStop()
			}()
			select {
			case <-done:
			case <-shCtx.Done():
				// Stop active streams without joining a handler that ignores cancellation.
				go a.grpcServer.Stop()
			}
		}
		if a.traceShutdown != nil {
			if err := a.traceShutdown(shCtx); err != nil {
				a.log.Error("tracer shutdown error", zap.Error(err))
			}
		}
	})
}

func (a *App) beginShutdown() {
	if a.drainOperations != nil {
		a.drainOperations()
	}
	if a.drainSyncJobs != nil {
		a.drainSyncJobs()
	}
	if a.httpHealth != nil {
		a.httpHealth.SetReady(false)
	}
	if a.grpcHealth != nil {
		a.grpcHealth.SetServing(false)
	}
	if a.cancelWorkers != nil {
		a.cancelWorkers()
	}
	if a.sseHub != nil {
		a.sseHub.Close()
	}
}

func (a *App) shutdownHTTP(ctx context.Context) {
	if a.httpServer == nil {
		return
	}
	if err := a.httpServer.Shutdown(ctx); err != nil {
		a.log.Error("http shutdown error", zap.Error(err))
		if stderrors.Is(err, context.DeadlineExceeded) {
			if closeErr := a.httpServer.Close(); closeErr != nil {
				a.log.Error("http force close error", zap.Error(closeErr))
			}
		}
	}
}

// Close stops the application and releases its long-lived resources.
func (a *App) Close() {
	a.shutdown()
	a.closeOnce.Do(func() {
		if a.httpLis != nil {
			_ = a.httpLis.Close()
		}
		if a.grpcLis != nil {
			_ = a.grpcLis.Close()
		}
		if a.sso != nil {
			a.sso.Close()
		}
		if a.redisClient != nil {
			a.redisClient.Close()
		}
		if a.healthSQLDB != nil {
			_ = a.healthSQLDB.Close()
		}
		if a.sqlDB != nil {
			_ = a.sqlDB.Close()
		}
	})
}
