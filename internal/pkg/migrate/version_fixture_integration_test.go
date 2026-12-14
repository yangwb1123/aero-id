//go:build integration

package migrate_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/aero/aero-id/internal/pkg/migrate"
	"github.com/aero/aero-id/internal/repository/testpg"
)

// Only ship the version range under test to this fixture. Later migrations
// should not change the target of a guarded Up or Down test.
func migrationFixtureThrough(t *testing.T, version uint64) string {
	t.Helper()
	root := filepath.Join(testpg.RepoRoot(t), "migrations")
	migrations, err := migrate.Discover(root)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for _, m := range migrations {
		if m.Version > version {
			break
		}
		for _, file := range []string{m.UpFile, m.DownFile} {
			contents, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, filepath.Base(file)), contents, 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	return dir
}
