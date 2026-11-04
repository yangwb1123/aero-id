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

func NewAuditLedgerHandlerWithVerification(audit service.AuditLedgerService, holds service.AuditHoldService,
	anchor service.AuditAnchorService, jobs service.SyncJobService, verification service.AuditVerificationService,
	permission middleware.PermissionChecker) *AuditLedgerHandler {
	return &AuditLedgerHandler{audit: audit, holds: holds, anchor: anchor, jobs: jobs, verification: verification, permission: permission}
}

func (h *AuditLedgerHandler) registerVerificationRoute(r Routes) {
	if r.ControlPlane == nil {
		return
	}
	r.ControlPlane.GET("/audit/verify-page", requireAuditVerificationPermission(h.permission), h.VerifyPage)
}

func (h *AuditLedgerHandler) VerifyPage(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	req, err := auditVerificationQuery(c.Request.URL.RawQuery)
	if err != nil {
		httpx.WriteError(c, err)
		return
	}
	if h.verification == nil {
		httpx.WriteError(c, apperr.Unavailable("audit.verification_unavailable", "audit verification is unavailable"))
		return
	}
	page, err := h.verification.VerifyPage(c.Request.Context(), req)
	if err != nil {
		httpx.WriteError(c, err)
		return
	}
	httpx.OK(c, page)
}

func auditVerificationQuery(raw string) (domain.AuditVerificationRequest, error) {
	invalid := apperr.BadRequest("audit.verification_input_invalid", "invalid verification page query")
	if len(raw) > 32*1024 {
		return domain.AuditVerificationRequest{}, invalid
	}
	values, err := url.ParseQuery(raw)
	if err != nil {
		return domain.AuditVerificationRequest{}, invalid
	}
	if !validAuditVerificationQueryKeys(values) {
		return domain.AuditVerificationRequest{}, invalid
	}
	req := domain.AuditVerificationRequest{Source: values.Get("source"), Partition: values.Get("partition"), Cursor: values.Get("cursor")}
	req.Limit, err = auditVerificationQueryLimit(values.Get("limit"))
	if err != nil || !req.Valid() {
		return req, invalid
	}
	return req, nil
}

func validAuditVerificationQueryKeys(values url.Values) bool {
	for key, value := range values {
		if len(value) != 1 || value[0] == "" {
			return false
		}
		switch key {
		case "source", "partition", "limit", "cursor":
		default:
			return false
		}
	}
	return true
}

func auditVerificationQueryLimit(raw string) (int, error) {
	if raw == "" {
		return 0, nil
	}
	limit, err := strconv.Atoi(raw)
	if err != nil || limit < 1 || strconv.Itoa(limit) != raw {
		return 0, apperr.BadRequest("audit.verification_input_invalid", "invalid verification page limit")
	}
	return limit, nil
}
