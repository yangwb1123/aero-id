package service

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/aero/aero-id/internal/domain"
	"github.com/aero/aero-id/internal/repository"
)

type operationWorkerTickProbe struct {
	repository.OperationRepository
	forward, recovery    []domain.ID
	listLimits           []int
	loaded               []domain.ID
	loadedAtRecoveryList []domain.ID
	recoveryListErr      error
	forwardFailure       *domain.Operation
	forwardFailureWrites int
	cancelOnLoad         domain.ID
	cancel               context.CancelFunc
}

func (r *operationWorkerTickProbe) ListRunnable(_ context.Context, limit int) ([]domain.ID, error) {
	r.listLimits = append(r.listLimits, limit)
	return r.forward, nil
}

func (r *operationWorkerTickProbe) ListReconcileRunnable(_ context.Context, limit int) ([]domain.ID, error) {
	r.listLimits = append(r.listLimits, limit)
	r.loadedAtRecoveryList = slices.Clone(r.loaded)
	return r.recovery, r.recoveryListErr
}

func (r *operationWorkerTickProbe) Get(_ context.Context, id domain.ID) (*domain.Operation, error) {
	r.loaded = append(r.loaded, id)
	if id == r.cancelOnLoad && r.cancel != nil {
		r.cancel()
	}
	if r.forwardFailure != nil && id == r.forwardFailure.ID {
		return r.forwardFailure, nil
	}
	return nil, repository.ErrNotFound
}

func (r *operationWorkerTickProbe) SetStatus(context.Context, domain.ID, domain.OperationStatus, string, string, map[string]any) error {
	r.forwardFailureWrites++
	return errors.New("cannot record operation started")
}

func TestOperationWorkerAlternatesBothBoundedLanes(t *testing.T) {
	probe := &operationWorkerTickProbe{}
	var want []domain.ID
	for i := byte(1); i <= 16; i++ {
		forward, recovery := domain.ID{1, i}, domain.ID{2, i}
		probe.forward = append(probe.forward, forward)
		probe.recovery = append(probe.recovery, recovery)
		want = append(want, forward, recovery)
	}
	svc := NewOperationService(probe).(*operationService)
	svc.processRunnable(t.Context())
	if !slices.Equal(probe.listLimits, []int{16, 16}) || !slices.Equal(probe.loadedAtRecoveryList, probe.forward[:1]) ||
		!slices.Equal(probe.loaded, want) {
		t.Fatalf("limits = %v, loads before recovery admission = %v, order = %v", probe.listLimits, probe.loadedAtRecoveryList, probe.loaded)
	}
}

func TestOperationWorkerLaneFailuresAndCancellation(t *testing.T) {
	t.Run("forward execution failure keeps recovery", func(t *testing.T) {
		operation := operationStateOp(domain.OperationWaiting, []*domain.OperationStep{{Status: domain.StepPending}})
		forward2, recovery1, recovery2 := domain.ID{1, 2}, domain.ID{2, 1}, domain.ID{2, 2}
		probe := &operationWorkerTickProbe{forward: []domain.ID{operation.ID, forward2},
			recovery: []domain.ID{recovery1, recovery2}, forwardFailure: operation}
		svc := NewOperationService(probe, operationTestExecutionPorts()).(*operationService)
		svc.processRunnable(t.Context())
		if probe.forwardFailureWrites != 1 || !slices.Equal(probe.loaded, []domain.ID{operation.ID, recovery1, recovery2}) {
			t.Fatalf("write attempts = %d, loads = %v", probe.forwardFailureWrites, probe.loaded)
		}
	})
	t.Run("failed recovery list keeps forward", func(t *testing.T) {
		forward1, forward2, recovery := domain.ID{1, 1}, domain.ID{1, 2}, domain.ID{2, 1}
		probe := &operationWorkerTickProbe{forward: []domain.ID{forward1, forward2}, recovery: []domain.ID{recovery},
			recoveryListErr: errors.New("recovery list failed")}
		NewOperationService(probe).(*operationService).processRunnable(t.Context())
		if !slices.Equal(probe.loaded, []domain.ID{forward1, forward2}) {
			t.Fatalf("loads = %v", probe.loaded)
		}
	})
	t.Run("cancel within recovery stops both lanes", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		forward1, forward2, recovery1, recovery2 := domain.ID{1, 1}, domain.ID{1, 2}, domain.ID{2, 1}, domain.ID{2, 2}
		probe := &operationWorkerTickProbe{forward: []domain.ID{forward1, forward2},
			recovery: []domain.ID{recovery1, recovery2}, cancelOnLoad: recovery1, cancel: cancel}
		NewOperationService(probe).(*operationService).processRunnable(ctx)
		if !slices.Equal(probe.loaded, []domain.ID{forward1, recovery1}) {
			t.Fatalf("loads after cancellation = %v", probe.loaded)
		}
	})
}
