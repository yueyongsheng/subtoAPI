package conversation

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// Total counts logical model calls (including the final merge). Completed
// only advances after validating the response and all its source references.
// No prompts, intermediate results or provider errors are stored here.
type SummaryProgress struct {
	Stage     string    `json:"stage"`
	Completed int       `json:"completed"`
	Total     int       `json:"total"`
	Since     time.Time `json:"since"`
	Failure   string    `json:"failure,omitempty"`
}

// Use the existing authenticated, encrypted per-report metadata. Older
// reports have no progress data; their selection and content stay readable.
func (s *Service) reportOptions(user int64, info ReportInfo) ([]byte, error) {
	b, err := json.Marshal(reportConfig{Scope: info.Scope, Selection: info.selection, Progress: info.Progress})
	if err != nil {
		return nil, err
	}
	return s.seal(reportAAD(user, info.ID), b), nil
}

// Check ownership, source snapshots and revocation in the same statement
// as the transition. If it fails, do not start the next billable call.
func (s *Service) advanceReport(ctx context.Context, user int64, info *ReportInfo, stage string, completed int) error {
	next := *info
	next.Progress = &SummaryProgress{Stage: stage, Total: info.Progress.Total, Completed: completed, Since: time.Now().UTC()}
	data, err := s.reportOptions(user, next)
	if err != nil {
		return err
	}
	var id string
	err = s.db.QueryRowContext(ctx, `UPDATE conversation_reports r SET options=$1 WHERE r.id=$2 AND r.user_id=$3 AND r.state='running' AND `+validReport+` RETURNING r.id`, data, info.ID, user).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrDenied
	}
	if err != nil {
		return errProgressWrite
	}
	info.Progress = next.Progress
	return nil
}

var (
	ErrSummaryRateLimit = errors.New("summary rate limited")
	ErrSummaryBilling   = errors.New("summary billing unavailable")
	ErrSummaryOutput    = errors.New("summary output unavailable")
	ErrSummaryUpstream  = errors.New("summary request failed")
	errProgressWrite    = errors.New("summary progress unavailable")
)

// Store only bounded categories. Gateway and storage failures can contain
// private request details and are never returned or logged verbatim.
func summaryFailure(err error, stage string) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, context.Canceled):
		return "interrupted"
	case errors.Is(err, errProgressWrite), err == nil:
		return "internal"
	case errors.Is(err, ErrDenied), errors.Is(err, ErrSummaryModel):
		return "access"
	case errors.Is(err, ErrSummaryBilling):
		return "billing"
	case errors.Is(err, ErrSummaryRateLimit):
		return "rate_limit"
	case errors.Is(err, ErrSummarySize):
		return "size"
	case stage == "saving":
		return "storage"
	case errors.Is(err, ErrInvalid), errors.Is(err, ErrSummaryOutput):
		return "invalid_output"
	default:
		return "model"
	}
}

func (s *Service) failReport(user int64, info ReportInfo, reason string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	progress := *info.Progress
	progress.Failure = reason
	info.Progress = &progress
	data, err := s.reportOptions(user, info)
	if err != nil {
		data = nil
	}
	// Do not resurrect revoked reports or overwrite a committed result.
	if _, err = s.db.ExecContext(ctx, `UPDATE conversation_reports SET state='failed',options=COALESCE($1,options) WHERE id=$2 AND user_id=$3 AND state='running'`, data, info.ID, user); err != nil {
		s.failed("summary_status")
	}
}
