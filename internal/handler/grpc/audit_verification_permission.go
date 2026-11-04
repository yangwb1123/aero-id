package grpc

import (
	"context"

	grpclib "google.golang.org/grpc"

	"github.com/aero/aero-id/internal/middleware"
	apperr "github.com/aero/aero-id/internal/pkg/errors"
	"github.com/aero/aero-id/internal/service"
)

// Only the new page RPC gets a server workflow deadline. Start it before
// transport permission I/O and retain the same deadline through the service.
func auditVerificationWorkflow(checker middleware.PermissionChecker) grpclib.UnaryServerInterceptor {
	availability := auditVerificationPermissionAvailability(checker)
	return func(ctx context.Context, req any, info *grpclib.UnaryServerInfo, handler grpclib.UnaryHandler) (any, error) {
		if info == nil || info.FullMethod != auditVerificationRPC {
			return handler(ctx, req)
		}
		ctx, cancel := service.AuditVerificationContext(ctx)
		defer cancel()
		return availability(ctx, req, info, handler)
	}
}

func auditVerificationPermission(ctx context.Context, req any, checker middleware.PermissionChecker, handler grpclib.UnaryHandler) (any, error) {
	actor, ok := service.ActorFrom(ctx)
	if !ok || actor == "" {
		return nil, apperr.GRPCError(apperr.Unauthorized("auth.unauthorized", "missing authenticated actor"))
	}
	if err := service.CheckAuditVerificationPermission(ctx, checker, actor); err != nil {
		return nil, apperr.GRPCError(err)
	}
	return handler(ctx, req)
}
