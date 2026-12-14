package http_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aero/aero-id/internal/domain"
	httpapi "github.com/aero/aero-id/internal/handler/http"
	apperr "github.com/aero/aero-id/internal/pkg/errors"
	"github.com/aero/aero-id/internal/pkg/idgen"
	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

const taskExceptionPath = "/v1/task-exceptions"
const taskExceptionQuery = "kind=operation&from=2026-12-07T00:00:00Z&to=2026-12-08T00:00:00Z"

type taskExceptionHTTPSpy struct {
	queries  []domain.TaskExceptionQuery
	deadline time.Time
	page     domain.TaskExceptionPage
	err      error
}

func (s *taskExceptionHTTPSpy) ListTaskExceptions(ctx context.Context, query domain.TaskExceptionQuery) (domain.TaskExceptionPage, error) {
	s.queries = append(s.queries, query)
	s.deadline, _ = ctx.Deadline()
	return s.page, s.err
}

func taskExceptionTestRouter(spy *taskExceptionHTTPSpy) *gin.Engine {
	router := gin.New()
	httpapi.NewTaskExceptionHandler(spy).RegisterRoutes(httpapi.Routes{ControlPlane: router.Group("/v1")})
	return router
}

func TestTaskExceptionsHTTPExactEnvelopeAndDeadline(t *testing.T) {
	id := idgen.NewID()
	at := time.Date(2026, 12, 7, 12, 0, 0, 0, time.FixedZone("test", 3600))
	spy := &taskExceptionHTTPSpy{page: domain.TaskExceptionPage{Items: []domain.TaskException{{
		ID: id, Kind: domain.TaskExceptionOperation, Status: "unknown", CreatedAt: at, UpdatedAt: at,
	}}, NextCursor: id}}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	request := httptest.NewRequest(http.MethodGet, taskExceptionPath+"?"+taskExceptionQuery+"&limit=1", nil).WithContext(ctx)
	response := httptest.NewRecorder()
	taskExceptionTestRouter(spy).ServeHTTP(response, request)
	var envelope struct {
		Data struct {
			Items      []map[string]string `json:"items"`
			NextCursor string              `json:"next_cursor"`
		} `json:"data"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	if response.Code != 200 || response.Header().Get("Cache-Control") != "no-store" || len(envelope.Data.Items) != 1 || envelope.Data.NextCursor != id.String() {
		t.Fatalf("response = %d %s", response.Code, response.Body)
	}
	item := envelope.Data.Items[0]
	if len(item) != 5 || item["id"] != id.String() || item["kind"] != "operation" || item["status"] != "unknown" ||
		item["created_at"] != "2026-12-07T11:00:00Z" || item["updated_at"] != "2026-12-07T11:00:00Z" {
		t.Fatalf("item = %#v", item)
	}
	deadline, _ := ctx.Deadline()
	if !deadline.Equal(spy.deadline) || len(spy.queries) != 1 || spy.queries[0].Limit != 1 {
		t.Fatalf("applied deadline %v, queries %+v", spy.deadline, spy.queries)
	}
}

func TestTaskExceptionsHTTPRejectsInvalidQueries(t *testing.T) {
	spy := &taskExceptionHTTPSpy{}
	router := taskExceptionTestRouter(spy)
	for _, raw := range []string{"", taskExceptionQuery + "&actor_uid=x", taskExceptionQuery + "&status=unknown",
		taskExceptionQuery + "&limit=0", taskExceptionQuery + "&limit=01", taskExceptionQuery + "&limit=101",
		taskExceptionQuery + "&limit=1&limit=2", taskExceptionQuery + "&cursor=%", taskExceptionQuery + "&cursor=",
		taskExceptionQuery + "&cursor=" + (domain.ID{}).String(), taskExceptionQuery + "&cursor=" + strings.Repeat("x", 513),
		strings.Replace(taskExceptionQuery, "operation", "operations", 1),
		strings.Replace(taskExceptionQuery, "08T00:00:00Z", "08T00:00:00.000000001Z", 1),
		strings.Replace(taskExceptionQuery, "08T00:00:00Z", "07T00:00:00Z", 1),
		strings.Replace(taskExceptionQuery, "00:00:00Z", "00:00:00%2B24:00", 1),
		strings.Replace(taskExceptionQuery, "00:00:00Z", "00:00:00,4Z", 1),
	} {
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, taskExceptionPath+"?"+raw, nil))
		if response.Code != 400 || !strings.Contains(response.Body.String(), "task_exceptions.query_invalid") || len(spy.queries) != 0 {
			t.Fatalf("query %q admitted: %d %s", raw, response.Code, response.Body)
		}
	}
}

func TestTaskExceptionsHTTPAuthorizationBlockedClassAndCursor(t *testing.T) {
	cursor := idgen.NewID()
	id := idgen.NewID()
	at := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	spy := &taskExceptionHTTPSpy{page: domain.TaskExceptionPage{Items: []domain.TaskException{{
		ID: id, Kind: domain.TaskExceptionOperation, Status: "waiting", ErrorCode: domain.TaskExceptionAuthorizationDeniedCode,
		CreatedAt: at, UpdatedAt: at,
	}}, NextCursor: id}}
	router := taskExceptionTestRouter(spy)
	blocked := taskExceptionQuery + "&class=authorization_blocked&limit=1"
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, taskExceptionPath+"?"+blocked+"&cursor=authorization_blocked%3A"+cursor.String(), nil))
	var result struct {
		Data struct {
			Items      []map[string]string `json:"items"`
			NextCursor string              `json:"next_cursor"`
		} `json:"data"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil || response.Code != http.StatusOK ||
		response.Header().Get("Cache-Control") != "no-store" || result.Data.NextCursor != "authorization_blocked:"+id.String() ||
		len(result.Data.Items) != 1 || len(result.Data.Items[0]) != 6 ||
		result.Data.Items[0]["error_code"] != domain.TaskExceptionAuthorizationDeniedCode {
		t.Fatalf("response = %d %s (%v)", response.Code, response.Body, err)
	}
	if len(spy.queries) != 1 || spy.queries[0].Class != domain.TaskExceptionAuthorizationBlocked || spy.queries[0].Cursor != cursor {
		t.Fatalf("query = %+v", spy.queries)
	}
	for _, raw := range []string{
		blocked + "&cursor=" + cursor.String(),
		taskExceptionQuery + "&cursor=authorization_blocked%3A" + cursor.String(),
		taskExceptionQuery + "&class=unknown&cursor=authorization_blocked%3A" + cursor.String(),
		blocked + "&cursor=authorization_blocked%3A",
		blocked + "&class=unknown",
		taskExceptionQuery + "&class=other",
		strings.Replace(blocked, "kind=operation", "kind=sync_job", 1),
	} {
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, taskExceptionPath+"?"+raw, nil))
		if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "task_exceptions.query_invalid") || len(spy.queries) != 1 {
			t.Fatalf("query %q admitted: %d %s", raw, response.Code, response.Body)
		}
	}
}

func TestTaskExceptionsHTTPPreservesRFC3339Instants(t *testing.T) {
	spy := &taskExceptionHTTPSpy{}
	raw := "kind=sync_job&from=0001-01-01T00:00:00Z&to=0001-01-01T01:00:00.000000001%2B01:00"
	response := httptest.NewRecorder()
	taskExceptionTestRouter(spy).ServeHTTP(response, httptest.NewRequest(http.MethodGet, taskExceptionPath+"?"+raw, nil))
	if response.Code != 200 || len(spy.queries) != 1 {
		t.Fatalf("RFC3339 bounds rejected: %d %s", response.Code, response.Body)
	}
	query := spy.queries[0]
	if query.Kind != domain.TaskExceptionSyncJob || !query.From.IsZero() || query.To.Sub(query.From) != time.Nanosecond {
		t.Fatalf("unexpected decoded bounds: %+v", query)
	}
}

func TestTaskExceptionsHTTPEmptyDenseAndVerifiedOnly(t *testing.T) {
	spy := &taskExceptionHTTPSpy{}
	request := httptest.NewRequest(http.MethodGet, taskExceptionPath+"?"+taskExceptionQuery, nil)
	response := httptest.NewRecorder()
	router := taskExceptionTestRouter(spy)
	router.ServeHTTP(response, request)
	if response.Code != 200 || !strings.Contains(response.Body.String(), `"items":[],"next_cursor":""`) || spy.queries[0].Limit != 50 {
		t.Fatalf("empty page = %d %s", response.Code, response.Body)
	}
	spy.err = apperr.BadRequest("task_exceptions.window_too_dense", "creation window too dense")
	response = httptest.NewRecorder()
	router.ServeHTTP(response, request)
	if response.Code != 400 || strings.Contains(response.Body.String(), `"data"`) || !strings.Contains(response.Body.String(), "task_exceptions.window_too_dense") {
		t.Fatalf("dense page = %d %s", response.Code, response.Body)
	}
	productionRouter := httpapi.NewRouter(zap.NewNop(), httpapi.RouterConfig{}, okValidator{}, httpapi.NewHealthHandler(), httpapi.NewTaskExceptionHandler(spy))
	request.Header.Set("Authorization", "Bearer uid-only")
	response = httptest.NewRecorder()
	productionRouter.ServeHTTP(response, request)
	if response.Code != 401 || len(spy.queries) != 2 {
		t.Fatalf("UID-only request admitted: %d %s", response.Code, response.Body)
	}
}
