package outbox

import "context"

// Chain is a composite Handler that dispatches to multiple handlers in order.
// The chain returns the first handler error or cancellation.
type Chain struct {
	handlers []Handler
}

func NewChain(handlers ...Handler) *Chain {
	return &Chain{handlers: handlers}
}

func (c *Chain) Handle(ctx context.Context, e *Event) error {
	for _, h := range c.handlers {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := h.Handle(ctx, e); err != nil {
			return err
		}
	}
	return nil
}
