package outbox

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"
)

func TestRelayStopJoinsOneFinalBatch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		first, next := newShutdownEvents()
		repo := newFakeRepo(first, next)
		entered := make(chan context.Context)
		release := make(chan struct{})
		released := false
		defer func() {
			if !released {
				close(release)
			}
		}()
		relay := NewRelay(repo, HandlerFunc(func(ctx context.Context, _ *Event) error {
			entered <- ctx
			<-release
			return nil
		}), 1, nil)
		relay.batch = 1
		stop := relay.Start(time.Hour)
		startedAt := time.Now()
		stopped := make(chan struct{})
		go func() {
			stop()
			close(stopped)
		}()
		ctx := <-entered
		if deadline, ok := ctx.Deadline(); !ok || !deadline.Equal(startedAt.Add(relayShutdownTimeout)) {
			t.Fatalf("final batch deadline = %v/%t", deadline, ok)
		}
		synctest.Wait()
		select {
		case <-stopped:
			t.Fatal("stop returned before the final batch finished")
		default:
		}
		close(release)
		released = true
		<-stopped
		stop()
		if !repo.isPublished(first.ID) || repo.isPublished(next.ID) || repo.claimsHeld() != 0 {
			t.Fatal("stop must finish exactly one batch before returning")
		}
	})
}

func TestRelayStopCancelsPeriodicWorkWithoutChangingItsRetryState(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		first, next := newShutdownEvents()
		repo := newFakeRepo(first, next)
		entered := make(chan struct{})
		relay := NewRelay(repo, HandlerFunc(func(ctx context.Context, event *Event) error {
			if event.ID == first.ID {
				close(entered)
				<-ctx.Done()
				return ctx.Err()
			}
			return nil
		}), 1, nil)
		relay.batch = 1
		stop := relay.Start(time.Hour)
		<-entered
		stop()
		if repo.isPublished(first.ID) || !repo.isPublished(next.ID) || repo.claimsHeld() != 1 ||
			first.RetryCount != 0 || first.DeadLetter || first.LastRetryAt != nil {
			t.Fatal("interrupted claim was settled or the next batch did not finish")
		}
	})
}

func TestRelayStopDeadlineForUncooperativeHandler(t *testing.T) {
	for _, tc := range []struct {
		name      string
		periodic  bool
		returnErr error
		batchSize int
	}{
		{name: "periodic handler returns success", periodic: true, batchSize: 1},
		{name: "final handler returns failure", returnErr: errors.New("late outcome"), batchSize: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				first, next := newShutdownEvents()
				repo := newFakeRepo(first, next)
				entered := make(chan struct{})
				release := make(chan struct{})
				released := false
				defer func() {
					if !released {
						close(release)
					}
				}()
				var handled, chained int
				relay := NewRelay(repo, NewChain(
					HandlerFunc(func(_ context.Context, event *Event) error {
						handled++
						if event.ID == first.ID {
							close(entered)
							<-release // Deliberately ignore the context.
							return tc.returnErr
						}
						return nil
					}),
					HandlerFunc(func(context.Context, *Event) error { chained++; return nil }),
				), 1, nil)
				relay.batch = tc.batchSize
				stop := relay.Start(time.Hour)
				if tc.periodic {
					<-entered
				}
				startedAt := time.Now()
				stopped := make(chan struct{})
				go func() {
					stop()
					close(stopped)
				}()
				if !tc.periodic {
					<-entered
				}
				<-stopped
				if elapsed := time.Since(startedAt); elapsed != relayShutdownTimeout {
					t.Fatalf("shutdown waited %v, want %v", elapsed, relayShutdownTimeout)
				}
				close(release)
				released = true
				synctest.Wait()
				if handled != 1 || chained != 0 || repo.claimsHeld() != tc.batchSize ||
					repo.isPublished(first.ID) || repo.isPublished(next.ID) || first.RetryCount != 0 || first.DeadLetter {
					t.Fatalf("relay continued after the budget: handled=%d chained=%d held=%d retry=%d dead=%t",
						handled, chained, repo.claimsHeld(), first.RetryCount, first.DeadLetter)
				}
			})
		})
	}
}

func newShutdownEvents() (*Event, *Event) {
	return &Event{ID: uuid.New(), EventType: "message.sent"}, &Event{ID: uuid.New(), EventType: "message.sent"}
}
