package app

import (
	"database/sql"
	"fmt"

	"github.com/aero/aero-id/internal/config"
	"github.com/aero/aero-id/internal/pkg/db"
	"gorm.io/gorm"
)

type applicationDatabases struct {
	gormDB   *gorm.DB
	normal   *sql.DB
	reserved *sql.DB
}

func (d applicationDatabases) probes() *sql.DB {
	if d.reserved != nil {
		return d.reserved
	}
	return d.normal
}

func openApplicationDatabases(cfg config.DatabaseConfig, open func(db.Options) (*gorm.DB, *sql.DB, error)) (applicationDatabases, error) {
	normalLimit, probeLimit, err := cfg.PoolOpenLimits()
	if err != nil {
		return applicationDatabases{}, err
	}
	options := db.Options{DSN: cfg.DSN(), MaxOpenConns: normalLimit, MaxIdleConns: cfg.MaxIdleConns,
		ConnMaxLifetime: cfg.ConnMaxLifetime, LogLevel: cfg.LogLevel}
	gormDB, normal, err := open(options)
	if err != nil {
		return applicationDatabases{}, fmt.Errorf("open db: %w", err)
	}
	pools := applicationDatabases{gormDB: gormDB, normal: normal}
	if probeLimit == 0 {
		return pools, nil
	}
	options.MaxOpenConns = probeLimit
	options.MaxIdleConns = 1
	_, pools.reserved, err = open(options)
	if err != nil {
		_ = normal.Close()
		return applicationDatabases{}, fmt.Errorf("open database health pool: %w", err)
	}
	return pools, nil
}

func openDatabasePool(options db.Options) (*gorm.DB, *sql.DB, error) {
	gormDB, err := db.Open(options)
	if err != nil {
		return nil, nil, err
	}
	sqlDB, err := gormDB.DB()
	if err != nil {
		return nil, nil, fmt.Errorf("sql db handle: %w", err)
	}
	return gormDB, sqlDB, nil
}
