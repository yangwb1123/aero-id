package repository

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/aero/aero-id/internal/domain"
	"gorm.io/gorm"
)

type SyncProjectionVisibilityScope struct {
	JobID                                  domain.ID
	Tenant, Actor, Issuer, Subject, Region string
}

type SyncProjectionVisibilityRepository interface {
	ObserveSyncProjectionVisibilityWithAudit(context.Context, SyncProjectionVisibilityScope, *domain.AuditFact) (domain.SyncProjectionVisibility, error)
}

type syncProjectionVisibilityRepository struct {
	db    *gorm.DB
	audit AuditLedgerTransactionalRepository
}

func NewSyncProjectionVisibilityRepository(db *gorm.DB, audit AuditLedgerTransactionalRepository) SyncProjectionVisibilityRepository {
	return &syncProjectionVisibilityRepository{db: db, audit: requireAuditLedger("sync projection visibility", audit)}
}

func (r *syncProjectionVisibilityRepository) ObserveSyncProjectionVisibilityWithAudit(ctx context.Context,
	scope SyncProjectionVisibilityScope, fact *domain.AuditFact) (domain.SyncProjectionVisibility, error) {
	if r.db == nil || !scope.valid() || !scope.matchesAudit(fact) {
		return domain.SyncProjectionVisibility{}, errors.New("sync projection visibility scope is invalid")
	}
	var observation domain.SyncProjectionVisibility
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("SET LOCAL statement_timeout = '2s'").Error; err != nil {
			return err
		}
		var err error
		observation, err = readSyncProjectionVisibility(tx, scope)
		if err != nil {
			return err
		}
		status := "unverified"
		if len(observation.Items) > 0 {
			status = "observed"
		}
		fact.Payload = map[string]any{"status": status, "count": len(observation.Items)}
		return r.audit.AppendInTx(ctx, tx, fact)
	}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return domain.SyncProjectionVisibility{}, err
	}
	return observation, nil
}

func (scope SyncProjectionVisibilityScope) valid() bool {
	return scope.JobID != (domain.ID{}) && scope.Tenant != "" && scope.Actor != "" &&
		scope.Issuer != "" && scope.Subject != "" && scope.Region != ""
}

func (scope SyncProjectionVisibilityScope) matchesAudit(fact *domain.AuditFact) bool {
	return fact != nil && fact.ActorUID == scope.Actor && fact.TenantID == scope.Tenant &&
		fact.Source == "aero-id" && fact.SourceRegion == scope.Region && fact.Action == "sync.projection_visibility.read" &&
		fact.ResourceType == "sync_job" && fact.ResourceID == scope.JobID.String() &&
		fact.ID != (domain.ID{}) && fact.EventID == fact.ID
}

// A single statement observes the owner binding, fence, receipt, and row from
// one MVCC snapshot. The subsequent audit append needs read committed so that
// its partition lock also exposes an earlier concurrent append.
const syncProjectionVisibilitySQL = `WITH target AS MATERIALIZED (
	SELECT j.id AS job_id, j.account_id, statement_timestamp() AS observed_at, d.home_region, e.epoch AS writer_epoch,
		a.home_region = d.home_region AND d.home_region = ? AND d.fenced_epoch = e.epoch AS local_authority
	FROM sync_jobs j JOIN accounts a ON a.id = j.account_id AND a.tenant_id = j.tenant_id
	JOIN account_identities i ON i.account_id = a.id AND i.tenant_id = a.tenant_id AND i.issuer = ? AND i.subject = ?
	LEFT JOIN region_directory d ON d.account_id = a.id AND d.tenant_id = a.tenant_id
	LEFT JOIN region_epochs e ON e.region = d.home_region
	WHERE j.id = ? AND j.tenant_id = ? AND j.actor_uid = ? AND j.job_type IN ('sync', 'reconcile') AND a.status = 'active'
), latest AS (
	SELECT replay.*, target.account_id, target.home_region, target.writer_epoch
	FROM target CROSS JOIN (VALUES ('snaplink'), ('aero-im'), ('aero-vault')) AS sources(name)
	CROSS JOIN LATERAL (
		SELECT r.job_id, r.source, r.execution_attempt, r.request_sha256, r.state FROM sync_job_summary_replays AS r
		WHERE r.job_id = target.job_id AND r.source = sources.name ORDER BY r.execution_attempt DESC LIMIT 1
	) AS replay WHERE target.local_authority
), comparisons AS (
	SELECT receipt.source, receipt.execution_attempt, ref.dataset, ref.snapshot_id, ref.revision,
		CASE WHEN snapshot.id IS NULL THEN 'missing'
			WHEN snapshot.id = ref.snapshot_id AND snapshot.local_revision = ref.revision THEN 'current'
			ELSE 'changed' END AS state
	FROM latest JOIN sync_job_summary_application_receipts AS receipt
		ON receipt.job_id = latest.job_id AND receipt.source = latest.source AND receipt.execution_attempt = latest.execution_attempt
		AND receipt.request_sha256 = latest.request_sha256
	CROSS JOIN LATERAL jsonb_to_recordset(receipt.refs) AS ref(dataset text, snapshot_id uuid, revision uuid)
	LEFT JOIN account_snapshots AS snapshot
		ON snapshot.account_id = latest.account_id AND snapshot.source = receipt.source AND snapshot.dataset = ref.dataset
	WHERE latest.state = 'resolved' AND receipt.home_region = latest.home_region AND receipt.writer_epoch = latest.writer_epoch
	ORDER BY receipt.source, ref.dataset LIMIT ?
)
SELECT target.observed_at, comparisons.*, comparisons.source IS NOT NULL AS has_match
FROM target LEFT JOIN comparisons ON TRUE ORDER BY comparisons.source, comparisons.dataset`

type syncProjectionVisibilityRow struct {
	domain.SyncProjectionVisibilityItem
	ObservedAt time.Time
	SnapshotID domain.ID
	Revision   domain.ID
	HasMatch   bool
}

func readSyncProjectionVisibility(tx *gorm.DB, scope SyncProjectionVisibilityScope) (domain.SyncProjectionVisibility, error) {
	var rows []syncProjectionVisibilityRow
	limit := len(domain.AccountDatasetRegistry())
	if err := tx.Raw(syncProjectionVisibilitySQL, scope.Region, scope.Issuer, scope.Subject,
		scope.JobID, scope.Tenant, scope.Actor, limit+1).Scan(&rows).Error; err != nil {
		return domain.SyncProjectionVisibility{}, err
	}
	if len(rows) == 0 {
		return domain.SyncProjectionVisibility{}, ErrNotFound
	}
	observation := domain.SyncProjectionVisibility{JobID: scope.JobID, ObservedAt: rows[0].ObservedAt.UTC()}
	if len(rows) == 1 && !rows[0].HasMatch {
		observation.Items = []domain.SyncProjectionVisibilityItem{}
		return observation, nil
	}
	items, err := validateSyncProjectionVisibilityRows(rows, limit)
	observation.Items = items
	return observation, err
}

func validateSyncProjectionVisibilityRows(rows []syncProjectionVisibilityRow, limit int) ([]domain.SyncProjectionVisibilityItem, error) {
	if len(rows) > limit {
		return nil, errors.New("sync projection visibility exceeds registered scope")
	}
	items := make([]domain.SyncProjectionVisibilityItem, 0, len(rows))
	seen := map[domain.AccountDataset]bool{}
	for _, row := range rows {
		descriptor, known := domain.DatasetDescriptorOf(row.Dataset)
		if !known || descriptor.Source != row.Source || seen[row.Dataset] || row.ExecutionAttempt < 1 ||
			row.SnapshotID == (domain.ID{}) || row.Revision == (domain.ID{}) {
			return nil, errors.New("sync projection visibility receipt is invalid")
		}
		seen[row.Dataset] = true
		items = append(items, row.SyncProjectionVisibilityItem)
	}
	return items, nil
}
