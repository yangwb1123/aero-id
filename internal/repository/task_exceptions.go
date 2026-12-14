package repository

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/aero/aero-id/internal/domain"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

type TaskExceptionRepository interface {
	ListTaskExceptionsWithAudit(context.Context, string, string, domain.TaskExceptionQuery, *domain.AuditFact) (domain.TaskExceptionPage, error)
}

type taskExceptionRepository struct {
	db    *gorm.DB
	audit AuditLedgerTransactionalRepository
}

func NewTaskExceptionRepository(db *gorm.DB, audit AuditLedgerTransactionalRepository) TaskExceptionRepository {
	return &taskExceptionRepository{db: db, audit: requireAuditLedger("task exception repository", audit)}
}

// Limit the owner and creation window before applying the class or cursor.
// The extra candidate detects a dense window without returning a partial page.
const taskExceptionPageSQL = `WITH candidates AS MATERIALIZED (
	SELECT id, status, created_at, updated_at, %s AS error_code FROM %s
	WHERE actor_uid = ? AND tenant_id = ? AND created_at >= ? AND created_at < ?
	ORDER BY created_at DESC, id DESC LIMIT 4097
), bounds AS (SELECT count(*) AS candidate_count FROM candidates), page AS (
	SELECT id, status, created_at, updated_at, error_code FROM candidates
	WHERE (SELECT candidate_count <= 4096 FROM bounds) AND %s %s
	ORDER BY id DESC LIMIT ?
)
SELECT candidate_count > 4096 AS dense,
	(SELECT COALESCE(jsonb_agg(page ORDER BY page.id DESC), '[]'::jsonb) FROM page) AS items
FROM bounds`

func (r *taskExceptionRepository) ListTaskExceptionsWithAudit(ctx context.Context, actor, tenant string,
	query domain.TaskExceptionQuery, fact *domain.AuditFact) (domain.TaskExceptionPage, error) {
	if r.db == nil || actor == "" || tenant == "" || !query.Valid() || !taskExceptionAuditMatches(fact, actor, tenant, query) {
		return domain.TaskExceptionPage{}, errors.New("task exception read scope is invalid")
	}
	var page domain.TaskExceptionPage
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("SET LOCAL statement_timeout = '2s'").Error; err != nil {
			return err
		}
		result, err := readTaskExceptionPage(tx, actor, tenant, query)
		if err != nil {
			return err
		}
		page = result
		fact.Payload["outcome"] = "read"
		if page.Dense {
			fact.Payload["outcome"] = "window_too_dense"
		}
		return r.audit.AppendInTx(ctx, tx, fact)
	})
	if err != nil {
		return domain.TaskExceptionPage{}, err
	}
	return page, nil
}

func taskExceptionAuditMatches(fact *domain.AuditFact, actor, tenant string, query domain.TaskExceptionQuery) bool {
	return taskExceptionAuditScopeMatches(fact, actor, tenant, query.Kind) &&
		(query.Class != domain.TaskExceptionAuthorizationBlocked || fact.Payload["mode"] == string(query.Class))
}

func taskExceptionAuditScopeMatches(fact *domain.AuditFact, actor, tenant string, kind domain.TaskExceptionKind) bool {
	return fact != nil && fact.ActorUID == actor && fact.TenantID == tenant &&
		fact.Source == "aero-id" && fact.Action == "task_exceptions.read" && fact.ResourceType == "task_exception_worklist" &&
		fact.ResourceID == string(kind) && fact.ID != (domain.ID{}) && fact.ID == fact.EventID && fact.Payload != nil
}

func readTaskExceptionPage(tx *gorm.DB, actor, tenant string, query domain.TaskExceptionQuery) (domain.TaskExceptionPage, error) {
	table := "operations"
	if query.Kind == domain.TaskExceptionSyncJob {
		table = "sync_jobs"
	}
	args := []any{actor, tenant, taskExceptionTimestampCeiling(query.From), taskExceptionTimestampCeiling(query.To)}
	errorColumn := "''::text"
	predicate := "status = 'unknown'"
	if query.Class == domain.TaskExceptionAuthorizationBlocked {
		errorColumn = "error_code"
		predicate = "status IN ? AND error_code IN ?"
		args = append(args, []string{string(domain.OperationRequested), string(domain.OperationWaiting)},
			[]string{domain.TaskExceptionAuthorizationDeniedCode, domain.TaskExceptionAuthorizationUnavailableCode})
	}
	cursor := ""
	if query.Cursor != (domain.ID{}) {
		cursor = "AND id < ?"
		args = append(args, query.Cursor)
	}
	var row struct {
		Dense bool
		Items datatypes.JSON
	}
	result := tx.Raw(fmt.Sprintf(taskExceptionPageSQL, errorColumn, table, predicate, cursor), append(args, query.Limit+1)...).Scan(&row)
	if result.Error != nil {
		return domain.TaskExceptionPage{}, result.Error
	}
	if result.RowsAffected != 1 {
		return domain.TaskExceptionPage{}, errors.New("task exception query did not return its scope result")
	}
	return decodeTaskExceptionPage(row.Items, row.Dense, query)
}

// PostgreSQL timestamps have microsecond precision. Round both comparisons up
// so >= from and < to preserve the caller's exact nanosecond boundaries.
func taskExceptionTimestampCeiling(value time.Time) time.Time {
	truncated := value.Truncate(time.Microsecond)
	if value.After(truncated) {
		return truncated.Add(time.Microsecond)
	}
	return truncated
}

func decodeTaskExceptionPage(raw []byte, dense bool, query domain.TaskExceptionQuery) (domain.TaskExceptionPage, error) {
	var items []domain.TaskException
	if err := json.Unmarshal(raw, &items); err != nil {
		return domain.TaskExceptionPage{}, err
	}
	if items == nil || len(items) > query.Limit+1 || (dense && len(items) != 0) {
		return domain.TaskExceptionPage{}, errors.New("task exception query returned an invalid page")
	}
	page := domain.TaskExceptionPage{Items: items, Dense: dense}
	for i := range items {
		items[i].Kind = query.Kind
	}
	if len(items) > query.Limit {
		page.Items = items[:query.Limit]
		page.NextCursor = page.Items[query.Limit-1].ID
	}
	return page, nil
}
