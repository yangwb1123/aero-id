package service

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/aero/aero-id/internal/domain"
	"github.com/aero/aero-id/internal/repository"
)

type operationWorkerListCall struct {
	region    string
	limit     int
	reconcile bool
}

type operationWorkerListProbe struct {
	repository.OperationRepository
	calls       []operationWorkerListCall
	afterList   func()
	listErr     error
	operationID domain.ID
}

func (r *operationWorkerListProbe) ListRunnable(_ context.Context, limit int) ([]domain.ID, error) {
	return r.record(operationWorkerListCall{limit: limit})
}

func (r *operationWorkerListProbe) ListReconcileRunnable(_ context.Context, limit int) ([]domain.ID, error) {
	return r.record(operationWorkerListCall{limit: limit, reconcile: true})
}

func (r *operationWorkerListProbe) record(call operationWorkerListCall) ([]domain.ID, error) {
	r.calls = append(r.calls, call)
	if r.afterList != nil {
		r.afterList()
	}
	if r.operationID != (domain.ID{}) {
		return []domain.ID{r.operationID}, r.listErr
	}
	return nil, r.listErr
}

type regionalOperationWorkerListProbe struct{ *operationWorkerListProbe }

func (r regionalOperationWorkerListProbe) ListRunnableForRegion(_ context.Context, limit int, region string) ([]domain.ID, error) {
	return r.record(operationWorkerListCall{region: region, limit: limit})
}

func (r regionalOperationWorkerListProbe) ListReconcileRunnableForRegion(_ context.Context, limit int, region string) ([]domain.ID, error) {
	return r.record(operationWorkerListCall{region: region, limit: limit, reconcile: true})
}

func TestOperationWorkerUsesRegionalListsWithLegacyFallback(t *testing.T) {
	for _, tc := range []struct {
		name           string
		region         string
		hasRegional    bool
		expectedRegion string
	}{
		{name: "regional repository", region: "east", hasRegional: true, expectedRegion: "east"},
		{name: "legacy repository", region: "east"},
		{name: "no configured region", hasRegional: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			probe := &operationWorkerListProbe{}
			var repo repository.OperationRepository = probe
			if tc.hasRegional {
				repo = regionalOperationWorkerListProbe{probe}
			}
			svc := NewOperationService(repo, WithOperationRegion(tc.region)).(*operationService)
			svc.processRunnable(t.Context())
			want := []operationWorkerListCall{{region: tc.expectedRegion, limit: 16}, {region: tc.expectedRegion, limit: 16, reconcile: true}}
			if !slices.Equal(probe.calls, want) {
				t.Fatalf("list calls = %+v, want %+v", probe.calls, want)
			}
		})
	}
}

func TestOperationWorkerStopsOnRegionalListErrorOrCancellation(t *testing.T) {
	for _, tc := range []struct {
		name         string
		listErr      error
		cancelBefore bool
		cancelAfter  bool
		wantCalls    int
	}{
		{name: "regional error has no fallback", listErr: errors.New("regional list failed"), wantCalls: 1},
		{name: "already cancelled", cancelBefore: true},
		{name: "cancel after list before load or reconcile", cancelAfter: true, wantCalls: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			probe := &operationWorkerListProbe{listErr: tc.listErr}
			if tc.cancelBefore {
				cancel()
			}
			if tc.cancelAfter {
				// A call to Get on the embedded nil repository fails the test.
				probe.operationID = domain.ID{1}
				probe.afterList = cancel
			}
			svc := NewOperationService(regionalOperationWorkerListProbe{probe}, WithOperationRegion("east")).(*operationService)
			svc.processRunnable(ctx)
			if len(probe.calls) != tc.wantCalls || len(probe.calls) > 0 && probe.calls[0] != (operationWorkerListCall{region: "east", limit: 16}) {
				t.Fatalf("unexpected list calls: %+v", probe.calls)
			}
		})
	}
}
