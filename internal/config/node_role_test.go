package config

import (
	"strings"
	"testing"
)

func TestResolveNodeRole(t *testing.T) {
	shared := S3StorageConfig{Region: "us-east-1", Bucket: "shared-artifacts"}
	for _, tc := range []struct {
		name        string
		role        NodeRole
		storage     StorageConfig
		autoMigrate bool
		want        NodeRole
		wantError   string
	}{
		{name: "zero value", want: NodeRoleCombined},
		{name: "combined permits local auto migration", role: NodeRoleCombined, autoMigrate: true, want: NodeRoleCombined},
		{name: "worker with shared storage", role: NodeRoleWorker, storage: StorageConfig{Type: "s3", S3: shared}, want: NodeRoleWorker},
		{name: "worker rejects local", role: NodeRoleWorker, storage: StorageConfig{Type: "local"}, wantError: "shared storage.type=s3"},
		{name: "api rejects incomplete s3", role: NodeRoleAPI, storage: StorageConfig{Type: "s3"}, wantError: "storage.s3.region"},
		{name: "api rejects auto migration", role: NodeRoleAPI, storage: StorageConfig{Type: "s3", S3: shared}, autoMigrate: true, wantError: "database.auto_migrate=false"},
		{name: "rejects casing and padding", role: " API ", wantError: "app.node_role"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := Config{App: AppConfig{NodeRole: tc.role}, Storage: tc.storage, Database: DatabaseConfig{AutoMigrate: tc.autoMigrate}}
			got, err := cfg.ResolveNodeRole()
			wantConfigErr(t, err, tc.wantError)
			if got != tc.want || cfg.App.NodeRole != tc.role {
				t.Fatalf("ResolveNodeRole() = %q, configured role = %q, want %q and %q", got, cfg.App.NodeRole, tc.want, tc.role)
			}
		})
	}
}

func TestLoadNodeRole(t *testing.T) {
	shared := strings.Replace(sample, `  type: local
  local: {root: /tmp/files, public_base_url: "http://x"}`, `  type: s3
  s3: {region: us-east-1, bucket: shared-artifacts}`, 1)
	for _, tc := range []struct {
		name, content, fileRole, envRole, migrateEnv string
		want                                         NodeRole
		wantError                                    string
	}{
		{name: "omitted", content: sample, want: NodeRoleCombined},
		{name: "empty", content: sample, fileRole: `""`, want: NodeRoleCombined},
		{name: "yaml api", content: shared, fileRole: "api", want: NodeRoleAPI},
		{name: "worker environment without yaml key", content: shared, envRole: "worker", want: NodeRoleWorker},
		{name: "environment overrides role", content: sample, fileRole: "worker", envRole: "combined", want: NodeRoleCombined},
		{name: "rejects invalid environment", content: shared, envRole: "invalid", wantError: "app.node_role"},
		{name: "rejects split using local storage", content: sample, fileRole: "worker", wantError: "shared storage.type=s3"},
		{name: "rejects auto migrate from environment", content: shared, fileRole: "api", migrateEnv: "true", wantError: "database.auto_migrate=false"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("AERO_ID_APP_NODE_ROLE", tc.envRole)
			t.Setenv("AERO_ID_DATABASE_AUTO_MIGRATE", tc.migrateEnv)
			content := tc.content
			if tc.fileRole != "" {
				content = strings.Replace(content, "version: 0.0.1}", "version: 0.0.1, node_role: "+tc.fileRole+"}", 1)
			}
			content = strings.Replace(content, "database:\n", "database:\n  auto_migrate: false\n", 1)
			cfg, err := Load(writeTemp(t, content))
			wantConfigErr(t, err, tc.wantError)
			if tc.wantError == "" && cfg.App.NodeRole != tc.want {
				t.Fatalf("loaded node role = %q, want %q", cfg.App.NodeRole, tc.want)
			}
		})
	}
}
