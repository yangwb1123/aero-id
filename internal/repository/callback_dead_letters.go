package repository

import (
	"context"
	"errors"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/aero/aero-id/internal/domain"
)

type CallbackDeadLetterReader interface {
	ListDeadLetterMetadataWithAudit(context.Context, string, string, domain.Page, *domain.AuditFact) ([]*domain.CallbackDeliveryMetadata, string, error)
}

// The status and ownership filters are fixed. Bound historical text before
// decoding the page; the selected columns omit payloads, callbacks' secrets,
// worker identity and remote response contents.
const callbackDeadLetterColumns = "d.id, d.subscription_id, d.event_id, d.status, d.attempt, " +
	"d.revision, d.lease_generation, d.lease_until, d.next_attempt_at, d.status_code, d.created_at, d.updated_at"
const callbackDeadLetterText = ", " +
	"CASE WHEN octet_length(d.action) <= 128 THEN d.action ELSE 'unknown' END AS action, " +
	"CASE WHEN octet_length(d.error_code) <= 128 THEN d.error_code ELSE 'callback.error_unknown' END AS error_code"

func (r *callbackRepo) ListDeadLetterMetadataWithAudit(ctx context.Context, owner, tenant string, page domain.Page,
	fact *domain.AuditFact) ([]*domain.CallbackDeliveryMetadata, string, error) {
	if !validCallbackDeadLetterRead(owner, tenant, page, fact) {
		return nil, "", errors.New("callback dead-letter read scope is invalid")
	}
	items := []*domain.CallbackDeliveryMetadata{}
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("SET LOCAL statement_timeout = '2s'").Error; err != nil {
			return err
		}
		if err := callbackDeadLetterQuery(tx, owner, tenant, page).Scan(&items).Error; err != nil {
			return err
		}
		return r.audit.AppendInTx(ctx, tx, fact)
	})
	if err != nil {
		return nil, "", err
	}
	if len(items) > page.Limit {
		items = items[:page.Limit]
		return items, items[len(items)-1].ID.String(), nil
	}
	return items, "", nil
}

func validCallbackDeadLetterRead(owner, tenant string, page domain.Page, fact *domain.AuditFact) bool {
	return owner != "" && tenant != "" && page.Limit >= 1 && page.Limit <= domain.MaxPageLimit &&
		callbackDeadLetterFactMatches(owner, tenant, fact)
}

func callbackDeadLetterFactMatches(owner, tenant string, fact *domain.AuditFact) bool {
	return fact != nil && fact.ActorUID == owner && fact.TenantID == tenant && fact.Source == "aero-id" &&
		fact.Action == "callback.deliveries.dead_letters.read" && fact.ResourceType == "callback_delivery_worklist" &&
		fact.ResourceID == "dead_letter" && fact.ID != (domain.ID{}) && fact.ID == fact.EventID
}

func callbackDeadLetterQuery(tx *gorm.DB, owner, tenant string, page domain.Page) *gorm.DB {
	limit := page.Limit + 1
	// Every subscription can contribute at most limit rows to the global top
	// limit. An ownership-driven lateral probe uses the subscription/status
	// keyset index without reading the deliveries of other tenants or owners.
	candidates := tx.Table("callback_deliveries AS d").Select(callbackDeadLetterColumns + callbackDeadLetterText).
		Where("d.subscription_id = s.id AND d.status = 'dead_letter'").Order("d.id DESC").Limit(limit)
	if page.Cursor != "" {
		candidates = candidates.Where("d.id < ?", page.Cursor)
	}
	return tx.Table("callback_subscriptions AS s").Select(callbackDeadLetterColumns+", d.action, d.error_code, s.tenant_id").
		Joins("JOIN LATERAL (?) AS d ON TRUE", candidates).
		Where("s.owner_uid = ? AND s.tenant_id = ?", owner, tenant).
		Order("d.id DESC").Limit(limit).
		Clauses(clause.Locking{Strength: clause.LockingStrengthShare, Table: clause.Table{Name: "s"}})
}
