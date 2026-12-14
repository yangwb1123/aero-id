package service

import (
	"bytes"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aero/aero-id/internal/domain"
	"github.com/aero/aero-id/internal/pkg/metrics"
)

func TestBoundedRefreshMetricsCountLeaderAndFollowerAfterLocalRead(t *testing.T) {
	for _, want := range []string{"follower_confirmed", "follower_unconfirmed"} {
		t.Run(want, func(t *testing.T) {
			fixture := newAggregationFlightFixture(t)
			registry := observeAggregationRefreshFixture(t, fixture)
			if want == "follower_unconfirmed" {
				fixture.store.rereadErr = "follower"
			}
			input := AggregationInput{Consistency: domain.ConsistencyBounded, MaxAge: time.Hour,
				Datasets: []domain.AccountDataset{refreshTestDataset}}
			leader := fixture.start(aggregationFlightCaller(t, "leader"), input)
			awaitSummaryRefresh(t, fixture.source.entered)
			waiterContext := &aggregationJoinContext{Context: aggregationFlightCaller(t, "follower"), waiting: make(chan struct{})}
			follower := fixture.start(waiterContext, input)
			awaitSummaryRefresh(t, waiterContext.waiting)
			close(fixture.source.release)
			expectRefreshView(t, leader, "", false)
			if want == "follower_unconfirmed" {
				expectRefreshView(t, follower, boundedRefreshUnconfirmed, true)
			} else {
				expectRefreshView(t, follower, "", false)
			}
			if fixture.source.count.Load() != 1 {
				t.Fatalf("coalescing made %d source calls", fixture.source.count.Load())
			}
			assertBoundedRefreshOutcomes(t, registry, want, "leader")
		})
	}
}

func TestBoundedRefreshMetricsCountCapacityBypassOnly(t *testing.T) {
	fixture := newAggregationFlightFixture(t)
	registry := observeAggregationRefreshFixture(t, fixture)
	service := fixture.service.(*aggregationService)
	for index := range maxBoundedRefreshes {
		if _, leader := service.boundedRefreshes.join(boundedSummaryKey{actor: fmt.Sprint(index)}); !leader {
			t.Fatal("fixture reached the cap before filling all slots")
		}
	}
	close(fixture.source.release)
	input := AggregationInput{Consistency: domain.ConsistencyBounded, MaxAge: time.Hour,
		Datasets: []domain.AccountDataset{refreshTestDataset}}
	expectRefreshView(t, fixture.start(aggregationFlightCaller(t, "capacity-bypass"), input), "", false)
	if fixture.source.count.Load() != 1 {
		t.Fatal("capacity fallback changed original refresh behavior")
	}
	assertBoundedRefreshOutcomes(t, registry, "capacity_bypassed")
}

func TestBoundedRefreshMetricsIgnoreNonCoalescingRequests(t *testing.T) {
	for _, tc := range []struct {
		name     string
		mode     domain.ConsistencyMode
		verified bool
		calls    int32
	}{
		{"eventual", domain.ConsistencyEventual, true, 0},
		{"strong", domain.ConsistencyStrong, true, 1},
		{"unverified bounded", domain.ConsistencyBounded, false, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := newAggregationFlightFixture(t)
			registry := observeAggregationRefreshFixture(t, fixture)
			close(fixture.source.release)
			ctx := aggregationFlightCaller(t, tc.name)
			if !tc.verified {
				ctx = WithActor(WithRequestID(t.Context(), tc.name), "actor")
			}
			input := AggregationInput{Consistency: tc.mode, MaxAge: time.Hour, Datasets: []domain.AccountDataset{refreshTestDataset}}
			if _, err := fixture.service.GetMeOverview(ctx, input); err != nil {
				t.Fatal(err)
			}
			if fixture.source.count.Load() != tc.calls {
				t.Fatalf("source calls = %d, want %d", fixture.source.count.Load(), tc.calls)
			}
			assertBoundedRefreshOutcomes(t, registry)
		})
	}
}

func observeAggregationRefreshFixture(t *testing.T, fixture aggregationFlightFixture) *metrics.Registry {
	t.Helper()
	registry := metrics.NewRegistry()
	setter, ok := fixture.service.(BoundedRefreshObserverSetter)
	if !ok {
		t.Fatal("aggregation service lacks bounded refresh observer wiring")
	}
	setter.SetBoundedRefreshObserver(registry.ObserveBoundedRefresh)
	return registry
}

func assertBoundedRefreshOutcomes(t *testing.T, registry *metrics.Registry, outcomes ...string) {
	t.Helper()
	var output bytes.Buffer
	registry.WriteText(&output)
	var got, want []string
	for line := range strings.SplitSeq(output.String(), "\n") {
		if strings.HasPrefix(line, "aero_control_bounded_refresh_total{") {
			got = append(got, line)
		}
	}
	for _, outcome := range outcomes {
		want = append(want, fmt.Sprintf("aero_control_bounded_refresh_total{source=%q,outcome=%q} 1", refreshTestSource, outcome))
	}
	if !slices.Equal(got, want) {
		t.Fatalf("bounded refresh samples = %v, want %v", got, want)
	}
}
