package conversation

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"time"
)

type ReportInfo struct {
	ID        string           `json:"id"`
	State     string           `json:"state"`
	Progress  *SummaryProgress `json:"progress,omitempty"`
	CheckedAt time.Time        `json:"checked_at"`
	Model     string           `json:"model"`
	Effort    string           `json:"effort"`
	Turns     int              `json:"turns"`
	Threads   int              `json:"threads"`
	Created   time.Time        `json:"created"`
	Expires   time.Time        `json:"expires"`
	Scope     SummaryScope     `json:"scope"`
	selection string
	object    string
}
type Report struct {
	ReportInfo
	Content    *SummaryContent `json:"content,omitempty"`
	SourceKeys []int64         `json:"source_keys,omitempty"`
}
type reportConfig struct {
	Scope     SummaryScope
	Selection string
	Progress  *SummaryProgress `json:",omitempty"`
}

// Every read and every billable dispatch checks the whole set. An FK cascade
// removing even one source invalidates the report, including during slow I/O.
const validReport = ` r.expires_at>now() AND EXISTS(SELECT 1 FROM conversation_accounts a JOIN users u ON u.id=a.user_id
 WHERE a.user_id=r.user_id AND a.enabled AND a.summary_enabled AND u.status='active' AND u.deleted_at IS NULL)
 AND (SELECT count(*) FROM conversation_keys k JOIN api_keys p ON p.id=k.api_key_id AND p.user_id=k.user_id
 WHERE k.user_id=r.user_id AND k.api_key_id=ANY(r.key_ids) AND k.allowed AND p.deleted_at IS NULL)=cardinality(r.key_ids)
 AND r.source_count=(SELECT count(*) FROM conversation_report_sources s JOIN conversation_turns t ON t.id=s.turn_id
 WHERE s.report_id=r.id AND t.api_key_id=ANY(r.key_ids) AND t.expires_at>now() AND t.status IN ('complete','truncated')
 AND t.prompt_object=s.prompt_object AND COALESCE(t.reply_object,'')=s.reply_object) `

func (s *Service) reportValid(ctx context.Context, user int64, id string) error {
	var ok bool
	if err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM conversation_reports r WHERE r.id=$1 AND r.user_id=$2 AND `+validReport+`)`, id, user).Scan(&ok); err != nil {
		return err
	}
	if !ok {
		return ErrDenied
	}
	return nil
}
func (s *Service) sweepReports(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, `UPDATE conversation_reports SET state='failed' WHERE state='running' AND created_at<now()-interval '21 minutes'`); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM conversation_reports WHERE id IN (SELECT r.id FROM conversation_reports r WHERE NOT (`+validReport+`) LIMIT 200 FOR UPDATE SKIP LOCKED)`)
	return err
}
func (s *Service) Reports(ctx context.Context, user int64) ([]ReportInfo, error) {
	return s.reports(ctx, user, "")
}
func (s *Service) reports(ctx context.Context, user int64, id string) ([]ReportInfo, error) {
	if err := s.summaryAllowed(ctx, user, nil); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT r.id,r.state,r.model,r.effort,r.source_count,r.thread_count,r.created_at,r.expires_at,r.options,COALESCE(r.object_name,'')
 FROM conversation_reports r WHERE r.user_id=$1 AND ($2='' OR r.id::text=$2) AND `+validReport+` ORDER BY r.created_at DESC`, user, id)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []ReportInfo{}
	for rows.Next() {
		var info ReportInfo
		var options []byte
		var config reportConfig
		if err = rows.Scan(&info.ID, &info.State, &info.Model, &info.Effort, &info.Turns, &info.Threads, &info.Created, &info.Expires, &options, &info.object); err != nil {
			return nil, err
		}
		raw, e := s.open(reportAAD(user, info.ID), options)
		if e != nil || json.Unmarshal(raw, &config) != nil {
			return nil, errUnavailable
		}
		info.Scope = config.Scope
		info.selection = config.Selection
		info.Progress = config.Progress
		info.CheckedAt = time.Now().UTC()
		if info.Progress != nil {
			if info.State == "ready" {
				info.Progress.Stage = "ready"
			}
			// The stale-job sweep can close a report after an unclean shutdown.
			if info.State == "failed" && info.Progress.Failure == "" {
				info.Progress.Failure = "interrupted"
			}
		}
		out = append(out, info)
	}
	return out, rows.Err()
}
func (s *Service) Report(ctx context.Context, user int64, id string) (Report, error) {
	if uuid.Validate(id) != nil {
		return Report{}, ErrInvalid
	}
	list, err := s.reports(ctx, user, id)
	if err != nil {
		return Report{}, err
	}
	if len(list) != 1 {
		return Report{}, ErrDenied
	}
	report := Report{ReportInfo: list[0]}
	if report.State != "ready" {
		return report, nil
	}
	data, err := s.fetch(ctx, report.object)
	if err != nil {
		return Report{}, err
	}
	var result struct {
		Content    SummaryContent
		SourceKeys []int64
	}
	if err = json.Unmarshal(data, &result); err != nil || len(result.SourceKeys) != report.Turns {
		return Report{}, errUnavailable
	}
	if err = s.reportValid(ctx, user, id); err != nil {
		return Report{}, err
	}
	report.Content = &result.Content
	report.SourceKeys = result.SourceKeys
	return report, nil
}
func (s *Service) ReportSource(ctx context.Context, user int64, id string, n int) (Row, error) {
	if n < 1 || n > maxSources || uuid.Validate(id) != nil {
		return Row{}, ErrInvalid
	}
	if err := s.summaryAllowed(ctx, user, nil); err != nil {
		return Row{}, err
	}
	var row Row
	var q, a string
	err := s.db.QueryRowContext(ctx, `SELECT t.id,t.thread_id,t.created_at,t.expires_at,t.status,t.prompt_object,COALESCE(t.reply_object,'') FROM conversation_reports r
 JOIN conversation_report_sources src ON src.report_id=r.id JOIN conversation_turns t ON t.id=src.turn_id
 WHERE r.id=$1 AND r.user_id=$2 AND src.position=$3 AND r.state='ready' AND `+validReport, id, user, n).Scan(&row.ID, &row.Thread, &row.At, &row.Expires, &row.Status, &q, &a)
	if errors.Is(err, sql.ErrNoRows) {
		return Row{}, ErrDenied
	}
	if err != nil {
		return Row{}, err
	}
	v, err := s.body(ctx, q, a)
	if err != nil {
		return Row{}, err
	}
	if err = s.reportValid(ctx, user, id); err != nil {
		return Row{}, err
	}
	row.Prompt = v.Prompt
	row.Answer = v.Answer
	return row, nil
}

func (s *Service) StartSummary(ctx context.Context, user int64, r SummaryRequest, g SummaryGateway) (ReportInfo, error) {
	if !r.Consent || len(r.Token) != 64 {
		return ReportInfo{}, ErrInvalid
	}
	sel, err := s.selectSummary(ctx, user, r.SummaryScope, g)
	if err != nil {
		return ReportInfo{}, err
	}
	if r.Token != sel.Token || sel.Turns == 0 {
		return ReportInfo{}, ErrScopeChanged
	}
	if !sel.permits(r) {
		return ReportInfo{}, ErrSummaryModel
	}
	fingerprint := s.digest("report-v1", r.Token, r.Model, r.Effort)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ReportInfo{}, err
	}
	defer func() { _ = tx.Rollback() }()
	var enabled bool
	if err = tx.QueryRowContext(ctx, `SELECT enabled AND summary_enabled FROM conversation_accounts WHERE user_id=$1 FOR UPDATE`, user).Scan(&enabled); err != nil || !enabled {
		return ReportInfo{}, ErrDenied
	}
	var oldID, oldState string
	err = tx.QueryRowContext(ctx, `SELECT id,state FROM conversation_reports r WHERE user_id=$1 AND fingerprint=$2 AND `+validReport, user, fingerprint).Scan(&oldID, &oldState)
	if err == nil && oldState != "failed" {
		_ = tx.Rollback()
		rows, e := s.reports(ctx, user, oldID)
		if e != nil {
			return ReportInfo{}, e
		}
		if len(rows) != 1 {
			return ReportInfo{}, ErrDenied
		}
		return rows[0], nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return ReportInfo{}, err
	}
	// A failed attempt requires a fresh, explicit confirmation. Never retry on a GET.
	if oldState == "failed" && r.Retry != oldID {
		return ReportInfo{}, ErrScopeChanged
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM conversation_reports WHERE user_id=$1 AND fingerprint=$2`, user, fingerprint); err != nil {
		return ReportInfo{}, err
	}
	select {
	case s.summarySlots <- struct{}{}:
	default:
		return ReportInfo{}, ErrSummaryBusy
	}
	handed := false
	defer func() {
		if !handed {
			<-s.summarySlots
		}
	}()
	info := ReportInfo{ID: uuid.NewString(), Scope: sel.scope, State: "running", Model: r.Model, Effort: r.Effort, Turns: sel.Turns, Threads: sel.Threads, Expires: sel.Expires}
	info.selection = sel.Token
	info.CheckedAt = time.Now().UTC()
	info.Progress = &SummaryProgress{Stage: "accepted", Total: sel.Calls, Since: info.CheckedAt}
	options, err := s.reportOptions(user, info)
	if err != nil {
		return ReportInfo{}, err
	}
	err = tx.QueryRowContext(ctx, `INSERT INTO conversation_reports (id,user_id,fingerprint,key_ids,source_count,thread_count,model,effort,options,state,expires_at)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,'running',$10) ON CONFLICT DO NOTHING RETURNING created_at`, info.ID, user, fingerprint, pq.Array(sel.scope.Keys), sel.Turns, sel.Threads, r.Model, r.Effort, options, sel.Expires).Scan(&info.Created)
	if errors.Is(err, sql.ErrNoRows) {
		return ReportInfo{}, ErrSummaryBusy
	}
	if err != nil {
		return ReportInfo{}, err
	}
	ids := make([]int64, 0, len(sel.refs))
	prompts := make([]string, 0, len(sel.refs))
	replies := make([]string, 0, len(sel.refs))
	for _, ref := range sel.refs {
		ids = append(ids, ref.ID)
		prompts = append(prompts, ref.Prompt)
		replies = append(replies, ref.Reply)
	}
	inserted, err := tx.ExecContext(ctx, `INSERT INTO conversation_report_sources(report_id,position,turn_id,prompt_object,reply_object)
 SELECT $1,x.n,x.id,x.q,x.a FROM unnest($2::bigint[],$3::text[],$4::text[]) WITH ORDINALITY x(id,q,a,n)
 JOIN conversation_turns t ON t.id=x.id AND t.prompt_object=x.q AND COALESCE(t.reply_object,'')=x.a AND t.expires_at>now()`, info.ID, pq.Array(ids), pq.Array(prompts), pq.Array(replies))
	if err != nil {
		return ReportInfo{}, err
	}
	if n, _ := inserted.RowsAffected(); int(n) != sel.Turns {
		return ReportInfo{}, ErrScopeChanged
	}
	if err = tx.Commit(); err != nil {
		return ReportInfo{}, err
	}
	info.CheckedAt = time.Now().UTC()
	handed = true
	s.workers.Go(func() {
		defer func() { <-s.summarySlots }()
		ctx, cancel := context.WithTimeout(s.summaryCtx, 20*time.Minute)
		defer cancel()
		// The request may marshal info concurrently; update only the worker copy.
		job := info
		var runErr error
		defer func() {
			if recover() != nil {
				s.failReport(user, job, "internal")
				return
			}
			if runErr != nil {
				if ctx.Err() != nil {
					runErr = ctx.Err()
				}
				s.failReport(user, job, summaryFailure(runErr, job.Progress.Stage))
			}
		}()
		runErr = s.generateSummary(ctx, user, &job, sel, g)
	})
	return info, nil
}
func (s *Service) generateSummary(ctx context.Context, user int64, info *ReportInfo, sel selection, g SummaryGateway) error {
	completed := 0
	call := func(stage string, input []byte, allowed map[int]bool) (SummaryContent, error) {
		if err := s.advanceReport(ctx, user, info, stage, completed); err != nil {
			return SummaryContent{}, err
		}
		output, err := g.Generate(ctx, user, sel.scope.BillingKey, sel.GroupID, info.Model, info.Effort, summaryInstruction, input)
		if err != nil {
			return SummaryContent{}, err
		}
		result, err := parseSummary(output, allowed)
		if err == nil {
			completed++
		}
		return result, err
	}
	var drafts []SummaryContent
	for _, chunk := range sel.chunks {
		var numbers []struct {
			Source int `json:"source"`
		}
		if err := json.Unmarshal(chunk, &numbers); err != nil {
			return err
		}
		allowed := map[int]bool{}
		for _, v := range numbers {
			allowed[v.Source] = true
		}
		result, err := call("analyzing", chunk, allowed)
		if err != nil {
			return err
		}
		drafts = append(drafts, result)
	}
	content := drafts[0]
	if len(drafts) > 1 {
		ids := map[int]bool{}
		for _, d := range drafts {
			for n := range d.citations() {
				ids[n] = true
			}
		}
		b, err := json.Marshal(drafts)
		if err != nil || len(b) > 512<<10 {
			return ErrSummarySize
		}
		content, err = call("merging", b, ids)
		if err != nil {
			return err
		}
	}
	if err := s.advanceReport(ctx, user, info, "saving", completed); err != nil {
		return err
	}
	keys := make([]int64, len(sel.refs))
	for i, ref := range sel.refs {
		keys[i] = ref.Key
	}
	data, err := json.Marshal(struct {
		Content    SummaryContent
		SourceKeys []int64
	}{content, keys})
	if err != nil {
		return err
	}
	name, _, err := s.upload(ctx, grant{owner: user, key: sel.scope.BillingKey, days: sel.days}, data)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var id string
	if err = tx.QueryRowContext(ctx, `UPDATE conversation_reports r SET state='ready',object_name=$1 WHERE id=$2 AND user_id=$3 AND state='running' AND `+validReport+` RETURNING id`, name, info.ID, user).Scan(&id); err != nil {
		return err
	}
	if err = tx.QueryRowContext(ctx, `UPDATE conversation_objects SET purge_after=$2 WHERE object_name=$1 AND turn_id IS NULL AND purge_after>now() RETURNING object_name`, name, info.Expires).Scan(&name); err != nil {
		return err
	}
	return tx.Commit()
}
