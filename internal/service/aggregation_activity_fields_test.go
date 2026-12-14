package service

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/aero/aero-id/internal/domain"
	apperr "github.com/aero/aero-id/internal/pkg/errors"
	"github.com/aero/aero-id/internal/pkg/idgen"
)

func TestAggregationActivityEgressPreservesOnlyApprovedFields(t *testing.T) {
	firstID, secondID := "native event 例/%", "native-event-2"
	occurredAt := "2026-12-09T10:50:12.123456789-08:30"
	first := map[string]any{
		"event_id": firstID, "occurred_at": occurredAt, "source": "aero-im", "event_type": "legacy.action",
		"status": "old opaque status", "operation_id": "opaque operation / β",
		"annotation": "unapproved column", "context": map[string]any{"note": "unapproved detail"},
	}
	second := map[string]any{
		"event_id": secondID, "occurred_at": "2026-12-09T24:00:00Z",
		"source": nil, "event_type": []any{"not a scalar"}, "status": "control\tcharacter",
		"operation_id": strings.Repeat("x", 513),
	}
	for _, data := range []map[string]any{
		{"events": []map[string]any{first, second}},
		{"items": []any{first, second}},
	} {
		svc := activityEgressFixture(data)
		page, err := svc.ListMeActivity(t.Context(), AggregationInput{}, domain.Page{Limit: 1})
		expected := []map[string]any{{
			"event_id": firstID, "occurred_at": occurredAt, "source": "aero-im",
			"event_type": "legacy.action", "status": "old opaque status", "operation_id": "opaque operation / β",
		}}
		if err != nil || !reflect.DeepEqual(page.Events, expected) || page.NextCursor != firstID {
			t.Fatalf("activity egress or cursor differs: %+v, %v", page, err)
		}
		page, err = svc.ListMeActivity(t.Context(), AggregationInput{}, domain.Page{Limit: 1, Cursor: firstID})
		if err != nil || !reflect.DeepEqual(page.Events, []map[string]any{{"event_id": secondID}}) || page.NextCursor != "" {
			t.Fatalf("invalid optional fields escaped or changed pagination: %+v, %v", page, err)
		}
		if first["annotation"] != "unapproved column" || !reflect.DeepEqual(first["context"], map[string]any{"note": "unapproved detail"}) {
			t.Fatal("activity egress edited the original projection")
		}
	}
}

func TestAggregationActivityEgressRequiresBoundedOriginalEventID(t *testing.T) {
	validID := strings.Repeat("界", 512)
	page, err := activityEgressFixture(map[string]any{"events": []any{
		map[string]any{"event_id": validID},
	}}).ListMeActivity(t.Context(), AggregationInput{}, domain.Page{})
	if err != nil || len(page.Events) != 1 || page.Events[0]["event_id"] != validID {
		t.Fatal("valid multibyte event ID was changed", err)
	}
	for _, invalidID := range []any{nil, "", "invalid\x7f", strings.Repeat("界", 513), strings.Repeat("🙂", 257)} {
		svc := activityEgressFixture(map[string]any{"events": []any{
			map[string]any{"event_id": "otherwise-visible"}, map[string]any{"event_id": invalidID},
		}})
		page, err := svc.ListMeActivity(t.Context(), AggregationInput{}, domain.Page{Limit: 1})
		var appErr *apperr.AppError
		if page != nil || !errors.As(err, &appErr) || appErr.Code != "activity.projection_invalid" {
			t.Fatalf("invalid required ID produced a partial success: %+v, %v", page, err)
		}
	}
}

func activityEgressFixture(data map[string]any) *aggregationService {
	now := time.Now().UTC()
	return &aggregationService{
		accounts: activityAccountFixture{accountID: idgen.NewID()},
		snapshots: activitySnapshotFixture{snapshot: &domain.AccountSnapshot{
			Source: "aero-im", Dataset: domain.DatasetAeroIMActivitySummary,
			Status: domain.SnapshotFresh, LastSyncedAt: &now, Data: data,
		}},
	}
}
