package http_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"github.com/aero/aero-id/internal/domain"
	httpapi "github.com/aero/aero-id/internal/handler/http"
	apperr "github.com/aero/aero-id/internal/pkg/errors"
	"github.com/aero/aero-id/internal/pkg/idgen"
)

type visibilityHTTPStub struct {
	page *domain.SyncProjectionVisibility
	err  error
	ids  []domain.ID
}

func (s *visibilityHTTPStub) ObserveSyncProjectionVisibility(_ context.Context, id domain.ID) (*domain.SyncProjectionVisibility, error) {
	s.ids = append(s.ids, id)
	return s.page, s.err
}

func TestSyncProjectionVisibilityHTTPEnvelopeAndClaims(t *testing.T) {
	id := idgen.NewID()
	path := "/v1/sync/jobs/" + id.String() + "/projection-visibility"
	stub := &visibilityHTTPStub{page: &domain.SyncProjectionVisibility{JobID: id,
		ObservedAt: time.Date(2026, 12, 7, 12, 0, 0, 42, time.FixedZone("test", 3600)),
		Items:      []domain.SyncProjectionVisibilityItem{{Source: "aero-vault", Dataset: "aero-vault.usage", ExecutionAttempt: 2, State: domain.SyncProjectionChanged}}}}
	handler := httpapi.NewSyncProjectionVisibilityHandler(stub)
	request := httptest.NewRequest(http.MethodGet, path, nil)
	request.Header.Set("Authorization", "Bearer opaque")
	response := httptest.NewRecorder()
	httpapi.NewRouter(zap.NewNop(), httpapi.RouterConfig{}, okValidator{}, httpapi.NewHealthHandler(), handler).ServeHTTP(response, request)
	if response.Code != http.StatusUnauthorized || len(stub.ids) != 0 {
		t.Fatalf("UID-only request reached observation: %d %s", response.Code, response.Body)
	}

	router := gin.New()
	handler.RegisterRoutes(httpapi.Routes{ControlPlaneTasks: router.Group("/v1")})
	response = httptest.NewRecorder()
	router.ServeHTTP(response, request)
	if response.Code != http.StatusOK || response.Header().Get("Cache-Control") != "no-store" || len(stub.ids) != 1 || stub.ids[0] != id {
		t.Fatalf("authorized result = %d %s", response.Code, response.Body)
	}
	var result struct {
		Data map[string]json.RawMessage
	}
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Data) != 4 || string(result.Data["job_id"]) != `"`+id.String()+`"` ||
		string(result.Data["observed_at"]) != `"2026-12-07T11:00:00.000000042Z"` || string(result.Data["status"]) != `"observed"` ||
		string(result.Data["items"]) != `[{"dataset":"aero-vault.usage","execution_attempt":2,"source":"aero-vault","state":"changed"}]` {
		t.Fatalf("unexpected observation response: %s", response.Body)
	}
}

func TestSyncProjectionVisibilityHTTPPreservesUnverifiedAndErrors(t *testing.T) {
	id := idgen.NewID()
	valid := &domain.SyncProjectionVisibility{JobID: id, ObservedAt: time.Now().UTC()}
	stub := &visibilityHTTPStub{}
	router := gin.New()
	httpapi.NewSyncProjectionVisibilityHandler(stub).RegisterRoutes(httpapi.Routes{ControlPlaneTasks: router.Group("/v1")})
	for _, tc := range []struct {
		path, fragment string
		page           *domain.SyncProjectionVisibility
		err            error
		status         int
	}{
		{id.String(), `"status":"unverified"`, valid, nil, http.StatusOK},
		{id.String(), "sync.projection_visibility_read_failed", nil, nil, http.StatusServiceUnavailable},
		{idgen.NewID().String(), "sync.projection_visibility_read_failed", valid, nil, http.StatusServiceUnavailable},
		{id.String(), "sync.not_found", nil, apperr.NotFound("sync.not_found", "sync job not found"), http.StatusNotFound},
		{"malformed", "request.", nil, nil, http.StatusBadRequest},
	} {
		stub.page, stub.err = tc.page, tc.err
		path := "/v1/sync/jobs/" + tc.path + "/projection-visibility"
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		body := response.Body.String()
		if response.Code != tc.status || response.Header().Get("Cache-Control") != "no-store" || !strings.Contains(body, tc.fragment) {
			t.Fatalf("path %s response = %d %s", path, response.Code, body)
		}
		if tc.status == http.StatusOK && !strings.Contains(body, `"items":[]`) {
			t.Fatalf("unverified response has no empty array: %s", body)
		}
	}
}
