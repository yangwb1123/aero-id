package http

import (
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/aero/aero-id/internal/domain"
	apperr "github.com/aero/aero-id/internal/pkg/errors"
	"github.com/aero/aero-id/internal/pkg/httpx"
	"github.com/aero/aero-id/internal/pkg/idgen"
	"github.com/aero/aero-id/internal/service"
	"github.com/gin-gonic/gin"
)

type TaskExceptionHandler struct{ tasks service.TaskExceptionService }

func NewTaskExceptionHandler(tasks service.TaskExceptionService) *TaskExceptionHandler {
	return &TaskExceptionHandler{tasks: tasks}
}

func (h *TaskExceptionHandler) RegisterRoutes(routes Routes) {
	routes.ControlPlane.GET("/task-exceptions", h.List)
}

func (h *TaskExceptionHandler) List(c *gin.Context) {
	ctx, cancel := service.TaskExceptionReadContext(c.Request.Context())
	defer cancel()
	c.Header("Cache-Control", "no-store")
	query, err := parseTaskExceptionQuery(c.Request.URL.RawQuery)
	if err != nil {
		httpx.WriteError(c, err)
		return
	}
	if h.tasks == nil {
		httpx.WriteError(c, apperr.Unavailable("task_exceptions.read_unavailable", "task exception reads are unavailable"))
		return
	}
	page, err := h.tasks.ListTaskExceptions(ctx, query)
	if err != nil {
		httpx.WriteError(c, err)
		return
	}
	if ctx.Err() != nil {
		httpx.WriteError(c, apperr.Unavailable("task_exceptions.read_failed", "task exception read or audit persistence failed"))
		return
	}
	items := make([]domain.TaskException, len(page.Items))
	for i, item := range page.Items {
		item.CreatedAt = item.CreatedAt.UTC()
		item.UpdatedAt = item.UpdatedAt.UTC()
		items[i] = item
	}
	next := ""
	if page.NextCursor != (domain.ID{}) {
		next = page.NextCursor.String()
		if query.Class == domain.TaskExceptionAuthorizationBlocked {
			next = taskExceptionAuthorizationCursorPrefix + next
		}
	}
	httpx.OK(c, gin.H{"items": items, "next_cursor": next})
}

const (
	maxTaskExceptionQueryBytes             = 512
	taskExceptionAuthorizationCursorPrefix = string(domain.TaskExceptionAuthorizationBlocked) + ":"
)

var taskExceptionTimeFormat = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(\.[0-9]{1,9})?(Z|[+-]([01][0-9]|2[0-3]):[0-5][0-9])$`)

func parseTaskExceptionQuery(raw string) (domain.TaskExceptionQuery, error) {
	invalid := apperr.BadRequest("task_exceptions.query_invalid", "task exception window or page is invalid")
	if len(raw) > maxTaskExceptionQueryBytes {
		return domain.TaskExceptionQuery{}, invalid
	}
	values, err := url.ParseQuery(raw)
	if err != nil || !validTaskExceptionQueryKeys(values) {
		return domain.TaskExceptionQuery{}, invalid
	}
	from, fromOK := parseTaskExceptionTime(values.Get("from"))
	to, toOK := parseTaskExceptionTime(values.Get("to"))
	limit, limitOK := parseTaskExceptionLimit(values.Get("limit"))
	class := domain.TaskExceptionClass(values.Get("class"))
	cursor, cursorOK := parseTaskExceptionCursor(values.Get("cursor"), class)
	query := domain.TaskExceptionQuery{Kind: domain.TaskExceptionKind(values.Get("kind")), Class: class,
		From: from, To: to, Limit: limit, Cursor: cursor}
	if !fromOK || !toOK || !limitOK || !cursorOK || !query.Valid() {
		return domain.TaskExceptionQuery{}, invalid
	}
	return query, nil
}

func validTaskExceptionQueryKeys(values url.Values) bool {
	for key, value := range values {
		if len(value) != 1 || value[0] == "" {
			return false
		}
		switch key {
		case "kind", "class", "from", "to", "limit", "cursor":
		default:
			return false
		}
	}
	return true
}

func parseTaskExceptionTime(raw string) (time.Time, bool) {
	if !taskExceptionTimeFormat.MatchString(raw) {
		return time.Time{}, false
	}
	parsed, err := time.Parse(time.RFC3339Nano, raw)
	return parsed.UTC(), err == nil
}

func parseTaskExceptionLimit(raw string) (int, bool) {
	if raw == "" {
		return 50, true
	}
	limit, err := strconv.Atoi(raw)
	return limit, err == nil && strconv.Itoa(limit) == raw
}

func parseTaskExceptionCursor(raw string, class domain.TaskExceptionClass) (domain.ID, bool) {
	if raw == "" {
		return domain.ID{}, true
	}
	if class == domain.TaskExceptionAuthorizationBlocked {
		var hasPrefix bool
		raw, hasPrefix = strings.CutPrefix(raw, taskExceptionAuthorizationCursorPrefix)
		if !hasPrefix {
			return domain.ID{}, false
		}
	}
	id, err := idgen.Parse(raw)
	return id, err == nil && id.String() == raw
}
