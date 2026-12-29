package handler

import (
	"context"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/conversation"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestHistorySummaryModelMatrix(t *testing.T) {
	group := &service.Group{Platform: service.PlatformOpenAI, Status: service.StatusActive}
	require.Len(t, summaryModels, 5)
	require.Len(t, summaryEfforts, 5)
	for _, model := range summaryModels {
		for _, effort := range summaryEfforts {
			t.Run(model+"/"+effort, func(t *testing.T) {
				require.True(t, summaryEffortAllowed(group, model, effort))
				body, err := summaryBody(model, effort, "instructions", []byte("sample"))
				require.NoError(t, err)
				require.Equal(t, model, gjson.GetBytes(body, "model").String())
				require.Equal(t, effort, gjson.GetBytes(body, "reasoning.effort").String())
				require.False(t, gjson.GetBytes(body, "store").Bool())
				require.False(t, gjson.GetBytes(body, "service_tier").Exists())
			})
		}
	}
	for _, e := range []string{"none", "ultra", "disabled", "persistent", "ultrafast"} {
		require.False(t, summaryEffortAllowed(group, summaryModels[0], e))
	}
	group.MaxReasoningEffort = "high"
	group.MaxReasoningEffortOverLimit = service.ReasoningEffortOverLimitDowngrade
	require.False(t, summaryEffortAllowed(group, summaryModels[0], "xhigh"))
	require.True(t, summaryEffortAllowed(group, summaryModels[0], "high"))
	group.ModelAllowlist = service.GroupModelAllowlist{Enabled: true, Models: []string{"gpt-6.1-sol"}}
	require.False(t, summaryEffortAllowed(group, summaryModels[0], "low"))
}
func TestHistorySummaryFinalText(t *testing.T) {
	v, e := summaryOutput([]byte(`{"status":"completed","output":[{"type":"reasoning","content":[{"type":"output_text","text":"hidden"}]},{"type":"message","role":"assistant","phase":"commentary","content":[{"type":"output_text","text":"progress"}]},{"type":"message","role":"assistant","content":[{"type":"output_text","text":"final"}]}]}`), summaryModels[0])
	require.NoError(t, e)
	require.Equal(t, "final", v)
	for _, raw := range []string{`{"status":"completed","output":[]}`, `{"status":"completed","model":"other"}`, `{"status":"incomplete"}`} {
		_, e = summaryOutput([]byte(raw), summaryModels[0])
		require.Error(t, e)
	}
}

func TestHistorySummaryGatewayFailureCategories(t *testing.T) {
	for status, want := range map[int]error{200: conversation.ErrSummaryOutput, 401: conversation.ErrSummaryModel, 402: conversation.ErrSummaryBilling, 403: conversation.ErrSummaryModel, 408: context.DeadlineExceeded, 429: conversation.ErrSummaryRateLimit, 502: conversation.ErrSummaryUpstream, 504: context.DeadlineExceeded} {
		response := &summaryResponse{status: status}
		_, writeErr := response.data.WriteString("private upstream message")
		require.NoError(t, writeErr)
		txt, err := response.result(summaryModels[0])
		require.Empty(t, txt)
		require.ErrorIs(t, err, want)
		require.NotContains(t, err.Error(), "private")
	}
}
