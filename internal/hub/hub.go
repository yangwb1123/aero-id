// Package hub provides a thread-safe SSE connection registry that allows
// publishing events to all subscribers for a given uid.
package hub

import (
	"context"
	"sync"
	"sync/atomic"
)

// SSEEvent is a single server-sent event payload.
type SSEEvent struct {
	// ID is an opaque identifier sent as the SSE id: field. Clients echo it
	// back in Last-Event-ID to resume from the last received event after a
	// disconnect. For real-time pushes it is the creating notification's
	// created_at unix-millis; for replayed missed events it is the same.
	ID   int64
	Type string
	Data string
}

// uidSubs holds all subscriber channels for a single uid, protected by its
// own mutex so that operations targeting different uids never contend.
type uidSubs struct {
	mu       sync.Mutex
	subs     map[int64]subscription
	detached bool // a subscriber that loaded this entry must retry on the live entry
}

type subscription struct {
	events chan SSEEvent
	cancel context.CancelFunc
}

// Hub is a thread-safe registry of subscriber channels keyed by uid. Multiple
// subscribers per uid are supported (e.g. same user on multiple devices).
// Locking is per-uid (sharded) so that publishing to alice never blocks
// subscribing or publishing to bob — only operations on the same uid serialise.
type Hub struct {
	subs   sync.Map // uid → *uidSubs
	nextID atomic.Int64
	closed atomic.Bool
}

// New returns an initialised Hub.
func New() *Hub {
	return &Hub{}
}

// Subscribe registers a new subscriber for uid and returns a read-only event
// channel plus an unsubscribe function. The caller must invoke the unsubscribe
// function (typically via defer) when the connection closes. The channel has a
// buffer of 16 events; slow consumers will silently drop events rather than
// block Publish.
//
// If the Hub has been closed, Subscribe returns an already-closed channel so
// the caller's select loop exits immediately.
func (h *Hub) Subscribe(uid string) (<-chan SSEEvent, func()) {
	_, events, unsubscribe := h.SubscribeStream(context.Background(), uid)
	return events, unsubscribe
}

// SubscribeStream cancels the returned context when the registration closes.
// Stream handlers check it before writing because a closed channel can still
// yield buffered events.
func (h *Hub) SubscribeStream(ctx context.Context, uid string) (context.Context, <-chan SSEEvent, func()) {
	ctx, cancel := context.WithCancel(ctx)
	events := make(chan SSEEvent, 16)
	for !h.closed.Load() {
		entry, _ := h.subs.LoadOrStore(uid, &uidSubs{subs: make(map[int64]subscription)})
		group := entry.(*uidSubs)
		group.mu.Lock()
		if group.detached {
			group.mu.Unlock()
			continue
		}
		if h.closed.Load() {
			h.closeGroupLocked(uid, group)
			group.mu.Unlock()
			break
		}
		id := h.nextID.Add(1)
		group.subs[id] = subscription{events: events, cancel: cancel}
		group.mu.Unlock()
		return ctx, events, func() { h.unsubscribe(uid, group, id) }
	}
	cancel()
	close(events)
	return ctx, events, func() {}
}

func (h *Hub) unsubscribe(uid string, group *uidSubs, id int64) {
	group.mu.Lock()
	defer group.mu.Unlock()
	if sub, ok := group.subs[id]; ok {
		delete(group.subs, id)
		sub.cancel()
		close(sub.events)
	}
	if len(group.subs) == 0 {
		h.closeGroupLocked(uid, group)
	}
}

// closeGroupLocked removes only this registration group. Callers holding a
// stale pointer can never remove its replacement or subscribe to this group.
func (h *Hub) closeGroupLocked(uid string, group *uidSubs) {
	for id, sub := range group.subs {
		sub.cancel()
		close(sub.events)
		delete(group.subs, id)
	}
	group.detached = true
	h.subs.CompareAndDelete(uid, group)
}

// pub delivers an event to all current subscribers for uid. Sends are
// non-blocking: if a subscriber's channel is full the event is dropped for
// that subscriber only.
func (h *Hub) pub(uid string, evt SSEEvent) {
	raw, ok := h.subs.Load(uid)
	if !ok {
		return
	}
	us := raw.(*uidSubs)
	us.mu.Lock()
	defer us.mu.Unlock()
	for _, sub := range us.subs {
		select {
		case sub.events <- evt:
		default:
			// subscriber is too slow; drop rather than block
		}
	}
}

// Disconnect closes every subscriber channel for the given uid and removes the
// uid from the registry. This is used to force-close SSE connections when a user
// is banned. Safe to call on a uid with no active subscribers (no-op).
func (h *Hub) Disconnect(uid string) {
	raw, ok := h.subs.Load(uid)
	if !ok {
		return
	}
	us := raw.(*uidSubs)
	us.mu.Lock()
	h.closeGroupLocked(uid, us)
	us.mu.Unlock()
}

// Close closes every subscriber channel and clears the registry. Any
// subsequent call to Subscribe will return a pre-closed channel.
func (h *Hub) Close() {
	h.closed.Store(true)
	h.subs.Range(func(key, value any) bool {
		us := value.(*uidSubs)
		us.mu.Lock()
		h.closeGroupLocked(key.(string), us)
		us.mu.Unlock()
		return true
	})
}

// Pusher publishes an event to all subscribers for a given uid. Implemented by
// *Hub (in adapter.go) so that notification/dispatcher can be decoupled from the
// concrete Hub type.
type Pusher interface {
	Publish(uid, eventType, data string)
}
