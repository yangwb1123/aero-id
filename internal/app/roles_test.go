package app

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"go.uber.org/zap"

	"github.com/aero/aero-id/internal/config"
	httpapi "github.com/aero/aero-id/internal/handler/http"
	"github.com/aero/aero-id/internal/pkg/metrics"
	"github.com/aero/aero-id/internal/sso"
)

func TestWorkerRoleServesOnlyHealthAndMetricsOnReservedHTTP(t *testing.T) {
	occupied := occupyLoopback(t)
	cfg := &config.Config{}
	cfg.App.NodeRole = config.NodeRoleWorker
	cfg.Server.GRPC.Host, cfg.Server.GRPC.Port = "127.0.0.1", occupied.Addr().(*net.TCPAddr).Port
	cfg.Server.HTTP.Host = "127.0.0.1"
	cfg.Server.HTTP.ShutdownTimeout = time.Second
	httpListener, grpcListener, err := reserveTransports(t.Context(), cfg)
	if err != nil || httpListener == nil || grpcListener != nil {
		t.Fatalf("worker listeners = %v and %v, error=%v", httpListener, grpcListener, err)
	}
	log := zap.NewNop()
	health := httpapi.NewHealthHandler()
	router := buildRoleRouter(routerDependencies{cfg: cfg, log: log, metricsReg: metrics.NewRegistry(), workers: workerBundle{health: health}})
	application := &App{cfg: cfg, log: log, httpLis: httpListener, httpHealth: health,
		httpServer: buildHTTPServer(cfg, router), sso: sso.NewClientFromConn(nil, sso.ClientConfig{})}
	t.Cleanup(application.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- application.Run(ctx) }()
	for _, path := range []string{"/healthz", "/readyz", "/metrics"} {
		probeRoleHTTP(t, ctx, http.MethodGet, httpListener.Addr(), path, http.StatusOK)
	}
	probeRoleHTTP(t, ctx, http.MethodGet, httpListener.Addr(), "/v1/me", http.StatusNotFound)
	probeRoleHTTP(t, ctx, http.MethodPost, httpListener.Addr(), "/v1/me/sync", http.StatusNotFound)
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := httpListener.(*net.TCPListener).SetDeadline(time.Now()); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("worker HTTP listener remains open after shutdown: %v", err)
	}
}

func probeRoleHTTP(t *testing.T, ctx context.Context, method string, addr net.Addr, path string, status int) {
	t.Helper()
	request, err := http.NewRequestWithContext(ctx, method, "http://"+addr.String()+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != status {
		t.Fatalf("%s %s: received %d, want %d", method, path, response.StatusCode, status)
	}
}

func TestNodeRoleRejectedBeforeOpeningDatabase(t *testing.T) {
	configurations := []*config.Config{{App: config.AppConfig{NodeRole: "unexpected-role"}},
		{App: config.AppConfig{NodeRole: config.NodeRoleWorker}, Storage: config.StorageConfig{Type: "local"}}}
	for _, cfg := range configurations {
		cfg.Database.MaxOpenConns = -1
		application, err := New(t.Context(), cfg, zap.NewNop())
		if application != nil || err == nil || !strings.Contains(err.Error(), "app.node_role") {
			t.Fatalf("invalid role dependency reached database opening: app=%v err=%v", application, err)
		}
	}
}
