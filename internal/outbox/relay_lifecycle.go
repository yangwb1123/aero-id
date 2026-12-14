package outbox

import (
	"context"
	"sync"
	"time"
)

const relayShutdownTimeout = 3 * time.Second

// Start drains the outbox every interval. Its idempotent stop function cancels
// periodic work, allows one final batch, and waits within one shutdown budget.
func (r *Relay) Start(interval time.Duration) func() {
	ticker := time.NewTicker(interval)
	periodic, cancelPeriodic := context.WithCancel(context.Background())
	final := make(chan context.Context, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for periodic.Err() == nil {
			select {
			case <-periodic.Done():
			case <-ticker.C:
				r.drain(periodic)
			}
		}
		ticker.Stop()
		r.drain(<-final)
	}()
	return sync.OnceFunc(func() {
		ctx, cancel := context.WithTimeout(context.Background(), relayShutdownTimeout)
		defer cancel()
		final <- ctx
		cancelPeriodic()
		select {
		case <-done:
		case <-ctx.Done():
			r.log.Warn("outbox relay shutdown deadline reached; unfinished claims remain leased")
		}
	})
}
