package config

import (
	"fmt"
	"strings"
	"testing"

	"github.com/aero/aero-id/internal/pkg/db"
)

func TestDatabaseHealthReservationLoadsAndKeepsNormalCapacity(t *testing.T) {
	t.Setenv("AERO_ID_DATABASE_HEALTH_MAX_OPEN_CONNS", "")
	t.Setenv("AERO_ID_DATABASE_MAX_OPEN_CONNS", "")
	for _, tc := range []struct {
		name                      string
		total, reserved, wantMain int
		wantError                 string
	}{
		{"legacy default", 0, 0, 0, ""},
		{"explicit total", 6, 2, 4, ""},
		{"bounded default total", 0, 1, db.DefaultMaxOpenConns - 1, ""},
		{"reserve all", 6, 6, 0, "database.health_max_open_conns must leave at least one normal connection"},
		{"reserve beyond default", 0, db.DefaultMaxOpenConns + 1, 0, "database.health_max_open_conns must leave at least one normal connection"},
		{"negative reservation", 6, -1, 0, "database.health_max_open_conns must not be negative"},
		{"negative total with reservation", -1, 1, 0, "database.max_open_conns must not be negative"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			content := strings.Replace(sample, "max_open_conns: 10",
				fmt.Sprintf("max_open_conns: %d\n  health_max_open_conns: %d", tc.total, tc.reserved), 1)
			cfg, err := Load(writeTemp(t, content))
			if tc.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantError) {
					t.Fatalf("Load = %v, want %s", err, tc.wantError)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			normal, health, err := cfg.Database.PoolOpenLimits()
			if err != nil || normal != tc.wantMain || health != tc.reserved || cfg.Database.MaxOpenConns != tc.total {
				t.Fatalf("pool limits = %d/%d, configured total %d, error %v", normal, health, cfg.Database.MaxOpenConns, err)
			}
		})
	}
}

func TestDatabaseHealthReservationBindsEnvironmentWithoutYAMLKey(t *testing.T) {
	t.Setenv("AERO_ID_DATABASE_MAX_OPEN_CONNS", "")
	t.Setenv("AERO_ID_DATABASE_HEALTH_MAX_OPEN_CONNS", "2")
	path := writeTemp(t, sample)
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Database.HealthMaxOpenConns != 2 {
		t.Fatalf("health reservation = %d, want 2", cfg.Database.HealthMaxOpenConns)
	}
	t.Setenv("AERO_ID_DATABASE_HEALTH_MAX_OPEN_CONNS", "10")
	if _, err := Load(path); err == nil || !strings.Contains(err.Error(), "database.health_max_open_conns") {
		t.Fatalf("environment bypassed capacity validation: %v", err)
	}
}
