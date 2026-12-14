package http

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/aero/aero-id/internal/domain"
	"github.com/aero/aero-id/internal/hub"
	"github.com/aero/aero-id/internal/service"
)

const (
	sseHeartbeatInterval = 10 * time.Second
	sseFrameWriteTimeout = 5 * time.Second
	sseStreamTimeout     = 30 * time.Second
)

// MissedNotifFetcher fetches notifications created strictly after a timestamp
// for a given recipient. Used by the SSE handler to replay missed events on
// reconnection (SSE last_event_id recovery).
type MissedNotifFetcher interface {
	ListSince(ctx context.Context, recipientUID string, since time.Time, limit int) ([]*domain.Notification, error)
}

// EventsHandler serves GET /v1/events as an SSE (Server-Sent Events) stream.
// Each authenticated client receives real-time pushes for notifications addressed
// to their uid. An idle stream emits heartbeat pings before its deadline.
// Supports last_event_id reconnection: when a client reconnects with the
// Last-Event-ID header (or ?last_event_id query param), missed notifications are
// replayed before switching to real-time streaming.
type EventsHandler struct {
	hub       *hub.Hub
	fetcher   MissedNotifFetcher
	heartbeat time.Duration
}

func NewEventsHandler(h *hub.Hub, fetcher MissedNotifFetcher) *EventsHandler {
	return &EventsHandler{hub: h, fetcher: fetcher, heartbeat: sseHeartbeatInterval}
}

func (h *EventsHandler) RegisterRoutes(r Routes) {
	r.Auth.GET("/events", h.Stream)
}

func (h *EventsHandler) Stream(c *gin.Context) {
	uid, ok := service.ActorFrom(c.Request.Context())
	if !ok {
		c.Status(http.StatusUnauthorized)
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), sseStreamTimeout)
	defer cancel()
	ctx, sub, unsub := h.hub.SubscribeStream(ctx, uid)
	defer unsub()

	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache")
	c.Header("Connection", "keep-alive")
	c.Header("X-Accel-Buffering", "no") // disable nginx proxy buffering
	c.Status(http.StatusOK)

	writer := newSSEWriter(ctx, c.Writer)
	if !writer.frame(ctx, "") || !h.replayMissed(ctx, c, writer, uid) {
		return
	}
	h.live(ctx, writer, sub)
}

func (h *EventsHandler) live(ctx context.Context, writer sseWriter, sub <-chan hub.SSEEvent) {
	interval := min(h.heartbeat, time.Until(writer.end)/2)
	if interval <= 0 {
		return
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case evt, ok := <-sub:
			if !ok || !writer.event(ctx, evt) {
				return
			}
		case <-ticker.C:
			if !writer.frame(ctx, ": ping\n\n") {
				return
			}
		}
	}
}

// replayMissed queries notifications created after the given lastEventID
// (a unix-millis timestamp) and writes them as SSE events.
func (h *EventsHandler) replayMissed(ctx context.Context, c *gin.Context, writer sseWriter, uid string) bool {
	lastEventID := c.Request.Header.Get("Last-Event-ID")
	if lastEventID == "" {
		lastEventID = c.Query("last_event_id")
	}
	millis, err := strconv.ParseInt(lastEventID, 10, 64)
	if h.fetcher == nil || err != nil || millis <= 0 {
		return true // invalid or missing id; skip replay
	}
	since := time.UnixMilli(millis)
	missed, err := h.fetcher.ListSince(ctx, uid, since, 50)
	if err != nil {
		if ctx.Err() != nil {
			return false
		}
		// Transient error — log but don't disrupt the connection.
		c.Error(err)
		return true
	}
	for _, n := range missed {
		if ctx.Err() != nil {
			return false
		}
		data, _ := json.Marshal(n)
		// Use the notification's created_at millis as the event id.
		if !writer.event(ctx, hub.SSEEvent{ID: n.CreatedAt.UnixMilli(), Type: n.Type, Data: string(data)}) {
			return false
		}
	}
	return true
}

type sseWriter struct {
	response   gin.ResponseWriter
	controller *http.ResponseController
	end        time.Time
}

func newSSEWriter(ctx context.Context, response gin.ResponseWriter) sseWriter {
	// Gin commits status on the wrapped writer, but its Flush drops socket
	// errors. Use the transport's FlushError where available.
	var transport http.ResponseWriter = response
	if unwrap, ok := response.(interface{ Unwrap() http.ResponseWriter }); ok {
		transport = unwrap.Unwrap()
	}
	end, _ := ctx.Deadline()
	return sseWriter{response: response, controller: http.NewResponseController(transport), end: end}
}

func (w sseWriter) event(ctx context.Context, evt hub.SSEEvent) bool {
	return w.frame(ctx, fmt.Sprintf("id: %d\nevent: %s\ndata: %s\n\n", evt.ID, evt.Type, evt.Data))
}

func (w sseWriter) frame(ctx context.Context, frame string) bool {
	deadline := time.Now().Add(sseFrameWriteTimeout)
	if w.end.Before(deadline) {
		deadline = w.end
	}
	if ctx.Err() != nil || !w.deadline(deadline) {
		return false
	}
	if frame == "" {
		w.response.WriteHeaderNow()
	} else if _, err := w.response.WriteString(frame); err != nil {
		return false
	}
	if ctx.Err() != nil || w.controller.Flush() != nil {
		return false
	}
	// Extend the deadline while idle. The handler still exits at its context
	// deadline, leaving bounded time for the server to finish the response.
	return w.deadline(w.end.Add(sseFrameWriteTimeout))
}

func (w sseWriter) deadline(at time.Time) bool {
	err := w.controller.SetWriteDeadline(at)
	return err == nil || errors.Is(err, http.ErrNotSupported)
}
