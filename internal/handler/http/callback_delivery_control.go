package http

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"github.com/aero/aero-id/internal/domain"
	apperr "github.com/aero/aero-id/internal/pkg/errors"
	"github.com/aero/aero-id/internal/pkg/httpx"
	"github.com/aero/aero-id/internal/service"
)

const maxCallbackDeliveryControlBody = 1024

type CallbackDeliveryControlHandler struct {
	control service.CallbackDeliveryControlService
}

func NewCallbackDeliveryControlHandler(control service.CallbackDeliveryControlService) *CallbackDeliveryControlHandler {
	return &CallbackDeliveryControlHandler{control: control}
}

func (h *CallbackDeliveryControlHandler) RegisterRoutes(routes Routes) {
	routes.ControlPlane.GET("/admin/callback-subscriptions/:id/delivery-state", h.Get)
	routes.ControlPlane.PATCH("/admin/callback-subscriptions/:id/delivery-state", h.Patch)
}

func (h *CallbackDeliveryControlHandler) Get(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	ctx, cancel := service.CallbackDeliveryControlContext(c.Request.Context())
	defer cancel()
	id, err := httpx.ParseIDFromParam(c, "id")
	if err != nil {
		httpx.WriteError(c, err)
		return
	}
	if h.control == nil {
		httpx.WriteError(c, unavailableCallbackDeliveryControl())
		return
	}
	state, err := h.control.GetDeliveryState(ctx, id)
	writeCallbackDeliveryControlState(ctx, c, id, state, err)
}

func (h *CallbackDeliveryControlHandler) Patch(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	ctx, cancel := service.CallbackDeliveryControlContext(c.Request.Context())
	defer cancel()
	id, err := httpx.ParseIDFromParam(c, "id")
	if err != nil {
		httpx.WriteError(c, err)
		return
	}
	if h.control == nil {
		httpx.WriteError(c, unavailableCallbackDeliveryControl())
		return
	}
	paused, revision, err := readCallbackDeliveryControlPatch(ctx, c)
	if err != nil {
		httpx.WriteError(c, err)
		return
	}
	state, err := h.control.SetDeliveryState(ctx, id, paused, revision)
	writeCallbackDeliveryControlState(ctx, c, id, state, err)
}

func unavailableCallbackDeliveryControl() error {
	return apperr.Unavailable("callback.delivery_control_unavailable", "callback delivery control is unavailable")
}

func writeCallbackDeliveryControlState(ctx context.Context, c *gin.Context, id domain.ID,
	state domain.CallbackDeliveryControlState, err error) {
	if err != nil {
		httpx.WriteError(c, err)
		return
	}
	if ctx.Err() != nil || state.SubscriptionID != id || state.Revision <= 0 {
		httpx.WriteError(c, apperr.Unavailable("callback.delivery_control_failed", "callback delivery state could not be verified"))
		return
	}
	httpx.OK(c, gin.H{"subscription_id": state.SubscriptionID.String(), "paused": state.Paused,
		"revision": strconv.FormatInt(state.Revision, 10)})
}

func readCallbackDeliveryControlPatch(ctx context.Context, c *gin.Context) (bool, int64, error) {
	invalid := apperr.BadRequest("callback.delivery_control_request_invalid", "callback delivery control request is invalid or too large")
	if c.Request.Body == nil || c.Request.ContentLength > maxCallbackDeliveryControlBody {
		return false, 0, invalid
	}
	// Request context expiry alone does not interrupt a socket read.
	deadline, _ := ctx.Deadline()
	if err := http.NewResponseController(c.Writer).SetReadDeadline(deadline); err != nil && !errors.Is(err, http.ErrNotSupported) {
		return false, 0, unavailableCallbackDeliveryControl()
	}
	body, err := io.ReadAll(io.LimitReader(c.Request.Body, maxCallbackDeliveryControlBody+1))
	if ctx.Err() != nil {
		return false, 0, apperr.Unavailable("callback.delivery_control_failed", "callback delivery control request expired")
	}
	if err != nil || len(body) > maxCallbackDeliveryControlBody {
		return false, 0, invalid
	}
	paused, revision, valid := decodeCallbackDeliveryControlPatch(body)
	if !valid {
		return false, 0, invalid
	}
	return paused, revision, nil
}

func decodeCallbackDeliveryControlPatch(body []byte) (bool, int64, bool) {
	decoder := json.NewDecoder(bytes.NewReader(body))
	if !takeJSONToken(decoder, json.Delim('{')) {
		return false, 0, false
	}
	fields := readCallbackDeliveryControlFields(decoder)
	if fields == nil || !takeJSONToken(decoder, json.Delim('}')) || !jsonAtEOF(decoder) {
		return false, 0, false
	}
	paused, hasPaused := fields["paused"].(bool)
	expected, hasExpected := fields["expected_revision"].(string)
	revision, err := strconv.ParseInt(expected, 10, 64)
	return paused, revision, hasPaused && hasExpected && err == nil && revision > 0 && strconv.FormatInt(revision, 10) == expected
}

func readCallbackDeliveryControlFields(decoder *json.Decoder) map[string]json.Token {
	fields := make(map[string]json.Token, 2)
	for range 2 {
		token, err := decoder.Token()
		field, ok := token.(string)
		if err != nil || !ok || fields[field] != nil {
			return nil
		}
		value, err := decoder.Token()
		if err != nil || value == nil {
			return nil
		}
		fields[field] = value
	}
	return fields
}
