//go:build integration

package service

import (
	"fmt"
	"testing"
	"time"

	"github.com/aero/aero-id/internal/domain"
	"github.com/aero/aero-id/internal/pkg/idgen"
	"gorm.io/gorm"
)

func TestTaskExceptionsAuthorizationBlockedPostgresScopePagesAndAudit(t *testing.T) {
	db := startStandaloneHarness(t).db
	account := createTaskExceptionAccount(t, db, "tenant-a")
	otherAccount := createTaskExceptionAccount(t, db, "tenant-b")
	query := taskExceptionTestQuery()
	base := query.From
	query.Class, query.Limit = domain.TaskExceptionAuthorizationBlocked, 1
	query.From, query.To = base.Add(100*time.Nanosecond), base.Add(3100*time.Nanosecond)
	seedTaskExceptions(t, db, query.Kind, account, otherAccount, base)
	ids := seedAuthorizationBlockedExceptions(t, db, base, account, otherAccount)

	ctx := taskExceptionTestContext(t.Context(), "owner", "tenant-a")
	svc := taskExceptionTestService(db, taskExceptionTestSigningKey)
	first, err := svc.ListTaskExceptions(ctx, query)
	if err != nil || len(first.Items) != 1 || first.Items[0].ID != ids[1] || first.Items[0].Status != "waiting" ||
		first.Items[0].ErrorCode != domain.TaskExceptionAuthorizationDeniedCode || first.NextCursor != ids[1] {
		t.Fatalf("first blocked page = %+v/%v", first, err)
	}
	query.Cursor = first.NextCursor
	second, err := svc.ListTaskExceptions(ctx, query)
	if err != nil || len(second.Items) != 1 || second.Items[0].ID != ids[0] || second.Items[0].Status != "requested" ||
		second.Items[0].ErrorCode != domain.TaskExceptionAuthorizationUnavailableCode || second.NextCursor != (domain.ID{}) {
		t.Fatalf("second blocked page = %+v/%v", second, err)
	}
	denseCtx := taskExceptionTestContext(t.Context(), "dense", "tenant-a")
	if page, err := svc.ListTaskExceptions(denseCtx, query); requireAppError(t, err).Code != "task_exceptions.window_too_dense" || len(page.Items) != 0 {
		t.Fatalf("dense blocked page = %+v/%v", page, err)
	}
	if page, err := taskExceptionTestService(db, "").ListTaskExceptions(ctx, query); requireAppError(t, err).Code != "task_exceptions.read_failed" || len(page.Items) != 0 {
		t.Fatalf("audit failure yielded blocked page %+v/%v", page, err)
	}
	query.Class, query.Cursor = domain.TaskExceptionUnknown, domain.ID{}
	unknown, err := svc.ListTaskExceptions(ctx, query)
	if err != nil || len(unknown.Items) != 1 || unknown.Items[0].ID != ids[4] || unknown.Items[0].Status != "unknown" ||
		unknown.Items[0].ErrorCode != "" {
		t.Fatalf("explicit unknown page changed: %+v/%v", unknown, err)
	}
	assertAuthorizationBlockedReadAudit(t, db)
}

func seedAuthorizationBlockedExceptions(t *testing.T, db *gorm.DB, base time.Time, account, other domain.ID) []domain.ID {
	t.Helper()
	inside := base.Add(time.Microsecond)
	denied, unavailable := domain.TaskExceptionAuthorizationDeniedCode, domain.TaskExceptionAuthorizationUnavailableCode
	rows := []struct {
		account                     domain.ID
		actor, tenant, status, code string
		at                          time.Time
	}{
		{account, "owner", "tenant-a", "requested", unavailable, inside},
		{account, "owner", "tenant-a", "waiting", denied, inside},
		{account, "owner", "tenant-a", "requested", "operation.execution_lease_lost", inside},
		{account, "owner", "tenant-a", "completed", denied, inside},
		{account, "owner", "tenant-a", "unknown", denied, inside},
		{account, "owner", "tenant-a", "running", unavailable, inside},
		{account, "other", "tenant-a", "requested", denied, inside},
		{other, "owner", "tenant-b", "waiting", unavailable, inside},
		{account, "owner", "tenant-a", "requested", denied, base},
		{account, "owner", "tenant-a", "requested", denied, base.Add(4 * time.Microsecond)},
	}
	ids := make([]domain.ID, 0, len(rows))
	for i, row := range rows {
		id, err := idgen.Parse(fmt.Sprintf("01900000-0000-7001-8000-%012x", i+1))
		if err != nil {
			t.Fatal(err)
		}
		if err := db.WithContext(t.Context()).Exec(`INSERT INTO operations
			(id, account_id, actor_uid, tenant_id, home_region, operation_type, status, idempotency_key, error_code, error_message, created_at, updated_at)
			VALUES (?, ?, ?, ?, 'local', 'sync', ?, ?, ?, 'internal fixture text', ?, ?)`,
			id, row.account, row.actor, row.tenant, row.status, id.String(), row.code, row.at, row.at).Error; err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	return ids
}

func assertAuthorizationBlockedReadAudit(t *testing.T, db *gorm.DB) {
	t.Helper()
	var facts []struct {
		Outcome, ActorUID, TenantID string
		CursorPresent, Leaked       bool
	}
	if err := db.WithContext(t.Context()).Raw(`SELECT actor_uid, tenant_id, payload->>'outcome' AS outcome,
		(payload->>'cursor_present')::boolean AS cursor_present,
		jsonb_exists_any(payload, array['cursor', 'error_code', 'error_message']) AS leaked
		FROM audit_ledger WHERE action = 'task_exceptions.read' AND payload->>'mode' = 'authorization_blocked'
		ORDER BY created_at, id`).Scan(&facts).Error; err != nil {
		t.Fatal(err)
	}
	if len(facts) != 3 {
		t.Fatalf("blocked read audit = %+v, want two pages and one dense disposition", facts)
	}
	for i, fact := range facts {
		actor, outcome := "owner", "read"
		if i == 2 {
			actor, outcome = "dense", "window_too_dense"
		}
		if fact.ActorUID != actor || fact.TenantID != "tenant-a" || fact.Outcome != outcome || fact.CursorPresent != (i > 0) || fact.Leaked {
			t.Fatalf("blocked audit %d = %+v", i, fact)
		}
	}
}
