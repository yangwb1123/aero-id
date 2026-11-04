package service

import (
	"context"
	"errors"

	"github.com/aero/aero-id/internal/domain"
	apperr "github.com/aero/aero-id/internal/pkg/errors"
)

// audit-site: standalone-fact
// Every authorized repository attempt (including invalid continuations,
// integrity/budget/dependency failures) gets a fresh sensitive-read fact. Input
// and authorization rejections before any repository read are not page facts.
// Audit failure suppresses both page evidence and the underlying read error.
func (s *auditVerificationService) auditVerificationPageFact(ctx context.Context, scope domain.AuditVerificationScope,
	req domain.AuditVerificationRequest, page *domain.AuditVerificationPage, resultErr error) error {
	input := auditVerificationPageFact(scope, req, page, resultErr)
	if err := s.audit.Record(ctx, input); err != nil || ctx.Err() != nil {
		return apperr.Unavailable("audit.ingest_failed", "audit ledger append failed")
	}
	return nil
}

func auditVerificationPageFact(scope domain.AuditVerificationScope, req domain.AuditVerificationRequest,
	page *domain.AuditVerificationPage, resultErr error) AuditFactInput {
	payload := map[string]any{"source": req.Source, "partition": req.Partition, "status": "failed", "complete": false,
		"event_count": int64(0), "page_limit": req.Limit, "cursor_present": req.Cursor != ""}
	target := "tenant:" + scope.Tenant
	if page != nil {
		target = page.Partition
		payload["source"] = page.Source
		payload["partition"] = page.Partition
		payload["status"] = page.Status
		payload["complete"] = page.Complete
		payload["event_count"] = page.PageCount
		payload["page_limit"] = page.Limit
		payload["target"] = auditVerificationHeadMetadata(page.Head)
		payload["previous"] = auditVerificationHeadMetadata(page.Last)
	}
	var ae *apperr.AppError
	if errors.As(resultErr, &ae) {
		payload["status"] = ae.Code
	}
	// Like audit.viewed, a read has no source event/idempotency key. Record
	// creates a fresh ledger fact ID as its execution ID; never deduplicate
	// these reads by request ID, cursor or target resource.
	return AuditFactInput{Source: "aero-id", TenantID: scope.Tenant, ActorUID: scope.Actor,
		Action: "audit.chain.verification_page", ResourceType: "audit_chain", ResourceID: target, Payload: payload}
}

func auditVerificationHeadMetadata(head domain.AuditVerificationHead) map[string]any {
	return map[string]any{"resource_id": head.ID, "chain_sequence": head.ChainSequence,
		"record_hash": head.RecordHash, "signature_version": head.SignatureVersion}
}
