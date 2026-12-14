package repository

import (
	"context"
	"errors"
	"strconv"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/aero/aero-id/internal/domain"
)

var ErrCallbackDeliveryControlConflict = errors.New("callback delivery control revision changed")

type CallbackDeliveryControlScope struct {
	SubscriptionID domain.ID
	TenantID       string
	OwnerUID       string
	Region         string
}

const (
	CallbackDeliveryControlReadAction   = "callback.delivery_control.read"
	CallbackDeliveryControlUpdateAction = "callback.delivery_control.updated"
)

type CallbackDeliveryControlRepository interface {
	GetDeliveryStateWithAudit(context.Context, CallbackDeliveryControlScope, *domain.AuditFact) (domain.CallbackDeliveryControlState, error)
	SetDeliveryStateWithAudit(context.Context, CallbackDeliveryControlScope, bool, int64, *domain.AuditFact) (domain.CallbackDeliveryControlState, error)
}

type callbackDeliveryControlRepo struct {
	db    *gorm.DB
	audit AuditLedgerTransactionalRepository
}

func NewCallbackDeliveryControlRepository(db *gorm.DB, audit AuditLedgerTransactionalRepository) CallbackDeliveryControlRepository {
	return &callbackDeliveryControlRepo{db: db, audit: requireAuditLedger("NewCallbackDeliveryControlRepository", audit)}
}

func (r *callbackDeliveryControlRepo) GetDeliveryStateWithAudit(ctx context.Context, scope CallbackDeliveryControlScope,
	fact *domain.AuditFact) (domain.CallbackDeliveryControlState, error) {
	if r == nil || r.db == nil || !validCallbackDeliveryControlFact(scope, fact, CallbackDeliveryControlReadAction) {
		return domain.CallbackDeliveryControlState{}, errors.New("callback delivery control read scope is invalid")
	}
	var state domain.CallbackDeliveryControlState
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("SET LOCAL statement_timeout = '2s'").Error; err != nil {
			return err
		}
		current, err := selectCallbackDeliveryControlState(tx, scope, clause.LockingStrengthShare)
		if err != nil {
			return err
		}
		state = current
		fact.Payload = callbackDeliveryControlAuditState(state)
		return r.audit.AppendInTx(ctx, tx, fact)
	})
	if err != nil {
		return domain.CallbackDeliveryControlState{}, err
	}
	return state, nil
}

func (r *callbackDeliveryControlRepo) SetDeliveryStateWithAudit(ctx context.Context, scope CallbackDeliveryControlScope,
	paused bool, expectedRevision int64, fact *domain.AuditFact) (domain.CallbackDeliveryControlState, error) {
	if r == nil || r.db == nil || expectedRevision <= 0 || !validCallbackDeliveryControlFact(scope, fact, CallbackDeliveryControlUpdateAction) {
		return domain.CallbackDeliveryControlState{}, errors.New("callback delivery control update scope is invalid")
	}
	var state domain.CallbackDeliveryControlState
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("SET LOCAL statement_timeout = '2s'").Error; err != nil {
			return err
		}
		current, changed, err := compareAndSetCallbackDeliveryControlState(tx, scope, paused, expectedRevision)
		if err != nil {
			return err
		}
		state = current
		fact.Payload = callbackDeliveryControlAuditState(state)
		fact.Payload["expected_revision"] = strconv.FormatInt(expectedRevision, 10)
		fact.Payload["changed"] = changed
		return r.audit.AppendInTx(ctx, tx, fact)
	})
	if err != nil {
		return domain.CallbackDeliveryControlState{}, err
	}
	return state, nil
}

func compareAndSetCallbackDeliveryControlState(tx *gorm.DB, scope CallbackDeliveryControlScope,
	paused bool, expectedRevision int64) (domain.CallbackDeliveryControlState, bool, error) {
	current, err := selectCallbackDeliveryControlState(tx, scope, clause.LockingStrengthUpdate)
	if err != nil {
		return domain.CallbackDeliveryControlState{}, false, err
	}
	if current.Revision != expectedRevision {
		return domain.CallbackDeliveryControlState{}, false, ErrCallbackDeliveryControlConflict
	}
	if current.Paused == paused {
		return current, false, nil
	}
	state, err := updateCallbackDeliveryControlState(tx, scope, paused, expectedRevision)
	return state, true, err
}

func validCallbackDeliveryControlFact(scope CallbackDeliveryControlScope, fact *domain.AuditFact, action string) bool {
	return scope.SubscriptionID != (domain.ID{}) && scope.TenantID != "" && scope.OwnerUID != "" &&
		scope.Region != "" && callbackDeliveryControlFactMatches(scope, fact, action)
}

func callbackDeliveryControlFactMatches(scope CallbackDeliveryControlScope, fact *domain.AuditFact, action string) bool {
	return fact != nil && fact.TenantID == scope.TenantID && fact.ActorUID == scope.OwnerUID && fact.Source == "aero-id" &&
		fact.SourceRegion == scope.Region && fact.Action == action && fact.ResourceType == "callback_subscription" &&
		fact.ResourceID == scope.SubscriptionID.String() && fact.ID != (domain.ID{}) && fact.EventID == fact.ID
}

const callbackDeliveryControlColumns = "id AS subscription_id, delivery_paused_at IS NOT NULL AS paused, delivery_control_revision AS revision"

func selectCallbackDeliveryControlState(tx *gorm.DB, scope CallbackDeliveryControlScope,
	lock string) (domain.CallbackDeliveryControlState, error) {
	var state domain.CallbackDeliveryControlState
	err := tx.Table("callback_subscriptions").Select(callbackDeliveryControlColumns).
		Where("id = ? AND tenant_id = ? AND owner_uid = ?", scope.SubscriptionID, scope.TenantID, scope.OwnerUID).
		Clauses(clause.Locking{Strength: lock}).Take(&state).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return domain.CallbackDeliveryControlState{}, ErrNotFound
	}
	if err != nil {
		return domain.CallbackDeliveryControlState{}, err
	}
	if state.SubscriptionID != scope.SubscriptionID || state.Revision <= 0 {
		return domain.CallbackDeliveryControlState{}, errors.New("callback delivery control state is invalid")
	}
	return state, nil
}

func updateCallbackDeliveryControlState(tx *gorm.DB, scope CallbackDeliveryControlScope,
	paused bool, revision int64) (domain.CallbackDeliveryControlState, error) {
	var state domain.CallbackDeliveryControlState
	result := tx.Raw(`UPDATE callback_subscriptions
SET delivery_paused_at = CASE WHEN ? THEN clock_timestamp() ELSE NULL END
WHERE id = ? AND tenant_id = ? AND owner_uid = ? AND delivery_control_revision = ?
RETURNING `+callbackDeliveryControlColumns, paused, scope.SubscriptionID, scope.TenantID, scope.OwnerUID, revision).Scan(&state)
	if result.Error != nil {
		return domain.CallbackDeliveryControlState{}, result.Error
	}
	if result.RowsAffected != 1 || state.SubscriptionID != scope.SubscriptionID ||
		state.Paused != paused || state.Revision <= 0 || state.Revision != revision+1 {
		return domain.CallbackDeliveryControlState{}, errors.New("callback delivery control update did not advance the revision")
	}
	return state, nil
}

func callbackDeliveryControlAuditState(state domain.CallbackDeliveryControlState) map[string]any {
	return map[string]any{"paused": state.Paused, "revision": strconv.FormatInt(state.Revision, 10)}
}
