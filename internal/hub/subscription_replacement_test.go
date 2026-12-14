package hub_test

import (
	"context"
	"errors"
	"testing"

	"github.com/aero/aero-id/internal/hub"
)

func TestStreamDisconnectCancelsBeforeBufferedEventsAreDrained(t *testing.T) {
	h := hub.New()
	ctx, events, unsubscribe := h.SubscribeStream(t.Context(), "alice")
	defer unsubscribe()
	h.Publish("alice", "message.received", "queued frame", 8)
	h.Disconnect("alice")
	if !errors.Is(ctx.Err(), context.Canceled) || len(events) != 1 {
		t.Fatal("disconnect did not cancel the stream while an event was buffered")
	}

	replacementCtx, _, closeReplacement := h.SubscribeStream(t.Context(), "alice")
	defer closeReplacement()
	unsubscribe()
	if replacementCtx.Err() != nil {
		t.Fatal("previous subscription cleanup canceled the replacement")
	}
	h.Close()
	if !errors.Is(replacementCtx.Err(), context.Canceled) {
		t.Fatal("close did not cancel the replacement")
	}
}

func TestOldSubscriptionCleanupPreservesReplacement(t *testing.T) {
	h := hub.New()
	_, closeOld := h.Subscribe("alice")
	h.Disconnect("alice")

	newEvents, closeNew := h.Subscribe("alice")
	defer closeNew()
	closeOld()

	h.Publish("alice", "message.received", "replacement", 9)
	select {
	case event, open := <-newEvents:
		if !open || event.ID != 9 || event.Data != "replacement" {
			t.Fatalf("unexpected event for replacement subscription: %+v, open=%v", event, open)
		}
	default:
		t.Fatal("previous subscription cleanup removed the replacement")
	}
	h.Close()
	select {
	case _, open := <-newEvents:
		if open {
			t.Fatal("hub close did not close the replacement")
		}
	default:
		t.Fatal("hub close lost the replacement")
	}
}
