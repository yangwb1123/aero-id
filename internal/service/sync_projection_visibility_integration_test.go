//go:build integration

package service

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/aero/aero-id/internal/domain"
	"github.com/aero/aero-id/internal/pkg/idgen"
	"github.com/aero/aero-id/internal/repository"
	"github.com/aero/aero-id/internal/repository/testpg"
	"gorm.io/gorm"
)

func TestSyncProjectionVisibilityPostgresScopeStatesAndAudit(t *testing.T) {
	db := testpg.Start(t)
	testpg.Migrate(t, db, filepath.Join(testpg.RepoRoot(t), "migrations"))
	f := seedProjectionVisibilityFixture(t, db)
	svc := projectionVisibilityTestService(db, "local", true)
	t.Run("exact current changed and missing on the latest sealed attempt", func(t *testing.T) {
		want := []domain.SyncProjectionVisibilityItem{
			{Source: "snaplink", Dataset: "snaplink.identity", ExecutionAttempt: 3, State: domain.SyncProjectionCurrent},
			{Source: "snaplink", Dataset: "snaplink.permissions", ExecutionAttempt: 3, State: domain.SyncProjectionMissing},
			{Source: "snaplink", Dataset: "snaplink.tenants", ExecutionAttempt: 3, State: domain.SyncProjectionChanged},
		}
		for i := 0; i < 2; i++ {
			assertProjectionVisibility(t, svc, f, f.job, want)
		}
		assertProjectionVisibilityAudit(t, db, f.job, 2, 0)
	})
	t.Run("issuer subject tenant actor and job kind are exact", func(t *testing.T) {
		assertProjectionVisibilityScopeRejected(t, svc, f)
		projectionVisibilityExec(t, db, `UPDATE accounts SET status='erased' WHERE id=?`, f.account)
		t.Cleanup(func() { projectionVisibilityExec(t, db, `UPDATE accounts SET status='active' WHERE id=?`, f.account) })
		assertProjectionVisibilityError(t, svc, f.context(t.Context()), f.job, http.StatusNotFound, "sync.not_found")
		assertProjectionVisibilityAudit(t, db, f.job, 2, 0)
		assertProjectionVisibilityAudit(t, db, f.exportJob, 0, 0)
	})
	t.Run("unknown or unsealed latest attempt never borrows old evidence", func(t *testing.T) {
		assertProjectionVisibility(t, svc, f, f.legacyJob, []domain.SyncProjectionVisibilityItem{})
		assertProjectionVisibilityAudit(t, db, f.legacyJob, 0, 1)
	})
	t.Run("home region and writer epoch require agreement", func(t *testing.T) {
		assertProjectionVisibilityRegionChecks(t, db, svc, f)
		assertProjectionVisibilityAudit(t, db, f.job, 2, 4)
	})
	t.Run("forbidden or failed audit returns no observation", func(t *testing.T) {
		denied := projectionVisibilityTestService(db, "local", false)
		assertProjectionVisibilityError(t, denied, f.context(t.Context()), f.job, http.StatusForbidden, "auth.forbidden")
		assertProjectionVisibilityAuditRollback(t, db, svc, f)
		assertProjectionVisibilityAudit(t, db, f.job, 2, 4)
	})
	t.Run("concurrent observations preserve the audit chain", func(t *testing.T) {
		assertConcurrentProjectionVisibility(t, db, svc, f)
		assertProjectionVisibilityAudit(t, db, f.job, 4, 4)
	})
}

func assertConcurrentProjectionVisibility(t *testing.T, db *gorm.DB, svc SyncProjectionVisibilityReader, f projectionVisibilityFixture) {
	t.Helper()
	ctx := f.context(t.Context())
	blocker := db.WithContext(ctx).Begin()
	defer blocker.Rollback()
	fact := buildAuditFact(ctx, AuditFactInput{})
	projectionVisibilityExec(t, blocker, "SELECT pg_advisory_xact_lock(hashtext(?))", fact.PartitionKey)
	type readResult struct {
		page *domain.SyncProjectionVisibility
		err  error
	}
	finished := make(chan readResult, 2)
	for range 2 {
		go func() {
			page, err := svc.ObserveSyncProjectionVisibility(ctx, f.job)
			finished <- readResult{page, err}
		}()
	}
	waitForQueuedProjectionReads(t, db)
	if err := blocker.Commit().Error; err != nil {
		t.Fatal(err)
	}
	for range 2 {
		select {
		case result := <-finished:
			if result.err != nil || result.page == nil || result.page.JobID != f.job || len(result.page.Items) != 3 {
				t.Errorf("concurrent observation = %+v, %v", result.page, result.err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("concurrent observation never finished")
		}
	}
}

func waitForQueuedProjectionReads(t *testing.T, db *gorm.DB) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 1500*time.Millisecond)
	defer cancel()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		var waiting int64
		err := db.WithContext(ctx).Raw(`SELECT count(*) FROM pg_locks WHERE locktype = 'advisory' AND NOT granted
			AND database = (SELECT oid FROM pg_database WHERE datname = current_database())`).Scan(&waiting).Error
		if err != nil {
			t.Fatal(err)
		}
		if waiting == 2 {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("advisory waiters = %d, want two readers at the audit lock", waiting)
		case <-ticker.C:
		}
	}
}

type projectionVisibilityFixture struct {
	account, job, legacyJob, exportJob domain.ID
	identity                           domain.TokenIdentity
}

func (f projectionVisibilityFixture) context(ctx context.Context) context.Context {
	return WithIdentity(ctx, &f.identity)
}

type projectionVisibilityTestPermission bool

func (p projectionVisibilityTestPermission) HasPermission(_ context.Context, _ string, permission string) (bool, error) {
	return bool(p) && permission == domain.PermSourceSync, nil
}

func projectionVisibilityTestService(db *gorm.DB, region string, allowed bool) SyncProjectionVisibilityReader {
	ledger := repository.NewAuditLedgerRepository(db, repository.AuditLedgerConfig{
		SigningKey: "integration-projection-visibility-key-0123456789abcdef",
	})
	return NewSyncProjectionVisibilityService(repository.NewSyncProjectionVisibilityRepository(db, ledger),
		projectionVisibilityTestPermission(allowed), region, true)
}

func seedProjectionVisibilityFixture(t *testing.T, db *gorm.DB) projectionVisibilityFixture {
	t.Helper()
	f := projectionVisibilityFixture{account: idgen.NewID(), job: idgen.NewID(), legacyJob: idgen.NewID(), exportJob: idgen.NewID(),
		identity: domain.TokenIdentity{Verified: true, UID: "projection-owner", TenantID: "tenant-a",
			Issuer: "https://snaplink.example", Subject: "opaque-subject", ClientID: "console"}}
	other := idgen.NewID()
	for _, account := range []domain.ID{f.account, other} {
		projectionVisibilityExec(t, db, `INSERT INTO accounts (id,canonical_uid,tenant_id,home_region,created_at,updated_at)
            VALUES (?,?,?,'local',now(),now())`, account, f.identity.UID, f.identity.TenantID)
	}
	projectionVisibilityExec(t, db, `INSERT INTO account_identities (id,account_id,issuer,subject,canonical_uid,tenant_id,created_at,last_seen_at)
        VALUES (?,?,?,?,?,?,now(),now())`, idgen.NewID(), f.account, f.identity.Issuer, f.identity.Subject, f.identity.UID, f.identity.TenantID)
	projectionVisibilityExec(t, db, `INSERT INTO region_directory (id,account_id,tenant_id,home_region,resolver_version,fenced_epoch,created_at,updated_at)
        VALUES (?,?,?,'local','v1',0,now(),now())`, idgen.NewID(), f.account, f.identity.TenantID)
	projectionVisibilityExec(t, db, `INSERT INTO region_epochs (region,epoch,updated_at) VALUES ('local',0,now())`)
	for _, job := range []struct {
		id   domain.ID
		kind string
	}{{f.job, "sync"}, {f.legacyJob, "reconcile"}, {f.exportJob, "export"}} {
		projectionVisibilityExec(t, db, `INSERT INTO sync_jobs (id,account_id,actor_uid,tenant_id,job_type,status,idempotency_key,attempt)
            VALUES (?,?,?,?,?,'completed',?,7)`, job.id, f.account, f.identity.UID, f.identity.TenantID, job.kind, job.id.String())
	}
	seedProjectionVisibilityEvidence(t, db, f, other)
	return f
}

func seedProjectionVisibilityEvidence(t *testing.T, db *gorm.DB, f projectionVisibilityFixture, other domain.ID) {
	t.Helper()
	current := seedProjectionVisibilitySnapshot(t, db, f.account, "snaplink", "snaplink.identity")
	missing := seedProjectionVisibilitySnapshot(t, db, f.account, "snaplink", "snaplink.permissions")
	changed := seedProjectionVisibilitySnapshot(t, db, f.account, "snaplink", "snaplink.tenants")
	old := seedProjectionVisibilitySnapshot(t, db, f.account, "snaplink", "snaplink.security")
	im := seedProjectionVisibilitySnapshot(t, db, f.account, "aero-im", "aero-im.profile")
	vault := seedProjectionVisibilitySnapshot(t, db, f.account, "aero-vault", "aero-vault.usage")
	older := []domain.SummaryMaterializationRef{old}
	seedProjectionVisibilityReplay(t, db, f, f.job, "snaplink", 1, "resolved", older, false)
	seedProjectionVisibilityReplay(t, db, f, f.job, "snaplink", 3, "resolved", []domain.SummaryMaterializationRef{current, missing, changed}, false)
	seedProjectionVisibilityReplay(t, db, f, f.job, "aero-im", 3, "resolved", []domain.SummaryMaterializationRef{im}, false)
	seedProjectionVisibilityReplay(t, db, f, f.job, "aero-im", 4, "resolved", nil, false)
	seedProjectionVisibilityReplay(t, db, f, f.job, "aero-vault", 2, "resolved", []domain.SummaryMaterializationRef{vault}, true)
	seedProjectionVisibilityReplay(t, db, f, f.legacyJob, "snaplink", 1, "resolved", older, false)
	seedProjectionVisibilityReplay(t, db, f, f.legacyJob, "snaplink", 2, "unknown", []domain.SummaryMaterializationRef{current}, false)
	projectionVisibilityExec(t, db, `UPDATE account_snapshots SET status='stale' WHERE id=?`, changed.SnapshotID)
	projectionVisibilityExec(t, db, `DELETE FROM account_snapshots WHERE id=?`, missing.SnapshotID)
	// A matching dataset owned by a different account or source must not mask a missing row.
	seedProjectionVisibilitySnapshot(t, db, other, "snaplink", "snaplink.permissions")
	seedProjectionVisibilitySnapshot(t, db, f.account, "aero-im", "snaplink.permissions")
}

func seedProjectionVisibilitySnapshot(t *testing.T, db *gorm.DB, account domain.ID, source string,
	dataset domain.AccountDataset) domain.SummaryMaterializationRef {
	t.Helper()
	ref := domain.SummaryMaterializationRef{Dataset: dataset, SnapshotID: idgen.NewID()}
	var row struct{ Revision domain.ID }
	err := db.Raw(`INSERT INTO account_snapshots (id,account_id,source,source_region,dataset,status,version,data)
        VALUES (?,?,?,'source-region',?,'fresh',7,'{"private_fixture":"projection payload"}') RETURNING local_revision AS revision`,
		ref.SnapshotID, account, source, dataset).Scan(&row).Error
	if err != nil || row.Revision == (domain.ID{}) {
		t.Fatalf("fixture snapshot lacked a committed revision: %v", err)
	}
	ref.Revision = row.Revision
	return ref
}

func seedProjectionVisibilityReplay(t *testing.T, db *gorm.DB, f projectionVisibilityFixture, job domain.ID,
	source string, attempt int, state string, refs []domain.SummaryMaterializationRef, mismatchedDigest bool) {
	t.Helper()
	request := domain.SummaryApplicationRequest{AccountID: f.account, Source: source, SourceRegion: "source-region", Version: 7, Complete: true}
	for _, ref := range refs {
		request.RequestedDatasets = append(request.RequestedDatasets, ref.Dataset)
	}
	raw, digest, err := summaryRequestDigest(request)
	if err != nil {
		t.Fatal(err)
	}
	projectionVisibilityExec(t, db, `INSERT INTO sync_job_summary_replays (job_id,source,execution_attempt,request,request_sha256,state,resolved_at)
        VALUES (?,?,?,?::jsonb,?,?,CASE WHEN ?='resolved' THEN now() END)`, job, source, attempt, string(raw), digest, state, state)
	if refs == nil {
		return
	}
	if mismatchedDigest {
		_, digest, err = summaryRequestDigest(domain.SummaryApplicationRequest{})
		if err != nil {
			t.Fatal(err)
		}
	}
	encoded, err := json.Marshal(refs)
	if err != nil {
		t.Fatal(err)
	}
	projectionVisibilityExec(t, db, `INSERT INTO sync_job_summary_application_receipts
        (job_id,source,execution_attempt,request_sha256,home_region,writer_epoch,outcome,refs)
        VALUES (?,?,?,?,'local',0,'applied',?::jsonb)`, job, source, attempt, digest, string(encoded))
}

func assertProjectionVisibilityScopeRejected(t *testing.T, svc SyncProjectionVisibilityReader, f projectionVisibilityFixture) {
	t.Helper()
	for name, alter := range map[string]func(*domain.TokenIdentity){
		"actor":   func(i *domain.TokenIdentity) { i.UID = "other-owner" },
		"tenant":  func(i *domain.TokenIdentity) { i.TenantID = "tenant-b" },
		"issuer":  func(i *domain.TokenIdentity) { i.Issuer = "https://other-issuer.example" },
		"subject": func(i *domain.TokenIdentity) { i.Subject = "other-subject" },
	} {
		t.Run(name, func(t *testing.T) {
			identity := f.identity
			alter(&identity)
			assertProjectionVisibilityError(t, svc, WithIdentity(t.Context(), &identity), f.job, http.StatusNotFound, "sync.not_found")
		})
	}
	assertProjectionVisibilityError(t, svc, f.context(t.Context()), f.exportJob, http.StatusNotFound, "sync.not_found")
}

func assertProjectionVisibilityRegionChecks(t *testing.T, db *gorm.DB, svc SyncProjectionVisibilityReader, f projectionVisibilityFixture) {
	t.Helper()
	empty := []domain.SyncProjectionVisibilityItem{}
	assertProjectionVisibility(t, projectionVisibilityTestService(db, "other", true), f, f.job, empty)
	projectionVisibilityExec(t, db, `UPDATE accounts SET home_region='other' WHERE id=?`, f.account)
	assertProjectionVisibility(t, svc, f, f.job, empty)
	projectionVisibilityExec(t, db, `UPDATE accounts SET home_region='local' WHERE id=?`, f.account)
	projectionVisibilityExec(t, db, `UPDATE region_epochs SET epoch=1 WHERE region='local'`)
	assertProjectionVisibility(t, svc, f, f.job, empty)
	projectionVisibilityExec(t, db, `UPDATE region_directory SET fenced_epoch=1 WHERE account_id=?`, f.account)
	assertProjectionVisibility(t, svc, f, f.job, empty)
	projectionVisibilityExec(t, db, `UPDATE region_directory SET fenced_epoch=0 WHERE account_id=?`, f.account)
	projectionVisibilityExec(t, db, `UPDATE region_epochs SET epoch=0 WHERE region='local'`)
}

func assertProjectionVisibilityAuditRollback(t *testing.T, db *gorm.DB, svc SyncProjectionVisibilityReader, f projectionVisibilityFixture) {
	t.Helper()
	projectionVisibilityExec(t, db, `CREATE FUNCTION projection_visibility_fixture_reject_publication() RETURNS trigger LANGUAGE plpgsql AS $$
        BEGIN RAISE EXCEPTION 'test rejects publication at commit'; END $$;
        CREATE CONSTRAINT TRIGGER projection_visibility_fixture_reject_publication AFTER INSERT ON audit_publications
        DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION projection_visibility_fixture_reject_publication()`)
	t.Cleanup(func() {
		projectionVisibilityExec(t, db, `DROP TRIGGER projection_visibility_fixture_reject_publication ON audit_publications;
            DROP FUNCTION projection_visibility_fixture_reject_publication()`)
	})
	assertProjectionVisibilityError(t, svc, f.context(t.Context()), f.job,
		http.StatusServiceUnavailable, "sync.projection_visibility_read_failed")
}

func assertProjectionVisibilityAudit(t *testing.T, db *gorm.DB, job domain.ID, observed, empty int64) {
	t.Helper()
	var got struct{ Facts, Publications, Observed, Empty, Scoped int64 }
	err := db.Raw(`SELECT count(*) AS facts, count(p.fact_id) AS publications,
        count(*) FILTER (WHERE l.payload = '{"status":"observed","count":3}'::jsonb) AS observed,
        count(*) FILTER (WHERE l.payload = '{"status":"unverified","count":0}'::jsonb) AS empty,
        count(*) FILTER (WHERE l.actor_uid='projection-owner' AND l.tenant_id='tenant-a' AND l.event_id=l.id) AS scoped
        FROM audit_ledger l LEFT JOIN audit_publications p ON p.fact_id=l.id
        WHERE l.action='sync.projection_visibility.read' AND l.resource_type='sync_job' AND l.resource_id=?`, job.String()).Scan(&got).Error
	if err != nil || got.Facts != observed+empty || got.Publications != got.Facts || got.Scoped != got.Facts ||
		got.Observed != observed || got.Empty != empty {
		t.Fatalf("audit did not persist only the expected redacted facts: %+v, %v", got, err)
	}
}

func assertProjectionVisibility(t *testing.T, svc SyncProjectionVisibilityReader, f projectionVisibilityFixture, job domain.ID,
	want []domain.SyncProjectionVisibilityItem) {
	t.Helper()
	page, err := svc.ObserveSyncProjectionVisibility(f.context(t.Context()), job)
	if err != nil || page == nil || page.JobID != job || page.ObservedAt.IsZero() || !reflect.DeepEqual(page.Items, want) {
		t.Fatalf("observation = %+v, %v, want %v", page, err, want)
	}
}

func assertProjectionVisibilityError(t *testing.T, svc SyncProjectionVisibilityReader, ctx context.Context, job domain.ID,
	status int, code string) {
	t.Helper()
	page, err := svc.ObserveSyncProjectionVisibility(ctx, job)
	app := requireAppError(t, err)
	if page != nil || app.Code != code || app.HTTP != status {
		t.Fatalf("failed observation = %+v, %v, want %d %s", page, err, status, code)
	}
}

func projectionVisibilityExec(t *testing.T, db *gorm.DB, query string, args ...any) {
	t.Helper()
	if err := db.Exec(query, args...).Error; err != nil {
		t.Fatal(err)
	}
}
