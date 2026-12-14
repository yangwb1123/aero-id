package http_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/aero/aero-id/internal/domain"
	httpapi "github.com/aero/aero-id/internal/handler/http"
	apperr "github.com/aero/aero-id/internal/pkg/errors"
	"github.com/aero/aero-id/internal/pkg/idgen"
)

type callbackDeliveryControlHTTPSpy struct {
	state         domain.CallbackDeliveryControlState
	err           error
	id            domain.ID
	reads, writes int
	paused        bool
	expected      int64
	deadline      time.Time
}

func (s *callbackDeliveryControlHTTPSpy) GetDeliveryState(ctx context.Context, id domain.ID) (domain.CallbackDeliveryControlState, error) {
	s.deadline, _ = ctx.Deadline()
	s.id = id
	s.reads++
	return s.state, s.err
}

func (s *callbackDeliveryControlHTTPSpy) SetDeliveryState(ctx context.Context, id domain.ID,
	paused bool, revision int64) (domain.CallbackDeliveryControlState, error) {
	s.deadline, _ = ctx.Deadline()
	s.writes++
	s.id, s.paused, s.expected = id, paused, revision
	return s.state, s.err
}

func callbackDeliveryControlTestRouter(spy *callbackDeliveryControlHTTPSpy) *gin.Engine {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	legacy := engine.Group("/v1", func(c *gin.Context) { c.AbortWithStatus(http.StatusTeapot) })
	control := engine.Group("/v1", func(c *gin.Context) { c.Header("X-Control-Plane-Fixture", "verified") })
	httpapi.NewCallbackDeliveryControlHandler(spy).RegisterRoutes(httpapi.Routes{Auth: legacy, ControlPlane: control})
	return engine
}

func callbackDeliveryControlTestPath(id domain.ID) string {
	return "/v1/admin/callback-subscriptions/" + id.String() + "/delivery-state"
}

type deliveryControlDeadlineResponse struct {
	*httptest.ResponseRecorder
	deadline time.Time
}

func (r *deliveryControlDeadlineResponse) SetReadDeadline(deadline time.Time) error {
	r.deadline = deadline
	return nil
}

func TestCallbackDeliveryControlHTTPExactSuccessAndSharedDeadline(t *testing.T) {
	id := idgen.NewID()
	spy := &callbackDeliveryControlHTTPSpy{state: domain.CallbackDeliveryControlState{SubscriptionID: id, Paused: false, Revision: 9007199254740994}}
	engine := callbackDeliveryControlTestRouter(spy)
	path := callbackDeliveryControlTestPath(id)
	get := httptest.NewRecorder()
	engine.ServeHTTP(get, httptest.NewRequest(http.MethodGet, path, nil))
	assertCallbackDeliveryControlHTTPState(t, get, id, false, "9007199254740994")
	if spy.reads != 1 || spy.writes != 0 || spy.id != id || time.Until(spy.deadline) > 3*time.Second || spy.deadline.IsZero() {
		t.Fatalf("wrong GET scope or deadline: %+v", spy)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	wantDeadline, _ := ctx.Deadline()
	request := httptest.NewRequest(http.MethodPatch, path, strings.NewReader(`{"expected_revision":"9007199254740994","paused":true}`)).WithContext(ctx)
	spy.state.Paused, spy.state.Revision = true, 9007199254740995
	patch := &deliveryControlDeadlineResponse{ResponseRecorder: httptest.NewRecorder()}
	engine.ServeHTTP(patch, request)
	assertCallbackDeliveryControlHTTPState(t, patch.ResponseRecorder, id, true, "9007199254740995")
	if spy.reads != 1 || spy.writes != 1 || spy.id != id || !spy.paused || spy.expected != 9007199254740994 ||
		!spy.deadline.Equal(wantDeadline) || !patch.deadline.Equal(wantDeadline) {
		t.Fatalf("wrong CAS or request/service deadlines: %+v/%s", spy, patch.deadline)
	}
}

func assertCallbackDeliveryControlHTTPState(t *testing.T, response *httptest.ResponseRecorder, id domain.ID, paused bool, revision string) {
	t.Helper()
	var payload map[string]any
	want := map[string]any{"data": map[string]any{"subscription_id": id.String(), "paused": paused, "revision": revision}}
	if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil || response.Code != http.StatusOK ||
		response.Header().Get("Cache-Control") != "no-store" || response.Header().Get("X-Control-Plane-Fixture") != "verified" ||
		!reflect.DeepEqual(payload, want) {
		t.Fatalf("response = %d %s / %v", response.Code, response.Body, err)
	}
}

func TestCallbackDeliveryControlHTTPRejectsInexactPatchBodies(t *testing.T) {
	id := idgen.NewID()
	spy := &callbackDeliveryControlHTTPSpy{}
	engine := callbackDeliveryControlTestRouter(spy)
	path := callbackDeliveryControlTestPath(id)
	for _, body := range []string{
		``, `null`, `[]`, `{"paused":false}`, `{"expected_revision":"1"}`,
		`{"paused":null,"expected_revision":"1"}`, `{"paused":"false","expected_revision":"1"}`,
		`{"paused":false,"expected_revision":null}`, `{"paused":false,"expected_revision":1}`,
		`{"paused":false,"expected_revision":"0"}`, `{"paused":false,"expected_revision":"-1"}`,
		`{"paused":false,"expected_revision":"+1"}`, `{"paused":false,"expected_revision":"01"}`,
		`{"paused":false,"expected_revision":" 1"}`, `{"paused":false,"expected_revision":"1e0"}`,
		`{"paused":false,"expected_revision":"9223372036854775808"}`,
		`{"Paused":false,"expected_revision":"1"}`, `{"paused":false,"expected_revision":"1","tenant_id":"other"}`,
		`{"paused":false,"expected_revision":"1","paused":true}`, `{"paused":false,"expected_revision":"1"}{}`,
		`{"paused":false,"expected_revision":"1"}` + strings.Repeat(" ", 1024),
	} {
		response := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodPatch, path, strings.NewReader(body))
		// Check the byte cap even when a sender does not give a Content-Length.
		request.ContentLength = -1
		engine.ServeHTTP(response, request)
		if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "callback.delivery_control_request_invalid") ||
			response.Header().Get("Cache-Control") != "no-store" || spy.reads != 0 || spy.writes != 0 {
			t.Fatalf("inexact PATCH admitted: %.90q -> %d %s", body, response.Code, response.Body)
		}
	}
}

func TestCallbackDeliveryControlHTTPExposesTypedConflictOnly(t *testing.T) {
	id := idgen.NewID()
	spy := &callbackDeliveryControlHTTPSpy{err: apperr.Conflict("callback.delivery_control_conflict", "callback delivery state has changed")}
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPatch, callbackDeliveryControlTestPath(id),
		strings.NewReader(`{"paused":false,"expected_revision":"9223372036854775807"}`))
	callbackDeliveryControlTestRouter(spy).ServeHTTP(response, request)
	if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), "callback.delivery_control_conflict") ||
		response.Header().Get("Cache-Control") != "no-store" || spy.writes != 1 || spy.paused || spy.expected != 9223372036854775807 {
		t.Fatalf("conflict = %d %s", response.Code, response.Body)
	}
}
