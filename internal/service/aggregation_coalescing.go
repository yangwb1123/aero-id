package service

import (
	"context"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/aero/aero-id/internal/connector"
	"github.com/aero/aero-id/internal/domain"
)

const (
	maxBoundedRefreshes       = 256
	boundedRefreshWait        = 2 * time.Second
	boundedRefreshUnconfirmed = "source.refresh_unconfirmed"
)

// BoundedRefreshObserverSetter wires aggregation metrics during application
// construction, before concurrent requests use the service.
type BoundedRefreshObserverSetter interface {
	SetBoundedRefreshObserver(func(source, outcome string))
}

func (s *aggregationService) SetBoundedRefreshObserver(observer func(source, outcome string)) {
	s.boundedRefreshObserver = observer
}

func (s *aggregationService) observeBoundedRefresh(source connector.Source, outcome string) {
	if s.boundedRefreshObserver != nil {
		s.boundedRefreshObserver(string(source), outcome)
	}
}

func (s *aggregationService) observeBoundedRefreshFollowers(sources []connector.Source, sourceErrors map[string]string, reloaded bool) {
	for _, source := range sources {
		outcome := "follower_unconfirmed"
		if reloaded && sourceErrors[string(source)] != boundedRefreshUnconfirmed {
			outcome = "follower_confirmed"
		}
		s.observeBoundedRefresh(source, outcome)
	}
}

type boundedSummaryKey struct {
	issuer, subject, actor, client, tenant string
	accountID                              domain.ID
	canonicalUID, homeRegion               string
	source                                 connector.Source
	datasets                               string
}

func boundedSummaryKeyFor(ctx context.Context, mode domain.ConsistencyMode, source connector.Source,
	request connector.SummaryRequest) (boundedSummaryKey, bool) {
	if mode != domain.ConsistencyBounded || ctx.Err() != nil {
		return boundedSummaryKey{}, false
	}
	identity, err := verifiedControlPlaneIdentity(ctx)
	if err != nil || identity.UID != request.ActorUID || identity.TenantID != request.TenantID ||
		request.AccountID == (domain.ID{}) || request.Region == "" || request.CanonicalUID == "" {
		return boundedSummaryKey{}, false
	}
	names := make([]string, len(request.Datasets))
	for i, dataset := range request.Datasets {
		names[i] = string(dataset)
	}
	slices.Sort(names)
	// All names have already been normalized against the public dataset registry.
	return boundedSummaryKey{
		issuer: identity.Issuer, subject: identity.Subject, actor: identity.UID, client: identity.ClientID, tenant: identity.TenantID,
		accountID: request.AccountID, canonicalUID: request.CanonicalUID, homeRegion: request.Region,
		source: source, datasets: strings.Join(names, "\x00"),
	}, true
}

type boundedSummaryRefreshes struct {
	mu      sync.Mutex
	pending map[boundedSummaryKey]*boundedSummaryFlight
}

// A flight publishes only a completion flag. Each caller has already resolved
// its own target and reads its own approved projection after waiting.
type boundedSummaryFlight struct {
	done      chan struct{}
	confirmed bool
}

func (r *boundedSummaryRefreshes) join(key boundedSummaryKey) (*boundedSummaryFlight, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if flight := r.pending[key]; flight != nil {
		return flight, false
	}
	if len(r.pending) >= maxBoundedRefreshes {
		return nil, false
	}
	if r.pending == nil {
		r.pending = make(map[boundedSummaryKey]*boundedSummaryFlight)
	}
	flight := &boundedSummaryFlight{done: make(chan struct{})}
	r.pending[key] = flight
	return flight, true
}

func (r *boundedSummaryRefreshes) finish(key boundedSummaryKey, flight *boundedSummaryFlight, confirmed bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	flight.confirmed = confirmed
	delete(r.pending, key)
	close(flight.done)
}

func (f *boundedSummaryFlight) wait(ctx context.Context, timeout time.Duration) bool {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return false
	case <-f.done:
		return ctx.Err() == nil && f.confirmed
	}
}
