package app

import (
	"context"
	"errors"
	"net"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"go.uber.org/zap"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	"github.com/aero/aero-id/internal/config"
	grpcsrv "github.com/aero/aero-id/internal/handler/grpc"
	"github.com/aero/aero-id/internal/sso"
)

func occupyLoopback(t *testing.T) net.Listener {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	return listener
}

func TestHTTPServeFailureStopsWorkersOnce(t *testing.T) {
	httpListener := occupyLoopback(t)
	if err := httpListener.Close(); err != nil {
		t.Fatal(err)
	}
	grpcListener := occupyLoopback(t)
	var stopped []string
	stop := func(name string) func() {
		return func() { stopped = append(stopped, name) }
	}
	cfg := &config.Config{}
	cfg.Server.HTTP.ShutdownTimeout = time.Second
	application := &App{
		cfg: cfg, log: zap.NewNop(), sso: sso.NewClientFromConn(nil, sso.ClientConfig{}),
		httpServer:      &http.Server{Addr: httpListener.Addr().String(), ReadHeaderTimeout: time.Second},
		grpcServer:      grpc.NewServer(),
		httpLis:         httpListener,
		grpcLis:         grpcListener,
		drainOperations: stop("drain operations"),
		drainSyncJobs:   stop("drain sync jobs"),
		cancelWorkers:   stop("cancel workers"),
		stopRelay:       stop("outbox"),
		stopOperations:  stop("operations"),
		stopSyncJobs:    stop("sync jobs"),
		stopQuotaSaga:   stop("quota"),
		stopEventBus:    stop("event consumer"),
		stopReplication: stop("replication"),
		stopDegradation: stop("degradation"),
		traceShutdown: func(context.Context) error {
			stop("tracing")()
			return nil
		},
	}
	t.Cleanup(application.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	err := application.Run(ctx)
	if err == nil || !strings.Contains(err.Error(), "http serve:") {
		t.Fatalf("Run error=%v, want HTTP serve failure", err)
	}
	application.shutdown()
	want := []string{"drain operations", "drain sync jobs", "cancel workers", "outbox", "operations", "sync jobs", "quota",
		"event consumer", "replication", "degradation", "tracing"}
	if !slices.Equal(stopped, want) {
		t.Fatalf("stops=%v, want once in %v order", stopped, want)
	}
}

func TestReserveTransportsReleasesFirstListenerOnSecondBindFailure(t *testing.T) {
	first := occupyLoopback(t)
	port := first.Addr().(*net.TCPAddr).Port
	address := first.Addr().String()
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{}
	cfg.Server.GRPC.Host, cfg.Server.GRPC.Port = "127.0.0.1", port
	cfg.Server.HTTP.Host, cfg.Server.HTTP.Port = "127.0.0.1", port
	httpListener, grpcListener, err := reserveTransports(t.Context(), cfg)
	if err == nil || !strings.Contains(err.Error(), "http listen on ") || httpListener != nil || grpcListener != nil {
		t.Fatalf("reservation = %v, %v, %v, want HTTP conflict", httpListener, grpcListener, err)
	}
	binder := net.ListenConfig{}
	probe, err := binder.Listen(t.Context(), "tcp", address)
	if err != nil {
		t.Fatalf("first listener survived failed reservation: %v", err)
	}
	defer func() { _ = probe.Close() }()
	if _, _, err := reserveTransports(t.Context(), cfg); err == nil || !strings.Contains(err.Error(), "grpc listen on ") {
		t.Fatalf("gRPC conflict precedence changed: %v", err)
	}
}

func TestRunServesBothReservedListeners(t *testing.T) {
	cfg := &config.Config{}
	cfg.Server.GRPC.Host, cfg.Server.HTTP.Host = "127.0.0.1", "127.0.0.1"
	cfg.Server.HTTP.ShutdownTimeout = time.Second
	httpListener, grpcListener, err := reserveTransports(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer()
	app := &App{cfg: cfg, log: zap.NewNop(), sso: sso.NewClientFromConn(nil, sso.ClientConfig{}),
		httpServer: &http.Server{ReadHeaderTimeout: time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNoContent)
		})}, grpcServer: server, grpcHealth: grpcsrv.RegisterHealth(server), httpLis: httpListener, grpcLis: grpcListener}
	t.Cleanup(app.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- app.Run(ctx) }()
	assertReservedHealth(t, ctx, httpListener.Addr(), grpcListener.Addr())
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	for _, listener := range []net.Listener{httpListener, grpcListener} {
		if err := listener.(*net.TCPListener).SetDeadline(time.Now()); !errors.Is(err, net.ErrClosed) {
			t.Fatalf("listener %v still open after Run: %v", listener.Addr(), err)
		}
	}
}

func assertReservedHealth(t *testing.T, ctx context.Context, httpAddr, grpcAddr net.Addr) {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+httpAddr.String()+"/", nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusNoContent {
		t.Fatalf("HTTP status = %d", response.StatusCode)
	}
	connection, err := grpc.NewClient("passthrough:///"+grpcAddr.String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = connection.Close() }()
	health, err := healthpb.NewHealthClient(connection).Check(ctx, &healthpb.HealthCheckRequest{})
	if err != nil || health.GetStatus() != healthpb.HealthCheckResponse_SERVING {
		t.Fatalf("gRPC health = %v, %v", health, err)
	}
}

func TestShutdownForcesGRPCHealthWatchClosedAtDeadline(t *testing.T) {
	listener := bufconn.Listen(1 << 20)
	server := grpc.NewServer()
	health := grpcsrv.RegisterHealth(server)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)
	connection, err := grpc.NewClient("passthrough:///local-watch",
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			return listener.DialContext(ctx)
		}),
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = connection.Close() })
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	watch, err := healthpb.NewHealthClient(connection).Watch(ctx, &healthpb.HealthCheckRequest{})
	if err != nil {
		t.Fatal(err)
	}
	update, err := watch.Recv()
	if err != nil || update.GetStatus() != healthpb.HealthCheckResponse_SERVING {
		t.Fatalf("initial health update=%v error=%v, want SERVING", update, err)
	}

	cfg := &config.Config{}
	cfg.Server.HTTP.ShutdownTimeout = 200 * time.Millisecond
	application := &App{cfg: cfg, log: zap.NewNop(), grpcServer: server, grpcHealth: health}
	done := make(chan struct{})
	go func() {
		defer close(done)
		application.shutdown()
	}()
	update, err = watch.Recv()
	if err != nil || update.GetStatus() != healthpb.HealthCheckResponse_NOT_SERVING {
		t.Fatalf("draining health update=%v error=%v, want NOT_SERVING", update, err)
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("application shutdown waited for the open health stream")
	}
	if _, err := watch.Recv(); err == nil || status.Code(err) == codes.DeadlineExceeded {
		t.Fatalf("watch error=%v, want connection closed before its own deadline", err)
	}
}
