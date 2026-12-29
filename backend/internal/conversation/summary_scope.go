package conversation

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/lib/pq"
	"golang.org/x/sync/errgroup"
)

var (
	ErrScopeChanged = errors.New("summary scope changed")
	ErrSummarySize  = errors.New("summary input too large")
	ErrSummaryBusy  = errors.New("summary still running")
	ErrSummaryModel = errors.New("summary option unavailable")
)

// Only the account owner can authorize a new transmission to a model service.
// A viewer's grant to read history does not include charging another account.
func (s *Service) summaryAllowed(ctx context.Context, user int64, keys []int64) error {
	if user <= 0 || s == nil || s.db == nil || s.bucket == nil || !s.Member(user) {
		return ErrDenied
	}
	var ok bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM conversation_accounts a JOIN users u ON u.id=a.user_id
 WHERE a.user_id=$1 AND a.enabled AND a.summary_enabled AND u.status='active' AND u.deleted_at IS NULL AND
 (SELECT count(*) FROM conversation_keys k JOIN api_keys p ON p.id=k.api_key_id AND p.user_id=k.user_id
 WHERE k.user_id=$1 AND k.allowed AND p.deleted_at IS NULL AND k.api_key_id=ANY($2::bigint[]))=$3)`, user, pq.Array(keys), len(keys)).Scan(&ok)
	if err != nil {
		return err
	}
	if !ok {
		return ErrDenied
	}
	return nil
}

type SummaryScope struct {
	Keys       []int64 `json:"keys"`
	Filter     Filter  `json:"filter"`
	BillingKey int64   `json:"billing_key"`
}
type SummaryRequest struct {
	SummaryScope
	Model   string `json:"model"`
	Effort  string `json:"effort"`
	Token   string `json:"token"`
	Retry   string `json:"retry,omitempty"`
	Consent bool   `json:"consent"`
}
type SummaryModel struct {
	ID      string   `json:"id"`
	Efforts []string `json:"efforts"`
}
type SummaryOptions struct {
	Group   string         `json:"group"`
	GroupID int64          `json:"-"`
	Models  []SummaryModel `json:"models"`
}
type SummaryGateway interface {
	Options(context.Context, int64, int64) (SummaryOptions, error)
	Generate(ctx context.Context, user, key, group int64, model, effort, instructions string, input []byte) (string, error)
}
type KeyCount struct {
	Key     int64 `json:"key"`
	Threads int   `json:"threads"`
	Turns   int   `json:"turns"`
	Skipped int   `json:"skipped"`
}
type SummaryPreview struct {
	SummaryOptions
	Counts   []KeyCount   `json:"counts"`
	Token    string       `json:"token"`
	Threads  int          `json:"threads"`
	Turns    int          `json:"turns"`
	Skipped  int          `json:"skipped"`
	Calls    int          `json:"calls"`
	Expires  time.Time    `json:"expires"`
	Existing []ReportInfo `json:"existing"`
}
type sourceRef struct {
	ID, Key                       int64
	Prompt, Reply, Thread, Status string
	Expiry                        time.Time
}
type sourceText struct {
	Number   int    `json:"source"`
	Key      int    `json:"key"`
	Question string `json:"question"`
	Answer   string `json:"answer"`
	Partial  bool   `json:"partial,omitempty"`
}
type selection struct {
	SummaryPreview
	scope  SummaryScope
	refs   []sourceRef
	chunks [][]byte
	days   int
}

const maxSources = 1000
const chunkBytes = 160 << 10
const maxChunks = 16

func (s *Service) Preview(ctx context.Context, user int64, scope SummaryScope, g SummaryGateway) (SummaryPreview, error) {
	sel, err := s.selectSummary(ctx, user, scope, g)
	if err != nil {
		return SummaryPreview{}, err
	}
	if sel.Turns > 0 {
		hist, err := s.Reports(ctx, user)
		if err != nil {
			return SummaryPreview{}, err
		}
		for _, report := range hist {
			if report.selection == sel.Token {
				sel.Existing = append(sel.Existing, report)
			}
		}
	}
	return sel.SummaryPreview, nil
}
func (s *Service) selectSummary(ctx context.Context, user int64, scope SummaryScope, g SummaryGateway) (selection, error) {
	var sel selection
	keys := slices.Clone(scope.Keys)
	slices.Sort(keys)
	if len(keys) == 0 || len(keys) > 500 || keys[0] <= 0 || len(slices.Compact(slices.Clone(keys))) != len(keys) || !slices.Contains(keys, scope.BillingKey) {
		return sel, ErrInvalid
	}
	f := scope.Filter
	if f.Thread != "" || f.ModelsOnly {
		return sel, ErrInvalid
	}
	f.Page = 1
	f.Key = keys[0]
	f.Keyword = strings.TrimSpace(f.Keyword)
	f.Model = strings.TrimSpace(f.Model)
	from, to, err := f.bounds()
	if err != nil {
		return sel, err
	}
	if err = s.summaryAllowed(ctx, user, keys); err != nil {
		return sel, err
	}
	if g == nil {
		return sel, ErrSummaryModel
	}
	select {
	case s.readers <- struct{}{}:
		defer func() { <-s.readers }()
	default:
		return sel, ErrSummaryBusy
	}
	sel.scope = SummaryScope{Keys: keys, Filter: f, BillingKey: scope.BillingKey}
	sel.SummaryOptions, err = g.Options(ctx, user, scope.BillingKey)
	if err != nil {
		return sel, err
	}
	if len(sel.Models) == 0 {
		return sel, ErrSummaryModel
	}
	var total atomic.Int64
	var chunk []sourceText
	size := 0
	flush := func() error {
		if len(chunk) == 0 {
			return nil
		}
		if len(sel.chunks) >= maxChunks {
			return ErrSummarySize
		}
		b, e := json.Marshal(chunk)
		if e != nil {
			return e
		}
		sel.chunks = append(sel.chunks, b)
		size = 0
		chunk = nil
		return nil
	}
	for idx, key := range keys {
		args := []any{key, user, int64(0), from, to, f.Model, "", nil}
		if f.Keyword != "" {
			hits, e := s.matches(ctx, key, args, strings.ToLower(f.Keyword))
			if e != nil {
				return sel, e
			}
			args[7] = pq.Array(hits)
		}
		var refs []sourceRef
		err = s.scanMatches(ctx, matching+`SELECT t.id,t.thread_id,t.prompt_object,COALESCE(t.reply_object,''),t.status,t.expires_at,k.retention_days
   FROM per_turn p JOIN conversation_turns t ON t.id=p.id JOIN conversation_keys k ON k.api_key_id=t.api_key_id
   WHERE k.allowed AND k.user_id=$2 ORDER BY t.created_at,t.id LIMIT 1001`, args, func(rows *sql.Rows) error {
			ref := sourceRef{Key: key}
			var days int
			if e := rows.Scan(&ref.ID, &ref.Thread, &ref.Prompt, &ref.Reply, &ref.Status, &ref.Expiry, &days); e != nil {
				return e
			}
			sel.days = max(sel.days, days)
			refs = append(refs, ref)
			return nil
		})
		if err != nil {
			return sel, err
		}
		if len(refs)+sel.Turns+sel.Skipped > maxSources {
			return sel, ErrSummarySize
		}
		group, ioCtx := errgroup.WithContext(ctx)
		group.SetLimit(4)
		texts := make([]sourceText, len(refs))
		for i, ref := range refs {
			if ref.Status != "complete" && ref.Status != "truncated" {
				continue
			}
			group.Go(func() error {
				rec, e := s.body(ioCtx, ref.Prompt, ref.Reply)
				if e != nil {
					return e
				}
				if rec.MissingPrompt {
					return nil
				}
				q, a := strings.TrimSpace(redact(withoutMedia(rec.Prompt))), strings.TrimSpace(redact(withoutMedia(rec.Answer)))
				if q == "" || a == "" {
					return nil
				}
				if total.Add(int64(len(q)+len(a))) > chunkBytes*maxChunks {
					return ErrSummarySize
				}
				texts[i] = sourceText{Question: q, Answer: a, Key: idx + 1, Partial: ref.Status == "truncated"}
				return nil
			})
		}
		if err = group.Wait(); err != nil {
			return sel, err
		}
		count := KeyCount{Key: key}
		threads := map[string]bool{}
		for i, ref := range refs {
			text := texts[i]
			if text.Question == "" {
				count.Skipped++
				continue
			}
			if sel.Expires.IsZero() || ref.Expiry.Before(sel.Expires) {
				sel.Expires = ref.Expiry
			}
			text.Number = len(sel.refs) + 1
			b, e := json.Marshal(text)
			if e != nil {
				return sel, e
			}
			if len(b)+2 > chunkBytes {
				return sel, ErrSummarySize
			}
			if size+len(b)+2 > chunkBytes || len(chunk) >= 80 {
				if e = flush(); e != nil {
					return sel, e
				}
			}
			chunk = append(chunk, text)
			size += len(b) + 1
			sel.refs = append(sel.refs, ref)
			count.Turns++
			threads[ref.Thread] = true
		}
		count.Threads = len(threads)
		sel.Counts = append(sel.Counts, count)
		sel.Threads += count.Threads
		sel.Turns += count.Turns
		sel.Skipped += count.Skipped
	}
	if err = flush(); err != nil {
		return sel, err
	}
	sel.Calls = len(sel.chunks)
	if sel.Calls > 1 {
		sel.Calls++
	}
	if err = s.summaryAllowed(ctx, user, keys); err != nil {
		return sel, err
	}
	if sel.Turns > 0 {
		if !sel.Expires.After(time.Now()) {
			return sel, ErrScopeChanged
		}
		signed, _ := json.Marshal([]any{user, sel.GroupID, sel.scope, sel.refs, sel.Counts, sel.Calls})
		sel.Token = s.digest("summary-v1", string(signed))
	}
	return sel, nil
}
func (sel *selection) permits(r SummaryRequest) bool {
	for _, m := range sel.Models {
		if m.ID == r.Model && slices.Contains(m.Efforts, r.Effort) {
			return true
		}
	}
	return false
}
func reportAAD(user int64, id string) string {
	return fmt.Sprintf("summary-filters/v1/%d/%s", user, id)
}
