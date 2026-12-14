package service

import (
	"context"
	"regexp"
	"time"
	"unicode/utf8"

	"github.com/aero/aero-id/internal/domain"
	apperr "github.com/aero/aero-id/internal/pkg/errors"
)

const maxActivityTextUnits = 512

var activityTimestampPattern = regexp.MustCompile(
	`^[0-9]{4}-[0-9]{2}-[0-9]{2}T([01][0-9]|2[0-3]):[0-5][0-9]:[0-5][0-9](\.[0-9]{1,9})?(Z|[+-]([01][0-9]|2[0-3]):[0-5][0-9])$`,
)

// ListMeActivity pages the bounded, redacted local activity projection. It
// never turns pagination into a synchronous source call.
func (s *aggregationService) ListMeActivity(ctx context.Context, input AggregationInput,
	page domain.Page) (*domain.AccountActivityPage, error) {
	if err := validateActivityRead(input, page.Cursor); err != nil {
		return nil, err
	}
	input.Datasets = []domain.AccountDataset{domain.DatasetAeroIMActivitySummary}
	overview, err := s.GetMeOverview(ctx, input)
	if err != nil {
		return nil, err
	}
	events, err := activityEvents(overview.Snapshots)
	if err != nil {
		return nil, err
	}
	page.Normalize()
	start, err := activityPageStart(events, page.Cursor)
	if err != nil {
		return nil, err
	}
	end := min(start+page.Limit, len(events))
	items := projectActivityEvents(events[start:end])
	next := ""
	if end < len(events) && len(items) > 0 {
		next, err = activityEventID(items[len(items)-1])
		if err != nil {
			return nil, err
		}
	}
	return &domain.AccountActivityPage{Events: items, NextCursor: next, Partial: overview.Partial,
		GeneratedAt: overview.GeneratedAt, SourceErrors: overview.SourceErrors,
		StaleDatasets: overview.StaleDatasets}, nil
}

func validateActivityRead(input AggregationInput, cursor string) error {
	if cursor != "" && (input.Consistency == domain.ConsistencyBounded || input.Consistency == domain.ConsistencyStrong) {
		return apperr.BadRequest("activity.invalid_consistency", "activity continuation reads require eventual consistency")
	}
	if len(input.Datasets) > 0 {
		_, err := normalizeDatasets(input.Datasets)
		return err
	}
	return nil
}

func activityEvents(snapshots []*domain.AccountSnapshot) ([]map[string]any, error) {
	for _, snapshot := range snapshots {
		if snapshot == nil || snapshot.Dataset != domain.DatasetAeroIMActivitySummary {
			continue
		}
		raw := snapshot.Data["events"]
		if raw == nil {
			raw = snapshot.Data["items"]
		}
		return normalizeActivityEvents(raw)
	}
	return []map[string]any{}, nil
}

func normalizeActivityEvents(raw any) ([]map[string]any, error) {
	if raw == nil {
		return []map[string]any{}, nil
	}
	if typed, ok := raw.([]map[string]any); ok {
		return typed, validateActivityEvents(typed)
	}
	values, ok := raw.([]any)
	if !ok {
		return nil, invalidActivityProjection()
	}
	result := make([]map[string]any, len(values))
	for i, value := range values {
		item, ok := value.(map[string]any)
		if !ok {
			return nil, invalidActivityProjection()
		}
		result[i] = item
	}
	return result, validateActivityEvents(result)
}

func validateActivityEvents(events []map[string]any) error {
	for _, event := range events {
		if _, err := activityEventID(event); err != nil {
			return err
		}
	}
	return nil
}

func activityPageStart(events []map[string]any, cursor string) (int, error) {
	if cursor == "" {
		return 0, nil
	}
	for i, event := range events {
		id, err := activityEventID(event)
		if err != nil {
			return 0, err
		}
		if id == cursor {
			return i + 1, nil
		}
	}
	return 0, apperr.BadRequest("activity.invalid_cursor", "activity cursor is invalid")
}

func activityEventID(event map[string]any) (string, error) {
	id, ok := activityText(event["event_id"], maxActivityTextUnits)
	if !ok || id == "" {
		return "", invalidActivityProjection()
	}
	return id, nil
}

func projectActivityEvents(events []map[string]any) []map[string]any {
	if len(events) == 0 {
		return nil
	}
	rows := make([]map[string]any, len(events))
	for i, event := range events {
		// normalizeActivityEvents validated this ID. Copy only approved fields;
		// the original JSONB map may contain unrelated historical extensions.
		row := map[string]any{"event_id": event["event_id"]}
		for _, field := range [...]string{"source", "event_type", "status", "operation_id"} {
			if value, ok := activityText(event[field], maxActivityTextUnits); ok {
				row[field] = value
			}
		}
		if value, ok := activityTimestamp(event["occurred_at"]); ok {
			row["occurred_at"] = value
		}
		rows[i] = row
	}
	return rows
}

func activityText(raw any, maxUnits int) (string, bool) {
	text, ok := raw.(string)
	if !ok || len(text) > 3*maxUnits || !utf8.ValidString(text) {
		return "", false
	}
	// Count UTF-16 units to preserve the existing browser text boundary for
	// historical multibyte IDs and approved text. The cursor remains opaque.
	units := 0
	for _, char := range text {
		if char < 0x20 || char == 0x7f {
			return "", false
		}
		units++
		if char > 0xffff {
			units++
		}
	}
	return text, units <= maxUnits
}

func activityTimestamp(raw any) (string, bool) {
	text, ok := activityText(raw, 64)
	if !ok || !activityTimestampPattern.MatchString(text) {
		return "", false
	}
	_, err := time.Parse(time.RFC3339Nano, text)
	return text, err == nil
}

func invalidActivityProjection() error {
	return apperr.Unavailable("activity.projection_invalid", "activity projection is unavailable")
}
