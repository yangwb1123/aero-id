package app

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"strings"
	"testing"
	"time"

	"go.uber.org/zap"
	"gorm.io/gorm"

	"github.com/aero/aero-id/internal/config"
	"github.com/aero/aero-id/internal/pkg/db"
)

var errDatabasePoolTestConnect = errors.New("test connector does not create backend sessions")

type databasePoolTestConnector struct{}

func (databasePoolTestConnector) Connect(context.Context) (driver.Conn, error) {
	return nil, errDatabasePoolTestConnect
}

func (databasePoolTestConnector) Driver() driver.Driver { return nil }

func TestApplicationDatabaseProbesShareTheDefaultPool(t *testing.T) {
	var options []db.Options
	open := func(opts db.Options) (*gorm.DB, *sql.DB, error) {
		options = append(options, opts)
		return nil, sql.OpenDB(databasePoolTestConnector{}), nil
	}
	settings := config.DatabaseConfig{MaxIdleConns: 3, ConnMaxLifetime: time.Minute}
	pools, err := openApplicationDatabases(settings, open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pools.normal.Close() })
	if len(options) != 1 || options[0].MaxOpenConns != 0 || options[0].MaxIdleConns != 3 || pools.reserved != nil || pools.probes() != pools.normal {
		t.Fatal("disabled reservation changed the existing normal and probe pool")
	}
}

func TestApplicationDatabaseProbePoolPartitionsCapacityAndCloses(t *testing.T) {
	var options []db.Options
	open := func(opts db.Options) (*gorm.DB, *sql.DB, error) {
		options = append(options, opts)
		return nil, sql.OpenDB(databasePoolTestConnector{}), nil
	}
	settings := config.DatabaseConfig{MaxOpenConns: 4, MaxIdleConns: 2, HealthMaxOpenConns: 1, ConnMaxLifetime: time.Minute}
	pools, err := openApplicationDatabases(settings, open)
	if err != nil {
		t.Fatal(err)
	}
	application := &App{cfg: &config.Config{}, log: zap.NewNop(), sqlDB: pools.normal, healthSQLDB: pools.reserved}
	t.Cleanup(application.Close)
	if len(options) != 2 || options[0].MaxOpenConns != 3 || options[0].MaxIdleConns != 2 || options[1].MaxOpenConns != 1 || options[1].MaxIdleConns != 1 ||
		options[0].DSN != options[1].DSN || options[0].ConnMaxLifetime != options[1].ConnMaxLifetime ||
		pools.reserved == pools.normal || pools.probes() != pools.reserved {
		t.Fatal("expected distinct normal/probe pools with one shared limit and connection profile")
	}
	application.Close()
	application.Close()
	assertApplicationDatabasePoolClosed(t, pools.normal)
	assertApplicationDatabasePoolClosed(t, pools.reserved)
}

func TestApplicationDatabaseProbeOpenFailureClosesNormalPool(t *testing.T) {
	primary := sql.OpenDB(databasePoolTestConnector{})
	t.Cleanup(func() { _ = primary.Close() })
	wantErr := errors.New("cannot open the reserve")
	open := func(opts db.Options) (*gorm.DB, *sql.DB, error) {
		if opts.MaxOpenConns == 1 {
			return nil, nil, wantErr
		}
		return nil, primary, nil
	}
	settings := config.DatabaseConfig{MaxOpenConns: 4, HealthMaxOpenConns: 1}
	pools, err := openApplicationDatabases(settings, open)
	if !errors.Is(err, wantErr) || pools.normal != nil || pools.reserved != nil {
		t.Fatalf("failed health pool construction returned resources: %v", err)
	}
	assertApplicationDatabasePoolClosed(t, primary)
}

func assertApplicationDatabasePoolClosed(t *testing.T, pool *sql.DB) {
	t.Helper()
	if err := pool.PingContext(t.Context()); err == nil || !strings.Contains(err.Error(), "database is closed") {
		t.Fatalf("database pool remains usable after close: %v", err)
	}
}
