package http_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/aero/aero-id/internal/domain"
	httpapi "github.com/aero/aero-id/internal/handler/http"
	apperr "github.com/aero/aero-id/internal/pkg/errors"
	"github.com/aero/aero-id/internal/pkg/idgen"
	"github.com/aero/aero-id/internal/service"
)

type exportDownloadHTTPStub struct {
	service.SyncJobService
	fail    error
	calls   int
	oneTime bool
}

type admittedDownloadHTTPStub struct {
	exportDownloadHTTPStub
	openedID domain.ID
	opened   bool
	maxBytes int64
}

func (s *admittedDownloadHTTPStub) OpenExportDownloadWithLimit(_ context.Context, id domain.ID, oneTime bool, maxBytes int64) (*service.ExportDownload, error) {
	s.openedID, s.opened, s.oneTime, s.maxBytes = id, true, oneTime, maxBytes
	if s.fail != nil {
		return nil, s.fail
	}
	return &service.ExportDownload{}, nil
}

func (s *exportDownloadHTTPStub) DownloadExport(_ context.Context, _ domain.ID, oneTime bool) ([]byte, error) {
	s.calls++
	s.oneTime = oneTime
	return []byte(`{"schema_version":1}`), s.fail
}

func TestExportDownloadHTTPNeverCachesContentOrAdmissionErrors(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, mode := range []string{"success", "forbidden", "invalid id"} {
		t.Run(mode, func(t *testing.T) {
			stub := &exportDownloadHTTPStub{}
			id, code := idgen.NewID().String(), http.StatusOK
			switch mode {
			case "forbidden":
				stub.fail = apperr.Forbidden("export.forbidden", "current export permission is required")
				code = http.StatusForbidden
			case "invalid id":
				id, code = "invalid-id", http.StatusBadRequest
			}
			engine := gin.New()
			httpapi.NewSyncJobHandler(stub, nil).RegisterRoutes(httpapi.Routes{ControlPlaneTasks: engine.Group("/v1")})
			response := httptest.NewRecorder()
			engine.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/v1/sync/jobs/"+id+"/export/download?one_time=true", nil))
			if response.Code != code || response.Header().Get("Cache-Control") != "no-store" {
				t.Fatal("download content/admission error was not explicitly non-cacheable")
			}
			if mode == "invalid id" {
				if stub.calls != 0 {
					t.Fatal("invalid ID reached service")
				}
			} else if stub.calls != 1 || !stub.oneTime {
				t.Fatal("handler changed one-time intent or repeated admission")
			}
			if mode == "success" && response.Body.String() != `{"schema_version":1}` {
				t.Fatal("download representation changed")
			}
		})
	}
}

func TestExportDownloadHTTPUsesVerifiedBodyAndDoesNotFallback(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, wanted := range []int{http.StatusOK, http.StatusServiceUnavailable} {
		stub := &admittedDownloadHTTPStub{}
		if wanted != http.StatusOK {
			stub.fail = apperr.Unavailable("export.staging_unavailable", "export download staging is unavailable")
		}
		engine := gin.New()
		httpapi.NewSyncJobHandler(stub, nil).RegisterRoutes(httpapi.Routes{ControlPlaneTasks: engine.Group("/v1")})
		id := idgen.NewID()
		response := httptest.NewRecorder()
		engine.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/v1/sync/jobs/"+id.String()+"/export/download?one_time=true&max_bytes=123", nil))
		if response.Code != wanted || response.Header().Get("Cache-Control") != "no-store" ||
			!stub.opened || !stub.oneTime || stub.openedID != id || stub.calls != 0 || stub.maxBytes != 123 {
			t.Fatalf("unexpected verified-download response/admission: %d, opened=%v, fallback calls=%d", response.Code, stub.opened, stub.calls)
		}
		attachment := response.Header().Get("Content-Disposition")
		if wanted == http.StatusOK && (attachment != `attachment; filename="aero-id-export.json"` || response.Header().Get("Content-Length") != "0") {
			t.Fatal("verified body did not use the attachment and exact wire length")
		}
		if wanted != http.StatusOK && attachment != "" {
			t.Fatal("failed admission was served as a download attachment")
		}
	}
}

func TestExportDownloadHTTPRejectsInvalidLimitWithoutAdmission(t *testing.T) {
	gin.SetMode(gin.TestMode)
	opener := &admittedDownloadHTTPStub{}
	engine := gin.New()
	httpapi.NewSyncJobHandler(opener, nil).RegisterRoutes(httpapi.Routes{ControlPlaneTasks: engine.Group("/v1")})
	path := "/v1/sync/jobs/" + idgen.NewID().String() + "/export/download?one_time=true&max_bytes="
	for _, invalid := range []string{"", "0", "-1", "01", "%2B1", "1.2", "9223372036854775808", "%", "1&max_bytes=2"} {
		response := httptest.NewRecorder()
		engine.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path+invalid, nil))
		if response.Code != http.StatusBadRequest || opener.opened || opener.calls != 0 {
			t.Fatalf("invalid limit %q reached admission, HTTP %d", invalid, response.Code)
		}
	}
}
