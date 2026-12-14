package http

import (
	"net/url"
	"strconv"

	"github.com/gin-gonic/gin"

	"github.com/aero/aero-id/internal/domain"
	apperr "github.com/aero/aero-id/internal/pkg/errors"
	"github.com/aero/aero-id/internal/pkg/httpx"
	"github.com/aero/aero-id/internal/service"
)

const maxCallbackDeadLetterQueryBytes = 256

func (h *CallbackHandler) ListDeadLetterDeliveries(c *gin.Context) {
	ctx, cancel := service.CallbackDeadLetterReadContext(c.Request.Context())
	defer cancel()
	c.Header("Cache-Control", "no-store")
	page, err := callbackDeadLetterQuery(c.Request.URL.RawQuery)
	if err != nil {
		httpx.WriteError(c, err)
		return
	}
	reader, ok := h.callbacks.(service.CallbackDeadLetterService)
	if !ok {
		httpx.WriteError(c, apperr.Unavailable("callback.delivery_read_unavailable", "callback delivery reads are unavailable"))
		return
	}
	items, next, err := reader.ListDeadLetterDeliveries(ctx, page)
	if err != nil {
		httpx.WriteError(c, err)
		return
	}
	if ctx.Err() != nil {
		httpx.WriteError(c, apperr.Unavailable("callback.delivery_read_failed", "callback delivery read or audit persistence failed"))
		return
	}
	result := make([]callbackDeliveryResponse, len(items))
	for i, item := range items {
		result[i] = callbackDeliveryResponseOf(item)
	}
	httpx.OK(c, gin.H{"deliveries": result, "next_cursor": next})
}

func callbackDeadLetterQuery(raw string) (domain.Page, error) {
	invalid := apperr.BadRequest("callback.dead_letter_query_invalid", "callback dead-letter page query is invalid")
	if len(raw) > maxCallbackDeadLetterQueryBytes {
		return domain.Page{}, invalid
	}
	query, err := url.ParseQuery(raw)
	if err != nil {
		return domain.Page{}, invalid
	}
	page := domain.Page{}
	for key, values := range query {
		if len(values) != 1 || values[0] == "" {
			return domain.Page{}, invalid
		}
		switch key {
		case "cursor":
			page.Cursor = values[0]
		case "limit":
			limit, valid := callbackDeadLetterLimit(values[0])
			if !valid {
				return domain.Page{}, invalid
			}
			page.Limit = limit
		default:
			return domain.Page{}, invalid
		}
	}
	return page, nil
}

func callbackDeadLetterLimit(raw string) (int, bool) {
	limit, err := strconv.Atoi(raw)
	return limit, err == nil && limit >= 1 && limit <= domain.MaxPageLimit && strconv.Itoa(limit) == raw
}
