//go:build integration

package app

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	tcnats "github.com/testcontainers/testcontainers-go/modules/nats"
	"go.uber.org/zap"
	"gorm.io/gorm"

	"github.com/aero/aero-id/internal/config"
	"github.com/aero/aero-id/internal/event"
	"github.com/aero/aero-id/internal/pkg/idgen"
	"github.com/aero/aero-id/internal/service"
)

func TestStartupFailureLeavesNoOwnedDatabaseOrNATSConnections(t *testing.T) {
	cfg, db := bootConfigFromShippedFile(t)
	natsURL, monitorURL, probe := startupNATSFixture(t)
	cfg.EventBus.NATS.Enabled = true
	cfg.EventBus.NATS.URL = natsURL
	js, err := probe.JetStream()
	if err != nil {
		t.Fatal(err)
	}
	subjects := []string{cfg.EventBus.NATS.Subject, cfg.EventBus.NATS.DeadLetterSubject}
	if _, err := js.AddStream(&nats.StreamConfig{Name: cfg.EventBus.NATS.Stream, Subjects: subjects}); err != nil {
		t.Fatal(err)
	}
	cfg.Replication.Enabled = true
	cfg.Replication.Transport = "nats"
	baseline := startupDatabaseConnections(t, db)
	eventID := insertPendingPublication(t, db, "bind-failure-fixture-tenant")
	assertOccupiedTransportDoesNotStartWorkers(t, *cfg, monitorURL)
	pollPublication(t, db, eventID, "pending", time.Second)
	if count := startupDatabaseConnections(t, db); count != baseline {
		t.Fatalf("PostgreSQL peers after bind refusal=%d, want baseline %d", count, baseline)
	}

	// A later failing dependency must still close connections that did open.
	cfg.Redis.Endpoint = "invalid-test-endpoint-without-port"
	assertStartupFailure(t, cfg, "redis client")
	assertStartupNATSConnectionsClosed(t, monitorURL)
	if !probe.IsConnected() {
		t.Fatal("startup rollback closed the fixture's independent connection")
	}
	if count := startupDatabaseConnections(t, db); count != baseline {
		t.Fatalf("PostgreSQL peers after rollback=%d, want baseline %d", count, baseline)
	}
}

func assertStartupFailure(t *testing.T, cfg *config.Config, expected string) {
	t.Helper()
	application, err := New(t.Context(), cfg, zap.NewNop())
	if application != nil {
		application.Close()
		t.Fatalf("New returned an application despite failing %s", expected)
	}
	if err == nil || !strings.Contains(err.Error(), expected) {
		t.Fatalf("New error=%v, want %s failure", err, expected)
	}
}

func assertOccupiedTransportDoesNotStartWorkers(t *testing.T, cfg config.Config, monitor string) {
	t.Helper()
	port := occupyLoopback(t).Addr().(*net.TCPAddr).Port
	failingGRPC, failingHTTP := cfg, cfg
	failingGRPC.Server.GRPC.Port = port
	failingHTTP.Server.HTTP.Port = port
	assertStartupFailure(t, &failingGRPC, "grpc listen on")
	assertStartupFailure(t, &failingHTTP, "http listen on")
	client := &http.Client{Timeout: 2 * time.Second}
	if open := startupNATSConnectionNames(t, client, monitor, "open"); !slices.Equal(open, []string{"startup-rollback-fixture"}) {
		t.Fatalf("NATS peers after bind refusal: %v", open)
	}
	closed := startupNATSConnectionNames(t, client, monitor, "closed")
	if slices.Contains(closed, "aero-id-event-consumer") || slices.Contains(closed, "aero-id-replication-publisher") {
		t.Fatalf("JetStream workers opened connections before transport admission: %v", closed)
	}
}

func startupNATSFixture(t *testing.T) (string, string, *nats.Conn) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	container, err := tcnats.Run(ctx, "nats:2.10-alpine", tcnats.WithArgument("http_port", "8222"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		stopCtx, cancelStop := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancelStop()
		if err := container.Terminate(stopCtx); err != nil {
			t.Error(err)
		}
	})
	url, err := container.ConnectionString(ctx)
	if err != nil {
		t.Fatal(err)
	}
	monitor, err := container.PortEndpoint(ctx, "8222/tcp", "http")
	if err != nil {
		t.Fatal(err)
	}
	probe, err := nats.Connect(url, nats.Name("startup-rollback-fixture"), nats.Timeout(3*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(probe.Close)
	return url, monitor, probe
}

func assertStartupNATSConnectionsClosed(t *testing.T, monitor string) {
	t.Helper()
	client := &http.Client{Timeout: 2 * time.Second}
	deadline := time.Now().Add(5 * time.Second)
	for {
		open := startupNATSConnectionNames(t, client, monitor, "open")
		closed := startupNATSConnectionNames(t, client, monitor, "closed")
		if slices.Contains(closed, "aero-id-event-consumer") &&
			slices.Contains(closed, "aero-id-replication-publisher") &&
			slices.Equal(open, []string{"startup-rollback-fixture"}) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("NATS connections after rollback: open=%v closed=%v", open, closed)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func startupNATSConnectionNames(t *testing.T, client *http.Client, monitor, state string) []string {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, monitor+"/connz?state="+state, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var response struct {
		Connections []struct{ Name string } `json:"connections"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&response); err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(response.Connections))
	for _, conn := range response.Connections {
		names = append(names, conn.Name)
	}
	return names
}

func startupDatabaseConnections(t *testing.T, db *gorm.DB) int64 {
	t.Helper()
	var result int64
	err := db.Raw(`SELECT count(*) FROM pg_stat_activity
		WHERE datname = current_database() AND backend_type = 'client backend' AND pid <> pg_backend_pid()`).Scan(&result).Error
	if err != nil {
		t.Fatal(err)
	}
	return result
}

type blockingStartupIngest struct {
	entered chan struct{}
	release chan struct{}
}

func (r blockingStartupIngest) Ingest(ctx context.Context, _ *event.Envelope) (*service.EventIngestResult, error) {
	close(r.entered)
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-r.release:
		return &service.EventIngestResult{}, nil
	}
}

func TestOwnedEventConsumerStopDrainsSuccessfulAcknowledgment(t *testing.T) {
	natsURL, _, probe := startupNATSFixture(t)
	cfg := &config.Config{}
	cfg.EventBus.NATS = config.NATSBusConfig{
		Enabled: true, URL: natsURL, Stream: "startup", Subject: "startup.event",
		DeadLetterSubject: "startup.dead_letter", Durable: "startup_consumer",
	}
	blocked := blockingStartupIngest{entered: make(chan struct{}), release: make(chan struct{})}
	release := sync.OnceFunc(func() { close(blocked.release) })
	js := createStartupConsumer(t, probe, cfg.EventBus.NATS)
	stop, err := buildEventBusConsumer(cfg, zap.NewNop(), blocked)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
	t.Cleanup(release)
	sequence := publishStartupEvent(t, js, cfg.EventBus.NATS.Subject)
	select {
	case <-blocked.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("in-flight event did not reach the handler")
	}
	stopped := make(chan struct{})
	go func() {
		stop()
		close(stopped)
	}()
	pollStartupConsumer(t, js, cfg.EventBus.NATS, func(info *nats.ConsumerInfo) bool { return !info.PushBound })
	select {
	case <-stopped:
		t.Fatal("consumer closed while its in-flight handler was blocked")
	case <-time.After(75 * time.Millisecond):
	}
	release()
	select {
	case <-stopped:
	case <-time.After(3 * time.Second):
		t.Fatal("event consumer did not stop after completing its work")
	}
	pollStartupConsumer(t, js, cfg.EventBus.NATS, func(info *nats.ConsumerInfo) bool {
		return info.AckFloor.Stream == sequence
	})
}

func createStartupConsumer(t *testing.T, probe *nats.Conn, cfg config.NATSBusConfig) nats.JetStreamContext {
	t.Helper()
	js, err := probe.JetStream()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := js.AddStream(&nats.StreamConfig{
		Name: cfg.Stream, Subjects: []string{cfg.Subject, cfg.DeadLetterSubject},
	}); err != nil {
		t.Fatal(err)
	}
	// An operator-created durable remains available for the final ACK check.
	if _, err := js.AddConsumer(cfg.Stream, &nats.ConsumerConfig{
		Durable: cfg.Durable, FilterSubject: cfg.Subject, DeliverSubject: nats.NewInbox(),
		AckPolicy: nats.AckExplicitPolicy, AckWait: 30 * time.Second, MaxDeliver: 5,
	}); err != nil {
		t.Fatal(err)
	}
	return js
}

func publishStartupEvent(t *testing.T, js nats.JetStreamContext, subject string) uint64 {
	t.Helper()
	raw, err := json.Marshal(event.Envelope{
		EventID: idgen.NewID(), Source: "aero-id", SourceRegion: "local", TenantID: "test-tenant",
		EventType: "test.updated", SchemaVersion: event.CurrentSchemaVersion, AggregateID: "test-aggregate",
		AggregateType: "test", AggregateVersion: 1, OccurredAt: time.Now(), Payload: map[string]any{},
	})
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := js.Publish(subject, raw)
	if err != nil {
		t.Fatal(err)
	}
	return receipt.Sequence
}

func pollStartupConsumer(t *testing.T, js nats.JetStreamContext, cfg config.NATSBusConfig,
	accept func(*nats.ConsumerInfo) bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		info, err := js.ConsumerInfo(cfg.Stream, cfg.Durable, nats.Context(ctx))
		if err == nil && accept(info) {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("durable %s did not reach expected state: info=%+v error=%v", cfg.Durable, info, err)
		case <-tick.C:
		}
	}
}
