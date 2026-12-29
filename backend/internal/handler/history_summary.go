package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/conversation"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ip"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

type historyGateway struct {
	keys           *service.APIKeyService
	catalog        *service.GatewayService
	gateway        *service.OpenAIGatewayService
	engine         *gin.Engine
	trustForwarded bool
	clientIP       string
}
type summaryPrincipal struct {
	owner, key, group int64
	model, effort     string
}
type summaryIdentity struct{}

func (h *HistoryHandler) BindSummaryGateway(keys *service.APIKeyService, catalog *GatewayHandler, openai *OpenAIGatewayHandler, trust bool, chain ...gin.HandlerFunc) {
	engine := gin.New()
	_ = engine.SetTrustedProxies(nil)
	engine.POST("/v1/responses", append(chain, func(c *gin.Context) {
		want, ok := c.Request.Context().Value(summaryIdentity{}).(summaryPrincipal)
		k, auth := middleware.GetAPIKeyFromContext(c)
		if !ok || !auth || k == nil || k.UserID != want.owner || k.ID != want.key || k.Group == nil || k.Group.ID != want.group || !summaryEffortAllowed(k.Group, want.model, want.effort) {
			c.AbortWithStatus(http.StatusForbidden)
			return
		}
		openai.Responses(c)
	})...)
	h.summary = &historyGateway{keys: keys, catalog: catalog.gatewayService, gateway: openai.gatewayService, engine: engine, trustForwarded: trust}
}
func (h *HistoryHandler) summaryFor(c *gin.Context) conversation.SummaryGateway {
	if h.summary == nil {
		return nil
	}
	g := *h.summary
	g.clientIP = ip.GetSecurityClientIP(c, g.trustForwarded)
	return &g
}

var summaryModels = []string{"gpt-6.3-astra", "gpt-6.2-astra", "gpt-6.2-sol", "gpt-6.1-sol", "gpt-6.1-terra"}
var summaryEfforts = []string{"low", "medium", "high", "xhigh", "max"}

func summaryEffortAllowed(group *service.Group, model, effort string) bool {
	if group == nil || !group.IsActive() || group.Platform != service.PlatformOpenAI || !slices.Contains(summaryModels, model) || !slices.Contains(summaryEfforts, effort) || !group.ModelAllowlist.Allows(model) {
		return false
	}
	body, _ := json.Marshal(map[string]any{"model": model, "reasoning": map[string]string{"effort": effort}})
	_, changed, err := service.ApplyOpenAIReasoningEffortPolicy(body, group.MaxReasoningEffort, group.ReasoningEffortMappings, group.MaxReasoningEffortOverLimit)
	return err == nil && !changed
}
func (g *historyGateway) key(ctx context.Context, user, id int64) (*service.APIKey, error) {
	k, err := g.keys.GetByID(ctx, id)
	if err != nil || k == nil || k.UserID != user || k.ID != id || !k.IsActive() || k.IsExpired() || k.IsQuotaExhausted() || k.GroupID == nil || k.Group == nil || k.Group.ID != *k.GroupID || !k.Group.IsActive() || k.Group.Platform != service.PlatformOpenAI {
		return nil, conversation.ErrSummaryModel
	}
	return k, nil
}
func (g *historyGateway) Options(ctx context.Context, user, id int64) (conversation.SummaryOptions, error) {
	k, err := g.key(ctx, user, id)
	if err != nil {
		return conversation.SummaryOptions{}, err
	}
	opt := conversation.SummaryOptions{Group: k.Group.Name, GroupID: *k.GroupID, Models: []conversation.SummaryModel{}}
	models := g.catalog.GetAvailableModels(ctx, k.GroupID, service.PlatformOpenAI)
	for _, m := range summaryModels {
		if (models != nil && !slices.Contains(models, m)) || g.gateway.IsModelRestricted(ctx, *k.GroupID, m) {
			continue
		}
		mapping, _ := g.gateway.ResolveChannelMappingAndRestrict(ctx, k.GroupID, m)
		if mapping.Mapped && mapping.MappedModel != m {
			continue
		}
		model := conversation.SummaryModel{ID: m}
		for _, e := range summaryEfforts {
			if summaryEffortAllowed(k.Group, m, e) {
				model.Efforts = append(model.Efforts, e)
			}
		}
		if len(model.Efforts) > 0 {
			opt.Models = append(opt.Models, model)
		}
	}
	return opt, nil
}

// No client-provided headers, URL, instructions or API key material are forwarded.
// Only the final assistant message is retained. Limit even malformed upstream bodies.
type summaryResponse struct {
	header   http.Header
	status   int
	data     bytes.Buffer
	overflow bool
}

func (w *summaryResponse) Header() http.Header { return w.header }
func (w *summaryResponse) WriteHeader(n int) {
	if w.status == 0 {
		w.status = n
	}
}
func (w *summaryResponse) Flush() {}
func (w *summaryResponse) Write(b []byte) (int, error) {
	w.WriteHeader(http.StatusOK)
	if w.data.Len()+len(b) > 2<<20 {
		w.overflow = true
		return 0, errors.New("summary response too large")
	}
	return w.data.Write(b)
}
func summaryBody(model, effort, instructions string, input []byte) ([]byte, error) {
	return json.Marshal(map[string]any{"model": model, "reasoning": map[string]string{"effort": effort}, "store": false, "stream": false, "instructions": instructions, "input": []any{map[string]any{"role": "user", "content": []any{map[string]string{"type": "input_text", "text": string(input)}}}}})
}
func summaryOutput(data []byte, model string) (string, error) {
	var res struct {
		Model, Status string
		Output        []struct {
			Type, Role, Phase string
			Content           []struct{ Type, Text string }
		}
	}
	if json.Unmarshal(data, &res) != nil || res.Status != "completed" || res.Model != "" && res.Model != model && !strings.HasPrefix(res.Model, model+"-20") {
		return "", conversation.ErrSummaryModel
	}
	var text strings.Builder
	for _, out := range res.Output {
		if out.Type != "message" || out.Role != "assistant" || out.Phase != "" && out.Phase != "final_answer" {
			continue
		}
		text.Reset()
		for _, part := range out.Content {
			if part.Type == "output_text" {
				if _, err := text.WriteString(part.Text); err != nil {
					return "", err
				}
			}
		}
	}
	if text.Len() == 0 {
		return "", conversation.ErrSummaryModel
	}
	return text.String(), nil
}
func (g *historyGateway) Generate(ctx context.Context, user, id, group int64, model, effort, instructions string, input []byte) (string, error) {
	k, err := g.key(ctx, user, id)
	if err != nil || *k.GroupID != group || !summaryEffortAllowed(k.Group, model, effort) || g.gateway.IsModelRestricted(ctx, group, model) {
		return "", conversation.ErrSummaryModel
	}
	body, err := summaryBody(model, effort, instructions, input)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 6*time.Minute)
	defer cancel()
	ctx = context.WithValue(ctx, summaryIdentity{}, summaryPrincipal{user, id, group, model, effort})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "/v1/responses", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.RemoteAddr = net.JoinHostPort(g.clientIP, "0")
	req.Header.Set("Authorization", "Bearer "+k.Key)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "HistorySummary/1")
	w := &summaryResponse{header: make(http.Header)}
	g.engine.ServeHTTP(w, req)
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return w.result(model)
}

func (w *summaryResponse) result(model string) (string, error) {
	if w.overflow {
		return "", conversation.ErrSummaryOutput
	}
	switch w.status {
	case http.StatusOK:
		text, err := summaryOutput(w.data.Bytes(), model)
		if err != nil {
			return "", conversation.ErrSummaryOutput
		}
		return text, nil
	case http.StatusRequestTimeout, http.StatusGatewayTimeout:
		return "", context.DeadlineExceeded
	case http.StatusUnauthorized, http.StatusForbidden:
		return "", conversation.ErrSummaryModel
	case http.StatusPaymentRequired:
		return "", conversation.ErrSummaryBilling
	case http.StatusTooManyRequests:
		return "", conversation.ErrSummaryRateLimit
	default:
		return "", conversation.ErrSummaryUpstream
	}
}
func (h *HistoryHandler) SummaryPreview(c *gin.Context) {
	h.handle(c, false, func(ctx context.Context, user int64) (any, error) {
		var in conversation.SummaryScope
		if c.ShouldBindJSON(&in) != nil {
			return nil, conversation.ErrInvalid
		}
		return h.history.Preview(ctx, user, in, h.summaryFor(c))
	})
}
func (h *HistoryHandler) SummaryGenerate(c *gin.Context) {
	h.handle(c, false, func(ctx context.Context, user int64) (any, error) {
		var in conversation.SummaryRequest
		if c.ShouldBindJSON(&in) != nil {
			return nil, conversation.ErrInvalid
		}
		return h.history.StartSummary(ctx, user, in, h.summaryFor(c))
	})
}
func (h *HistoryHandler) SummaryReports(c *gin.Context) {
	h.handle(c, false, func(ctx context.Context, user int64) (any, error) { return h.history.Reports(ctx, user) })
}
func (h *HistoryHandler) SummaryReport(c *gin.Context) {
	h.handle(c, false, func(ctx context.Context, user int64) (any, error) {
		return h.history.Report(ctx, user, c.Param("report"))
	})
}
func (h *HistoryHandler) SummarySource(c *gin.Context) {
	h.handle(c, false, func(ctx context.Context, user int64) (any, error) {
		n, err := strconv.Atoi(c.Param("number"))
		if err != nil {
			return nil, conversation.ErrInvalid
		}
		return h.history.ReportSource(ctx, user, c.Param("report"), n)
	})
}
