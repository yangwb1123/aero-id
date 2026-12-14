//go:build integration

package migrate_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/aero/aero-id/internal/pkg/idgen"
	"github.com/aero/aero-id/internal/pkg/migrate"
	"github.com/aero/aero-id/internal/repository/testpg"
	"gorm.io/gorm"
)

func TestSyncProjectionVisibilityMigrationOnPostgres(t *testing.T) {
	db := testpg.Start(t)
	root := migrationFixtureThrough(t, migrate.MinSyncProjectionVisibilityVersion)
	testpg.Migrate(t, db, root)
	m := migrate.New(db, root, nil)
	assertSyncProjectionDown(t, m)
	if err := m.VerifyCommandIntents(); err != nil {
		t.Fatalf("preexisting startup schema rejected: %v", err)
	}
	if err := m.VerifySyncProjectionVisibility(false); err != nil {
		t.Fatalf("disabled visibility rejected schema 000075: %v", err)
	}
	if err := m.VerifySyncProjectionVisibility(true); err == nil || !strings.Contains(err.Error(), "000076") {
		t.Fatalf("enabled visibility accepted pre-migration schema: %v", err)
	}
	f := seedSyncProjectionLegacyRows(t, db)
	nodeBefore := syncProjectionText(t, db, "SELECT pg_relation_filenode('public.account_snapshots')::text")
	versions, err := m.Up()
	if err != nil || len(versions) != 1 || versions[0] != 76 {
		t.Fatalf("migration applied %v, %v", versions, err)
	}
	if err := m.VerifySyncProjectionVisibility(true); err != nil {
		t.Fatal(err)
	}
	if nodeAfter := syncProjectionText(t, db, "SELECT pg_relation_filenode('public.account_snapshots')::text"); nodeAfter != nodeBefore {
		t.Fatalf("legacy snapshot table filenode changed from %s to %s", nodeBefore, nodeAfter)
	}
	if f.revision(t, db) != "" || syncProjectionText(t, db, "SELECT state FROM sync_job_summary_replays WHERE job_id=?", f.job) != "resolved" {
		t.Fatal("migration filled a legacy revision or changed legacy replay state")
	}
	t.Run("schema drift", func(t *testing.T) { assertSyncProjectionCatalogGuard(t, db) })
	t.Run("all writer trigger", func(t *testing.T) { assertSyncProjectionRevisions(t, db, f) })
	t.Run("sealed metadata", func(t *testing.T) { assertSyncProjectionSeal(t, db, m, f) })
	assertSyncProjectionDown(t, m)
	if state := syncProjectionText(t, db, "SELECT state FROM sync_job_summary_replays WHERE job_id=?", f.job); state != "resolved" {
		t.Fatalf("guarded down changed the original replay: %q", state)
	}
}

type syncProjectionFixture struct{ account, snapshot, job idgen.ID }

const syncProjectionDigest = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func seedSyncProjectionLegacyRows(t *testing.T, db *gorm.DB) syncProjectionFixture {
	t.Helper()
	f := syncProjectionFixture{idgen.NewID(), idgen.NewID(), idgen.NewID()}
	syncProjectionExec(t, db, `INSERT INTO accounts (id,canonical_uid,tenant_id,home_region,created_at,updated_at)
        VALUES (?,'owner','tenant','local',now(),now())`, f.account)
	syncProjectionExec(t, db, `INSERT INTO account_snapshots (id,account_id,source,source_region,dataset,version)
        VALUES (?,?,'snaplink','source-region','snaplink.identity',7)`, f.snapshot, f.account)
	syncProjectionExec(t, db, `INSERT INTO sync_jobs (id,account_id,actor_uid,tenant_id,job_type,status,idempotency_key)
        VALUES (?,?,'owner','tenant','sync','completed','projection-fixture')`, f.job, f.account)
	syncProjectionExec(t, db, `INSERT INTO sync_job_summary_replays (job_id,source,execution_attempt,request,request_sha256,state,resolved_at)
        VALUES (?,'snaplink',1,'{}',?,'resolved',now())`, f.job, syncProjectionDigest)
	return f
}

func assertSyncProjectionCatalogGuard(t *testing.T, db *gorm.DB) {
	t.Helper()
	for _, sql := range []string{
		`DELETE FROM schema_migrations WHERE version = 76; INSERT INTO schema_migrations (version,name) VALUES (77,'fixture')`,
		`ALTER TABLE account_snapshots ALTER COLUMN local_revision SET DEFAULT gen_random_uuid()`,
		`ALTER TABLE account_snapshots DISABLE TRIGGER account_snapshot_local_revision_guard`,
		`ALTER TABLE account_snapshots ENABLE REPLICA TRIGGER account_snapshot_local_revision_guard`,
		`CREATE OR REPLACE FUNCTION public.assign_account_snapshot_local_revision() RETURNS trigger LANGUAGE plpgsql
            AS $$ BEGIN RETURN NEW; END $$`,
		`ALTER TABLE sync_job_summary_application_receipts DROP CONSTRAINT fk_sync_summary_application_replay`,
		`ALTER TABLE sync_job_summary_application_receipts DISABLE TRIGGER sync_summary_application_receipt_guard`,
	} {
		tx := db.Begin()
		if tx.Error != nil {
			t.Fatal(tx.Error)
		}
		if err := tx.Exec(sql).Error; err != nil {
			_ = tx.Rollback()
			t.Fatal(err)
		}
		err := migrate.VerifySyncProjectionVisibility(tx, true)
		if rollback := tx.Rollback().Error; rollback != nil {
			t.Fatal(rollback)
		}
		if err == nil {
			t.Fatalf("guard accepted schema mutation %q", sql)
		}
	}
}

func assertSyncProjectionRevisions(t *testing.T, db *gorm.DB, f syncProjectionFixture) {
	t.Helper()
	first := syncProjectionText(t, db, `UPDATE account_snapshots SET status = status WHERE id=? RETURNING local_revision::text`, f.snapshot)
	second := syncProjectionText(t, db, `UPDATE account_snapshots SET local_revision = ?::uuid WHERE id=? RETURNING local_revision::text`, first, f.snapshot)
	if _, err := idgen.Parse(first); err != nil || second == "" || first == second {
		t.Fatalf("old row or same-version update did not get a fresh revision: %q, %q", first, second)
	}
	inserted := syncProjectionText(t, db, `INSERT INTO account_snapshots (id,account_id,source,source_region,dataset,local_revision)
        VALUES (?,?,'snaplink','source-region','snaplink.tenants',?::uuid) RETURNING local_revision::text`, idgen.NewID(), f.account, second)
	if _, err := idgen.Parse(inserted); err != nil || inserted == second {
		t.Fatalf("insert retained a caller-supplied revision: %q", inserted)
	}
	syncProjectionExec(t, db, `INSERT INTO account_snapshots (id,account_id,source,source_region,dataset,version)
        VALUES (?,?,'snaplink','source-region','snaplink.identity',6) ON CONFLICT (account_id,source,dataset)
        DO UPDATE SET version=EXCLUDED.version WHERE account_snapshots.version<=EXCLUDED.version`, idgen.NewID(), f.account)
	if f.revision(t, db) != second {
		t.Fatal("an ignored conflict changed the existing revision")
	}
	tx := db.Begin()
	syncProjectionExec(t, tx, `SET LOCAL session_replication_role = replica`)
	rolledBack := syncProjectionText(t, tx, `UPDATE account_snapshots SET status = 'unavailable' WHERE id=? RETURNING local_revision::text`, f.snapshot)
	if err := tx.Rollback().Error; err != nil {
		t.Fatal(err)
	}
	if rolledBack == "" || rolledBack == second || f.revision(t, db) != second {
		t.Fatal("ALWAYS trigger or rollback did not preserve revision semantics")
	}
}

func assertSyncProjectionSeal(t *testing.T, db *gorm.DB, m *migrate.Migrator, f syncProjectionFixture) {
	t.Helper()
	ref := fmt.Sprintf(`{"dataset":"snaplink.identity","snapshot_id":"%s","revision":"%s"}`, f.snapshot, f.revision(t, db))
	const insert = `INSERT INTO sync_job_summary_application_receipts (job_id,source,execution_attempt,request_sha256,home_region,writer_epoch,outcome,refs)
        VALUES (?,'snaplink',?,?,'local',0,?,?::jsonb)`
	for _, invalid := range []string{`{}`, `[null]`, `[{"dataset":"snaplink.identity"}]`,
		`[` + strings.TrimSuffix(ref, "}") + `,"data":{}}]`, `[` + ref + `,` + ref + `]`, `[` + strings.Repeat(ref+",", 11) + ref + `]`} {
		if err := db.Exec(insert, f.job, 1, syncProjectionDigest, "applied", invalid).Error; err == nil {
			t.Fatalf("accepted invalid projection refs: %s", invalid)
		}
	}
	refs := "[" + ref + "]"
	if err := db.Exec(insert, f.job, 1, syncProjectionDigest, "stale_ignored", refs).Error; err == nil {
		t.Fatal("accepted projection evidence for a stale-ignored application")
	}
	if err := db.Exec(insert, f.job, 2, syncProjectionDigest, "applied", refs).Error; err == nil {
		t.Fatal("accepted a receipt without its original replay")
	}
	syncProjectionExec(t, db, insert, f.job, 1, syncProjectionDigest, "applied", refs)
	for _, sql := range []string{"UPDATE sync_job_summary_application_receipts SET refs='[]' WHERE job_id=?",
		"DELETE FROM sync_job_summary_application_receipts WHERE job_id=?"} {
		if err := db.Exec(sql, f.job).Error; err == nil {
			t.Fatalf("append-only receipt accepted %q", sql)
		}
	}
	if _, err := m.Down(1); err == nil || !strings.Contains(err.Error(), "application receipts exist") {
		t.Fatalf("guarded down accepted durable evidence: %v", err)
	}
	if err := m.VerifySyncProjectionVisibility(true); err != nil {
		t.Fatalf("failed down removed schema or bookkeeping: %v", err)
	}
	// Check cascade under a separate replay while preserving the legacy fixture.
	syncProjectionExec(t, db, `INSERT INTO sync_job_summary_replays (job_id,source,execution_attempt,request,request_sha256) VALUES (?,'snaplink',2,'{}',?)`, f.job, syncProjectionDigest)
	syncProjectionExec(t, db, insert, f.job, 2, syncProjectionDigest, "applied", refs)
	syncProjectionExec(t, db, `DELETE FROM sync_job_summary_replays WHERE job_id=? AND execution_attempt=2`, f.job)
	if count := syncProjectionText(t, db, `SELECT count(*)::text FROM sync_job_summary_application_receipts WHERE job_id=?`, f.job); count != "1" {
		t.Fatalf("cascade left an orphan receipt: %s rows", count)
	}
	// Replace the sealed replay in the test fixture to verify guarded down with
	// unrelated legacy state still present. Production does not rewrite replays.
	syncProjectionExec(t, db, `DELETE FROM sync_job_summary_replays WHERE job_id=? AND execution_attempt=1`, f.job)
	syncProjectionExec(t, db, `INSERT INTO sync_job_summary_replays (job_id,source,execution_attempt,request,request_sha256,state,resolved_at)
        VALUES (?,'snaplink',1,'{}',?,'resolved',now())`, f.job, syncProjectionDigest)
}

func assertSyncProjectionDown(t *testing.T, m *migrate.Migrator) {
	t.Helper()
	versions, err := m.Down(1)
	if err != nil || len(versions) != 1 || versions[0] != 76 {
		t.Fatalf("migration rolled back %v, %v", versions, err)
	}
}

func (f syncProjectionFixture) revision(t *testing.T, db *gorm.DB) string {
	t.Helper()
	return syncProjectionText(t, db, `SELECT coalesce(local_revision::text,'') FROM account_snapshots WHERE id=?`, f.snapshot)
}

func syncProjectionText(t *testing.T, db *gorm.DB, sql string, args ...any) string {
	t.Helper()
	var value string
	if err := db.Raw(sql, args...).Scan(&value).Error; err != nil {
		t.Fatal(err)
	}
	return value
}

func syncProjectionExec(t *testing.T, db *gorm.DB, sql string, args ...any) {
	t.Helper()
	if err := db.Exec(sql, args...).Error; err != nil {
		t.Fatal(err)
	}
}
