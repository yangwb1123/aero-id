//go:build integration

package service

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/aero/aero-id/internal/domain"
	"github.com/aero/aero-id/internal/pkg/idgen"
	"github.com/aero/aero-id/internal/repository"
	"github.com/aero/aero-id/internal/repository/testpg"
)

const deadLetterWorklistTestKey = "integration-callback-worklist-key-0123456789abcdef"

type deadLetterWorklistTrace struct {
	logger.Interface
	mu         sync.Mutex
	statements []string
}

func (l *deadLetterWorklistTrace) Trace(_ context.Context, _ time.Time, query func() (string, int64), _ error) {
	sql, _ := query()
	l.mu.Lock()
	defer l.mu.Unlock()
	l.statements = append(l.statements, strings.ToLower(sql))
}

func deadLetterWorklistFact() *domain.AuditFact {
	id := idgen.NewID()
	return &domain.AuditFact{ID: id, EventID: id, Source: "aero-id", SourceRegion: "local",
		PartitionKey: "tenant-a:cb", TenantID: "tenant-a", ActorUID: "u-1",
		Action: "callback.deliveries.dead_letters.read", ResourceType: "callback_delivery_worklist",
		ResourceID: "dead_letter", OccurredAt: time.Now().UTC(), Payload: map[string]any{}}
}

func deadLetterWorklistReader(db *gorm.DB, key string) repository.CallbackDeadLetterReader {
	ledger := repository.NewAuditLedgerRepository(db, repository.AuditLedgerConfig{SigningKey: key})
	return repository.NewCallbackRepository(db, ledger).(repository.CallbackDeadLetterReader)
}

func countDeadLetterWorklistAudit(t *testing.T, db *gorm.DB, eventID domain.ID) (int64, int64) {
	t.Helper()
	var result struct{ Ledger, Publications int64 }
	err := db.Raw(`SELECT count(*) AS ledger, count(p.fact_id) AS publications
		FROM audit_ledger AS l LEFT JOIN audit_publications AS p ON p.fact_id = l.id
		WHERE l.event_id = ?`, eventID).Scan(&result).Error
	if err != nil {
		t.Fatal(err)
	}
	return result.Ledger, result.Publications
}

func seedDeadLetterWorklist(t *testing.T, db *gorm.DB, repo repository.CallbackRepository) ([]domain.ID, []domain.ID) {
	t.Helper()
	subs := make([]domain.ID, 4)
	for i := range subs {
		sub := &domain.CallbackSubscription{ID: idgen.NewID(), OwnerUID: "u-1", TenantID: "tenant-a",
			Endpoint: "https://callback.invalid/PRIVATE-ENDPOINT", SecretCiphertext: "PRIVATE-CIPHERTEXT"}
		switch i {
		case 2:
			sub.TenantID = "tenant-b"
		case 3:
			sub.OwnerUID = "u-2"
		}
		sub.EventTypes = []string{}
		if err := repo.CreateSubscription(t.Context(), sub); err != nil {
			t.Fatal(err)
		}
		subs[i] = sub.ID
	}
	ids := make([]domain.ID, 6)
	for i, sub := range []int{0, 1, 0, 1, 2, 3} {
		id, err := idgen.Parse(fmt.Sprintf("01800000-0000-7000-8000-%012x", i+1))
		if err != nil {
			t.Fatal(err)
		}
		ids[i] = id
		delivery := &domain.CallbackDelivery{ID: id, SubscriptionID: subs[sub], EventID: idgen.NewID(),
			Action: "account.provisioned", Payload: map[string]any{"secret": "PRIVATE-PAYLOAD"},
			CreatedAt: time.Now().Add(-time.Duration(i) * time.Hour)}
		if err := repo.EnqueueDelivery(t.Context(), delivery); err != nil {
			t.Fatal(err)
		}
		if i != 2 {
			err = db.Exec("UPDATE callback_deliveries SET status = 'dead_letter', response_body = ? WHERE id = ?",
				"PRIVATE-RESPONSE", id).Error
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	return subs, ids
}

func TestCallbackDeadLetterWorklistPostgresScopeAuditAndPlan(t *testing.T) {
	db := testpg.Start(t)
	testpg.Migrate(t, db, filepath.Join(testpg.RepoRoot(t), "migrations"))
	ledger := repository.NewAuditLedgerRepository(db, repository.AuditLedgerConfig{SigningKey: deadLetterWorklistTestKey})
	base := repository.NewCallbackRepository(db, ledger)
	subs, ids := seedDeadLetterWorklist(t, db, base)
	trace := &deadLetterWorklistTrace{Interface: logger.Default}
	repo := deadLetterWorklistReader(db.Session(&gorm.Session{Logger: trace}), deadLetterWorklistTestKey)
	t.Run("current owner tenant and state across subscriptions", func(t *testing.T) {
		page := domain.Page{Limit: 2}
		for i, expected := range [][]domain.ID{{ids[3], ids[1]}, {ids[0]}, {}} {
			fact := deadLetterWorklistFact()
			items, next, err := repo.ListDeadLetterMetadataWithAudit(t.Context(), "u-1", "tenant-a", page, fact)
			if err != nil || items == nil || len(items) != len(expected) {
				t.Fatalf("page %d: %v/%s %v", i, items, next, err)
			}
			for j, item := range items {
				if item.ID != expected[j] || item.Status != "dead_letter" || item.TenantID != "tenant-a" ||
					(item.SubscriptionID != subs[0] && item.SubscriptionID != subs[1]) {
					t.Fatalf("page %d row %d: %+v", i, j, item)
				}
			}
			if i == 0 && next != ids[1].String() || i > 0 && next != "" {
				t.Fatalf("page %d next=%s", i, next)
			}
			ledger, pub := countDeadLetterWorklistAudit(t, db, fact.EventID)
			if ledger != 1 || pub != 1 {
				t.Fatalf("page %d missing read audit: %d/%d", i, ledger, pub)
			}
			page.Cursor = next
			if i == 1 {
				page.Cursor = ids[0].String()
			}
		}
	})
	t.Run("audit failure returns no items or cursor", func(t *testing.T) {
		keyless := deadLetterWorklistReader(db, "")
		fact := deadLetterWorklistFact()
		items, next, err := keyless.ListDeadLetterMetadataWithAudit(t.Context(), "u-1", "tenant-a", domain.Page{Limit: 2}, fact)
		if err == nil || items != nil || next != "" {
			t.Fatalf("partial unaudited response: %v/%s %v", items, next, err)
		}
		ledger, pub := countDeadLetterWorklistAudit(t, db, fact.EventID)
		if ledger != 0 || pub != 0 {
			t.Fatal("failed audit left rows")
		}
	})
	t.Run("database statement timeout aborts blocked read", func(t *testing.T) {
		blocking := db.Begin()
		defer func() { _ = blocking.Rollback().Error }()
		if err := blocking.Exec("LOCK TABLE callback_deliveries IN ACCESS EXCLUSIVE MODE").Error; err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		fact := deadLetterWorklistFact()
		items, next, err := repo.ListDeadLetterMetadataWithAudit(ctx, "u-1", "tenant-a", domain.Page{Limit: 2}, fact)
		var dbErr *pgconn.PgError
		if !errors.As(err, &dbErr) || dbErr.Code != "57014" || !strings.Contains(dbErr.Message, "statement timeout") ||
			items != nil || next != "" {
			t.Fatalf("blocked query: %v/%s %v", items, next, err)
		}
		ledger, pub := countDeadLetterWorklistAudit(t, db, fact.EventID)
		if ledger != 0 || pub != 0 {
			t.Fatal("failed query produced successful-read audit")
		}
	})
	t.Run("seeded actual query plan and metadata projection", func(t *testing.T) {
		seedDeadLetterPlan(t, db, subs)
		fact := deadLetterWorklistFact()
		items, next, err := repo.ListDeadLetterMetadataWithAudit(t.Context(), "u-1", "tenant-a", domain.Page{Limit: 50}, fact)
		if err != nil || len(items) != 50 || next != items[49].ID.String() {
			t.Fatalf("seeded result=%d/%s %v", len(items), next, err)
		}
		query := deadLetterWorklistSQL(t, trace)
		var rows []string
		if err := db.Raw("EXPLAIN (ANALYZE, BUFFERS) " + query).Scan(&rows).Error; err != nil {
			t.Fatal(err)
		}
		plan := strings.Join(rows, "\n")
		t.Logf("PostgreSQL plan, 40,000 foreign rows + 800 owned generated rows (+6 fixtures):\n%s", plan)
		if !strings.Contains(plan, "idx_callback_deliveries_subscription_status_keyset") ||
			strings.Contains(plan, "callback_deliveries_pkey") {
			t.Fatal("seeded PostgreSQL plan did not use exclusively scoped delivery keysets")
		}
	})
}

func seedDeadLetterPlan(t *testing.T, db *gorm.DB, subs []domain.ID) {
	t.Helper()
	statements := []string{
		`INSERT INTO callback_subscriptions (id, owner_uid, tenant_id, endpoint, secret_ciphertext)
		 SELECT md5('foreign-sub:' || i)::uuid, CASE WHEN i % 2 = 0 THEN 'u-1' ELSE 'u-2' END,
		        CASE WHEN i % 2 = 0 THEN 'tenant-b' ELSE 'tenant-a' END, 'fixture', 'fixture'
		 FROM generate_series(1, 200) AS i`,
		`INSERT INTO callback_deliveries (id, subscription_id, event_id, action, status, payload)
		 SELECT md5('foreign-del:' || i)::uuid, md5('foreign-sub:' || (((i - 1) % 200) + 1))::uuid,
		        md5('foreign-event:' || i)::uuid, 'account.provisioned',
		        CASE WHEN i % 3 = 0 THEN 'pending' ELSE 'dead_letter' END, '{}'
		 FROM generate_series(1, 40000) AS i`,
	}
	for _, sql := range statements {
		if err := db.Exec(sql).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, sub := range subs[:2] {
		err := db.Exec(`INSERT INTO callback_deliveries (id, subscription_id, event_id, action, status, payload)
		 SELECT md5('owned-del:' || ? || i)::uuid, ?, md5('owned-event:' || ? || i)::uuid,
		        'account.provisioned', CASE WHEN i % 2 = 0 THEN 'dead_letter' ELSE 'pending' END, '{}'
		 FROM generate_series(1, 400) AS i`, sub.String(), sub, sub.String()).Error
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Exec("ANALYZE callback_subscriptions; ANALYZE callback_deliveries").Error; err != nil {
		t.Fatal(err)
	}
}

func deadLetterWorklistSQL(t *testing.T, trace *deadLetterWorklistTrace) string {
	t.Helper()
	trace.mu.Lock()
	defer trace.mu.Unlock()
	var query string
	for _, sql := range trace.statements {
		if !strings.Contains(sql, "join lateral") {
			continue
		}
		for _, forbidden := range []string{"payload", "response_body", "secret_ciphertext", "endpoint", "lease_owner", "select *", "d.*"} {
			if strings.Contains(sql, forbidden) {
				t.Fatalf("worklist SQL read %s: %s", forbidden, sql)
			}
		}
		query = sql
	}
	if query == "" {
		t.Fatal("worklist query was not observed")
	}
	return query
}
