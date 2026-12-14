package http

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"go.uber.org/zap"

	"github.com/aero/aero-id/internal/domain"
	"github.com/aero/aero-id/internal/hub"
)

type sseDeadlineValidator struct{}

func (sseDeadlineValidator) ValidateToken(_ context.Context, token string) (string, error) {
	if token != "sse-test" {
		return "", errors.New("invalid fixture token")
	}
	return "sse-test-actor", nil
}

type sseReplayCall struct {
	actor    string
	millis   int64
	limit    int
	deadline time.Time
}

type sseGatedReplay struct {
	entered chan sseReplayCall
	release chan struct{}
}

func (replay sseGatedReplay) ListSince(ctx context.Context, actor string, since time.Time, limit int) ([]*domain.Notification, error) {
	deadline, _ := ctx.Deadline()
	replay.entered <- sseReplayCall{actor: actor, millis: since.UnixMilli(), limit: limit, deadline: deadline}
	select {
	case <-replay.release:
		return nil, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func TestEventsStreamFlushesAndSurvivesOriginalWriteTimeout(t *testing.T) {
	const (
		writeTimeout   = 150 * time.Millisecond
		heartbeat      = 260 * time.Millisecond
		requestTimeout = 900 * time.Millisecond
		cursorMillis   = 9007199254740993
	)
	events := hub.New()
	t.Cleanup(events.Close)
	replay := sseGatedReplay{entered: make(chan sseReplayCall, 1), release: make(chan struct{})}
	handler := NewEventsHandler(events, replay)
	handler.heartbeat = heartbeat
	started := time.Now()
	res := openSSEHTTPTestStream(t, handler, writeTimeout, requestTimeout)
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK || res.Header.Get("Content-Type") != "text/event-stream" ||
		res.Header.Get("Cache-Control") != "no-cache" || res.Header.Get("X-Accel-Buffering") != "no" {
		t.Fatalf("wrong SSE handshake status or headers: %d %v", res.StatusCode, res.Header)
	}
	call := waitForSSEReplay(t, replay)
	if call.actor != "sse-test-actor" || call.millis != cursorMillis || call.limit != 50 || call.deadline.IsZero() {
		t.Fatalf("incorrect replay scope, precision, or deadline: %+v", call)
	}
	close(replay.release)

	reader := bufio.NewReader(res.Body)
	if frame := readSSEFrame(t, reader); frame != ": ping\n\n" {
		t.Fatalf("unexpected first heartbeat: %q", frame)
	}
	if time.Since(started) <= writeTimeout {
		t.Fatal("heartbeat did not test survival beyond the normal write timeout")
	}
	events.Publish("sse-test-actor", "live", "live-data", cursorMillis+1)
	want := "id: 9007199254740994\nevent: live\ndata: live-data\n\n"
	for frame := readSSEFrame(t, reader); frame != want; frame = readSSEFrame(t, reader) {
		if frame != ": ping\n\n" {
			t.Fatalf("unexpected frame after publishing live event: %q", frame)
		}
	}
	if _, err := io.Copy(io.Discard, reader); err != nil {
		t.Fatalf("SSE did not end cleanly at its request deadline: %v", err)
	}
	if time.Now().Before(call.deadline) {
		t.Fatal("stream closed before the request deadline")
	}
}

func TestEventsStreamDisconnectCancelsReplayAndDropsQueuedLiveFrames(t *testing.T) {
	events := hub.New()
	t.Cleanup(events.Close)
	replay := sseGatedReplay{entered: make(chan sseReplayCall, 1), release: make(chan struct{})}
	res := openSSEHTTPTestStream(t, NewEventsHandler(events, replay), time.Second, 10*time.Second)
	defer res.Body.Close()
	waitForSSEReplay(t, replay)
	events.Publish("sse-test-actor", "live", "queued-before-disconnect", 1)
	events.Disconnect("sse-test-actor")
	// Replay only returns if its stream context is canceled. The client budget
	// is shorter than the request budget, so a timeout cannot stand in for it.
	body, err := io.ReadAll(res.Body)
	if err != nil || len(body) != 0 {
		t.Fatalf("disconnect must close the stream without draining queued frames: %q, %v", body, err)
	}
}

func openSSEHTTPTestStream(t *testing.T, handler *EventsHandler, writeTimeout, requestTimeout time.Duration) *http.Response {
	t.Helper()
	router := NewRouter(zap.NewNop(), RouterConfig{RequestTimeout: requestTimeout}, sseDeadlineValidator{}, NewHealthHandler(), handler)
	server := httptest.NewUnstartedServer(router)
	server.Config.ReadHeaderTimeout = time.Second
	server.Config.WriteTimeout = writeTimeout
	server.Start()
	t.Cleanup(server.Close)
	client := server.Client()
	client.Timeout = 4 * time.Second
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, server.URL+"/v1/events?last_event_id=1", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer sse-test")
	req.Header.Set("Last-Event-ID", "9007199254740993")
	res, err := client.Do(req)
	if err != nil {
		t.Fatalf("SSE headers did not arrive before replay release: %v", err)
	}
	return res
}

func waitForSSEReplay(t *testing.T, replay sseGatedReplay) sseReplayCall {
	t.Helper()
	select {
	case call := <-replay.entered:
		return call
	case <-time.After(time.Second):
		t.Fatal("SSE never started cursor replay")
	}
	return sseReplayCall{}
}

func readSSEFrame(t *testing.T, reader *bufio.Reader) string {
	t.Helper()
	var frame strings.Builder
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatalf("SSE terminated before flushing a frame: %v", err)
		}
		frame.WriteString(line)
		if line == "\n" {
			return frame.String()
		}
	}
}
