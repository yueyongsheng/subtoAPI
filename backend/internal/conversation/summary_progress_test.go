package conversation

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// Simulate a slow model; the real SQL store and HTTP-facing report data stay in use.
type steppedGateway struct {
	demoSummary
	entered chan struct{}
	resume  chan struct{}
}

func (g *steppedGateway) Generate(ctx context.Context, user, key, group int64, model, effort, instructions string, input []byte) (string, error) {
	select {
	case g.entered <- struct{}{}:
	case <-ctx.Done():
		return "", ctx.Err()
	}
	select {
	case <-g.resume:
	case <-ctx.Done():
		return "", ctx.Err()
	}
	return g.demoSummary.Generate(ctx, user, key, group, model, effort, instructions, input)
}
func TestSummaryProgressAcrossCalls(t *testing.T) {
	s, _ := isolated(t)
	ctx := t.Context()
	enableReports(t, s)
	g := &steppedGateway{entered: make(chan struct{}, 3), resume: make(chan struct{})}
	defer func() { close(g.resume); s.workers.Wait() }()
	for i := range 6 {
		id := fmt.Sprint(i)
		a := collect(t, s, 11, id, question, stream(strings.Repeat("a ", 15100)), id)
		ledger(t, s, a)
		require.NoError(t, s.store(ctx, a))
	}
	req := summaryRequest()
	p, e := s.Preview(ctx, 1, req.SummaryScope, g)
	require.NoError(t, e)
	require.Equal(t, 3, p.Calls)
	req.Token = p.Token
	info, e := s.StartSummary(ctx, 1, req, g)
	require.NoError(t, e)
	check := func(info ReportInfo, stage string, done int) {
		t.Helper()
		b, err := json.Marshal(info)
		require.NoError(t, err)
		var out struct {
			Progress struct {
				Stage            string
				Completed, Total int
			}
		}
		require.NoError(t, json.Unmarshal(b, &out))
		require.Equal(t, stage, out.Progress.Stage)
		require.Equal(t, done, out.Progress.Completed)
		require.Equal(t, 3, out.Progress.Total)
	}
	check(info, "accepted", 0)
	for i, stage := range []string{"analyzing", "analyzing", "merging"} {
		select {
		case <-g.entered:
		case <-time.After(3 * time.Second):
			t.Fatal("model call never started")
		}
		report, e := s.Report(ctx, 1, info.ID)
		require.NoError(t, e)
		require.Nil(t, report.Content)
		check(report.ReportInfo, stage, i)
		list, e := s.Reports(ctx, 1)
		require.NoError(t, e)
		require.Len(t, list, 1)
		check(list[0], stage, i)
		_, e = s.Report(ctx, 3, info.ID)
		require.ErrorIs(t, e, ErrDenied)
		g.resume <- struct{}{}
	}
	s.workers.Wait()
	report, e := s.Report(ctx, 1, info.ID)
	require.NoError(t, e)
	require.Equal(t, "ready", report.State)
	check(report.ReportInfo, "ready", 3)
	require.Equal(t, int32(3), g.calls.Load())
}

type rejectedSummary struct {
	demoSummary
	reason error
}

func (g *rejectedSummary) Generate(context.Context, int64, int64, int64, string, string, string, []byte) (string, error) {
	g.calls.Add(1)
	return "bad private response", g.reason
}
func TestSummaryFailureProgress(t *testing.T) {
	s, _ := isolated(t)
	ctx := t.Context()
	enableReports(t, s)
	addSummaryTurn(t, s, 11, "first")
	req := summaryRequest()
	g := &rejectedSummary{}
	p, e := s.Preview(ctx, 1, req.SummaryScope, g)
	require.NoError(t, e)
	req.Token = p.Token
	for _, tc := range []struct {
		reason error
		want   string
	}{{context.DeadlineExceeded, "timeout"}, {nil, "invalid_output"}, {fmt.Errorf("private error"), "model"}, {context.Canceled, "interrupted"},
		{ErrSummaryModel, "access"}, {ErrSummaryBilling, "billing"}, {ErrSummaryRateLimit, "rate_limit"}, {ErrSummaryOutput, "invalid_output"},
	} {
		g.reason = tc.reason
		info, e := s.StartSummary(ctx, 1, req, g)
		require.NoError(t, e)
		s.workers.Wait()
		got, e := s.Report(ctx, 1, info.ID)
		require.NoError(t, e)
		require.Equal(t, "failed", got.State)
		b, e := json.Marshal(got)
		require.NoError(t, e)
		require.NotContains(t, string(b), "private")
		require.Contains(t, string(b), `"failure":"`+tc.want+`"`)
		require.Equal(t, "analyzing", got.Progress.Stage)
		require.Zero(t, got.Progress.Completed)
		req.Retry = info.ID
	}
	require.Equal(t, int32(8), g.calls.Load())
}

func TestSummarySaveProgressAndLegacyRead(t *testing.T) {
	s, store := isolated(t)
	ctx := t.Context()
	enableReports(t, s)
	addSummaryTurn(t, s, 11, "save")
	req := summaryRequest()
	g := &demoSummary{}
	p, e := s.Preview(ctx, 1, req.SummaryScope, g)
	require.NoError(t, e)
	req.Token = p.Token
	saved := make(chan struct{})
	finish := make(chan struct{})
	store.afterPut = func() { close(saved); <-finish }
	defer func() {
		if finish != nil {
			close(finish)
		}
		s.workers.Wait()
	}()
	info, e := s.StartSummary(ctx, 1, req, g)
	require.NoError(t, e)
	select {
	case <-saved:
	case <-time.After(5 * time.Second):
		t.Fatal("report not saved")
	}
	live, e := s.Report(ctx, 1, info.ID)
	require.NoError(t, e)
	require.Equal(t, "saving", live.Progress.Stage)
	require.Equal(t, 1, live.Progress.Completed)
	require.Nil(t, live.Content)
	close(finish)
	s.workers.Wait()
	finish = nil
	// Pre-progress reports have just the original two encrypted fields.
	opts, e := json.Marshal(struct {
		Scope     SummaryScope
		Selection string
	}{info.Scope, p.Token})
	require.NoError(t, e)
	_, e = s.db.ExecContext(ctx, `UPDATE conversation_reports SET options=$1 WHERE id=$2`, s.seal(reportAAD(1, info.ID), opts), info.ID)
	require.NoError(t, e)
	previous, e := s.Report(ctx, 1, info.ID)
	require.NoError(t, e)
	require.Nil(t, previous.Progress)
	require.NotNil(t, previous.Content)
	reused, e := s.StartSummary(ctx, 1, req, g)
	require.NoError(t, e)
	require.Equal(t, info.ID, reused.ID)
	require.Equal(t, int32(1), g.calls.Load())
}
