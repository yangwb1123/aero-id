//go:build integration

package app

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"go.uber.org/zap"
	"gorm.io/gorm"
)

func TestAppHealthDatabaseReservationPostgres(t *testing.T) {
	cfg, fixture := bootConfigFromShippedFile(t)
	cfg.Database.MaxOpenConns = 2
	cfg.Database.HealthMaxOpenConns = 1
	cfg.SSO.Endpoint = "127.0.0.1:1"
	cfg.SSO.ReadinessCritical = false
	application, err := New(t.Context(), cfg, zap.NewNop())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(application.Close)
	normal, reserved := application.sqlDB, application.healthSQLDB
	if reserved == nil || reserved == normal || normal.Stats().MaxOpenConnections != 1 || reserved.Stats().MaxOpenConnections != 1 {
		t.Fatal("application did not partition its two configured database connections")
	}

	startCtx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	held, err := normal.Conn(startCtx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = held.Close() }()
	var normalPID, reservedPID int
	if err := held.QueryRowContext(startCtx, `SELECT pg_backend_pid()`).Scan(&normalPID); err != nil {
		t.Fatal(err)
	}
	queueCtx, cancelQueue := context.WithTimeout(t.Context(), 100*time.Millisecond)
	err = normal.PingContext(queueCtx)
	cancelQueue()
	if !errors.Is(err, context.DeadlineExceeded) || normal.Stats().InUse != 1 || normal.Stats().WaitCount == 0 {
		t.Fatalf("normal pool was not saturated: %+v, %v", normal.Stats(), err)
	}

	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/readyz", nil).WithContext(startCtx)
	application.httpServer.Handler.ServeHTTP(response, request)
	var ready struct{ Checks map[string]string }
	if err := json.Unmarshal(response.Body.Bytes(), &ready); err != nil || response.Code != http.StatusOK || ready.Checks["database"] != "ok" {
		t.Fatalf("/readyz while the normal pool is saturated = %d %s (%v)", response.Code, response.Body, err)
	}
	if err := reserved.QueryRowContext(startCtx, `SELECT pg_backend_pid()`).Scan(&reservedPID); err != nil || normalPID == reservedPID {
		t.Fatalf("health traffic shared a normal PostgreSQL session: %v", err)
	}
	if err := held.Close(); err != nil {
		t.Fatal(err)
	}
	application.Close()
	assertApplicationDatabasePoolClosed(t, normal)
	assertApplicationDatabasePoolClosed(t, reserved)
	assertApplicationDatabaseSessionsClosed(t, fixture, normalPID, reservedPID)
}

func assertApplicationDatabaseSessionsClosed(t *testing.T, fixture *gorm.DB, normalPID, reservedPID int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for {
		var sessions int
		if err := fixture.WithContext(ctx).Raw(`SELECT count(*) FROM pg_stat_activity WHERE pid IN (?, ?)`, normalPID, reservedPID).Scan(&sessions).Error; err != nil {
			t.Fatal(err)
		}
		if sessions == 0 {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("owned normal/health PostgreSQL sessions still open after Close: %d", sessions)
		case <-tick.C:
		}
	}
}
