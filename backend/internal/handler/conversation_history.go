package handler

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/conversation"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

type HistoryHandler struct {
	history *conversation.Service
	summary *historyGateway
}

type historyWriter struct {
	gin.ResponseWriter
	tap *conversation.Tap
}

func (w *historyWriter) Write(p []byte) (int, error) {
	n, err := w.ResponseWriter.Write(p)
	if n > 0 {
		w.tap.Observe(p[:n])
	}
	return n, err
}
func (w *historyWriter) WriteString(p string) (int, error) {
	n, err := w.ResponseWriter.WriteString(p)
	if n > 0 {
		w.tap.Observe([]byte(p[:n]))
	}
	return n, err
}
func (w *historyWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// Only inspect a stream on the allowlisted, authenticated Responses path. The
// ordinary handler and its existing writer remain untouched when no grant exists.
func (h *OpenAIGatewayHandler) beginHistory(c *gin.Context, owner, key int64, body []byte, started time.Time) *conversation.Exchange {
	if h.history == nil || !h.history.Member(owner) || c.Request.URL.Path != "/v1/responses" || !openai.IsCodexOfficialClientByHeaders(c.GetHeader("User-Agent"), c.GetHeader("originator")) {
		return nil
	}
	if c.GetHeader("x-openai-subagent") != "" || c.GetHeader("x-codex-parent-thread-id") != "" || conversation.ChildTaskMetadata(c.GetHeader("x-codex-turn-metadata")) {
		h.history.NoteChild(owner, key)
		return nil
	}
	return h.history.BeginLiveStep(owner, key, service.ExtractClientSessionID(c), c.GetHeader("x-codex-turn-metadata"), body, started, c.GetHeader("x-codex-turn-state") != "")
}

// Only authenticated web identities can use this feature. Admin APIs manage
// grants, quotas and deletion by reference, never a tenant's conversation body.
func (h *HistoryHandler) handle(c *gin.Context, admin bool, do func(context.Context, int64) (any, error)) {
	c.Header("Cache-Control", "private, no-store")
	sub, ok := middleware.GetAuthSubjectFromContext(c)
	method := c.GetString("auth_method")
	role, _ := middleware.GetUserRoleFromContext(c)
	if !ok || sub.UserID <= 0 || h == nil || h.history == nil || (method != "" && method != "jwt") || (admin && (method != "jwt" || role != service.RoleAdmin)) {
		response.Forbidden(c, "仅允许已登录的授权用户访问")
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 256<<10)
	timeout := 15 * time.Second
	if c.FullPath() == "/api/v1/history/summary/preview" || c.FullPath() == "/api/v1/history/summary/generate" {
		timeout = 110 * time.Second
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), timeout)
	defer cancel()
	data, err := do(ctx, sub.UserID)
	switch {
	case err == nil:
		response.Success(c, data)
	case errors.Is(err, conversation.ErrDenied):
		response.Forbidden(c, "无访问权限或授权已变更，请刷新页面")
	case errors.Is(err, conversation.ErrInvalid):
		response.BadRequest(c, "设置无效或版本已更新，请重新加载")
	case errors.Is(err, conversation.ErrSummaryModel):
		response.BadRequest(c, "该密钥暂无可用汇总模型或不支持所选强度，请更换结算密钥或模型")
	case errors.Is(err, conversation.ErrSummaryBusy):
		response.Error(c, http.StatusTooManyRequests, "已有汇总正在处理，请稍后查看历史报告")
	case errors.Is(err, conversation.ErrSummarySize):
		response.BadRequest(c, "问答过多，请缩短日期范围或减少所选密钥后重试")
	case errors.Is(err, conversation.ErrScopeChanged):
		response.Error(c, http.StatusConflict, "问答范围或任务状态已变化，请重新核对后确认")
	case errors.Is(err, conversation.ErrNarrow):
		response.BadRequest(c, "关键词搜索一次最多核对 50 轮，请缩短日期范围或指定模型")
	default:
		response.Error(c, http.StatusServiceUnavailable, "对话归档暂不可用，请稍后再试")
	}
}
func (h *HistoryHandler) Settings(c *gin.Context) {
	h.handle(c, false, func(ctx context.Context, user int64) (any, error) { return h.history.Policy(ctx, user, false) })
}
func (h *HistoryHandler) AdminSettings(c *gin.Context) {
	h.handle(c, true, func(ctx context.Context, _ int64) (any, error) {
		id, err := strconv.ParseInt(c.Param("id"), 10, 64)
		if err != nil || id <= 0 {
			return nil, conversation.ErrInvalid
		}
		return h.history.Policy(ctx, id, true)
	})
}
func (h *HistoryHandler) AdminSave(c *gin.Context) {
	h.handle(c, true, func(ctx context.Context, actor int64) (any, error) {
		var p conversation.Policy
		id, err := strconv.ParseInt(c.Param("id"), 10, 64)
		if err != nil || id <= 0 || c.ShouldBindJSON(&p) != nil || p.User != id {
			return nil, conversation.ErrInvalid
		}
		// Old grant forms must not bypass current switch checks or their audit.
		for _, k := range p.Keys {
			if k.AuthorizedStart || k.AuthorizedResume {
				return nil, conversation.ErrInvalid
			}
		}
		if err = h.history.Configure(ctx, actor, p); err != nil {
			return nil, err
		}
		return h.history.Policy(ctx, id, true)
	})
}
func (h *HistoryHandler) Toggle(c *gin.Context) {
	h.handle(c, false, func(ctx context.Context, user int64) (any, error) {
		var in struct {
			Key        int64 `json:"key_id"`
			Generation int64 `json:"generation"`
			Start      *bool `json:"recording"`
			Consent    bool  `json:"consent"`
		}
		if c.ShouldBindJSON(&in) != nil || in.Start == nil {
			return nil, conversation.ErrInvalid
		}
		if err := h.history.Recording(ctx, user, in.Key, in.Generation, *in.Start, in.Consent); err != nil {
			return nil, err
		}
		return h.history.Policy(ctx, user, false)
	})
}
func (h *HistoryHandler) Search(c *gin.Context) {
	h.handle(c, false, func(ctx context.Context, user int64) (any, error) {
		var f conversation.Filter
		if c.ShouldBindJSON(&f) != nil {
			return nil, conversation.ErrInvalid
		}
		return h.history.Search(ctx, user, f)
	})
}
func (h *HistoryHandler) Rename(c *gin.Context) {
	h.handle(c, false, func(ctx context.Context, user int64) (any, error) {
		key, err := strconv.ParseInt(c.Param("key"), 10, 64)
		var in struct {
			Title *string `json:"title"`
		}
		if c.Request.Method != http.MethodPut || err != nil || key <= 0 || c.ShouldBindJSON(&in) != nil || in.Title == nil {
			return nil, conversation.ErrInvalid
		}
		return true, h.history.Rename(ctx, user, key, c.Param("thread"), *in.Title)
	})
}

func historyTarget(c *gin.Context) (int64, int64, error) {
	owner, e1 := strconv.ParseInt(c.Param("id"), 10, 64)
	key, e2 := strconv.ParseInt(c.Param("key"), 10, 64)
	if e1 != nil || e2 != nil || owner <= 0 || key <= 0 {
		return 0, 0, conversation.ErrInvalid
	}
	return owner, key, nil
}

func (h *HistoryHandler) AdminThreads(c *gin.Context) {
	h.handle(c, true, func(ctx context.Context, actor int64) (any, error) {
		owner, key, err := historyTarget(c)
		page, pageErr := strconv.Atoi(c.DefaultQuery("page", "1"))
		if err != nil || pageErr != nil {
			return nil, conversation.ErrInvalid
		}
		return h.history.AdminThreads(ctx, actor, owner, key, page)
	})
}

func (h *HistoryHandler) AdminDelete(c *gin.Context) {
	h.handle(c, true, func(ctx context.Context, actor int64) (any, error) {
		owner, key, err := historyTarget(c)
		var in struct {
			LastID  int64 `json:"last_id"`
			Turns   int   `json:"turns"`
			Confirm bool  `json:"confirm"`
		}
		if err != nil || c.Request.Method != http.MethodDelete || c.ShouldBindJSON(&in) != nil || !in.Confirm {
			return nil, conversation.ErrInvalid
		}
		preview := conversation.ThreadSummary{Thread: c.Param("thread"), LastID: in.LastID, Turns: in.Turns}
		middleware.SetAuditAction(c, "admin.history.thread.delete")
		if err = h.history.AdminDelete(ctx, actor, owner, key, preview); err != nil {
			return nil, err
		}
		middleware.SetAuditExtra(c, map[string]any{"matched_count": in.Turns, "confirm": true})
		return true, nil
	})
}
