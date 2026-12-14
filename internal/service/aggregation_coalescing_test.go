package service

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aero/aero-id/internal/connector"
	"github.com/aero/aero-id/internal/domain"
	"github.com/aero/aero-id/internal/repository"
)

const (
	refreshTestSource  = connector.SourceAeroVault
	refreshTestDataset = domain.AccountDataset("aero-vault.buckets")
	refreshTestExtra   = domain.AccountDataset("aero-vault.tenants")
)

type gatedAggregationConnector struct {
	entered chan connector.SummaryRequest
	release chan struct{}
	count   atomic.Int32
	err     error
	partial bool
}

func (*gatedAggregationConnector) Source() connector.Source     { return refreshTestSource }
func (*gatedAggregationConnector) Health(context.Context) error { return nil }
func (c *gatedAggregationConnector) Summary(ctx context.Context, request connector.SummaryRequest) (*connector.Summary, error) {
	c.count.Add(1)
	c.entered <- request
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-c.release:
		return &connector.Summary{Source: refreshTestSource, Complete: !c.partial}, c.err
	}
}

type aggregationFlightSnapshots struct {
	repository.SnapshotRepository
	mu        sync.Mutex
	reads     map[string]int
	rereadErr string
	changed   bool
	writes    int
	updatedAt time.Time
	outcome   domain.SummaryApplyOutcome
	writeErr  error
}

func (s *aggregationFlightSnapshots) ListSnapshots(ctx context.Context, _ domain.ID,
	datasets []domain.AccountDataset) ([]*domain.AccountSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := RequestIDFrom(ctx)
	s.reads[id]++
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if id == s.rereadErr && s.reads[id] > 1 {
		return nil, errors.New("local reread failure")
	}
	result := make([]*domain.AccountSnapshot, len(datasets))
	for i, dataset := range datasets {
		snapshot := freshnessSnapshot(refreshTestSource, dataset, s.updatedAt, nil)
		if !s.changed {
			snapshot.Status = domain.SnapshotStale
		}
		result[i] = snapshot
	}
	return result, nil
}

func (s *aggregationFlightSnapshots) ApplySummary(_ context.Context, request domain.SummaryApplicationRequest) (domain.SummaryApplicationResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.writes++
	if request.Complete && s.outcome == domain.SummaryApplied && s.writeErr == nil {
		s.changed = true
	}
	return domain.SummaryApplicationResult{Outcome: s.outcome}, s.writeErr
}

type aggregationFlightFixture struct {
	service AggregationService
	loader  *bindingLoader
	source  *gatedAggregationConnector
	store   *aggregationFlightSnapshots
}

func newAggregationFlightFixture(t *testing.T) aggregationFlightFixture {
	t.Helper()
	account := bindingAccount(20, "tenant", "canonical", "west-1")
	loader := &bindingLoader{account: account}
	source := &gatedAggregationConnector{entered: make(chan connector.SummaryRequest, 8), release: make(chan struct{})}
	store := &aggregationFlightSnapshots{
		reads: make(map[string]int), updatedAt: time.Now().Add(-2 * time.Minute), outcome: domain.SummaryApplied,
	}
	return aggregationFlightFixture{
		service: NewAggregationServiceWithAuthoritativeAccounts(freshnessAccountFixture{account: account}, loader, store, store, source),
		loader:  loader, source: source, store: store,
	}
}

type aggregationJoinContext struct {
	context.Context
	once    sync.Once
	waiting chan struct{}
}

func (c *aggregationJoinContext) Done() <-chan struct{} {
	c.once.Do(func() { close(c.waiting) })
	return c.Context.Done()
}

func aggregationFlightCaller(t *testing.T, requestID string) context.Context {
	t.Helper()
	return WithIdentity(WithRequestID(t.Context(), requestID), &domain.TokenIdentity{
		Verified: true, Issuer: "issuer", UID: "actor", Subject: "subject", ClientID: "client", TenantID: "tenant",
	})
}

type aggregationFlightResult struct {
	view *domain.AggregateOverview
	err  error
}

func (f aggregationFlightFixture) start(ctx context.Context, input AggregationInput) <-chan aggregationFlightResult {
	done := make(chan aggregationFlightResult, 1)
	go func() {
		view, err := f.service.GetMeOverview(ctx, input)
		done <- aggregationFlightResult{view: view, err: err}
	}()
	return done
}

func awaitSummaryRefresh[T any](t *testing.T, event <-chan T) T {
	t.Helper()
	select {
	case value := <-event:
		return value
	case <-time.After(3 * time.Second):
		t.Fatal("summary refresh did not reach the expected step")
		var zero T
		return zero
	}
}

func expectRefreshView(t *testing.T, done <-chan aggregationFlightResult, code string, partial bool) *domain.AggregateOverview {
	t.Helper()
	result := awaitSummaryRefresh(t, done)
	if result.err != nil || result.view == nil || result.view.Partial != partial || result.view.SourceErrors[string(refreshTestSource)] != code {
		t.Fatalf("overview = %+v, err = %v, want partial=%v with code %q", result.view, result.err, partial, code)
	}
	return result.view
}

func TestBoundedSummaryCoalescesSameSetAndChecksFollowerFreshness(t *testing.T) {
	fixture := newAggregationFlightFixture(t)
	input := AggregationInput{Consistency: domain.ConsistencyBounded, MaxAge: time.Hour,
		Datasets: []domain.AccountDataset{refreshTestDataset, refreshTestExtra}}
	leader := fixture.start(aggregationFlightCaller(t, "leader"), input)
	request := awaitSummaryRefresh(t, fixture.source.entered)
	if request.RequestID != "leader" || request.ActorUID != "actor" {
		t.Fatalf("source received the wrong caller: %+v", request)
	}
	observer := &aggregationJoinContext{Context: aggregationFlightCaller(t, "follower"), waiting: make(chan struct{})}
	input.Datasets = []domain.AccountDataset{refreshTestExtra, refreshTestDataset}
	input.MaxAge = 30 * time.Second
	follower := fixture.start(observer, input)
	awaitSummaryRefresh(t, observer.waiting)
	close(fixture.source.release)
	leadView := expectRefreshView(t, leader, "", false)
	followView := expectRefreshView(t, follower, "", true)
	if !slices.Equal(followView.StaleDatasets, input.Datasets) || len(leadView.StaleDatasets) != 0 {
		t.Fatalf("caller freshness leaked between responses, leader=%v, follower=%v", leadView.StaleDatasets, followView.StaleDatasets)
	}
	if fixture.source.count.Load() != 1 || fixture.loader.calls.Load() != 2 || fixture.store.writes != 1 ||
		fixture.store.reads["leader"] != 2 || fixture.store.reads["follower"] != 2 {
		t.Fatalf("remote=%d, bindings=%d, writes=%d, local reads=%v", fixture.source.count.Load(), fixture.loader.calls.Load(), fixture.store.writes, fixture.store.reads)
	}
}

func TestBoundedSummaryFollowerReceivesOnlyLocalProjectionAndFixedFailure(t *testing.T) {
	for _, tc := range []struct {
		name       string
		remoteErr  error
		incomplete bool
		outcome    domain.SummaryApplyOutcome
		writeErr   error
		leaderCode string
		rereadErr  string
	}{
		{name: "source", remoteErr: &connector.RemoteError{
			Source: refreshTestSource, Code: "source.leader_only", Cause: errors.New("raw source failure")},
			leaderCode: "source.leader_only"},
		{name: "partial", incomplete: true, outcome: domain.SummaryIncomplete, leaderCode: "source.summary_incomplete"},
		{name: "stale_ignored", outcome: domain.SummaryStaleIgnored},
		{name: "ambiguous commit", writeErr: &repository.SummaryApplicationError{Kind: repository.SummaryApplyCommitUnknown,
			Cause: errors.New("commit result unknown")}, leaderCode: "projection.write_failed"},
		{name: "local reread failed", outcome: domain.SummaryApplied, rereadErr: "follower"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := newAggregationFlightFixture(t)
			fixture.source.err, fixture.source.partial = tc.remoteErr, tc.incomplete
			fixture.store.outcome, fixture.store.writeErr, fixture.store.rereadErr = tc.outcome, tc.writeErr, tc.rereadErr
			input := AggregationInput{Consistency: domain.ConsistencyBounded, Datasets: []domain.AccountDataset{refreshTestDataset}}
			leader := fixture.start(aggregationFlightCaller(t, "leader"), input)
			awaitSummaryRefresh(t, fixture.source.entered)
			observer := &aggregationJoinContext{Context: aggregationFlightCaller(t, "follower"), waiting: make(chan struct{})}
			follower := fixture.start(observer, input)
			awaitSummaryRefresh(t, observer.waiting)
			close(fixture.source.release)
			expectRefreshView(t, leader, tc.leaderCode, tc.name != "local reread failed")
			view := expectRefreshView(t, follower, boundedRefreshUnconfirmed, true)
			if len(view.Snapshots) != 1 || view.Snapshots[0].Status != domain.SnapshotStale || fixture.source.count.Load() != 1 ||
				fixture.store.reads["follower"] != 2 {
				t.Fatalf("follower lost its local fallback or retried a source: %v calls=%d reads=%v", view, fixture.source.count.Load(), fixture.store.reads)
			}
		})
	}
}

func TestBoundedSummaryCancellationDoesNotCancelPeer(t *testing.T) {
	for _, cancelLeader := range []bool{false, true} {
		t.Run(fmt.Sprintf("cancel leader=%t", cancelLeader), func(t *testing.T) {
			fixture := newAggregationFlightFixture(t)
			input := AggregationInput{Consistency: domain.ConsistencyBounded, Datasets: []domain.AccountDataset{refreshTestDataset}}
			ownerContext, cancelOwner := context.WithCancel(aggregationFlightCaller(t, "leader"))
			defer cancelOwner()
			peerContext, cancelPeer := context.WithCancel(aggregationFlightCaller(t, "follower"))
			defer cancelPeer()
			leader := fixture.start(ownerContext, input)
			awaitSummaryRefresh(t, fixture.source.entered)
			observer := &aggregationJoinContext{Context: peerContext, waiting: make(chan struct{})}
			follower := fixture.start(observer, input)
			awaitSummaryRefresh(t, observer.waiting)
			if cancelLeader {
				cancelOwner()
				expectRefreshView(t, follower, boundedRefreshUnconfirmed, true)
				if got := awaitSummaryRefresh(t, leader); !errors.Is(got.err, context.Canceled) || peerContext.Err() != nil {
					t.Fatalf("leader cancellation did not stay scoped: %+v, follower context = %v", got, peerContext.Err())
				}
			} else {
				cancelPeer()
				expectRefreshView(t, follower, boundedRefreshUnconfirmed, true)
				if ownerContext.Err() != nil {
					t.Fatalf("follower canceled its leader: %v", ownerContext.Err())
				}
				close(fixture.source.release)
				expectRefreshView(t, leader, "", false)
			}
			if fixture.source.count.Load() != 1 {
				t.Fatalf("cancellation started another source call: %d", fixture.source.count.Load())
			}
		})
	}
}

func TestOtherCallersAndStrongDoNotJoinBoundedSummary(t *testing.T) {
	fixture := newAggregationFlightFixture(t)
	input := AggregationInput{Consistency: domain.ConsistencyBounded, Datasets: []domain.AccountDataset{refreshTestDataset}}
	leader := fixture.start(aggregationFlightCaller(t, "leader"), input)
	awaitSummaryRefresh(t, fixture.source.entered)
	ctx := aggregationFlightCaller(t, "other-client")
	identity, _ := IdentityFrom(ctx)
	changed := *identity
	changed.ClientID += "-another"
	other := fixture.start(WithIdentity(ctx, &changed), input)
	if request := awaitSummaryRefresh(t, fixture.source.entered); request.RequestID != "other-client" {
		t.Fatalf("caller with another client did not use its own context: %+v", request)
	}
	input.Consistency = domain.ConsistencyStrong
	strong := fixture.start(aggregationFlightCaller(t, "strong"), input)
	if request := awaitSummaryRefresh(t, fixture.source.entered); request.RequestID != "strong" {
		t.Fatalf("strong read did not use its own context: %+v", request)
	}
	input.Consistency = domain.ConsistencyEventual
	expectRefreshView(t, fixture.start(aggregationFlightCaller(t, "eventual"), input), "", true)
	close(fixture.source.release)
	expectRefreshView(t, leader, "", false)
	expectRefreshView(t, other, "", false)
	expectRefreshView(t, strong, "", false)
	if fixture.source.count.Load() != 3 || fixture.store.reads["eventual"] != 1 {
		t.Fatalf("remote calls=%d, eventual reads=%d", fixture.source.count.Load(), fixture.store.reads["eventual"])
	}
}

func TestBoundedSummaryKeySeparatesEachVerifiedAndBoundTargetField(t *testing.T) {
	ctx := aggregationFlightCaller(t, "initial")
	identity, _ := IdentityFrom(ctx)
	accountID := bindingAccount(20, "tenant", "canonical", "west-1").ID
	request := connector.SummaryRequest{
		AccountID: accountID, CanonicalUID: "canonical", ActorUID: identity.UID, TenantID: identity.TenantID,
		Region: "west-1", Datasets: []domain.AccountDataset{refreshTestDataset},
	}
	key, ok := boundedSummaryKeyFor(ctx, domain.ConsistencyBounded, refreshTestSource, request)
	if !ok {
		t.Fatal("verified exact scope had no coalescing key")
	}
	for _, tc := range []struct {
		name   string
		change func(*domain.TokenIdentity, *connector.SummaryRequest, *connector.Source)
	}{
		{"issuer", func(id *domain.TokenIdentity, _ *connector.SummaryRequest, _ *connector.Source) {
			id.Issuer += "-other"
		}},
		{"subject", func(id *domain.TokenIdentity, _ *connector.SummaryRequest, _ *connector.Source) {
			id.Subject += "-other"
		}},
		{"client", func(id *domain.TokenIdentity, _ *connector.SummaryRequest, _ *connector.Source) {
			id.ClientID += "-other"
		}},
		{"actor", func(id *domain.TokenIdentity, req *connector.SummaryRequest, _ *connector.Source) {
			id.UID += "-other"
			req.ActorUID = id.UID
		}},
		{"tenant", func(id *domain.TokenIdentity, req *connector.SummaryRequest, _ *connector.Source) {
			id.TenantID += "-other"
			req.TenantID = id.TenantID
		}},
		{"account", func(_ *domain.TokenIdentity, req *connector.SummaryRequest, _ *connector.Source) {
			req.AccountID = bindingAccount(21, "tenant", "canonical", "west-1").ID
		}},
		{"canonical UID", func(_ *domain.TokenIdentity, req *connector.SummaryRequest, _ *connector.Source) {
			req.CanonicalUID += "-other"
		}},
		{"home", func(_ *domain.TokenIdentity, req *connector.SummaryRequest, _ *connector.Source) {
			req.Region = "east-1"
		}},
		{"datasets", func(_ *domain.TokenIdentity, req *connector.SummaryRequest, _ *connector.Source) {
			req.Datasets = []domain.AccountDataset{refreshTestDataset, refreshTestExtra}
		}},
		{"source", func(_ *domain.TokenIdentity, _ *connector.SummaryRequest, source *connector.Source) {
			*source = connector.SourceAeroIM
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			changedIdentity, changedRequest, changedSource := *identity, request, refreshTestSource
			tc.change(&changedIdentity, &changedRequest, &changedSource)
			other, allowed := boundedSummaryKeyFor(WithIdentity(ctx, &changedIdentity),
				domain.ConsistencyBounded, changedSource, changedRequest)
			if !allowed || key == other {
				t.Fatal("distinct verified or bound target scope can share a flight")
			}
		})
	}
	unverified := *identity
	unverified.Verified = false
	for _, unscoped := range []context.Context{
		WithActor(t.Context(), identity.UID),
		WithIdentity(t.Context(), &unverified),
		WithActor(ctx, "mismatched-actor"),
	} {
		if _, ok := boundedSummaryKeyFor(unscoped, domain.ConsistencyBounded, refreshTestSource, request); ok {
			t.Fatal("unverified or inconsistent caller obtained a coalescing key")
		}
	}
}

func TestBoundedSummarySaturationRetainsAdmittedFlights(t *testing.T) {
	var active boundedSummaryRefreshes
	first := boundedSummaryKey{actor: "existing"}
	flight, leader := active.join(first)
	if flight == nil || !leader {
		t.Fatal("first flight could not lead")
	}
	for i := 1; i < maxBoundedRefreshes; i++ {
		if flight, leader := active.join(boundedSummaryKey{actor: fmt.Sprint(i)}); flight == nil || !leader {
			t.Fatalf("flight %d reached the limit early", i)
		}
	}
	overflow := boundedSummaryKey{actor: "overflow"}
	if newFlight, leader := active.join(overflow); newFlight != nil || leader || len(active.pending) != 256 {
		t.Fatal("a new key was retained beyond the in-flight limit")
	}
	if waiter, leader := active.join(first); waiter != flight || leader || waiter.wait(t.Context(), time.Millisecond) {
		t.Fatal("existing flight did not stay joinable and bound its wait")
	}
	active.finish(first, flight, true)
	if !flight.wait(t.Context(), time.Second) {
		t.Fatal("a waiting caller revoked its peer's completion")
	}
	if newFlight, leader := active.join(overflow); newFlight == nil || !leader || len(active.pending) != 256 {
		t.Fatal("capacity was not restored after flight completion")
	}
}
