package http

import (
	"net/url"
	"strconv"

	"github.com/gin-gonic/gin"

	"github.com/aero/aero-id/internal/domain"
	"github.com/aero/aero-id/internal/middleware"
	apperr "github.com/aero/aero-id/internal/pkg/errors"
	"github.com/aero/aero-id/internal/pkg/httpx"
	"github.com/aero/aero-id/internal/service"
)

type SyncJobHandler struct {
	jobs       service.SyncJobService
	permission middleware.PermissionChecker
}

func NewSyncJobHandler(jobs service.SyncJobService, permission middleware.PermissionChecker) *SyncJobHandler {
	return &SyncJobHandler{jobs: jobs, permission: permission}
}

func (h *SyncJobHandler) RegisterRoutes(r Routes) {
	r.ControlPlaneTasks.POST("/me/sync", h.SyncMe)
	r.ControlPlaneTasks.POST("/me/export", h.ExportMe)
	r.ControlPlaneTasks.POST("/me/erase", h.EraseMe)
	r.ControlPlaneTasks.GET("/sync/jobs", h.List)
	r.ControlPlaneTasks.GET("/sync/jobs/:id", h.Get)
	r.ControlPlaneTasks.POST("/sync/jobs/:id/reconcile", h.Reconcile)
	r.ControlPlaneTasks.GET("/sync/jobs/:id/export/download", h.DownloadExport)
	admin := r.ControlPlaneTasks.Group("/admin/accounts")
	adminSync := admin.Group("", middleware.RequirePermissionIfConfigured(domain.PermSourceSync, h.permission))
	adminSync.POST("/:id/sync", h.SyncAccount)
	adminExport := admin.Group("", middleware.RequirePermissionIfConfigured(domain.PermAccountExport, h.permission))
	adminExport.POST("/:id/export", h.ExportAccount)
	adminErase := admin.Group("", middleware.RequirePermissionIfConfigured(domain.PermAccountErase, h.permission))
	adminErase.POST("/:id/erase", h.EraseAccount)
}

type syncJobRequest struct {
	Datasets       []domain.AccountDataset `json:"datasets"`
	IdempotencyKey string                  `json:"idempotency_key"`
}

func (h *SyncJobHandler) SyncMe(c *gin.Context) {
	h.create(c, domain.SyncJobSync, domain.ID{})
}

func (h *SyncJobHandler) ExportMe(c *gin.Context) {
	h.create(c, domain.SyncJobExport, domain.ID{})
}

func (h *SyncJobHandler) EraseMe(c *gin.Context) {
	h.create(c, domain.SyncJobErase, domain.ID{})
}

func (h *SyncJobHandler) SyncAccount(c *gin.Context) {
	id, err := httpx.ParseIDFromParam(c, "id")
	if err != nil {
		httpx.WriteError(c, err)
		return
	}
	h.create(c, domain.SyncJobSync, id)
}

func (h *SyncJobHandler) ExportAccount(c *gin.Context) {
	id, err := httpx.ParseIDFromParam(c, "id")
	if err != nil {
		httpx.WriteError(c, err)
		return
	}
	h.create(c, domain.SyncJobExport, id)
}

func (h *SyncJobHandler) EraseAccount(c *gin.Context) {
	id, err := httpx.ParseIDFromParam(c, "id")
	if err != nil {
		httpx.WriteError(c, err)
		return
	}
	h.create(c, domain.SyncJobErase, id)
}

func (h *SyncJobHandler) create(c *gin.Context, jobType domain.SyncJobType, accountID domain.ID) {
	var body syncJobRequest
	if err := c.ShouldBindJSON(&body); err != nil && c.Request.ContentLength != 0 {
		httpx.WriteError(c, apperr.BadRequest("sync.invalid_request", "invalid request body"))
		return
	}
	key := body.IdempotencyKey
	if key == "" {
		key = c.GetHeader("Idempotency-Key")
	}
	job, err := h.jobs.Create(c.Request.Context(), service.SyncJobInput{AccountID: accountID, JobType: jobType,
		Datasets: body.Datasets, IdempotencyKey: key})
	if err != nil {
		httpx.WriteError(c, err)
		return
	}
	httpx.Created(c, syncJobResponseOf(job))
}

func (h *SyncJobHandler) Get(c *gin.Context) {
	id, err := httpx.ParseIDFromParam(c, "id")
	if err != nil {
		httpx.WriteError(c, err)
		return
	}
	job, err := h.jobs.Get(c.Request.Context(), id)
	if err != nil {
		httpx.WriteError(c, err)
		return
	}
	httpx.OK(c, syncJobResponseOf(job))
}

func (h *SyncJobHandler) List(c *gin.Context) {
	items, next, err := h.jobs.List(c.Request.Context(), httpx.PageFromQuery(c))
	if err != nil {
		httpx.WriteError(c, err)
		return
	}
	result := make([]syncJobResponse, len(items))
	for i, item := range items {
		result[i] = syncJobResponseOf(item)
	}
	httpx.OK(c, gin.H{"jobs": result, "next_cursor": next})
}

func (h *SyncJobHandler) Reconcile(c *gin.Context) {
	id, err := httpx.ParseIDFromParam(c, "id")
	if err != nil {
		httpx.WriteError(c, err)
		return
	}
	job, err := h.jobs.Reconcile(c.Request.Context(), id, c.GetHeader("X-Worker-ID"))
	if err != nil {
		httpx.WriteError(c, err)
		return
	}
	httpx.OK(c, syncJobResponseOf(job))
}

func (h *SyncJobHandler) DownloadExport(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	id, err := httpx.ParseIDFromParam(c, "id")
	if err != nil {
		httpx.WriteError(c, err)
		return
	}
	oneTime := c.Query("one_time") == "true"
	maxBytes, err := exportDownloadLimit(c)
	if err != nil {
		httpx.WriteError(c, err)
		return
	}
	if opener, ok := h.jobs.(service.SyncExportDownloadOpener); ok {
		serveExportDownload(c, opener, id, oneTime, maxBytes)
		return
	}
	if maxBytes > 0 {
		httpx.WriteError(c, apperr.Unavailable("export.download_limit_unavailable", "bounded export download is unavailable"))
		return
	}
	data, err := h.jobs.DownloadExport(c.Request.Context(), id, oneTime)
	if err != nil {
		httpx.WriteError(c, err)
		return
	}
	c.Header("Content-Type", "application/json")
	c.Header("Content-Disposition", `attachment; filename="aero-id-export.json"`)
	c.Data(200, "application/json", data)
}

func exportDownloadLimit(c *gin.Context) (int64, error) {
	query, err := url.ParseQuery(c.Request.URL.RawQuery)
	if err != nil {
		return 0, apperr.BadRequest("export.invalid_download_limit", "invalid export download limit")
	}
	values, present := query["max_bytes"]
	if !present {
		return 0, nil
	}
	if len(values) == 1 {
		limit, err := strconv.ParseInt(values[0], 10, 64)
		if err == nil && limit > 0 && strconv.FormatInt(limit, 10) == values[0] {
			return limit, nil
		}
	}
	return 0, apperr.BadRequest("export.invalid_download_limit", "invalid export download limit")
}

func serveExportDownload(c *gin.Context, opener service.SyncExportDownloadOpener, id domain.ID, oneTime bool, maxBytes int64) {
	ctx := c.Request.Context()
	download, err := opener.OpenExportDownloadWithLimit(ctx, id, oneTime, maxBytes)
	if err != nil {
		httpx.WriteError(c, err)
		return
	}
	defer download.Close()
	c.Header("Content-Type", "application/json")
	c.Header("Content-Disposition", `attachment; filename="aero-id-export.json"`)
	c.Header("Content-Length", strconv.FormatInt(download.ContentLength(), 10))
	c.Status(200)
	if err := download.WriteBody(ctx, c.Writer); err != nil {
		// Once admitted, a transport failure leaves a truncated response and
		// does not restore a consumed pointer or append JSON error bytes.
		c.Abort()
	}
}

type syncJobResponse struct {
	ID             string         `json:"job_id"`
	AccountID      string         `json:"account_id"`
	ActorUID       string         `json:"actor_uid"`
	TenantID       string         `json:"tenant_id,omitempty"`
	RequestID      string         `json:"request_id,omitempty"`
	JobType        string         `json:"job_type"`
	Status         string         `json:"status"`
	IdempotencyKey string         `json:"idempotency_key"`
	Request        map[string]any `json:"request"`
	Result         map[string]any `json:"result"`
	ErrorCode      string         `json:"error_code,omitempty"`
	ErrorMessage   string         `json:"error_message,omitempty"`
	Attempt        int            `json:"attempt"`
	CreatedAt      any            `json:"created_at"`
	UpdatedAt      any            `json:"updated_at"`
	CompletedAt    any            `json:"completed_at,omitempty"`
}

func syncJobResponseOf(job *domain.SyncJob) syncJobResponse {
	return syncJobResponse{ID: job.ID.String(), AccountID: job.AccountID.String(), ActorUID: job.ActorUID, TenantID: job.TenantID, RequestID: job.RequestID,
		JobType: string(job.JobType), Status: string(job.Status), IdempotencyKey: job.IdempotencyKey, Request: job.Request,
		Result: publicSyncResult(job.Result), ErrorCode: job.ErrorCode, ErrorMessage: job.ErrorMessage, Attempt: job.Attempt,
		CreatedAt: job.CreatedAt, UpdatedAt: job.UpdatedAt, CompletedAt: job.CompletedAt}
}

func publicSyncResult(value map[string]any) map[string]any {
	result := make(map[string]any, len(value))
	for key, item := range value {
		if len(key) > 0 && key[0] == '_' {
			continue
		}
		result[key] = item
	}
	return result
}
