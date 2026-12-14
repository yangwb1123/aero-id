package app

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"go.uber.org/zap"

	"github.com/aero/aero-id/internal/config"
	"github.com/aero/aero-id/internal/hub"
)

func TestCloseWithoutRunStopsWorkersBeforeReleasingListener(t *testing.T) {
	grpcListener, httpListener := occupyLoopback(t), occupyLoopback(t)
	cfg := &config.Config{}
	cfg.Server.HTTP.ShutdownTimeout = time.Second
	workerCtx, cancelWorkers := context.WithCancel(t.Context())
	t.Cleanup(cancelWorkers)
	notifications := hub.New()
	stream, unsubscribe := notifications.Subscribe("fixture")
	t.Cleanup(unsubscribe)
	var stopped []string
	application := &App{
		cfg:           cfg,
		log:           zap.NewNop(),
		grpcLis:       grpcListener,
		httpLis:       httpListener,
		sseHub:        notifications,
		cancelWorkers: cancelWorkers,
		stopCallbacks: func() {
			if !errors.Is(workerCtx.Err(), context.Canceled) {
				t.Error("worker joined before cancellation")
			}
			select {
			case _, open := <-stream:
				if open {
					t.Error("stream is still open while waiting for workers")
				}
			default:
				t.Error("stream is still open while waiting for workers")
			}
			stopped = append(stopped, "worker")
		},
		traceShutdown: func(context.Context) error {
			stopped = append(stopped, "tracing")
			return nil
		},
	}
	application.Close()
	application.Close()
	if want := []string{"worker", "tracing"}; !slices.Equal(stopped, want) {
		t.Fatalf("shutdown steps after repeated Close calls: %v, want %v", stopped, want)
	}
	for _, listener := range []net.Listener{grpcListener, httpListener} {
		if err := listener.(*net.TCPListener).SetDeadline(time.Now()); !errors.Is(err, net.ErrClosed) {
			t.Fatalf("prebound listener %v after Close: %v", listener.Addr(), err)
		}
	}
}

func TestHTTPShutdownDeadlineClosesActiveConnections(t *testing.T) {
	entered, requestCanceled := make(chan struct{}), make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		close(entered)
		<-r.Context().Done()
		close(requestCanceled)
	}))
	t.Cleanup(server.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	clientDone := make(chan error, 1)
	go func() {
		response, err := server.Client().Do(req)
		if response != nil {
			_ = response.Body.Close()
		}
		clientDone <- err
	}()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("fixture request didn't reach the HTTP handler", ctx.Err())
	}
	cfg := &config.Config{}
	cfg.Server.HTTP.ShutdownTimeout = 25 * time.Millisecond
	application := &App{cfg: cfg, log: zap.NewNop(), httpServer: server.Config}
	application.Close()
	select {
	case <-requestCanceled:
	case <-time.After(time.Second):
		t.Fatal("HTTP connection remained open after the shutdown deadline")
	}
	select {
	case err := <-clientDone:
		if err == nil || errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("client wasn't disconnected at forced HTTP close: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("forced HTTP close didn't release the client")
	}
}
