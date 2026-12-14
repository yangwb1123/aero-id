package config

import (
	"fmt"

	"github.com/aero/aero-id/internal/pkg/db"
)

// PoolOpenLimits reserves health connections from the existing database cap.
// With no reservation the returned normal setting retains its original value,
// so the regular database builder keeps applying its usual defaults.
func (d DatabaseConfig) PoolOpenLimits() (normal, health int, err error) {
	if d.HealthMaxOpenConns < 0 {
		return 0, 0, fmt.Errorf("database.health_max_open_conns must not be negative")
	}
	if d.HealthMaxOpenConns == 0 {
		return d.MaxOpenConns, 0, nil
	}
	if d.MaxOpenConns < 0 {
		return 0, 0, fmt.Errorf("database.max_open_conns must not be negative")
	}
	total := d.MaxOpenConns
	if total == 0 {
		total = db.DefaultMaxOpenConns
	}
	if d.HealthMaxOpenConns >= total {
		return 0, 0, fmt.Errorf("database.health_max_open_conns must leave at least one normal connection in max_open_conns (%d)", total)
	}
	return total - d.HealthMaxOpenConns, d.HealthMaxOpenConns, nil
}
