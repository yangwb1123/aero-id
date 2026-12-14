package http_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/aero/aero-id/internal/domain"
	httpapi "github.com/aero/aero-id/internal/handler/http"
	"github.com/aero/aero-id/internal/pkg/idgen"
	"github.com/aero/aero-id/internal/service"
)

const callbackDeadLetterPath = "/v1/admin/callback-deliveries/dead-letters"

type callbackDeadLetterHTTPSpy struct {
	callbackServiceFake
	calls    int
	page     domain.Page
	deadline time.Time
}

func (f *callbackDeadLetterHTTPSpy) ListDeadLetterDeliveries(ctx context.Context, page domain.Page) ([]*domain.CallbackDeliveryMetadata, string, error) {
	f.calls++
	f.page = page
	f.deadline, _ = ctx.Deadline()
	return nil, "", nil
}

func deadLetterHTTPRouter(callbacks service.CallbackService) *gin.Engine {
	engine := gin.New()
	auth := engine.Group("/v1", func(c *gin.Context) {
		c.AbortWithStatus(http.StatusTeapot)
	})
	httpapi.NewCallbackHandler(callbacks, nil).RegisterRoutes(httpapi.Routes{
		Auth: auth, ControlPlane: engine.Group("/v1"),
	})
	return engine
}

func TestCallbackDeadLetterHTTPValidQueryUsesControlPlaneAndSharesDeadline(t *testing.T) {
	gin.SetMode(gin.TestMode)
	fake := &callbackDeadLetterHTTPSpy{}
	engine := deadLetterHTTPRouter(fake)
	cursor := idgen.NewID().String()
	request := httptest.NewRequest(http.MethodGet, callbackDeadLetterPath+"?limit=3&cursor="+cursor, nil)
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, request)
	if response.Code != 200 || response.Header().Get("Cache-Control") != "no-store" ||
		fake.calls != 1 || fake.page.Limit != 3 || fake.page.Cursor != cursor ||
		!strings.Contains(response.Body.String(), `"deliveries":[],"next_cursor":""`) {
		t.Fatalf("worklist=%d %s, page=%v", response.Code, response.Body, fake.page)
	}
	if remaining := time.Until(fake.deadline); remaining <= 0 || remaining > 3*time.Second {
		t.Fatal("request did not get one bounded deadline", fake.deadline)
	}
	ctx, cancel := context.WithDeadline(request.Context(), time.Now().Add(time.Second))
	defer cancel()
	expected, _ := ctx.Deadline()
	engine.ServeHTTP(httptest.NewRecorder(), request.WithContext(ctx))
	if !fake.deadline.Equal(expected) {
		t.Fatalf("earlier caller deadline=%s, applied=%s", expected, fake.deadline)
	}
}

func TestCallbackDeadLetterHTTPRejectsUnexpectedQueryBeforeService(t *testing.T) {
	gin.SetMode(gin.TestMode)
	fake := &callbackDeadLetterHTTPSpy{}
	engine := deadLetterHTTPRouter(fake)
	for _, query := range []string{
		"?tenant_id=another", "?status=dead_letter", "?limit=0", "?limit=101", "?limit=01", "?limit=%201", "?limit=1&limit=2",
		"?cursor=", "?cursor=%", "?cursor=value&cursor=other", "?cursor=" + strings.Repeat("x", 256),
	} {
		response := httptest.NewRecorder()
		engine.ServeHTTP(response, httptest.NewRequest(http.MethodGet, callbackDeadLetterPath+query, nil))
		if response.Code != 400 || response.Header().Get("Cache-Control") != "no-store" || fake.calls != 0 {
			t.Fatalf("%s admitted: %d %s", query, response.Code, response.Body)
		}
	}
}

func TestCallbackDeadLetterHTTPRejectsUIDOnlyWithoutFallback(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := deadLetterHTTPRouter(service.NewCallbackService(nil, service.CallbackConfig{}))
	request := httptest.NewRequest(http.MethodGet, callbackDeadLetterPath, nil)
	request = request.WithContext(service.WithActor(request.Context(), "owner"))
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, request)
	if response.Code != 401 || !strings.Contains(response.Body.String(), "auth.claims_required") {
		t.Fatal("UID-only worklist admitted", response.Code, response.Body)
	}
}
