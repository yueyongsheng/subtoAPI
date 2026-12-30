package handler

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"

	"github.com/Wei-Shaw/sub2api/internal/conversation"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/gin-gonic/gin"
)

func validRecordBody(c *gin.Context, dst any) bool {
	d := json.NewDecoder(c.Request.Body)
	d.DisallowUnknownFields()
	return c.Request.Method == http.MethodPost && d.Decode(dst) == nil && d.Decode(new(any)) == io.EOF
}
func (h *HistoryHandler) AdminRecordPreview(c *gin.Context) { h.adminRecords(c, false) }
func (h *HistoryHandler) AdminRecordApply(c *gin.Context)   { h.adminRecords(c, true) }
func (h *HistoryHandler) adminRecords(c *gin.Context, apply bool) {
	h.handle(c, true, func(ctx context.Context, actor int64) (any, error) {
		var in struct {
			conversation.RecordTarget
			Confirm bool   `json:"confirm"`
			Token   string `json:"token"`
		}
		if !validRecordBody(c, &in) || in.Confirm != apply {
			return nil, conversation.ErrInvalid
		}
		middleware.SetAuditAction(c, "admin.history.recording.preview")
		if apply {
			middleware.SetAuditAction(c, "admin.history.recording.change")
		}
		r, err := h.history.RecordControls(ctx, actor, in.RecordTarget, apply, in.Token)
		if err != nil {
			return nil, err
		}
		middleware.SetAuditExtra(c, map[string]any{"history_scope": in.Scope, "key_count": r.Changed, "matched_count": r.Affected, "confirm": apply})
		return r, nil
	})
}
func (h *HistoryHandler) PauseOwned(c *gin.Context) {
	h.handle(c, false, func(ctx context.Context, user int64) (any, error) {
		var in struct {
			Keys    []conversation.RecordVersion `json:"keys"`
			Confirm bool                         `json:"confirm"`
		}
		if !validRecordBody(c, &in) || !in.Confirm {
			return nil, conversation.ErrInvalid
		}
		if err := h.history.PauseOwned(ctx, user, in.Keys); err != nil {
			return nil, err
		}
		return h.history.Policy(ctx, user, false)
	})
}
func (h *HistoryHandler) AdminRecordEvents(c *gin.Context) {
	h.handle(c, true, func(ctx context.Context, actor int64) (any, error) {
		owner, err := strconv.ParseInt(c.Query("user_id"), 10, 64)
		if err != nil || owner < 0 {
			return nil, conversation.ErrInvalid
		}
		return h.history.RecordEvents(ctx, actor, owner, true)
	})
}
func (h *HistoryHandler) OwnerRecordEvents(c *gin.Context) {
	h.handle(c, false, func(ctx context.Context, owner int64) (any, error) {
		return h.history.RecordEvents(ctx, owner, owner, false)
	})
}
