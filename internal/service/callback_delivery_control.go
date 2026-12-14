package service

import (
	"context"
	"errors"
	"time"

	"github.com/aero/aero-id/internal/domain"
	apperr "github.com/aero/aero-id/internal/pkg/errors"
	"github.com/aero/aero-id/internal/repository"
)

type CallbackDeliveryControlService interface {
	GetDeliveryState(context.Context, domain.ID) (domain.CallbackDeliveryControlState, error)
	SetDeliveryState(context.Context, domain.ID, bool, int64) (domain.CallbackDeliveryControlState, error)
}

type callbackDeliveryControlService struct {
	repo       repository.CallbackDeliveryControlRepository
	permission PermissionChecker
	region     string
	enabled    bool
}

// NewCallbackDeliveryControlService requires the current Snaplink permission
// checker. Legacy roles and owner identity alone cannot authorize this surface.
func NewCallbackDeliveryControlService(repo repository.CallbackDeliveryControlRepository,
	permission PermissionChecker, region string, enabled bool) CallbackDeliveryControlService {
	return &callbackDeliveryControlService{repo: repo, permission: permission, region: region, enabled: enabled}
}

// CallbackDeliveryControlContext bounds HTTP decoding and service work with the
// same deadline. Direct service callers receive the same maximum budget.
func CallbackDeliveryControlContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, 3*time.Second)
}

func (s *callbackDeliveryControlService) GetDeliveryState(ctx context.Context,
	id domain.ID) (domain.CallbackDeliveryControlState, error) {
	ctx, cancel := CallbackDeliveryControlContext(ctx)
	defer cancel()
	scope, err := s.authorize(ctx, id)
	if err != nil {
		return domain.CallbackDeliveryControlState{}, err
	}
	fact := callbackDeliveryControlFact(ctx, scope, repository.CallbackDeliveryControlReadAction)
	state, err := s.repo.GetDeliveryStateWithAudit(ctx, scope, fact)
	return checkCallbackDeliveryControlResult(ctx, id, state, err)
}

func (s *callbackDeliveryControlService) SetDeliveryState(ctx context.Context,
	id domain.ID, paused bool, expectedRevision int64) (domain.CallbackDeliveryControlState, error) {
	ctx, cancel := CallbackDeliveryControlContext(ctx)
	defer cancel()
	if expectedRevision <= 0 {
		return domain.CallbackDeliveryControlState{}, apperr.BadRequest("callback.delivery_control_request_invalid", "expected revision is invalid")
	}
	scope, err := s.authorize(ctx, id)
	if err != nil {
		return domain.CallbackDeliveryControlState{}, err
	}
	fact := callbackDeliveryControlFact(ctx, scope, repository.CallbackDeliveryControlUpdateAction)
	state, err := s.repo.SetDeliveryStateWithAudit(ctx, scope, paused, expectedRevision, fact)
	if err == nil && (state.Paused != paused || (state.Revision != expectedRevision && state.Revision != expectedRevision+1)) {
		err = errors.New("callback delivery control state differs from the request")
	}
	return checkCallbackDeliveryControlResult(ctx, id, state, err)
}

func (s *callbackDeliveryControlService) authorize(ctx context.Context, id domain.ID) (repository.CallbackDeliveryControlScope, error) {
	identity, err := verifiedControlPlaneIdentity(ctx)
	if err != nil {
		return repository.CallbackDeliveryControlScope{}, err
	}
	if !s.enabled || isNilExecutionDependency(s.repo) || s.region == "" {
		return repository.CallbackDeliveryControlScope{}, apperr.Unavailable(
			"callback.delivery_control_unavailable", "callback delivery control is unavailable")
	}
	if id == (domain.ID{}) {
		return repository.CallbackDeliveryControlScope{}, apperr.BadRequest("callback.subscription_id_invalid", "callback subscription ID is invalid")
	}
	if err := s.requirePermission(ctx, identity.UID); err != nil {
		return repository.CallbackDeliveryControlScope{}, err
	}
	return repository.CallbackDeliveryControlScope{SubscriptionID: id, TenantID: identity.TenantID, OwnerUID: identity.UID, Region: s.region}, nil
}

func (s *callbackDeliveryControlService) requirePermission(ctx context.Context, actor string) error {
	unavailable := apperr.Unavailable("callback.authorization_unavailable", "current callback authorization is unavailable")
	if isNilExecutionDependency(s.permission) || ctx.Err() != nil {
		return unavailable
	}
	allowed, err := s.permission.HasPermission(ctx, actor, domain.PermCallbackManage)
	if err != nil || ctx.Err() != nil {
		return unavailable
	}
	if !allowed {
		return apperr.Forbidden("callback.authorization_denied", "current callback action is not authorized")
	}
	return nil
}

func callbackDeliveryControlFact(ctx context.Context, scope repository.CallbackDeliveryControlScope, action string) *domain.AuditFact {
	fact := buildAuditFact(ctx, AuditFactInput{Source: "aero-id", SourceRegion: scope.Region, TenantID: scope.TenantID,
		ActorUID: scope.OwnerUID, Action: action, ResourceType: "callback_subscription", ResourceID: scope.SubscriptionID.String()})
	fact.EventID = fact.ID
	return fact
}

func checkCallbackDeliveryControlResult(ctx context.Context, id domain.ID,
	state domain.CallbackDeliveryControlState, err error) (domain.CallbackDeliveryControlState, error) {
	failure := apperr.Unavailable("callback.delivery_control_failed", "callback delivery state or audit persistence could not be verified")
	if ctx.Err() != nil {
		return domain.CallbackDeliveryControlState{}, failure.Wrap(ctx.Err())
	}
	switch {
	case errors.Is(err, repository.ErrNotFound):
		return domain.CallbackDeliveryControlState{}, apperr.NotFound("callback.not_found", "callback subscription not found")
	case errors.Is(err, repository.ErrCallbackDeliveryControlConflict):
		return domain.CallbackDeliveryControlState{}, apperr.Conflict("callback.delivery_control_conflict", "callback delivery state has changed")
	case err != nil:
		return domain.CallbackDeliveryControlState{}, failure.Wrap(err)
	case state.SubscriptionID != id || state.Revision <= 0:
		return domain.CallbackDeliveryControlState{}, failure
	default:
		return state, nil
	}
}
