package conversation

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/stretchr/testify/require"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type demoSummary struct {
	calls atomic.Int32
	fail  bool
	last  string
}

func (g *demoSummary) Options(context.Context, int64, int64) (SummaryOptions, error) {
	return SummaryOptions{Group: "demo", GroupID: 7, Models: []SummaryModel{{ID: "gpt-6.3-astra", Efforts: []string{"low", "xhigh"}}}}, nil
}
func (g *demoSummary) Generate(_ context.Context, user, key, group int64, model, effort, instructions string, data []byte) (string, error) {
	g.calls.Add(1)
	g.last = string(data)
	if g.fail || user != 1 || key != 11 || group != 7 || model != "gpt-6.3-astra" || effort != "xhigh" || instructions == "" {
		return "", ErrDenied
	}
	var in []struct {
		Source int `json:"source"`
	}
	_ = json.Unmarshal(data, &in)
	n := 1
	if len(in) > 0 && in[0].Source > 0 {
		n = in[0].Source
	}
	return fmt.Sprintf(`{"headline":"导出测试","overview":"待复核","items":[{"project":"订单","title":"导出","detail":"已提交方案","status":"已完成","sources":[%d]}],"followups":[],"tips":[]}`, n), nil
}
func enableReports(t *testing.T, s *Service) {
	ctx := t.Context()
	p, e := s.Policy(ctx, 1, true)
	require.NoError(t, e)
	require.NotNil(t, p.SummaryEnabled)
	require.False(t, *p.SummaryEnabled)
	*p.SummaryEnabled = true
	require.ErrorIs(t, s.Configure(ctx, 3, p), ErrDenied)
	require.NoError(t, s.Configure(ctx, testAdmin, p))
	p, e = s.Policy(ctx, 1, false)
	require.NoError(t, e)
	require.True(t, *p.SummaryEnabled)
	require.True(t, p.Keys[0].Recording)
}
func addSummaryTurn(t *testing.T, s *Service, key int64, id string) {
	a := collect(t, s, key, id, question, stream("output-"+id+" user@example.invalid"), id)
	ledger(t, s, a)
	require.NoError(t, s.store(t.Context(), a))
}
func summaryRequest() SummaryRequest {
	return SummaryRequest{SummaryScope: SummaryScope{Keys: []int64{11}, Filter: day(11), BillingKey: 11}, Model: "gpt-6.3-astra", Effort: "xhigh", Consent: true}
}
func TestSummaryScopeAndGrants(t *testing.T) {
	s, _ := isolated(t)
	ctx := t.Context()
	g := &demoSummary{}
	req := summaryRequest()
	_, err := s.Preview(ctx, 1, req.SummaryScope, g)
	require.ErrorIs(t, err, ErrDenied)
	enableReports(t, s)
	p, err := s.Preview(ctx, 1, req.SummaryScope, g)
	require.NoError(t, err)
	require.Empty(t, p.Token)
	require.Zero(t, p.Calls)
	_, err = s.Preview(ctx, 3, req.SummaryScope, g)
	require.ErrorIs(t, err, ErrDenied)
	req.Keys = []int64{11, 21}
	_, err = s.Preview(ctx, 1, req.SummaryScope, g)
	require.ErrorIs(t, err, ErrDenied)
	req.Keys = []int64{11, 11}
	_, err = s.Preview(ctx, 1, req.SummaryScope, g)
	require.ErrorIs(t, err, ErrInvalid)
	req.Keys = []int64{12}
	_, err = s.Preview(ctx, 1, req.SummaryScope, g)
	require.ErrorIs(t, err, ErrInvalid)
	for i := 0; i < 22; i++ {
		addSummaryTurn(t, s, 11, fmt.Sprint(i))
	}
	addSummaryTurn(t, s, 12, "other")
	req.Keys = []int64{12, 11}
	req.Filter.Page = 2
	p, err = s.Preview(ctx, 1, req.SummaryScope, g)
	require.NoError(t, err)
	require.Equal(t, 23, p.Turns)
	require.Equal(t, 23, p.Threads)
	require.Len(t, p.Counts, 2)
	req.Keys = []int64{11, 12}
	req.Token = p.Token
	req.Consent = false
	_, err = s.StartSummary(ctx, 1, req, g)
	require.ErrorIs(t, err, ErrInvalid)
	req.Consent = true
	req.Effort = "ultra"
	_, err = s.StartSummary(ctx, 1, req, g)
	require.ErrorIs(t, err, ErrSummaryModel)
	req.Effort = "xhigh"
	req.Filter.Model = "no-such-model"
	_, err = s.StartSummary(ctx, 1, req, g)
	require.ErrorIs(t, err, ErrScopeChanged)
	req.Filter.Model = ""
	req.Filter.Keyword = "output-other"
	p, err = s.Preview(ctx, 1, req.SummaryScope, g)
	require.NoError(t, err)
	require.Equal(t, 1, p.Turns)
	require.Zero(t, g.calls.Load())
}
func TestSummaryReportLifecycle(t *testing.T) {
	s, _ := isolated(t)
	ctx := t.Context()
	enableReports(t, s)
	g := &demoSummary{}
	req := summaryRequest()
	addSummaryTurn(t, s, 11, "first")
	addSummaryTurn(t, s, 12, "excluded")
	p, e := s.Preview(ctx, 1, req.SummaryScope, g)
	require.NoError(t, e)
	req.Token = p.Token
	info, e := s.StartSummary(ctx, 1, req, g)
	require.NoError(t, e)
	s.workers.Wait()
	require.Equal(t, int32(1), g.calls.Load())
	require.NotContains(t, g.last, "excluded")
	require.NotContains(t, g.last, "user@example.invalid")
	require.NotContains(t, g.last, "Orders")
	again, e := s.StartSummary(ctx, 1, req, g)
	require.NoError(t, e)
	require.Equal(t, info.ID, again.ID)
	require.Equal(t, "ready", again.State)
	p, e = s.Preview(ctx, 1, req.SummaryScope, g)
	require.NoError(t, e)
	require.Len(t, p.Existing, 1)
	report, e := s.Report(ctx, 1, info.ID)
	require.NoError(t, e)
	require.Equal(t, "待核实", report.Content.Items[0].Status)
	require.Equal(t, []int64{11}, report.SourceKeys)
	src, e := s.ReportSource(ctx, 1, info.ID, 1)
	require.NoError(t, e)
	require.Contains(t, src.Answer, "output-first")
	_, e = s.ReportSource(ctx, 1, info.ID, 2)
	require.ErrorIs(t, e, ErrDenied)
	_, e = s.Report(ctx, 3, info.ID)
	require.ErrorIs(t, e, ErrDenied)
	_, e = s.ReportSource(ctx, 2, info.ID, 1)
	require.ErrorIs(t, e, ErrDenied)
	addSummaryTurn(t, s, 11, "new")
	_, e = s.StartSummary(ctx, 1, req, g)
	require.ErrorIs(t, e, ErrScopeChanged)
	require.Equal(t, int32(1), g.calls.Load())
	_, e = s.db.Exec(`DELETE FROM conversation_turns WHERE id=$1`, src.ID)
	require.NoError(t, e)
	_, e = s.Report(ctx, 1, info.ID)
	require.ErrorIs(t, e, ErrDenied)
	require.NoError(t, s.sweep(ctx))
	var count int
	require.NoError(t, s.db.QueryRow(`SELECT count(*) FROM conversation_reports`).Scan(&count))
	require.Zero(t, count)
}
func TestSummaryFailureAndRevocation(t *testing.T) {
	s, _ := isolated(t)
	ctx := t.Context()
	enableReports(t, s)
	g := &demoSummary{fail: true}
	req := summaryRequest()
	addSummaryTurn(t, s, 11, "first")
	p, e := s.Preview(ctx, 1, req.SummaryScope, g)
	require.NoError(t, e)
	req.Token = p.Token
	info, e := s.StartSummary(ctx, 1, req, g)
	require.NoError(t, e)
	s.workers.Wait()
	_, e = s.StartSummary(ctx, 1, req, g)
	require.ErrorIs(t, e, ErrScopeChanged)
	require.Equal(t, int32(1), g.calls.Load())
	req.Retry = info.ID
	g.fail = false
	info, e = s.StartSummary(ctx, 1, req, g)
	require.NoError(t, e)
	s.workers.Wait()
	report, e := s.Report(ctx, 1, info.ID)
	require.NoError(t, e)
	require.NotNil(t, report.Content)
	policy, e := s.Policy(ctx, 1, true)
	require.NoError(t, e)
	*policy.SummaryEnabled = false
	require.NoError(t, s.Configure(ctx, testAdmin, policy))
	_, e = s.Report(ctx, 1, info.ID)
	require.ErrorIs(t, e, ErrDenied)
	policy, e = s.Policy(ctx, 1, true)
	require.NoError(t, e)
	require.True(t, policy.Keys[0].Recording)
	*policy.SummaryEnabled = true
	require.NoError(t, s.Configure(ctx, testAdmin, policy))
	_, e = s.Report(ctx, 1, info.ID)
	require.ErrorIs(t, e, ErrDenied)
}
func TestSummaryInvalidReferences(t *testing.T) {
	for _, raw := range []string{`{}`, `{"headline":"hi","items":[{"title":"test","detail":"text","sources":[2]}]}`, strings.Repeat("a", 100000)} {
		_, e := parseSummary(raw, map[int]bool{1: true})
		require.ErrorIs(t, e, ErrInvalid)
	}
}

func TestSummarySegmentAndExpiry(t *testing.T) {
	s, _ := isolated(t)
	ctx := t.Context()
	enableReports(t, s)
	g := &demoSummary{}
	req := summaryRequest()
	for i := 0; i < 6; i++ {
		id := fmt.Sprint(i)
		a := collect(t, s, 11, id, question, stream(strings.Repeat("a ", 15100)), id)
		ledger(t, s, a)
		require.NoError(t, s.store(ctx, a))
	}
	p, e := s.Preview(ctx, 1, req.SummaryScope, g)
	require.NoError(t, e)
	require.Equal(t, 3, p.Calls)
	req.Token = p.Token
	info, e := s.StartSummary(ctx, 1, req, g)
	require.NoError(t, e)
	s.workers.Wait()
	require.Equal(t, int32(3), g.calls.Load())
	report, e := s.Report(ctx, 1, info.ID)
	require.NoError(t, e)
	require.Equal(t, "ready", report.State)
	_, e = s.db.Exec(`UPDATE conversation_turns SET expires_at=$1 WHERE id=(SELECT min(id) FROM conversation_turns)`, time.Now().Add(-time.Second))
	require.NoError(t, e)
	_, e = s.Report(ctx, 1, info.ID)
	require.ErrorIs(t, e, ErrDenied)
	_, e = s.ReportSource(ctx, 1, info.ID, 2)
	require.ErrorIs(t, e, ErrDenied)
}
