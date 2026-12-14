package repository

import (
	"context"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/aero/aero-id/internal/domain"
)

const maxCallbackClaimBatch = 50
const callbackDeliveryClaimBudget = 3 * time.Second

const dueCallbackCondition = "((status = 'pending' AND next_attempt_at <= ?) OR (status = 'delivering' AND lease_until < ?))"

func (r *callbackRepo) FetchDueDeliveries(ctx context.Context, limit int, worker string, lease time.Duration) ([]*domain.CallbackDelivery, error) {
	if limit <= 0 {
		limit = maxCallbackClaimBatch
	}
	limit = min(limit, maxCallbackClaimBatch)
	if lease <= 0 {
		lease = 5 * time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, callbackDeliveryClaimBudget)
	defer cancel()
	var result []*domain.CallbackDelivery
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		now := time.Now().UTC()
		until := now.Add(lease)
		claimed, err := r.lockDueCallbackClaims(tx, limit, now)
		if err != nil {
			return err
		}
		if err := claimCallbackDeliveryBatch(tx, claimed, worker, now, until); err != nil {
			return err
		}
		result = make([]*domain.CallbackDelivery, len(claimed))
		for i := range claimed {
			delivery := claimed[i].domain()
			delivery.Status = "delivering"
			delivery.LeaseGeneration++
			delivery.LeaseOwner, delivery.LeaseUntil = worker, &until
			result[i] = delivery
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

type callbackDeliveryClaimRow struct {
	Delivery         callbackDeliveryRow `gorm:"embedded"`
	ParentEndpoint   string
	ParentCiphertext string
	ParentOwner      string
	ParentTenant     string
	ParentRevision   int64
}

func (row *callbackDeliveryClaimRow) domain() *domain.CallbackDelivery {
	delivery := callbackDeliveryToDomain(&row.Delivery)
	delivery.Endpoint, delivery.SecretCiphertext = row.ParentEndpoint, row.ParentCiphertext
	delivery.OwnerUID, delivery.TenantID = row.ParentOwner, row.ParentTenant
	delivery.SubscriptionDeliveryRevision = row.ParentRevision
	return delivery
}

func (r *callbackRepo) lockDueCallbackClaims(tx *gorm.DB, limit int, now time.Time) ([]callbackDeliveryClaimRow, error) {
	fields := "d.*, s.endpoint AS parent_endpoint, s.secret_ciphertext AS parent_ciphertext, s.owner_uid AS parent_owner, s.tenant_id AS parent_tenant"
	query := tx.Table("callback_deliveries AS d").Joins("JOIN callback_subscriptions AS s ON s.id = d.subscription_id").
		Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate, Table: clause.Table{Name: "d"}, Options: clause.LockingOptionsSkipLocked}).
		Where(dueCallbackCondition, now, now).
		Order("d.next_attempt_at ASC, d.id ASC").Limit(limit)
	if r.subscriptionDeliveryControl {
		fields += ", s.delivery_control_revision AS parent_revision"
		query = query.Where("s.enabled = true AND s.verified = true AND s.delivery_paused_at IS NULL")
	}
	var rows []callbackDeliveryClaimRow
	err := query.Select(fields).Find(&rows).Error
	return rows, err
}

func claimCallbackDeliveryBatch(tx *gorm.DB, rows []callbackDeliveryClaimRow, worker string, now, until time.Time) error {
	if len(rows) == 0 {
		return nil
	}
	ids := make([]uuid.UUID, len(rows))
	for i, row := range rows {
		ids[i] = row.Delivery.ID
	}
	result := tx.Model(&callbackDeliveryRow{}).Where("id IN ?", ids).Updates(map[string]any{
		"status": "delivering", "lease_owner": worker, "lease_generation": gorm.Expr("lease_generation + 1"),
		"lease_until": until, "updated_at": now,
	})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != int64(len(rows)) {
		return ErrCallbackDeliveryLeaseLost
	}
	return nil
}
