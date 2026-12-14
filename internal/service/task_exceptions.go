package service

import (
	"context"
	"time"

	"github.com/aero/aero-id/internal/domain"
	apperr "github.com/aero/aero-id/internal/pkg/errors"
	"github.com/aero/aero-id/internal/repository"
)

type TaskExceptionService interface {
	ListTaskExceptions(context.Context, domain.TaskExceptionQuery) (domain.TaskExceptionPage, error)
}

type taskExceptionService struct {
	repo   repository.TaskExceptionRepository
	region string
}

func NewTaskExceptionService(repo repository.TaskExceptionRepository, region string) TaskExceptionService {
	return &taskExceptionService{repo: repo, region: region}
}

func TaskExceptionReadContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, 3*time.Second)
}

func (s *taskExceptionService) ListTaskExceptions(ctx context.Context, query domain.TaskExceptionQuery) (domain.TaskExceptionPage, error) {
	ctx, cancel := TaskExceptionReadContext(ctx)
	defer cancel()
	identity, err := verifiedControlPlaneIdentity(ctx)
	if err != nil {
		return domain.TaskExceptionPage{}, err
	}
	if !query.Valid() {
		return domain.TaskExceptionPage{}, apperr.BadRequest("task_exceptions.query_invalid", "task exception window or page is invalid")
	}
	if s.repo == nil || isNilExecutionDependency(s.repo) {
		return domain.TaskExceptionPage{}, apperr.Unavailable("task_exceptions.read_unavailable", "task exception reads are unavailable")
	}
	fact := taskExceptionReadFact(ctx, query, s.region)
	page, err := s.repo.ListTaskExceptionsWithAudit(ctx, identity.UID, identity.TenantID, query, fact)
	if err != nil {
		return domain.TaskExceptionPage{}, taskExceptionReadFailed().Wrap(err)
	}
	if ctx.Err() != nil || !validTaskExceptionPage(page, query) {
		return domain.TaskExceptionPage{}, taskExceptionReadFailed()
	}
	if page.Dense {
		return domain.TaskExceptionPage{}, apperr.BadRequest("task_exceptions.window_too_dense",
			"choose a narrower creation window because it contains too many tasks")
	}
	return page, nil
}

func taskExceptionReadFailed() *apperr.AppError {
	return apperr.Unavailable("task_exceptions.read_failed", "task exception read or audit persistence failed")
}

func validTaskExceptionPage(page domain.TaskExceptionPage, query domain.TaskExceptionQuery) bool {
	if len(page.Items) > query.Limit || (page.Dense && len(page.Items) != 0) {
		return false
	}
	previous := query.Cursor
	for _, item := range page.Items {
		if !validTaskExceptionItem(item, query, previous) {
			return false
		}
		previous = item.ID
	}
	return page.NextCursor == (domain.ID{}) || (len(page.Items) == query.Limit && page.NextCursor == previous)
}

func validTaskExceptionItem(item domain.TaskException, query domain.TaskExceptionQuery, previous domain.ID) bool {
	return item.ID != (domain.ID{}) && item.Kind == query.Kind && matchesTaskExceptionClass(item, query.Class) &&
		!item.CreatedAt.Before(query.From) && item.CreatedAt.Before(query.To) && !item.UpdatedAt.IsZero() &&
		(previous == (domain.ID{}) || item.ID.String() < previous.String())
}

func matchesTaskExceptionClass(item domain.TaskException, class domain.TaskExceptionClass) bool {
	if class == domain.TaskExceptionAuthorizationBlocked {
		return (item.Status == string(domain.OperationRequested) || item.Status == string(domain.OperationWaiting)) &&
			(item.ErrorCode == domain.TaskExceptionAuthorizationDeniedCode || item.ErrorCode == domain.TaskExceptionAuthorizationUnavailableCode)
	}
	return item.Status == "unknown" && item.ErrorCode == ""
}

func taskExceptionReadFact(ctx context.Context, query domain.TaskExceptionQuery, region string) *domain.AuditFact {
	payload := map[string]any{"kind": query.Kind, "page_limit": query.Limit,
		"from_present": true, "to_present": true, "cursor_present": query.Cursor != (domain.ID{})}
	if query.Class == domain.TaskExceptionAuthorizationBlocked {
		payload["mode"] = string(query.Class)
	} else {
		payload["status"] = "unknown"
	}
	fact := buildAuditFact(ctx, AuditFactInput{
		Source: "aero-id", SourceRegion: region, Action: "task_exceptions.read",
		ResourceType: "task_exception_worklist", ResourceID: string(query.Kind),
		Payload: payload,
	})
	fact.EventID = fact.ID
	return fact
}
