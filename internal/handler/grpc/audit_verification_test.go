package grpc

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"go.uber.org/zap"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	grpclib "google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	"github.com/aero/aero-id/internal/domain"
	"github.com/aero/aero-id/internal/handler/grpc/aeropb"
	"github.com/aero/aero-id/internal/middleware"
	"github.com/aero/aero-id/internal/repository"
	"github.com/aero/aero-id/internal/service"
)

type auditVerificationGRPCIdentity struct{}

func (auditVerificationGRPCIdentity) ValidateToken(context.Context, string) (string, error) {
	return "actor", nil
}
func (auditVerificationGRPCIdentity) ValidateControlPlaneIdentity(context.Context, string) (*domain.TokenIdentity, error) {
	return &domain.TokenIdentity{Verified: true, UID: "actor", Subject: "subject", TenantID: "tenant", ClientID: "console", Issuer: "issuer"}, nil
}

type auditVerificationGRPCPermission struct {
	allow    bool
	calls    int
	err      error
	contexts []context.Context
}

func (p *auditVerificationGRPCPermission) HasPermission(ctx context.Context, actor, perm string) (bool, error) {
	p.calls++
	p.contexts = append(p.contexts, ctx)
	return p.allow && actor == "actor" && perm == domain.PermAuditRead, p.err
}

type auditVerificationGRPCReader struct {
	err   error
	calls int
}

func (r *auditVerificationGRPCReader) VerifyPage(_ context.Context, scope domain.AuditVerificationScope, req domain.AuditVerificationRequest) (*domain.AuditVerificationPage, error) {
	r.calls++
	if scope.Tenant != "tenant" {
		return nil, errors.New("wrong scope")
	}
	return &domain.AuditVerificationPage{Source: req.Source, Partition: "tenant:p", Head: domain.AuditVerificationHead{ChainSequence: 9007199254740993}, VerifiedCount: 9007199254740993, Status: "in_progress"}, r.err
}

type auditVerificationGRPCAudit struct {
	service.AuditLedgerService
	err   error
	calls int
}

func (a *auditVerificationGRPCAudit) Record(context.Context, service.AuditFactInput) error {
	a.calls++
	return a.err
}

type auditVerificationGRPCServiceSpy struct {
	service.AuditVerificationService
	calls int
}

func (s *auditVerificationGRPCServiceSpy) VerifyPage(ctx context.Context, req domain.AuditVerificationRequest) (*domain.AuditVerificationPage, error) {
	s.calls++
	return s.AuditVerificationService.VerifyPage(ctx, req)
}

func auditVerificationGRPCClient(t *testing.T, permission middleware.PermissionChecker, verification service.AuditVerificationService) aeropb.AuditLedgerServiceClient {
	t.Helper()
	server := NewServerWithOptions(auditVerificationGRPCIdentity{}, zap.NewNop(), nil, []ServerOption{WithPermissionChecker(permission)}, NewAuditLedgerServerWithVerification(nil, verification))
	listener := bufconn.Listen(1024 * 1024)
	t.Cleanup(func() { server.Stop(); _ = listener.Close() })
	go func() { _ = server.Serve(listener) }()
	conn, err := grpclib.NewClient("passthrough:///audit-verification-regression", grpclib.WithTransportCredentials(insecure.NewCredentials()), grpclib.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return listener.DialContext(ctx) }))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return aeropb.NewAuditLedgerServiceClient(conn)
}

func TestAuditVerificationGRPCPermissionDependencyUnavailable(t *testing.T) {
	reader := &auditVerificationGRPCReader{}
	audit := &auditVerificationGRPCAudit{}
	permission := &auditVerificationGRPCPermission{allow: true, err: errors.New("SELECT secret_password FROM private_endpoint")}
	svc, err := service.NewAuditVerificationService(reader, audit, permission)
	if err != nil {
		t.Fatal(err)
	}
	spy := &auditVerificationGRPCServiceSpy{AuditVerificationService: svc}
	client := auditVerificationGRPCClient(t, permission, spy)
	ctx := metadata.NewOutgoingContext(t.Context(), metadata.Pairs("authorization", "Bearer fixture"))
	if _, ok := ctx.Deadline(); ok {
		t.Fatal("regression must not supply a caller deadline")
	}
	if _, err := client.ListAuditFacts(ctx, &aeropb.ListAuditFactsRequest{}); status.Code(err) != codes.Internal {
		t.Fatalf("legacy RPC changed: %v", err)
	}
	page, err := client.VerifyAuditChainPage(ctx, &aeropb.VerifyAuditChainPageRequest{Source: "aero-id", Partition: "p"})
	if page != nil || status.Code(err) != codes.Unavailable {
		t.Fatalf("permission dependency: %+v %v", page, err)
	}
	st := status.Convert(err)
	found := false
	for _, detail := range st.Details() {
		if info, ok := detail.(*errdetails.ErrorInfo); ok && info.Reason == "audit.authorization_unavailable" {
			found = true
		}
	}
	if !found {
		t.Fatalf("shared AppError detail missing: %v", err)
	}
	for _, sensitive := range []string{"SELECT", "secret_password", "private_endpoint"} {
		if strings.Contains(st.String(), sensitive) {
			t.Fatalf("dependency leaked: %v", err)
		}
	}
	if spy.calls != 0 || reader.calls != 0 || audit.calls != 0 || permission.calls != 2 {
		t.Fatalf("coarse RBAC bypassed: service=%d repo=%d audit=%d checker=%d", spy.calls, reader.calls, audit.calls, permission.calls)
	}
}

func TestAuditVerificationGRPCWorkflowDeadline(t *testing.T) {
	permission := &auditVerificationGRPCPermission{allow: true}
	svc, err := service.NewAuditVerificationService(&auditVerificationGRPCReader{}, &auditVerificationGRPCAudit{}, permission)
	if err != nil {
		t.Fatal(err)
	}
	client := auditVerificationGRPCClient(t, permission, svc)
	ctx := metadata.NewOutgoingContext(t.Context(), metadata.Pairs("authorization", "Bearer fixture"))
	if _, ok := ctx.Deadline(); ok {
		t.Fatal("no caller deadline expected")
	}
	started := time.Now()
	if _, err := client.VerifyAuditChainPage(ctx, &aeropb.VerifyAuditChainPageRequest{Source: "aero-id", Partition: "p"}); err != nil {
		t.Fatal(err)
	}
	if len(permission.contexts) != 2 {
		t.Fatal("both current permission checks required")
	}
	first, ok := permission.contexts[0].Deadline()
	if !ok || first.After(started.Add(5100*time.Millisecond)) {
		t.Fatalf("transport has no server budget: %v", first)
	}
	second, ok := permission.contexts[1].Deadline()
	if !ok || !second.Equal(first) {
		t.Fatalf("service renewed workflow: %v != %v", second, first)
	}
}

func TestAuditVerificationGRPCTypedTransport(t *testing.T) {
	reader := &auditVerificationGRPCReader{}
	audit := &auditVerificationGRPCAudit{}
	permission := &auditVerificationGRPCPermission{allow: true}
	svc, err := service.NewAuditVerificationService(reader, audit, permission)
	if err != nil {
		t.Fatal(err)
	}
	server := NewServerWithOptions(auditVerificationGRPCIdentity{}, zap.NewNop(), nil, []ServerOption{WithPermissionChecker(permission)}, NewAuditLedgerServerWithVerification(nil, svc))
	listener := bufconn.Listen(1024 * 1024)
	defer listener.Close()
	defer server.Stop()
	go func() {
		if err := server.Serve(listener); err != nil {
			t.Logf("server stopped: %v", err)
		}
	}()
	conn, err := grpclib.NewClient("passthrough:///audit-verification", grpclib.WithTransportCredentials(insecure.NewCredentials()), grpclib.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return listener.DialContext(ctx) }))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	client := aeropb.NewAuditLedgerServiceClient(conn)
	ctx, cancel := context.WithTimeout(metadata.NewOutgoingContext(t.Context(), metadata.Pairs("authorization", "Bearer fixture")), 5*time.Second)
	defer cancel()
	req := &aeropb.VerifyAuditChainPageRequest{Source: "aero-id", Partition: "p", Limit: 50}
	page, err := client.VerifyAuditChainPage(ctx, req)
	if err != nil || page.GetHead().GetChainSequence() != 9007199254740993 || page.GetVerifiedCount() != 9007199254740993 || page.GetVerified() {
		t.Fatalf("typed page: %+v %v", page, err)
	}
	if permission.calls != 2 || audit.calls != 1 {
		t.Fatalf("RBAC/audit: %d/%d", permission.calls, audit.calls)
	}
	reader.err = repository.ErrAuditVerificationIntegrity
	if _, err := client.VerifyAuditChainPage(ctx, req); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("integrity: %v", err)
	}
	reader.err = repository.ErrAuditVerificationCursor
	if _, err := client.VerifyAuditChainPage(ctx, req); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("cursor: %v", err)
	}
	reader.err = repository.ErrAuditVerificationBudget
	if _, err := client.VerifyAuditChainPage(ctx, req); status.Code(err) != codes.ResourceExhausted {
		t.Fatalf("budget: %v", err)
	}
	reader.err = nil
	audit.err = errors.New("append failure")
	if _, err := client.VerifyAuditChainPage(ctx, req); status.Code(err) != codes.Unavailable {
		t.Fatalf("audit: %v", err)
	}
	permission.allow = false
	if _, err := client.VerifyAuditChainPage(ctx, req); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("revoked: %v", err)
	}
}

func TestAuditVerificationGRPCValidationAndUIDOnly(t *testing.T) {
	server := NewAuditLedgerServerWithVerification(nil, nil)
	unknown := &aeropb.VerifyAuditChainPageRequest{Source: "aero-id", Partition: "p"}
	unknown.ProtoReflect().SetUnknown([]byte{0xf8, 0x07, 0x01})
	for _, req := range []*aeropb.VerifyAuditChainPageRequest{nil, {}, unknown, {Source: "aero-id", Partition: "p", Limit: -1}, {Source: "aero-id", Partition: "p", Limit: 101}} {
		if _, err := server.VerifyAuditChainPage(t.Context(), req); status.Code(err) != codes.InvalidArgument {
			t.Fatalf("bad input: %v", err)
		}
	}
	called := false
	ctx := metadata.NewIncomingContext(t.Context(), metadata.Pairs("authorization", "Bearer fixture"))
	if _, err := AuthInterceptor(fakeValidator{uid: "actor"})(ctx, nil, &grpclib.UnaryServerInfo{FullMethod: auditVerificationRPC}, func(context.Context, any) (any, error) { called = true; return nil, nil }); status.Code(err) != codes.Unauthenticated || called {
		t.Fatalf("UID-only: %v called=%v", err, called)
	}
	if perm, ok := requiredPermForMethod(auditVerificationRPC); !ok || perm != domain.PermAuditRead {
		t.Fatal("missing independent transport RBAC")
	}
}

func TestAuditVerificationGRPCNilTransportPermission(t *testing.T) {
	for _, checker := range []middleware.PermissionChecker{nil, (*auditVerificationGRPCPermission)(nil)} {
		called := false
		_, err := auditVerificationPermissionAvailability(checker)(t.Context(), nil, &grpclib.UnaryServerInfo{FullMethod: auditVerificationRPC}, func(context.Context, any) (any, error) { called = true; return nil, nil })
		if status.Code(err) != codes.Unavailable || called {
			t.Fatalf("nil permission granted: %v called=%v", err, called)
		}
	}
}
