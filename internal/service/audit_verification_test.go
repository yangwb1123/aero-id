package service

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/aero/aero-id/internal/domain"
	apperr "github.com/aero/aero-id/internal/pkg/errors"
	"github.com/aero/aero-id/internal/repository"
)

type auditVerificationReaderFake struct {
	page  *domain.AuditVerificationPage
	err   error
	calls int
	scope domain.AuditVerificationScope
	ctx   context.Context
	read  func(context.Context)
}

func (f *auditVerificationReaderFake) VerifyPage(ctx context.Context, scope domain.AuditVerificationScope, _ domain.AuditVerificationRequest) (*domain.AuditVerificationPage, error) {
	f.calls++
	f.scope = scope
	f.ctx = ctx
	if f.read != nil {
		f.read(ctx)
	}
	return f.page, f.err
}

type auditVerificationAuditFake struct {
	AuditLedgerService
	inputs []AuditFactInput
	facts  []*domain.AuditFact
	err    error
	ctx    context.Context
	record func(context.Context) error
}

func (f *auditVerificationAuditFake) Record(ctx context.Context, input AuditFactInput) error {
	f.ctx = ctx
	f.inputs = append(f.inputs, input)
	f.facts = append(f.facts, buildAuditFact(ctx, input))
	if f.record != nil {
		return f.record(ctx)
	}
	return f.err
}

type auditVerificationPermissionFake struct {
	allow bool
	err   error
	calls int
	ctx   context.Context
	check func(context.Context) error
}

func (f *auditVerificationPermissionFake) HasPermission(ctx context.Context, actor, permission string) (bool, error) {
	f.calls++
	f.ctx = ctx
	if actor != "actor" || permission != domain.PermAuditRead {
		return false, errors.New("wrong permission intent")
	}
	if f.check != nil {
		return f.allow, f.check(ctx)
	}
	return f.allow, f.err
}
func auditVerificationContext(t *testing.T) context.Context {
	t.Helper()
	return WithTraceID(WithRequestID(WithIdentity(t.Context(), &domain.TokenIdentity{Verified: true, UID: "actor", Subject: "subject", TenantID: "tenant", ClientID: "console", Issuer: "issuer"}), "request"), "trace")
}
func auditVerificationAppCode(t *testing.T, err error) string {
	t.Helper()
	var ae *apperr.AppError
	if !errors.As(err, &ae) {
		t.Fatalf("not AppError: %v", err)
	}
	return ae.Code
}

func TestAuditVerificationServiceFreshAuditAndRevocation(t *testing.T) {
	reader := &auditVerificationReaderFake{page: &domain.AuditVerificationPage{Source: "aero-id", Partition: "tenant:p", Status: "in_progress", PageCount: 2, VerifiedCount: 2, Limit: 2, NextCursor: "not-recorded"}}
	audit := &auditVerificationAuditFake{}
	permission := &auditVerificationPermissionFake{allow: true}
	svc, err := NewAuditVerificationService(reader, audit, permission)
	if err != nil {
		t.Fatal(err)
	}
	ctx := auditVerificationContext(t)
	req := domain.AuditVerificationRequest{Source: "aero-id", Partition: "p", Limit: 2}
	for range 2 {
		if _, err := svc.VerifyPage(ctx, req); err != nil {
			t.Fatal(err)
		}
	}
	if len(audit.facts) != 2 || audit.facts[0].ID == audit.facts[1].ID {
		t.Fatal("GET replay deduplicated")
	}
	if audit.facts[0].EventID != (domain.ID{}) || audit.facts[1].EventID != (domain.ID{}) {
		t.Fatal("read executions must not reuse a source-event dedup key")
	}
	if reader.scope != (domain.AuditVerificationScope{Tenant: "tenant", Actor: "actor", Client: "console", Issuer: "issuer"}) {
		t.Fatalf("scope: %+v", reader.scope)
	}
	fact := buildAuditFact(ctx, audit.inputs[0])
	if fact.RequestID != "request" || fact.TraceID != "trace" || fact.ID.String() == fact.RequestID || fact.Payload["page_limit"] != 2 {
		t.Fatalf("fact: %+v", fact)
	}
	if _, exists := fact.Payload["target"]; !exists {
		t.Fatal("redaction dropped endpoint metadata")
	}
	encoded, err := json.Marshal(fact.Payload)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "not-recorded") {
		t.Fatal("cursor recorded")
	}
	permission.allow = false
	if page, err := svc.VerifyPage(ctx, domain.AuditVerificationRequest{Cursor: "opaque"}); page != nil || auditVerificationAppCode(t, err) != "auth.forbidden" {
		t.Fatalf("revocation: %+v %v", page, err)
	}
	if reader.calls != 2 || len(audit.inputs) != 2 {
		t.Fatal("revoked request read/audited page")
	}
	permission.err = errors.New("dependency SQL secret")
	if _, err := svc.VerifyPage(ctx, req); auditVerificationAppCode(t, err) != "audit.authorization_unavailable" {
		t.Fatal(err)
	}
}

func TestAuditVerificationServiceFailuresFailClosed(t *testing.T) {
	for _, readErr := range []error{nil, repository.ErrAuditVerificationCursor, repository.ErrAuditVerificationIntegrity, repository.ErrAuditVerificationBudget, errors.New("SELECT secret_url")} {
		reader := &auditVerificationReaderFake{page: &domain.AuditVerificationPage{Status: "empty", Empty: true, Complete: true}, err: readErr}
		audit := &auditVerificationAuditFake{}
		permission := &auditVerificationPermissionFake{allow: true}
		svc, err := NewAuditVerificationService(reader, audit, permission)
		if err != nil {
			t.Fatal(err)
		}
		page, err := svc.VerifyPage(auditVerificationContext(t), domain.AuditVerificationRequest{Source: "s", Partition: "p"})
		if readErr != nil && (page != nil || err == nil || strings.Contains(err.Error(), "secret_url")) {
			t.Fatalf("error leak: %+v %v", page, err)
		}
		if len(audit.inputs) != 1 {
			t.Fatal("missing failure/page audit")
		}
		audit.err = errors.New("append failed")
		if page, err := svc.VerifyPage(auditVerificationContext(t), domain.AuditVerificationRequest{Source: "s", Partition: "p"}); page != nil || auditVerificationAppCode(t, err) != "audit.ingest_failed" {
			t.Fatalf("audit failure: %+v %v", page, err)
		}
	}
}

func TestAuditVerificationServiceIdentityAndConstructor(t *testing.T) {
	reader := &auditVerificationReaderFake{}
	audit := &auditVerificationAuditFake{}
	permission := &auditVerificationPermissionFake{allow: true}
	for _, deps := range []struct {
		r repository.AuditVerificationRepository
		a AuditLedgerService
		p PermissionChecker
	}{
		{nil, audit, permission}, {reader, nil, permission}, {reader, audit, nil}, {(*auditVerificationReaderFake)(nil), audit, permission},
	} {
		if _, err := NewAuditVerificationService(deps.r, deps.a, deps.p); err == nil {
			t.Fatal("nil dependency accepted")
		}
	}
	svc, err := NewAuditVerificationService(reader, audit, permission)
	if err != nil {
		t.Fatal(err)
	}
	for _, mutate := range []func(*domain.TokenIdentity){
		func(i *domain.TokenIdentity) { i.Verified = false }, func(i *domain.TokenIdentity) { i.ClientID = "" }, func(i *domain.TokenIdentity) { i.Issuer = "" },
		func(i *domain.TokenIdentity) { i.TenantID = "" }, func(i *domain.TokenIdentity) { i.Subject = "" }, func(i *domain.TokenIdentity) { i.TenantID = " tenant" },
	} {
		identity := &domain.TokenIdentity{Verified: true, UID: "actor", Subject: "subject", TenantID: "tenant", ClientID: "console", Issuer: "issuer"}
		mutate(identity)
		if _, err := svc.VerifyPage(WithIdentity(t.Context(), identity), domain.AuditVerificationRequest{Source: "s", Partition: "p"}); err == nil {
			t.Fatal("incomplete identity accepted")
		}
	}
	for _, ctx := range []context.Context{WithActor(t.Context(), "actor"), WithActor(auditVerificationContext(t), "other")} {
		if _, err := svc.VerifyPage(ctx, domain.AuditVerificationRequest{Source: "s", Partition: "p"}); err == nil {
			t.Fatal("UID-only/mismatched actor accepted")
		}
	}
	if reader.calls != 0 {
		t.Fatal("identity failure accessed repository")
	}
}

func TestAuditVerificationServiceWorkflowDeadline(t *testing.T) {
	for _, early := range []bool{false, true} {
		ctx := auditVerificationContext(t)
		upper := time.Now().Add(5 * time.Second)
		if early {
			upper = time.Now().Add(time.Second)
			var cancel context.CancelFunc
			ctx, cancel = context.WithDeadline(ctx, upper)
			defer cancel()
		}
		permission := &auditVerificationPermissionFake{allow: true}
		reader := &auditVerificationReaderFake{page: &domain.AuditVerificationPage{Status: "verified", Complete: true, Verified: true}}
		audit := &auditVerificationAuditFake{}
		svc, err := NewAuditVerificationService(reader, audit, permission)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := svc.VerifyPage(ctx, domain.AuditVerificationRequest{Source: "s", Partition: "p"}); err != nil {
			t.Fatal(err)
		}
		first, ok := permission.ctx.Deadline()
		if !ok || first.After(upper.Add(100*time.Millisecond)) || (early && !first.Equal(upper)) {
			t.Fatalf("authorization has no bounded/earlier workflow: %v early=%v", first, early)
		}
		for _, downstream := range []context.Context{reader.ctx, audit.ctx} {
			deadline, ok := downstream.Deadline()
			if !ok || !deadline.Equal(first) {
				t.Fatalf("deadline renewed between dependencies: %v != %v", deadline, first)
			}
		}
	}
}

func TestAuditVerificationServiceExpiredDependenciesFailClosed(t *testing.T) {
	for _, stage := range []string{"permission", "read", "audit"} {
		t.Run(stage, func(t *testing.T) {
			ctx, cancel := context.WithCancel(auditVerificationContext(t))
			defer cancel()
			permission := &auditVerificationPermissionFake{allow: true}
			reader := &auditVerificationReaderFake{page: &domain.AuditVerificationPage{Status: "verified", Verified: true, Complete: true}}
			audit := &auditVerificationAuditFake{}
			want := "audit.ingest_failed"
			switch stage {
			case "permission":
				permission.check = func(context.Context) error { cancel(); return nil }
				want = "audit.authorization_unavailable"
			case "read":
				reader.read = func(context.Context) { cancel() }
			case "audit":
				audit.record = func(context.Context) error { cancel(); return nil }
			}
			svc, err := NewAuditVerificationService(reader, audit, permission)
			if err != nil {
				t.Fatal(err)
			}
			page, err := svc.VerifyPage(ctx, domain.AuditVerificationRequest{Source: "s", Partition: "p"})
			if page != nil || auditVerificationAppCode(t, err) != want {
				t.Fatalf("expired dependency result adopted: %+v %v", page, err)
			}
			if stage == "permission" && (reader.calls != 0 || len(audit.inputs) != 0) {
				t.Fatal("expired authorization entered page workflow")
			}
		})
	}
}

func TestAuditVerificationServiceEarlierAuditDeadline(t *testing.T) {
	permission := &auditVerificationPermissionFake{allow: true}
	reader := &auditVerificationReaderFake{page: &domain.AuditVerificationPage{Status: "verified", Verified: true}}
	audit := &auditVerificationAuditFake{record: func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }}
	svc, err := NewAuditVerificationService(reader, audit, permission)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(auditVerificationContext(t), 20*time.Millisecond)
	defer cancel()
	started := time.Now()
	page, err := svc.VerifyPage(ctx, domain.AuditVerificationRequest{Source: "s", Partition: "p"})
	if page != nil || auditVerificationAppCode(t, err) != "audit.ingest_failed" || time.Since(started) > time.Second {
		t.Fatalf("earlier caller audit deadline lost: %+v %v", page, err)
	}
}

func TestAuditVerificationInputBounds(t *testing.T) {
	for _, req := range []domain.AuditVerificationRequest{
		{}, {Source: "aero-id", Partition: " p"}, {Source: " aero-id", Partition: "p"}, {Source: "aero-id", Partition: "p\x00"},
		{Source: strings.Repeat("x", 129), Partition: "p"}, {Source: "s", Partition: strings.Repeat("p", 257)},
		{Source: "s", Partition: "p", Limit: 101}, {Source: "s", Partition: "p", Limit: -1}, {Cursor: "x", Source: "s"}, {Cursor: strings.Repeat("x", 8193)},
	} {
		if req.Valid() {
			t.Fatalf("accepted: %+v", req)
		}
	}
}
