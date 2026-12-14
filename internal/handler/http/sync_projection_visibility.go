package http

import (
	"github.com/gin-gonic/gin"

	apperr "github.com/aero/aero-id/internal/pkg/errors"
	"github.com/aero/aero-id/internal/pkg/httpx"
	"github.com/aero/aero-id/internal/service"
)

type SyncProjectionVisibilityHandler struct {
	visibility service.SyncProjectionVisibilityReader
}

func NewSyncProjectionVisibilityHandler(visibility service.SyncProjectionVisibilityReader) *SyncProjectionVisibilityHandler {
	return &SyncProjectionVisibilityHandler{visibility: visibility}
}

func (h *SyncProjectionVisibilityHandler) RegisterRoutes(routes Routes) {
	routes.ControlPlaneTasks.GET("/sync/jobs/:id/projection-visibility", h.Get)
}

func (h *SyncProjectionVisibilityHandler) Get(c *gin.Context) {
	ctx, cancel := service.SyncProjectionVisibilityContext(c.Request.Context())
	defer cancel()
	c.Header("Cache-Control", "no-store")
	id, err := httpx.ParseIDFromParam(c, "id")
	if err != nil {
		httpx.WriteError(c, err)
		return
	}
	if h.visibility == nil {
		httpx.WriteError(c, apperr.Unavailable("sync.projection_visibility_unavailable", "projection visibility verification is unavailable"))
		return
	}
	observation, err := h.visibility.ObserveSyncProjectionVisibility(ctx, id)
	if err != nil {
		httpx.WriteError(c, err)
		return
	}
	if ctx.Err() != nil || observation == nil || observation.JobID != id {
		httpx.WriteError(c, apperr.Unavailable("sync.projection_visibility_read_failed", "projection visibility read or audit persistence failed"))
		return
	}
	items := make([]gin.H, len(observation.Items))
	for i, item := range observation.Items {
		items[i] = gin.H{"source": item.Source, "dataset": string(item.Dataset), "execution_attempt": item.ExecutionAttempt, "state": string(item.State)}
	}
	status := "unverified"
	if len(items) > 0 {
		status = "observed"
	}
	httpx.OK(c, gin.H{"job_id": observation.JobID.String(), "observed_at": observation.ObservedAt.UTC(), "status": status, "items": items})
}
