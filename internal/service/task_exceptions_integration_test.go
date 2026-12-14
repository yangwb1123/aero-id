//go:build integration

package service

import (
	"fmt"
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

const taskExceptionTestSigningKey = "integration-task-exception-key-0123456789abcdef"

func TestTaskExceptionWorklistPostgresIsolationBoundaryDensityAndAudit(t *testing.T) {
	db := testpg.Start(t)
	testpg.Migrate(t, db, filepath.Join(testpg.RepoRoot(t), "migrations"))
	accountA := createTaskExceptionAccount(t, db, "tenant-a")
	accountB := createTaskExceptionAccount(t, db, "tenant-b")
	for _, kind := range []domain.TaskExceptionKind{domain.TaskExceptionOperation, domain.TaskExceptionSyncJob} {
		t.Run(string(kind), func(t *testing.T) {
			base := taskExceptionTestQuery().From
			ids := seedTaskExceptions(t, db, kind, accountA, accountB, base)
			query := domain.TaskExceptionQuery{Kind: kind, From: base.Add(100 * time.Nanosecond), To: base.Add(3100 * time.Nanosecond), Limit: 2}
			ctx := taskExceptionTestContext(t.Context(), "owner", "tenant-a")
			svc := taskExceptionTestService(db, taskExceptionTestSigningKey)
			assertTaskExceptionPages(t, svc, query, ids)
			denseCtx := taskExceptionTestContext(t.Context(), "dense", "tenant-a")
			query.Cursor = ids[0]
			page, err := svc.ListTaskExceptions(denseCtx, query)
			if requireAppError(t, err).Code != "task_exceptions.window_too_dense" || page.Items != nil || page.NextCursor != (domain.ID{}) {
				t.Fatalf("dense result = %+v, %v", page, err)
			}
			query.Cursor = domain.ID{}
			page, err = taskExceptionTestService(db, "").ListTaskExceptions(ctx, query)
			if requireAppError(t, err).Code != "task_exceptions.read_failed" || page.Items != nil || page.NextCursor != (domain.ID{}) {
				t.Fatalf("audit failure = %+v, %v", page, err)
			}
			assertTaskExceptionAudit(t, db, kind)
		})
	}
}

func createTaskExceptionAccount(t *testing.T, db *gorm.DB, tenant string) domain.ID {
	t.Helper()
	id := idgen.NewID()
	if err := db.Exec(`INSERT INTO accounts (id, canonical_uid, tenant_id, home_region, created_at, updated_at)
		VALUES (?, 'owner', ?, 'local', now(), now())`, id, tenant).Error; err != nil {
		t.Fatal(err)
	}
	return id
}

func seedTaskExceptions(t *testing.T, db *gorm.DB, kind domain.TaskExceptionKind, accountA, accountB domain.ID, base time.Time) []domain.ID {
	t.Helper()
	table, kindColumn, kindValue := "operations", "operation_type, home_region", "'sync', 'local'"
	if kind == domain.TaskExceptionSyncJob {
		table, kindColumn, kindValue = "sync_jobs", "job_type", "'sync'"
	}
	columns := fmt.Sprintf("(id, account_id, actor_uid, tenant_id, %s, status, idempotency_key, created_at, updated_at)", kindColumn)
	insert := fmt.Sprintf("INSERT INTO %s %s VALUES (?, ?, ?, ?, %s, ?, ?, ?, ?)", table, columns, kindValue)
	ids := make([]domain.ID, 5)
	for i := range ids {
		id, err := idgen.Parse(fmt.Sprintf("01900000-0000-7000-8000-%012x", i+1))
		if err != nil {
			t.Fatal(err)
		}
		ids[i] = id
		at := base.Add(time.Duration(i) * time.Microsecond)
		if err := db.Exec(insert, ids[i], accountA, "owner", "tenant-a", "unknown", ids[i].String(), at, at).Error; err != nil {
			t.Fatal(err)
		}
	}
	inside := base.Add(time.Microsecond)
	for _, row := range []struct {
		account               domain.ID
		actor, tenant, status string
	}{{accountB, "owner", "tenant-b", "unknown"}, {accountA, "other", "tenant-a", "unknown"}, {accountA, "owner", "tenant-a", "completed"}} {
		id := idgen.NewID()
		if err := db.Exec(insert, id, row.account, row.actor, row.tenant, row.status, id.String(), inside, inside).Error; err != nil {
			t.Fatal(err)
		}
	}
	dense := fmt.Sprintf(`INSERT INTO %s %s
		SELECT md5('dense-' || i)::uuid, ?, 'dense', 'tenant-a', %s, 'completed',
		'dense-' || i, ?, ? FROM generate_series(1, 4097) AS i`, table, columns, kindValue)
	if err := db.Exec(dense, accountA, inside, inside).Error; err != nil {
		t.Fatal(err)
	}
	return ids
}

func taskExceptionTestService(db *gorm.DB, key string) TaskExceptionService {
	audit := repository.NewAuditLedgerRepository(db, repository.AuditLedgerConfig{SigningKey: key})
	return NewTaskExceptionService(repository.NewTaskExceptionRepository(db, audit), "local")
}

func assertTaskExceptionPages(t *testing.T, svc TaskExceptionService, query domain.TaskExceptionQuery, ids []domain.ID) {
	t.Helper()
	ctx := taskExceptionTestContext(t.Context(), "owner", "tenant-a")
	for i, expected := range [][]domain.ID{{ids[3], ids[2]}, {ids[1]}, {}} {
		page, err := svc.ListTaskExceptions(ctx, query)
		got := make([]domain.ID, 0, len(page.Items))
		for _, item := range page.Items {
			if item.Status != "unknown" || item.Kind != query.Kind {
				t.Fatalf("wrong item scope: %+v", item)
			}
			got = append(got, item.ID)
		}
		if err != nil || !reflect.DeepEqual(got, expected) || (i == 0 && page.NextCursor != ids[2]) || (i != 0 && page.NextCursor != (domain.ID{})) {
			t.Fatalf("page %d = %+v, %v, want %v", i, page, err, expected)
		}
		if i < 2 {
			query.Cursor = expected[len(expected)-1]
		}
	}
}

func assertTaskExceptionAudit(t *testing.T, db *gorm.DB, kind domain.TaskExceptionKind) {
	t.Helper()
	var facts []struct {
		Outcome       string
		ActorUID      string
		TenantID      string
		CursorPresent bool
		CursorLeaked  bool
	}
	if err := db.Raw(`SELECT payload->>'outcome' AS outcome, actor_uid, tenant_id,
		(payload->>'cursor_present')::boolean AS cursor_present, jsonb_exists(payload, 'cursor') AS cursor_leaked
		FROM audit_ledger WHERE action = 'task_exceptions.read' AND resource_id = ? ORDER BY created_at, id`, string(kind)).Scan(&facts).Error; err != nil {
		t.Fatal(err)
	}
	if len(facts) != 4 {
		t.Fatalf("audit = %+v, want three page facts and one dense disposition", facts)
	}
	for i, fact := range facts {
		actor, outcome := "owner", "read"
		if i == 3 {
			actor, outcome = "dense", "window_too_dense"
		}
		if fact.ActorUID != actor || fact.Outcome != outcome || fact.TenantID != "tenant-a" || fact.CursorLeaked || fact.CursorPresent != (i > 0) {
			t.Fatalf("wrong audit fact %d: %+v", i, fact)
		}
	}
}
