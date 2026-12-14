//go:build integration

package migrate_test

import (
	"math"
	"strings"
	"testing"
	"time"

	"github.com/aero/aero-id/internal/pkg/idgen"
	"github.com/aero/aero-id/internal/pkg/migrate"
	"github.com/aero/aero-id/internal/repository/testpg"
	"gorm.io/gorm"
)

func TestCallbackSubscriptionDeliveryControlMigrationOnPostgres(t *testing.T) {
	db := testpg.Start(t)
	root := migrationFixtureThrough(t, migrate.MinCallbackSubscriptionDeliveryControlVersion)
	testpg.Migrate(t, db, root)
	m := migrate.New(db, root, nil)
	assertCallbackSubscriptionDeliveryControlDown(t, m)
	assertCallbackSubscriptionDeliveryControlGate(t, m, false, false, "")
	assertCallbackSubscriptionDeliveryControlGate(t, m, true, false, "000077")
	if err := m.VerifyCommandIntents(); err != nil {
		t.Fatalf("disabled subscription control changed the existing baseline: %v", err)
	}

	legacy := idgen.NewID()
	callbackSubscriptionMigrationExec(t, db, `INSERT INTO callback_subscriptions
        (id,owner_uid,tenant_id,endpoint,secret_ciphertext,enabled,verified,updated_at)
        VALUES (?,'owner','tenant','https://example.invalid/callback','fixture',false,true,'2026-12-01T00:00:00Z')`, legacy)
	before := callbackSubscriptionFilenode(t, db)
	assertCallbackSubscriptionDeliveryControlUp(t, m)
	state := callbackSubscriptionMigrationState(t, db, legacy)
	if after := callbackSubscriptionFilenode(t, db); before != after || state.Revision != 1 || state.PausedAt != nil ||
		state.Enabled || !state.Verified || !state.UpdatedAt.Equal(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("migration rewrote or changed legacy subscription: filenode=%d/%d state=%+v", before, after, state)
	}

	t.Run("schema drift fails even with writes disabled", func(t *testing.T) {
		assertCallbackSubscriptionDeliveryControlSchemaGuard(t, db, root)
	})
	t.Run("clean down preserves original subscription data", func(t *testing.T) {
		assertCallbackSubscriptionDeliveryControlDown(t, m)
		assertCallbackSubscriptionDeliveryControlGate(t, m, false, false, "")
		assertCallbackSubscriptionDeliveryControlUp(t, m)
		if got := callbackSubscriptionMigrationState(t, db, legacy); got.Revision != 1 || got.PausedAt != nil || got.Enabled || !got.Verified {
			t.Fatalf("clean down/up changed legacy subscription: %+v", got)
		}
	})
	t.Run("all writers rotate the revision and guard down", func(t *testing.T) {
		assertCallbackSubscriptionRevisionTransitions(t, db, m, legacy)
	})
}

type callbackSubscriptionFixtureState struct {
	Revision  int64      `gorm:"column:delivery_control_revision"`
	PausedAt  *time.Time `gorm:"column:delivery_paused_at"`
	Enabled   bool
	Verified  bool
	UpdatedAt time.Time
}

func callbackSubscriptionMigrationState(t *testing.T, db *gorm.DB, id idgen.ID) callbackSubscriptionFixtureState {
	t.Helper()
	var state callbackSubscriptionFixtureState
	err := db.Table("callback_subscriptions").Select("delivery_control_revision, delivery_paused_at, enabled, verified, updated_at").
		Where("id = ?", id).Take(&state).Error
	if err != nil {
		t.Fatal(err)
	}
	return state
}

func assertCallbackSubscriptionDeliveryControlUp(t *testing.T, m *migrate.Migrator) {
	t.Helper()
	versions, err := m.Up()
	if err != nil || len(versions) != 1 || versions[0] != migrate.MinCallbackSubscriptionDeliveryControlVersion {
		t.Fatalf("migration applied %v, %v", versions, err)
	}
	assertCallbackSubscriptionDeliveryControlGate(t, m, false, true, "")
	assertCallbackSubscriptionDeliveryControlGate(t, m, true, true, "")
}

func assertCallbackSubscriptionDeliveryControlDown(t *testing.T, m *migrate.Migrator) {
	t.Helper()
	versions, err := m.Down(1)
	if err != nil || len(versions) != 1 || versions[0] != migrate.MinCallbackSubscriptionDeliveryControlVersion {
		t.Fatalf("migration rolled back %v, %v", versions, err)
	}
}

func assertCallbackSubscriptionDeliveryControlGate(t *testing.T, m *migrate.Migrator, requested, enforced bool, wantError string) {
	t.Helper()
	got, err := m.VerifyCallbackSubscriptionDeliveryControl(requested)
	if got != enforced || wantError == "" && err != nil || wantError != "" && (err == nil || !strings.Contains(err.Error(), wantError)) {
		t.Fatalf("requested=%t enforced=%t err=%v, want %t/%q", requested, got, err, enforced, wantError)
	}
}

func assertCallbackSubscriptionDeliveryControlSchemaGuard(t *testing.T, db *gorm.DB, root string) {
	t.Helper()
	for _, tc := range []struct{ sql, wantError string }{
		{`DELETE FROM schema_migrations WHERE version = 77`, "without migration 000077 bookkeeping"},
		{`DELETE FROM schema_migrations WHERE version = 77; INSERT INTO schema_migrations (version,name) VALUES (78,'fixture')`, "000077"},
		{`ALTER TABLE callback_subscriptions DROP COLUMN delivery_paused_at`, "schema is incompatible"},
		{`ALTER TABLE callback_subscriptions ALTER COLUMN delivery_control_revision SET DEFAULT 2`, "schema is incompatible"},
		{`ALTER TABLE callback_subscriptions DROP CONSTRAINT ck_callback_subscription_delivery_control_revision`, "schema is incompatible"},
		{`ALTER TABLE callback_subscriptions DISABLE TRIGGER callback_subscription_delivery_control_revision_guard`, "schema is incompatible"},
		{`CREATE OR REPLACE FUNCTION public.advance_callback_subscription_delivery_control_revision() RETURNS trigger LANGUAGE plpgsql
            AS $$ BEGIN RETURN NEW; END $$`, "schema is incompatible"},
	} {
		tx := db.Begin()
		if tx.Error != nil {
			t.Fatal(tx.Error)
		}
		if err := tx.Exec(tc.sql).Error; err != nil {
			_ = tx.Rollback()
			t.Fatal(err)
		}
		got, err := migrate.New(tx, root, nil).VerifyCallbackSubscriptionDeliveryControl(false)
		if rollback := tx.Rollback().Error; rollback != nil {
			t.Fatal(rollback)
		}
		if got || err == nil || !strings.Contains(err.Error(), tc.wantError) {
			t.Fatalf("incompatible schema %q: enforced=%t err=%v, want %s", tc.sql, got, err, tc.wantError)
		}
	}
}

func assertCallbackSubscriptionRevisionTransitions(t *testing.T, db *gorm.DB, m *migrate.Migrator, id idgen.ID) {
	t.Helper()
	paused := idgen.NewID()
	callbackSubscriptionMigrationExec(t, db, `INSERT INTO callback_subscriptions
        (id,owner_uid,tenant_id,endpoint,secret_ciphertext,delivery_paused_at)
        VALUES (?,'owner','tenant','https://example.invalid/paused','fixture',clock_timestamp())`, paused)
	if state := callbackSubscriptionMigrationState(t, db, paused); state.Revision != 1 || state.PausedAt == nil {
		t.Fatalf("new row did not start at revision 1: %+v", state)
	}
	assertCallbackSubscriptionDeliveryControlDownBlocked(t, m)
	callbackSubscriptionMigrationExec(t, db, `DELETE FROM callback_subscriptions WHERE id = ?`, paused)

	callbackSubscriptionMigrationExec(t, db, `UPDATE callback_subscriptions SET delivery_paused_at=clock_timestamp() WHERE id=?`, id)
	if state := callbackSubscriptionMigrationState(t, db, id); state.Revision != 2 || state.PausedAt == nil || state.Enabled || !state.Verified {
		t.Fatalf("pause did not preserve activation or increment revision: %+v", state)
	}
	callbackSubscriptionMigrationExec(t, db, `UPDATE callback_subscriptions SET delivery_paused_at=NULL WHERE id=?`, id)
	if state := callbackSubscriptionMigrationState(t, db, id); state.Revision != 3 || state.PausedAt != nil {
		t.Fatalf("resume revision: %+v", state)
	}
	assertCallbackSubscriptionDeliveryControlDownBlocked(t, m)

	if err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec(`SET LOCAL session_replication_role = replica`).Error; err != nil {
			return err
		}
		return tx.Exec(`UPDATE callback_subscriptions SET enabled=enabled, delivery_control_revision=1 WHERE id=?`, id).Error
	}); err != nil {
		t.Fatal(err)
	}
	if state := callbackSubscriptionMigrationState(t, db, id); state.Revision != 4 || state.PausedAt != nil {
		t.Fatalf("same-state legacy update did not rotate the database revision: %+v", state)
	}
	exhausted := idgen.NewID()
	callbackSubscriptionMigrationExec(t, db, `INSERT INTO callback_subscriptions
        (id,owner_uid,tenant_id,endpoint,secret_ciphertext,delivery_control_revision)
        VALUES (?,'owner','tenant','https://example.invalid/exhausted','fixture',?)`, exhausted, int64(math.MaxInt64))
	if err := db.Exec(`UPDATE callback_subscriptions SET delivery_paused_at=clock_timestamp() WHERE id=?`, exhausted).Error; err == nil || !strings.Contains(err.Error(), "revision exhausted") {
		t.Fatalf("exhausted subscription revision accepted an update: %v", err)
	}
	if state := callbackSubscriptionMigrationState(t, db, exhausted); state.Revision != math.MaxInt64 || state.PausedAt != nil {
		t.Fatalf("failed revision bump changed the subscription: %+v", state)
	}
}

func assertCallbackSubscriptionDeliveryControlDownBlocked(t *testing.T, m *migrate.Migrator) {
	t.Helper()
	if _, err := m.Down(1); err == nil || !strings.Contains(err.Error(), "with pauses or advanced revisions") {
		t.Fatalf("guarded rollback: %v", err)
	}
	assertCallbackSubscriptionDeliveryControlGate(t, m, false, true, "")
}

func callbackSubscriptionFilenode(t *testing.T, db *gorm.DB) int64 {
	t.Helper()
	var node int64
	if err := db.Raw(`SELECT pg_relation_filenode('public.callback_subscriptions')::bigint`).Scan(&node).Error; err != nil {
		t.Fatal(err)
	}
	return node
}

func callbackSubscriptionMigrationExec(t *testing.T, db *gorm.DB, sql string, args ...any) {
	t.Helper()
	if err := db.Exec(sql, args...).Error; err != nil {
		t.Fatal(err)
	}
}
