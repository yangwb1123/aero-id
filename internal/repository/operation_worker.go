package repository

import (
	"context"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/aero/aero-id/internal/domain"
)

// OperationRegionalWorkerRepository selects work within the current writer's
// regional scope. Execution must still recheck authorization and the lease.
type OperationRegionalWorkerRepository interface {
	ListRunnableForRegion(context.Context, int, string) ([]domain.ID, error)
	ListReconcileRunnableForRegion(context.Context, int, string) ([]domain.ID, error)
}

func (r *operationRepo) ListRunnable(ctx context.Context, limit int) ([]domain.ID, error) {
	return listRunnableOperations(r.operationWorkerQuery(ctx), limit)
}

func (r *operationRepo) ListReconcileRunnable(ctx context.Context, limit int) ([]domain.ID, error) {
	return listReconcileRunnableOperations(r.operationWorkerQuery(ctx), limit)
}

func (r *operationRepo) ListRunnableForRegion(ctx context.Context, limit int, region string) ([]domain.ID, error) {
	return listRunnableOperations(regionalOperationWorkerQuery(r.operationWorkerQuery(ctx), region), limit)
}

func (r *operationRepo) ListReconcileRunnableForRegion(ctx context.Context, limit int, region string) ([]domain.ID, error) {
	return listReconcileRunnableOperations(regionalOperationWorkerQuery(r.operationWorkerQuery(ctx), region), limit)
}

func (r *operationRepo) operationWorkerQuery(ctx context.Context) *gorm.DB {
	return paceBlockedOperationQuery(r.db.WithContext(ctx)).Table("operations").Select("DISTINCT operations.id AS id")
}

func regionalOperationWorkerQuery(query *gorm.DB, region string) *gorm.DB {
	// Erased accounts still reach the existing execution guard and blocked audit.
	return query.Where(`operations.home_region = NULLIF(?, '') AND EXISTS (
		SELECT 1 FROM accounts target
		JOIN region_directory directory ON directory.account_id = target.id AND directory.tenant_id = target.tenant_id
		JOIN region_epochs epoch ON epoch.region = directory.home_region
		WHERE target.id = operations.account_id AND target.tenant_id = operations.tenant_id
			AND target.home_region = operations.home_region AND directory.home_region = target.home_region
			AND directory.fenced_epoch = epoch.epoch
	)`, region)
}

func listRunnableOperations(query *gorm.DB, limit int) ([]domain.ID, error) {
	query = query.Where("operations.status IN ? AND EXISTS (SELECT 1 FROM operation_steps candidate WHERE candidate.operation_id = operations.id AND "+
		"((candidate.status = ? AND NOT EXISTS (SELECT 1 FROM operation_steps previous_step WHERE previous_step.operation_id = candidate.operation_id "+
		"AND (previous_step.created_at < candidate.created_at OR (previous_step.created_at = candidate.created_at AND previous_step.id < candidate.id)) "+
		"AND previous_step.status IN ('pending', 'running', 'unknown', 'failed'))) OR "+
		"(candidate.status = ? AND candidate.lease_kind = ? AND candidate.lease_until < now())))",
		[]string{string(domain.OperationRequested), string(domain.OperationRunning), string(domain.OperationWaiting)},
		string(domain.StepPending), string(domain.StepRunning), "forward")
	return scanRunnableOperationIDs(query, limit)
}

func listReconcileRunnableOperations(query *gorm.DB, limit int) ([]domain.ID, error) {
	unknown := string(domain.StepUnknown)
	running := string(domain.StepRunning)
	query = query.
		Where("(operations.status IN ? OR (operations.status IN ? AND EXISTS "+
			"(SELECT 1 FROM operation_steps failed WHERE failed.operation_id = operations.id AND failed.status = ?)))",
			[]string{string(domain.OperationUnknown), string(domain.OperationCompensating)},
			[]string{string(domain.OperationRunning), string(domain.OperationWaiting)}, string(domain.StepFailed)).
		Where("EXISTS (SELECT 1 FROM operation_steps candidate WHERE candidate.operation_id = operations.id AND "+
			"((candidate.status = ? AND (candidate.lease_until IS NULL OR candidate.lease_until < now())) OR "+
			"(candidate.status = ? AND candidate.lease_kind = ? AND candidate.lease_until < now()) OR "+
			"(candidate.status = ? AND candidate.compensation_action <> '' AND candidate.compensation_status = ? AND "+
			"(candidate.compensation_lease_until IS NULL OR candidate.compensation_lease_until < now())) OR "+
			"(candidate.status = ? AND candidate.compensation_action <> '' AND candidate.compensation_status = ? AND "+
			"candidate.compensation_lease_until < now()) OR "+
			"(candidate.status = 'succeeded' AND candidate.compensation_action <> '' AND candidate.compensation_status = 'pending' AND "+
			"(operations.status = 'compensating' OR EXISTS (SELECT 1 FROM operation_steps failed "+
			"WHERE failed.operation_id = operations.id AND failed.status = 'failed')) AND "+
			"NOT EXISTS (SELECT 1 FROM operation_steps uncertain WHERE uncertain.operation_id = operations.id "+
			"AND uncertain.status IN ('running','unknown')))))",
			unknown, running, "reconcile", string(domain.StepSucceeded), unknown, string(domain.StepSucceeded), running)
	return scanRunnableOperationIDs(query, limit)
}

func scanRunnableOperationIDs(query *gorm.DB, limit int) ([]domain.ID, error) {
	if limit <= 0 {
		limit = 16
	}
	var rows []struct {
		ID uuid.UUID `gorm:"column:id"`
	}
	err := query.Order("operations.id ASC").Limit(limit).Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	ids := make([]domain.ID, len(rows))
	for i := range rows {
		ids[i] = domain.ID(rows[i].ID)
	}
	return ids, nil
}
