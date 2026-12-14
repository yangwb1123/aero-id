//go:build integration

package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"go.uber.org/zap"
	grpclib "google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"gorm.io/driver/postgres"

	"github.com/aero/aero-id/internal/config"
	"github.com/aero/aero-id/internal/handler/grpc/aeropb"
	"github.com/aero/aero-id/internal/repository/testpg"
)

func TestAuditVerificationPostgresRealAppConstruction(t *testing.T) {
	db := testpg.Start(t)
	testpg.Migrate(t, db, filepath.Join(testpg.RepoRoot(t), "migrations"))
	connection, err := pgx.ParseConfig(db.Dialector.(*postgres.Dialector).DSN)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("AERO_ID_SIGNING_KEY", "verification-app-test-key-0123456789")
	t.Setenv("AERO_ID_AUDIT_LEDGER_SIGNING_KEY", "verification-app-audit-key-0123456789")
	t.Setenv("AERO_ID_AUDIT_GOVERNANCE_ENABLED", "false")
	cfg, err := config.Load(filepath.Join(testpg.RepoRoot(t), "configs", "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	cfg.Database = config.DatabaseConfig{Host: connection.Host, Port: int(connection.Port), User: connection.User, Password: connection.Password, DBName: connection.Database, SSLMode: "disable", LogLevel: "silent", MaxOpenConns: 5, MaxIdleConns: 2}
	cfg.Storage.Type = "local"
	cfg.Storage.Local.Root = t.TempDir()
	cfg.Server.HTTP.Host = "127.0.0.1"
	cfg.Server.HTTP.Port = 0
	cfg.Server.GRPC.Host = "127.0.0.1"
	cfg.Server.GRPC.Port = 0
	cfg.SSO.Endpoint = ""
	cfg.SSO.JWKSURL = "https://snaplink.example.test/.well-known/jwks.json"
	cfg.SSO.Issuer = "snaplink"
	cfg.SSO.Audience = "aero-id"
	// Construction only: no JWT, JWKS fetch, app.Run, source or storage writes.
	application, err := New(t.Context(), cfg, zap.NewNop())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { application.shutdown(); application.Close() })
	rec := httptest.NewRecorder()
	application.httpServer.Handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/audit/verify-page?source=aero-id&partition=p", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("real HTTP route missing/unprotected: %d %s", rec.Code, rec.Body.String())
	}
	found := false
	for _, method := range application.grpcServer.GetServiceInfo()["aero_id.v1.AuditLedgerService"].Methods {
		if method.Name == "VerifyAuditChainPage" {
			found = true
		}
	}
	if !found {
		t.Fatal("real app omitted RPC")
	}
	go func() {
		if err := application.grpcServer.Serve(application.grpcLis); err != nil {
			t.Logf("server stopped: %v", err)
		}
	}()
	conn, err := grpclib.NewClient(application.grpcLis.Addr().String(), grpclib.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if _, err := aeropb.NewAuditLedgerServiceClient(conn).VerifyAuditChainPage(ctx, &aeropb.VerifyAuditChainPageRequest{Source: "aero-id", Partition: "p"}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("real RPC missing/unprotected: %v", err)
	}
}
