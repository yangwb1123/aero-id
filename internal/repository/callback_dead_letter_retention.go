package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"

	"github.com/aero/aero-id/internal/domain"
)

const callbackHoldPurgeBudget = time.Second

// ErrCallbackDeadLetterPurgeDeferred means the hold registry could not be
// locked immediately. This attempt deleted nothing and can retry next tick.
var ErrCallbackDeadLetterPurgeDeferred = errors.New("callback dead-letter purge deferred because the hold registry is busy")

func (r *callbackRepo) PurgeDeadLetterDeliveries(ctx context.Context, cutoff time.Time, limit int) (int64, error) {
	if limit <= 0 {
		limit = purgeDefaultLimit
	}
	if !r.protectHeldDeadLetters {
		return purgeCallbackDeadLetterBatch(r.db.WithContext(ctx), cutoff, limit, false)
	}
	ctx, cancel := context.WithTimeout(ctx, callbackHoldPurgeBudget)
	defer cancel()
	var purged int64
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockCallbackPurgeHolds(tx); err != nil {
			return err
		}
		var err error
		purged, err = purgeCallbackDeadLetterBatch(tx, cutoff, limit, true)
		return err
	}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return 0, err
	}
	return purged, nil
}

func lockCallbackPurgeHolds(tx *gorm.DB) error {
	// The separate statement serializes the decision with INSERT/UPDATE/DELETE
	// of hold rows, including a tenant with no prior hold to lock. The purge
	// then uses its own READ COMMITTED snapshot after the lock is acquired.
	err := tx.Session(&gorm.Session{Logger: logger.Discard}).Exec("LOCK TABLE audit_holds IN SHARE MODE NOWAIT").Error
	if err == nil {
		return nil
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "55P03" {
		return ErrCallbackDeadLetterPurgeDeferred
	}
	return fmt.Errorf("lock callback retention holds: %w", err)
}

const callbackDeliveryTenantHoldExclusion = `NOT EXISTS (
	SELECT 1 FROM callback_subscriptions AS subscription
	JOIN audit_holds AS active_hold ON active_hold.tenant_id = subscription.tenant_id
	WHERE subscription.id = callback_deliveries.subscription_id
	  AND active_hold.scope_type = ?
	  AND active_hold.scope_id = subscription.tenant_id
	  AND (active_hold.expires_at IS NULL OR active_hold.expires_at > statement_timestamp())
)`

func purgeCallbackDeadLetterBatch(db *gorm.DB, cutoff time.Time, limit int, protectHolds bool) (int64, error) {
	sub := db.Model(&callbackDeliveryRow{}).
		Where("status = 'dead_letter' AND lease_owner = '' AND (lease_until IS NULL OR lease_until < now()) AND updated_at < ?", cutoff)
	if protectHolds {
		sub = sub.Where(callbackDeliveryTenantHoldExclusion, string(domain.AuditHoldScopeTenant))
	}
	// Apply hold eligibility before LIMIT. Retain SKIP LOCKED for an in-flight
	// replay and the outer status guard so EPQ cannot delete a requeued row.
	sub = sub.Order("updated_at ASC, id ASC").Select("id").Limit(limit).
		Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate, Options: clause.LockingOptionsSkipLocked})
	result := db.Where("id IN (?) AND status = 'dead_letter'", sub).Delete(&callbackDeliveryRow{})
	if result.Error != nil {
		return 0, fmt.Errorf("purge dead-letter deliveries: %w", result.Error)
	}
	return result.RowsAffected, nil
}
