package http

import (
	"github.com/gin-gonic/gin"

	"github.com/aero/aero-id/internal/middleware"
	apperr "github.com/aero/aero-id/internal/pkg/errors"
	"github.com/aero/aero-id/internal/pkg/httpx"
	"github.com/aero/aero-id/internal/service"
)

// This new-route-only adapter preserves legacy RequirePermission semantics.
func requireAuditVerificationPermission(checker middleware.PermissionChecker) gin.HandlerFunc {
	return func(c *gin.Context) {
		ctx, cancel := service.AuditVerificationContext(c.Request.Context())
		defer cancel()
		c.Request = c.Request.WithContext(ctx)
		c.Header("Cache-Control", "no-store")
		uid, _ := c.Get("actor_uid")
		actor, _ := uid.(string)
		if actor == "" {
			httpx.WriteError(c, apperr.Unauthorized("auth.unauthorized", "missing authenticated actor"))
			c.Abort()
			return
		}
		if err := service.CheckAuditVerificationPermission(ctx, checker, actor); err != nil {
			httpx.WriteError(c, err)
			c.Abort()
			return
		}
		c.Next()
	}
}
