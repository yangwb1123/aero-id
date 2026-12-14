package connector

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aero/aero-id/internal/domain"
	"github.com/aero/aero-id/internal/pkg/metrics"
)

func TestBackgroundSummaryUsesExistingQueryCapacity(t *testing.T) {
	for _, tc := range []struct {
		name                           string
		cfg                            HTTPConfig
		interactive, background, total int
	}{
		{"default", HTTPConfig{}, 24, 0, 24},
		{"fallback", HTTPConfig{MaxConcurrency: 8, BackgroundQueryMaxConcurrency: 2}, 4, 2, 6},
		{"explicit", HTTPConfig{MaxConcurrency: 8, QueryMaxConcurrency: 2, BackgroundQueryMaxConcurrency: 1}, 1, 1, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			legacy := tc.cfg
			legacy.BackgroundQueryMaxConcurrency = 0
			base, split := workloadLimits(legacy), workloadLimits(tc.cfg)
			if split.query != tc.interactive || split.backgroundQuery != tc.background || split.query+split.backgroundQuery != tc.total ||
				split.command != base.command || split.health != base.health {
				t.Fatalf("workload limits = %+v, legacy = %+v", split, base)
			}
		})
	}
	for _, cfg := range []HTTPConfig{
		{BackgroundQueryMaxConcurrency: -1}, {BackgroundQueryMaxConcurrency: 24},
		{MaxConcurrency: 2, BackgroundQueryMaxConcurrency: 1}, {QueryMaxConcurrency: 2, BackgroundQueryMaxConcurrency: 2},
	} {
		cfg.Endpoint = "https://snaplink.example"
		if _, err := NewJSONSummaryConnector(SourceSnaplink, cfg); err == nil || !strings.Contains(err.Error(), "background_query_max_concurrency") {
			t.Fatalf("invalid background lane accepted: %v", err)
		}
	}
}

func TestBackgroundSummarySaturationPreservesForegroundCapacity(t *testing.T) {
	var sourceCalls atomic.Int32
	backgroundStarted, foregroundStarted := make(chan struct{}, 1), make(chan struct{}, 1)
	blockBackground, blockForeground := make(chan struct{}, 1), make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sourceCalls.Add(1)
		switch r.Header.Get("X-Request-ID") {
		case "held-background":
			signalSummaryArrival(r.Context(), backgroundStarted, blockBackground)
		case "held-foreground":
			signalSummaryArrival(r.Context(), foregroundStarted, blockForeground)
		}
		writeWorkloadSummary(w)
	}))
	defer server.Close()
	defer close(blockBackground)
	defer close(blockForeground)
	registry := metrics.NewRegistry()
	client := newTestConnector(t, server.URL, HTTPConfig{QueryMaxConcurrency: 2, BackgroundQueryMaxConcurrency: 1,
		Timeout: 5 * time.Second, MaxAttempts: 1, Metrics: registry})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	background := startSummaryCall(client, WithBackgroundSummary(ctx), "held-background")
	awaitSummaryResult(t, backgroundStarted)
	foreground := startSummaryCall(client, ctx, "held-foreground")
	awaitSummaryResult(t, foregroundStarted)

	queuedCtx, stopQueue := context.WithTimeout(ctx, 100*time.Millisecond)
	defer stopQueue()
	queuedBackground := startSummaryCall(client, WithBackgroundSummary(queuedCtx), "waiting-background")
	queuedForeground := startSummaryCall(client, queuedCtx, "waiting-foreground")
	for _, pending := range []<-chan error{queuedBackground, queuedForeground} {
		assertSummaryBulkheadTimeout(t, awaitSummaryResult(t, pending))
	}
	if calls := sourceCalls.Load(); calls != 2 {
		t.Fatalf("queues exceeded the original combined capacity: %d HTTP calls while both slots held", calls)
	}
	blockForeground <- struct{}{}
	if err := awaitSummaryResult(t, foreground); err != nil {
		t.Fatalf("foreground failed while background remained blocked: %v", err)
	}
	select {
	case err := <-background:
		t.Fatalf("background stopped before the test released it: %v", err)
	default:
	}
	blockBackground <- struct{}{}
	if err := awaitSummaryResult(t, background); err != nil {
		t.Fatal(err)
	}
	var exposition strings.Builder
	registry.WriteText(&exposition)
	for _, line := range []string{
		`aeroid_source_bulkhead_rejections_total{source="aero-im",workload="background_query"} 1`,
		`aeroid_source_bulkhead_rejections_total{source="aero-im",workload="query"} 1`,
		`aeroid_source_calls_total{source="aero-im",operation="summary"} 4`,
	} {
		if !strings.Contains(exposition.String(), line) {
			t.Fatalf("expected %s in workload metrics", line)
		}
	}
}

func TestBackgroundSummaryConnectorTimeoutIncludesQueue(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		writeWorkloadSummary(w)
	}))
	defer server.Close()
	client := newTestConnector(t, server.URL, HTTPConfig{QueryMaxConcurrency: 2, BackgroundQueryMaxConcurrency: 1,
		Timeout: 20 * time.Millisecond, MaxAttempts: 1})
	release, err := client.begin(t.Context(), workloadBackgroundQuery)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	caller, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	result := startSummaryCall(client, WithBackgroundSummary(caller), "queued")
	assertSummaryBulkheadTimeout(t, awaitSummaryResult(t, result))
	if caller.Err() != nil || calls.Load() != 0 {
		t.Fatalf("connector did not stop at its own queue deadline: parent=%v, HTTP calls=%d", caller.Err(), calls.Load())
	}
}

func TestBackgroundSummaryCircuitIsOptionalAndIsolated(t *testing.T) {
	for _, backgroundLimit := range []int{0, 1} {
		name := map[int]string{0: "legacy shared circuit", 1: "separate circuit"}[backgroundLimit]
		t.Run(name, func(t *testing.T) {
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				if r.Header.Get("X-Request-ID") == "failing" {
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
				writeWorkloadSummary(w)
			}))
			defer server.Close()
			registry := metrics.NewRegistry()
			client := newTestConnector(t, server.URL, HTTPConfig{QueryMaxConcurrency: 2, BackgroundQueryMaxConcurrency: backgroundLimit,
				MaxAttempts: 1, Metrics: registry})
			for range 5 {
				if err := awaitSummaryResult(t, startSummaryCall(client, WithBackgroundSummary(t.Context()), "failing")); err == nil {
					t.Fatal("synthetic availability fault unexpectedly succeeded")
				}
			}
			err := awaitSummaryResult(t, startSummaryCall(client, WithBackgroundSummary(t.Context()), "failing"))
			if remote, _ := IsRemote(err); remote == nil || remote.Code != "source.circuit_open" || requests.Load() != 5 {
				t.Fatalf("background did not open its circuit: %v, %d HTTP calls", err, requests.Load())
			}
			err = awaitSummaryResult(t, startSummaryCall(client, t.Context(), "foreground"))
			if backgroundLimit == 0 {
				if remote, _ := IsRemote(err); remote == nil || remote.Code != "source.circuit_open" || requests.Load() != 5 {
					t.Fatalf("disabled partition broke the legacy shared circuit: %v, %d HTTP calls", err, requests.Load())
				}
				return
			}
			if err != nil || requests.Load() != 6 {
				t.Fatalf("background circuit affected foreground: %v, %d HTTP calls", err, requests.Load())
			}
			var exposition strings.Builder
			registry.WriteText(&exposition)
			if !strings.Contains(exposition.String(), `aeroid_source_workload_circuit_state{source="aero-im",workload="background_query",state="open"} 1`) {
				t.Fatal("background circuit state was omitted from metrics")
			}
		})
	}
}

func signalSummaryArrival(ctx context.Context, started chan<- struct{}, release <-chan struct{}) {
	started <- struct{}{}
	select {
	case <-release:
	case <-ctx.Done():
	}
}

func startSummaryCall(client *JSONSummaryConnector, ctx context.Context, requestID string) <-chan error {
	done := make(chan error, 1)
	go func() {
		_, err := client.Summary(ctx, SummaryRequest{AccountID: domain.ID{1}, RequestID: requestID,
			Datasets: []domain.AccountDataset{"aero-im.profile"}})
		done <- err
	}()
	return done
}

func awaitSummaryResult[T any](t *testing.T, result <-chan T) T {
	t.Helper()
	select {
	case value := <-result:
		return value
	case <-time.After(3 * time.Second):
		t.Fatal("summary test timed out waiting for completion")
		var zero T
		return zero
	}
}

func assertSummaryBulkheadTimeout(t *testing.T, err error) {
	t.Helper()
	if remote, _ := IsRemote(err); remote == nil || remote.Code != "source.bulkhead" || remote.Kind != ErrorTimeout ||
		!remote.Temporary || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected a timed-out bulkhead wait, got %v", err)
	}
}
