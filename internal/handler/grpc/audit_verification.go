package grpc

import (
	"context"

	grpclib "google.golang.org/grpc"

	"github.com/aero/aero-id/internal/domain"
	"github.com/aero/aero-id/internal/handler/grpc/aeropb"
	"github.com/aero/aero-id/internal/middleware"
	apperr "github.com/aero/aero-id/internal/pkg/errors"
	"github.com/aero/aero-id/internal/service"
)

const auditVerificationRPC = "/aero_id.v1.AuditLedgerService/VerifyAuditChainPage"

func NewAuditLedgerServerWithVerification(audit service.AuditLedgerService, verification service.AuditVerificationService) *AuditLedgerServer {
	return &AuditLedgerServer{audit: audit, verification: verification}
}

func (s *AuditLedgerServer) VerifyAuditChainPage(ctx context.Context, req *aeropb.VerifyAuditChainPageRequest) (*aeropb.VerifyAuditChainPageResponse, error) {
	if req == nil || len(req.ProtoReflect().GetUnknown()) != 0 {
		return nil, apperr.GRPCError(apperr.BadRequest("audit.verification_input_invalid", "invalid verification page request"))
	}
	input := domain.AuditVerificationRequest{Source: req.GetSource(), Partition: req.GetPartition(), Limit: int(req.GetLimit()), Cursor: req.GetCursor()}
	if !input.Valid() {
		return nil, apperr.GRPCError(apperr.BadRequest("audit.verification_input_invalid", "invalid verification page request"))
	}
	if s.verification == nil {
		return nil, apperr.GRPCError(apperr.Unavailable("audit.verification_unavailable", "audit verification is unavailable"))
	}
	page, err := s.verification.VerifyPage(ctx, input)
	if err != nil {
		return nil, apperr.GRPCError(err)
	}
	return auditVerificationPageToProto(page), nil
}

// Unlike the legacy optional-RBAC surface, this new RPC may not omit its
// transport permission dependency even when a service happens to be supplied.
func auditVerificationPermissionAvailability(checker middleware.PermissionChecker) grpclib.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpclib.UnaryServerInfo, handler grpclib.UnaryHandler) (any, error) {
		if info != nil && info.FullMethod == auditVerificationRPC && isNilInterface(checker) {
			return nil, apperr.GRPCError(apperr.Unavailable("audit.authorization_unavailable", "audit permission check is unavailable"))
		}
		return handler(ctx, req)
	}
}

func auditVerificationPageToProto(page *domain.AuditVerificationPage) *aeropb.VerifyAuditChainPageResponse {
	return &aeropb.VerifyAuditChainPageResponse{Source: page.Source, Partition: page.Partition,
		Head: auditVerificationHeadToProto(page.Head), Last: auditVerificationHeadToProto(page.Last),
		PageStartSequence: page.PageStartSequence, PageCount: page.PageCount, VerifiedCount: page.VerifiedCount,
		Limit: auditVersion(page.Limit), NextCursor: page.NextCursor, Complete: page.Complete,
		Verified: page.Verified, Empty: page.Empty, Status: page.Status}
}

func auditVerificationHeadToProto(head domain.AuditVerificationHead) *aeropb.AuditVerificationHead {
	return &aeropb.AuditVerificationHead{Id: head.ID, ChainSequence: head.ChainSequence, RecordHash: head.RecordHash,
		SignatureVersion: auditVersion(head.SignatureVersion)}
}
