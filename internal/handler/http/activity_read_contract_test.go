package http_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"gopkg.in/yaml.v3"

	"github.com/aero/aero-id/internal/domain"
	httpapi "github.com/aero/aero-id/internal/handler/http"
	apperr "github.com/aero/aero-id/internal/pkg/errors"
	"github.com/aero/aero-id/internal/service"
)

type activityReadContractService struct {
	service.AggregationService
	view  domain.AccountActivityPage
	page  domain.Page
	input service.AggregationInput
	err   error
}

func (s *activityReadContractService) ListMeActivity(_ context.Context, input service.AggregationInput,
	page domain.Page) (*domain.AccountActivityPage, error) {
	s.page, s.input = page, input
	return &s.view, s.err
}

func activityReadContractRequest(svc *activityReadContractService) *httptest.ResponseRecorder {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	httpapi.NewAggregationHandler(svc, nil).RegisterRoutes(httpapi.Routes{ControlPlane: engine.Group("/v1")})
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet,
		"/v1/me/activity?cursor=original%2F%2Bcursor%3F%25%26&limit=50&tenant_id=ignored&account_id=ignored", nil)
	engine.ServeHTTP(recorder, request)
	return recorder
}

func TestActivityReadHTTPExactRootMetadataAndOpaqueCursor(t *testing.T) {
	generated := time.Date(2026, 10, 25, 22, 15, 0, 0, time.UTC)
	svc := &activityReadContractService{view: domain.AccountActivityPage{
		Events:     []map[string]any{{"event_id": "event-local", "occurred_at": "2026-10-24T10:00:00Z"}},
		NextCursor: "original/+cursor?%&", Partial: true, GeneratedAt: generated,
		SourceErrors:  map[string]string{"aero-im": "source.unavailable"},
		StaleDatasets: []domain.AccountDataset{domain.DatasetAeroIMActivitySummary},
	}}
	recorder := activityReadContractRequest(svc)
	if recorder.Code != http.StatusOK || svc.page.Cursor != "original/+cursor?%&" || svc.page.Limit != 50 {
		t.Fatal("original activity GET or cursor/limit contract changed")
	}
	if svc.input.Consistency != domain.ConsistencyEventual || len(svc.input.Datasets) != 0 {
		t.Fatal("default local read must not become a strong refresh or browser-selected scope")
	}
	data := decodeActivityReadContract(t, recorder)
	for key, want := range map[string]any{
		"next_cursor": "original/+cursor?%&", "partial": true, "generated_at": "2026-10-25T22:15:00Z",
		"source_errors": map[string]string{"aero-im": "source.unavailable"}, "stale_datasets": []string{"aero-im.activity_summary"},
	} {
		encoded, err := json.Marshal(want)
		if err != nil {
			t.Fatal(err)
		}
		if string(data[key]) != string(encoded) {
			t.Errorf("root %s = %s; want %s", key, data[key], encoded)
		}
	}
	var events []map[string]any
	if err := json.Unmarshal(data["events"], &events); err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || events[0]["occurred_at"] != "2026-10-24T10:00:00Z" {
		t.Fatal("aggregate generation time must not overwrite event time")
	}
}

func decodeActivityReadContract(t *testing.T, recorder *httptest.ResponseRecorder) map[string]json.RawMessage {
	t.Helper()
	var envelope struct {
		Data map[string]json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	if len(envelope.Data) != 6 {
		t.Fatal("activity has exactly six published root fields; no complete/coverage or source watermark")
	}
	return envelope.Data
}

func TestActivityReadHTTPEmptyArraysAndExistingNilSerialization(t *testing.T) {
	for _, explicitArray := range []bool{false, true} {
		t.Run(map[bool]string{true: "empty-array", false: "nil-slice"}[explicitArray], func(t *testing.T) {
			svc := &activityReadContractService{view: domain.AccountActivityPage{
				GeneratedAt: time.Date(2026, 10, 25, 22, 15, 0, 0, time.UTC),
			}}
			if explicitArray {
				svc.view.Events = []map[string]any{}
				svc.view.SourceErrors = map[string]string{}
				svc.view.StaleDatasets = []domain.AccountDataset{}
			}
			recorder := activityReadContractRequest(svc)
			if recorder.Code != http.StatusOK {
				t.Fatal("empty local query must remain successful")
			}
			data := decodeActivityReadContract(t, recorder)
			want := map[bool]string{true: "[]", false: "null"}[explicitArray]
			if string(data["events"]) != want || string(data["stale_datasets"]) != want {
				t.Fatal("document the actual Go empty serialization without changing the handler")
			}
			if string(data["partial"]) != "false" || string(data["next_cursor"]) != `""` {
				t.Fatal("empty query status/cursor changed")
			}
			wantErrors := map[bool]string{true: "{}", false: "null"}[explicitArray]
			if string(data["source_errors"]) != wantErrors {
				t.Fatal("source error report serialization changed")
			}
		})
	}
}

func TestActivityReadHTTPFailureIsNotSuccessfulEmpty(t *testing.T) {
	svc := &activityReadContractService{err: apperr.Unavailable("activity.projection_invalid", "activity projection is unavailable")}
	recorder := activityReadContractRequest(svc)
	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatal("unavailable activity projection must not return a successful empty page")
	}
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(recorder.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	if _, exists := envelope["data"]; exists {
		t.Fatal("failed activity read must not publish success data")
	}
}

type activityReadSchema struct {
	Type       string                        `yaml:"type"`
	Format     string                        `yaml:"format"`
	Nullable   bool                          `yaml:"nullable"`
	Required   []string                      `yaml:"required"`
	Properties map[string]activityReadSchema `yaml:"properties"`
}

func TestOpenAPIActivityReadExactMetadataAndNullableCollections(t *testing.T) {
	encoded, err := yaml.Marshal(loadOpenAPISpec(t).Components.Schemas["ActivityEnvelope"])
	if err != nil {
		t.Fatal(err)
	}
	var schema activityReadSchema
	if err := yaml.Unmarshal(encoded, &schema); err != nil {
		t.Fatal(err)
	}
	data := schema.Properties["data"]
	if !slices.Contains(schema.Required, "data") || len(data.Properties) != 6 {
		t.Fatal("activity envelope must document the six actual root fields")
	}
	for field, kind := range map[string]string{"events": "array", "next_cursor": "string", "partial": "boolean",
		"generated_at": "string", "source_errors": "object", "stale_datasets": "array"} {
		if !slices.Contains(data.Required, field) || data.Properties[field].Type != kind {
			t.Errorf("missing actual root activity field/type: %s", field)
		}
	}
	for _, field := range []string{"events", "source_errors", "stale_datasets"} {
		if !data.Properties[field].Nullable {
			t.Errorf("%s must document actual Go nil serialization", field)
		}
	}
	if data.Properties["generated_at"].Format != "date-time" {
		t.Fatal("aggregation generation time remains a timestamp, not an event time or version")
	}
}
