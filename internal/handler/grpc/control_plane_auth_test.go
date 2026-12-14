package grpc

import (
	"context"
	"testing"

	"github.com/aero/aero-id/internal/domain"
	"github.com/aero/aero-id/internal/handler/grpc/aeropb"
	"github.com/aero/aero-id/internal/service"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

type grpcClaimsValidator struct{}

func (grpcClaimsValidator) ValidateToken(context.Context, string) (string, error) { return "uid", nil }
func (grpcClaimsValidator) ValidateControlPlaneIdentity(context.Context, string) (*domain.TokenIdentity, error) {
	return &domain.TokenIdentity{Verified: true, UID: "uid", Issuer: "issuer", Subject: "subject", TenantID: "tenant", ClientID: "client"}, nil
}

func TestAuthInterceptorControlPlaneMethodsRejectUIDOnlyValidators(t *testing.T) {
	methods := []string{
		"/aero_id.v1.AccountService/GetMe",
		"/aero_id.v1.AggregationService/GetMeOverview",
		"/aero_id.v1.SourceIngestService/IngestEvents",
	}
	for _, method := range methods {
		t.Run(method, func(t *testing.T) {
			called := false
			ctx := metadata.NewIncomingContext(context.Background(), metadata.Pairs("authorization", "Bearer token"))
			_, err := AuthInterceptor(fakeValidator{uid: "uid"})(ctx, nil,
				&grpc.UnaryServerInfo{FullMethod: method}, func(context.Context, any) (any, error) {
					called = true
					return nil, nil
				})
			if status.Code(err) != codes.Unauthenticated || called {
				t.Fatalf("code=%v called=%v, want unauthenticated and no handler call", status.Code(err), called)
			}
		})
	}
}

func TestAuthInterceptorControlPlaneMethodsInjectCompleteIdentity(t *testing.T) {
	ctx := metadata.NewIncomingContext(context.Background(), metadata.Pairs("authorization", "Bearer token"))
	var got *domain.TokenIdentity
	_, err := AuthInterceptor(grpcClaimsValidator{})(ctx, nil,
		&grpc.UnaryServerInfo{FullMethod: "/aero_id.v1.AccountService/GetMe"}, func(ctx context.Context, _ any) (any, error) {
			got, _ = service.IdentityFrom(ctx)
			return nil, nil
		})
	if err != nil || got == nil || got.TenantID != "tenant" || got.ClientID != "client" {
		t.Fatalf("identity=%+v err=%v", got, err)
	}
}

type grpcIncompleteTaskValidator struct{ grpcClaimsValidator }

func (grpcIncompleteTaskValidator) ValidateControlPlaneIdentity(context.Context, string) (*domain.TokenIdentity, error) {
	return &domain.TokenIdentity{Verified: true, UID: "uid", Issuer: "issuer", Subject: "subject", TenantID: "tenant"}, nil
}

func TestTaskRPCsRequireCompleteClaims(t *testing.T) {
	methods := []string{
		aeropb.OperationService_CreateOperation_FullMethodName,
		aeropb.OperationService_GetOperation_FullMethodName,
		aeropb.OperationService_ListOperations_FullMethodName,
		aeropb.OperationService_RunOperation_FullMethodName,
		aeropb.OperationService_ReconcileOperation_FullMethodName,
		aeropb.SyncJobService_CreateSyncJob_FullMethodName,
		aeropb.SyncJobService_GetSyncJob_FullMethodName,
		aeropb.SyncJobService_ListSyncJobs_FullMethodName,
		aeropb.SyncJobService_ReconcileSyncJob_FullMethodName,
	}
	for _, method := range methods {
		t.Run(method, func(t *testing.T) {
			ctx := metadata.NewIncomingContext(context.Background(), metadata.Pairs("authorization", "Bearer token"))
			info := &grpc.UnaryServerInfo{FullMethod: method}
			for _, validator := range []TokenValidator{fakeValidator{uid: "uid"}, grpcIncompleteTaskValidator{}} {
				_, err := AuthInterceptor(validator)(ctx, nil, info, func(context.Context, any) (any, error) {
					t.Fatal("incomplete claims reached task handler")
					return nil, nil
				})
				if status.Code(err) != codes.Unauthenticated {
					t.Fatalf("code=%v, want %v", status.Code(err), codes.Unauthenticated)
				}
			}
			called := false
			_, err := AuthInterceptor(grpcClaimsValidator{})(ctx, nil, info, func(authenticated context.Context, _ any) (any, error) {
				called = true
				identity, ok := service.IdentityFrom(authenticated)
				if !ok || !identity.Verified || identity.TenantID != "tenant" || identity.ClientID != "client" {
					t.Fatalf("identity = %+v, want complete claims", identity)
				}
				return nil, nil
			})
			if !called || err != nil {
				t.Fatalf("complete claims called=%v err=%v", called, err)
			}
		})
	}
}

func TestAuthInterceptorLeavesLegacyMethodsUIDCompatible(t *testing.T) {
	ctx := metadata.NewIncomingContext(context.Background(), metadata.Pairs("authorization", "Bearer token"))
	called := false
	_, err := AuthInterceptor(fakeValidator{uid: "uid"})(ctx, nil,
		&grpc.UnaryServerInfo{FullMethod: "/aero_id.v1.MessageService/SendMessage"}, func(ctx context.Context, _ any) (any, error) {
			called = true
			_, _ = service.ActorFrom(ctx)
			return nil, nil
		})
	if err != nil || !called {
		t.Fatalf("err=%v called=%v, want legacy method to remain compatible", err, called)
	}
}

var _ TokenValidator = grpcClaimsValidator{}
var _ interface {
	ValidateControlPlaneIdentity(context.Context, string) (*domain.TokenIdentity, error)
} = grpcClaimsValidator{}
