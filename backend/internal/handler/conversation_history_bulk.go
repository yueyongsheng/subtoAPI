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

func (h *HistoryHandler) AdminBulkPreview(c *gin.Context) { h.adminBulk(c, false) }
func (h *HistoryHandler) AdminBulkDelete(c *gin.Context)  { h.adminBulk(c, true) }

func (h *HistoryHandler) adminBulk(c *gin.Context, apply bool) {
	h.handle(c, true, func(ctx context.Context, actor int64) (any, error) {
		owner, err := strconv.ParseInt(c.Param("id"), 10, 64)
		var in struct {
			conversation.BulkTarget
			Confirm       bool   `json:"confirm"`
			ConfirmUserID int64  `json:"confirm_user_id"`
			Token         string `json:"token"`
		}
		dec := json.NewDecoder(c.Request.Body)
		dec.DisallowUnknownFields()
		if err != nil || owner <= 0 || c.Request.Method != http.MethodPost || dec.Decode(&in) != nil || dec.Decode(new(any)) != io.EOF || in.Confirm != apply {
			return nil, conversation.ErrInvalid
		}
		if !apply {
			if in.Token != "" || in.ConfirmUserID != 0 {
				return nil, conversation.ErrInvalid
			}
			middleware.SetAuditAction(c, "admin.history.bulk.preview")
			return h.history.AdminBulkPreview(ctx, actor, owner, in.BulkTarget)
		}
		if in.Token == "" || (in.Scope == "account" && in.ConfirmUserID != owner) || (in.Scope != "account" && in.ConfirmUserID != 0) {
			return nil, conversation.ErrInvalid
		}
		middleware.SetAuditAction(c, "admin.history.bulk.delete")
		result, err := h.history.AdminBulkDelete(ctx, actor, owner, in.BulkTarget, in.Token)
		if err != nil {
			return nil, err
		}
		middleware.SetAuditExtra(c, map[string]any{"history_scope": in.Scope, "key_count": result.Keys, "thread_count": result.Threads, "matched_count": result.Turns, "report_count": result.Reports, "confirm": true})
		return result, nil
	})
}
