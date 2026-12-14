package service

import (
	"context"
	"errors"

	"github.com/aero/aero-id/internal/domain"
	apperr "github.com/aero/aero-id/internal/pkg/errors"
	"github.com/aero/aero-id/internal/pkg/idgen"
	"github.com/aero/aero-id/internal/repository"
)

type CallbackDeadLetterService interface {
	ListDeadLetterDeliveries(context.Context, domain.Page) ([]*domain.CallbackDeliveryMetadata, string, error)
}

const defaultCallbackDeadLetterPageLimit = 50

// CallbackDeadLetterReadContext is shared by the HTTP handler and direct
// service callers. An inherited deadline is never extended at service entry.
func CallbackDeadLetterReadContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, callbackDeliveryReadBudget)
}

func (s *callbackService) ListDeadLetterDeliveries(ctx context.Context,
	page domain.Page) ([]*domain.CallbackDeliveryMetadata, string, error) {
	ctx, cancel := CallbackDeadLetterReadContext(ctx)
	defer cancel()
	identity, err := verifiedControlPlaneIdentity(ctx)
	if err != nil {
		return nil, "", err
	}
	if err := s.requireCallbackDeliveryPermission(ctx, identity.UID); err != nil {
		return nil, "", err
	}
	page, err = normalizeCallbackDeadLetterPage(page)
	if err != nil {
		return nil, "", err
	}
	repo, ok := s.repo.(repository.CallbackDeadLetterReader)
	if !ok || isNilExecutionDependency(repo) {
		return nil, "", apperr.Unavailable("callback.delivery_read_unavailable", "callback delivery reads are unavailable")
	}
	fact := callbackDeadLetterReadFact(ctx, page)
	items, next, err := repo.ListDeadLetterMetadataWithAudit(ctx, identity.UID, identity.TenantID, page, fact)
	if err != nil {
		return nil, "", callbackDeliveryReadError(err)
	}
	if err := ctx.Err(); err != nil {
		return nil, "", callbackDeliveryReadError(err)
	}
	items, err = sanitizeCallbackDeadLetterPage(items, next, identity.TenantID, page)
	if err != nil {
		return nil, "", err
	}
	return items, next, nil
}

func normalizeCallbackDeadLetterPage(page domain.Page) (domain.Page, error) {
	if page.Category != "" || page.Limit < 0 || page.Limit > domain.MaxPageLimit {
		return page, apperr.BadRequest("callback.dead_letter_query_invalid", "callback dead-letter page limit or filter is invalid")
	}
	if page.Limit == 0 {
		page.Limit = defaultCallbackDeadLetterPageLimit
	}
	if page.Cursor != "" {
		id, err := idgen.Parse(page.Cursor)
		if err != nil || page.Cursor != id.String() {
			return page, apperr.BadRequest("callback.delivery_cursor_invalid", "callback delivery cursor is invalid")
		}
	}
	return page, nil
}

func sanitizeCallbackDeadLetterPage(items []*domain.CallbackDeliveryMetadata, next, tenant string,
	page domain.Page) ([]*domain.CallbackDeliveryMetadata, error) {
	invalid := callbackDeliveryReadError(errors.New("callback dead-letter page metadata differs from the request"))
	if len(items) > page.Limit {
		return nil, invalid
	}
	result := make([]*domain.CallbackDeliveryMetadata, len(items))
	previous := page.Cursor
	for i, item := range items {
		if !validCallbackDeadLetterItem(item) {
			return nil, invalid
		}
		id := item.ID.String()
		if previous != "" && id >= previous {
			return nil, invalid
		}
		safe, err := safeCallbackDeliveryMetadata(item, item.SubscriptionID, tenant)
		if err != nil {
			return nil, err
		}
		result[i], previous = safe, id
	}
	if next != "" && (len(items) != page.Limit || next != previous) {
		return nil, invalid
	}
	return result, nil
}

func validCallbackDeadLetterItem(item *domain.CallbackDeliveryMetadata) bool {
	return item != nil && item.SubscriptionID != (domain.ID{}) && item.EventID != (domain.ID{}) &&
		item.Revision > 0 && item.LeaseGeneration >= 0 && item.Status == "dead_letter"
}

func callbackDeadLetterReadFact(ctx context.Context, page domain.Page) *domain.AuditFact {
	fact := buildAuditFact(ctx, AuditFactInput{Source: "aero-id", Action: "callback.deliveries.dead_letters.read",
		ResourceType: "callback_delivery_worklist", ResourceID: "dead_letter",
		Payload: map[string]any{"status": "dead_letter", "page_limit": page.Limit, "cursor_present": page.Cursor != ""}})
	fact.EventID = fact.ID
	return fact
}
