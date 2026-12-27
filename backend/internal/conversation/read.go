package conversation

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/lib/pq"
	"golang.org/x/sync/errgroup"
)

var threadPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)
var beijing = time.FixedZone("UTC+8", 8*3600)

const pageSize = 20
const searchLimit = 50

type Filter struct {
	Key        int64  `json:"key_id"`
	From       string `json:"from"`
	FromTime   string `json:"from_time"`
	ToTime     string `json:"to_time"`
	To         string `json:"to"`
	Thread     string `json:"thread"`
	Model      string `json:"model"`
	Keyword    string `json:"keyword"`
	Page       int    `json:"page"`
	ModelsOnly bool   `json:"models_only,omitempty"`
}
type Row struct {
	MissingPrompt bool      `json:"missing_prompt,omitempty"`
	ID            int64     `json:"id"`
	Thread        string    `json:"thread"`
	Title         string    `json:"title"`
	Prompt        string    `json:"prompt,omitempty"`
	Answer        string    `json:"answer,omitempty"`
	At            time.Time `json:"at"`
	Expires       time.Time `json:"expires"`
	Model         string    `json:"model"`
	Status        string    `json:"status"`
	Ungrouped     bool      `json:"ungrouped"`
	Turns         int       `json:"turns"`
	Requests      int       `json:"requests"`
	OpenTurns     int       `json:"open_turns"`
	Pending       int       `json:"pending"`
	Cost          float64   `json:"cost"`
}
type Page struct {
	Models          []string    `json:"models,omitempty"`
	BeforeRecording int         `json:"before_recording_requests,omitempty"`
	Unlinked        int         `json:"unlinked_requests,omitempty"`
	LastRequest     *time.Time  `json:"last_request_at,omitempty"`
	Diagnostic      *Diagnostic `json:"diagnostic,omitempty"`
	Items           []Row       `json:"items"`
	Total           int         `json:"total"`
	Cost            float64     `json:"cost"`
	Requests        int         `json:"requests"`
	Turns           int         `json:"turns"`
	Other           *float64    `json:"other_cost,omitempty"`
}

func (f Filter) bounds() (time.Time, time.Time, error) {
	from, e1 := time.ParseInLocation(time.DateOnly, f.From, beijing)
	to, e2 := time.ParseInLocation(time.DateOnly, f.To, beijing)
	to = to.AddDate(0, 0, 1)
	if e1 != nil || e2 != nil || !to.After(from) || to.Sub(from) > 31*24*time.Hour || f.Page < 1 || f.Page > 100000 || len(f.Model) > 150 || utf8.RuneCountInString(f.Keyword) > 80 || f.Key <= 0 || (f.Thread != "" && !threadPattern.MatchString(f.Thread)) {
		return from, to, ErrInvalid
	}
	if f.FromTime != "" {
		from, e1 = time.ParseInLocation("2006-01-02 15:04", f.From+" "+f.FromTime, beijing)
	}
	if f.ToTime != "" {
		to, e2 = time.ParseInLocation("2006-01-02 15:04", f.To+" "+f.ToTime, beijing)
		to = to.Add(time.Minute)
	}
	if e1 != nil || e2 != nil || !to.After(from) {
		return from, to, ErrInvalid
	}
	return from, to, nil
}

type access struct{ owner, scope, generation int64 }

func (s *Service) access(ctx context.Context, user, key int64) (access, error) {
	var a access
	if s == nil || s.bucket == nil || user <= 0 {
		return a, ErrDenied
	}
	err := s.db.QueryRowContext(ctx, `SELECT k.user_id,k.scope,k.generation FROM conversation_keys k JOIN conversation_accounts a ON a.user_id=k.user_id
 JOIN api_keys p ON p.id=k.api_key_id AND p.user_id=k.user_id JOIN users u ON u.id=k.user_id
 WHERE a.enabled AND k.allowed AND p.deleted_at IS NULL AND u.deleted_at IS NULL AND u.status='active' AND (k.user_id=$1 OR k.viewer_id=$1) AND k.api_key_id=$2 AND EXISTS(SELECT 1 FROM users WHERE id=$1 AND deleted_at IS NULL AND status='active')`, user, key).Scan(&a.owner, &a.scope, &a.generation)
	if errors.Is(err, sql.ErrNoRows) {
		return a, ErrDenied
	}
	return a, err
}
func (s *Service) body(ctx context.Context, prompt, reply string) (record, error) {
	var v record
	for _, n := range []string{prompt, reply} {
		if n == "" {
			continue
		}
		data, err := s.fetch(ctx, n)
		if err != nil {
			return record{}, err
		}
		var part record
		if err = json.Unmarshal(data, &part); err != nil {
			return record{}, err
		}
		if n == prompt {
			v = part
		} else {
			v.Answer = part.Answer
		}
	}
	return v, nil
}

// A request is priced only by the immutable usage ledger. Missing links remain
// visible as pending; billing rows outside the selected threads are reconciled separately.
// Use dated ledger entries for billing, including cross-day continuations.
// A newly published question has no billing link and contributes neither
// requests nor charges. Determine idle state independently of date filters.
// Keep lookups correlated (OFFSET 0 / LIMIT 1) so PostgreSQL uses the
// turn and request indexes instead of hashing all rows for a busy key.
const billedEvents = ` SELECT r.turn_id,u.created_at AS activity,u.id AS billed,u.actual_cost AS cost,
 COALESCE(NULLIF(u.requested_model,''),u.model) AS model, false AS unbilled
 FROM usage_logs u JOIN conversation_requests r ON r.api_key_id=u.api_key_id AND r.request_id=u.request_id
 WHERE u.api_key_id=$1 AND u.user_id=$2 AND u.created_at>=$4 AND u.created_at<$5`
const visibleTurn = ` WHERE id=e.turn_id AND status IN ('complete','truncated','running','running_cut','interrupted') AND api_key_id=$1 AND ($3::bigint=0 OR scope=$3) AND expires_at>now()`

// Options use the same linked requests and turn visibility as search, before
// filtering by model, keyword, thread or page. Never split display labels.
const modelOptions = `WITH events AS (` + billedEvents + `)
 SELECT DISTINCT e.model FROM events e JOIN LATERAL (
 SELECT 1 FROM conversation_turns` + visibleTurn + ` LIMIT 1
 ) t ON true WHERE e.model <> '' AND octet_length(e.model) <= 150
 ORDER BY e.model`

const matching = `WITH events AS (` + billedEvents + `
 AND ($6='' OR COALESCE(NULLIF(u.requested_model,''),u.model)=$6)
 UNION ALL
 SELECT t.id,t.created_at,NULL,NULL,NULL,true FROM conversation_turns t
 JOIN LATERAL (SELECT request_id FROM conversation_requests WHERE turn_id=t.id AND api_key_id=t.api_key_id OFFSET 0) r ON true
 WHERE $6='' AND t.api_key_id=$1 AND t.created_at>=$4 AND t.created_at<$5 AND t.expires_at>now()
 AND (SELECT u.id FROM usage_logs u WHERE u.request_id=r.request_id AND u.api_key_id=$1 AND u.user_id=$2 LIMIT 1) IS NULL
 UNION ALL
 SELECT t.id,t.created_at,NULL,NULL,NULL,false FROM conversation_turns t
 WHERE $6='' AND t.api_key_id=$1 AND t.created_at>=$4 AND t.created_at<$5 AND t.expires_at>now()
 AND t.status IN ('running','running_cut','interrupted') AND NOT EXISTS (SELECT 1 FROM conversation_requests WHERE turn_id=t.id)
), rollup AS (
 SELECT t.id,t.thread_id,MAX(e.activity) AS activity,
 count(e.billed) AS requests,count(*) FILTER (WHERE e.unbilled) AS pending,COALESCE(sum(e.cost),0) AS cost,
 string_agg(DISTINCT e.model,', ') AS models,t.created_at,t.status,t.renamed
 FROM events e JOIN LATERAL (
 SELECT id,thread_id,created_at,status,custom_title IS NOT NULL AS renamed FROM conversation_turns
` + visibleTurn + `
 AND ($7='' OR thread_id=$7) AND ($8::text[] IS NULL OR thread_id=ANY($8)) LIMIT 1
 ) t ON true
 GROUP BY t.id,t.thread_id,t.created_at,t.status,t.renamed
), per_turn AS (
 SELECT p.*, CASE
 WHEN p.status NOT IN ('running','running_cut') THEN p.status
 WHEN NOT EXISTS (SELECT 1 FROM conversation_keys k WHERE k.api_key_id=$1 AND k.recording AND k.consent_at<=p.created_at) THEN 'interrupted'
 WHEN GREATEST(p.created_at,p.activity)>=now()-interval '2 hours' THEN 'running'
 WHEN EXISTS (SELECT 1 FROM conversation_requests r JOIN LATERAL (
   SELECT 1 FROM usage_logs u WHERE u.api_key_id=$1 AND u.request_id=r.request_id AND u.user_id=$2
   AND u.created_at>=now()-interval '2 hours' LIMIT 1
 ) recent ON true WHERE r.turn_id=p.id AND r.api_key_id=$1) THEN 'running'
 ELSE 'waiting' END AS state
 FROM rollup p
) `

// Limit expensive index/ledger aggregation separately from the three reader
// slots. A slow object GET must never retain a SQL connection or this slot.
func (s *Service) scanMatches(ctx context.Context, query string, args []any, scan func(*sql.Rows) error) error {
	select {
	case s.aggregating <- struct{}{}:
		defer func() { <-s.aggregating }()
	case <-ctx.Done():
		return ctx.Err()
	}
	if err := waitUntil(ctx, s.nextQuery); err != nil {
		return err
	}
	started := time.Now()
	defer func() {
		// Leave extra headroom after expensive reports, without retaining a connection.
		s.nextQuery = time.Now().Add(max(queryGap, min(2*time.Second, 2*time.Since(started))))
	}()
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		if err := scan(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

func (s *Service) matches(ctx context.Context, key int64, args []any, term string) ([]string, error) {
	type ref struct {
		thread, prompt, reply string
		title                 []byte
	}
	var items []ref
	query := matching + `SELECT t.thread_id,t.prompt_object,COALESCE(t.reply_object,''),COALESCE(t.custom_title,t.title) FROM per_turn p JOIN conversation_turns t ON t.id=p.id LIMIT 51`
	err := s.scanMatches(ctx, query, args, func(rows *sql.Rows) error {
		var r ref
		if err := rows.Scan(&r.thread, &r.prompt, &r.reply, &r.title); err != nil {
			return err
		}
		items = append(items, r)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(items) > searchLimit {
		return nil, ErrNarrow
	}
	// At most three readers and four object requests per reader. Keep only
	// the match flags after each bounded decryption. No plaintext index.
	matched := make([]bool, len(items))
	group, ioCtx := errgroup.WithContext(ctx)
	group.SetLimit(4)
	for i, r := range items {
		group.Go(func() error {
			title, err := s.open(titleAAD(key, r.thread), r.title)
			if err != nil {
				return err
			}
			if strings.Contains(strings.ToLower(string(title)), term) {
				matched[i] = true
				return nil
			}
			v, err := s.body(ioCtx, r.prompt, r.reply)
			if err != nil {
				return err
			}
			matched[i] = strings.Contains(strings.ToLower(v.Prompt+"\n"+v.Answer), term)
			return nil
		})
	}
	if err := group.Wait(); err != nil {
		return nil, err
	}
	hits := []string{}
	seen := map[string]bool{}
	for i, r := range items {
		if matched[i] && !seen[r.thread] {
			hits = append(hits, r.thread)
			seen[r.thread] = true
		}
	}
	return hits, nil
}
func (s *Service) Search(ctx context.Context, user int64, f Filter) (Page, error) {
	page := Page{Items: []Row{}}
	from, to, err := f.bounds()
	if err != nil {
		return page, err
	}
	if s == nil || s.bucket == nil || user <= 0 {
		return page, ErrDenied
	}
	// Reject bursts before querying permissions or waiting for a connection.
	select {
	case s.readers <- struct{}{}:
		defer func() { <-s.readers }()
	default:
		return page, errUnavailable
	}
	access, err := s.access(ctx, user, f.Key)
	if err != nil {
		return page, err
	}
	page, err = s.searchPage(ctx, user, f, access, from, to)
	if err != nil {
		return Page{}, err
	}
	// Recheck permission and expiry after remote I/O. A concurrently deleted turn cannot leak via a slow GET.
	if current, e := s.access(ctx, user, f.Key); e != nil || current != access {
		return Page{}, ErrDenied
	}
	for _, item := range page.Items {
		if !item.Expires.After(time.Now()) {
			return Page{}, errUnavailable
		}
	}
	return page, nil
}

func (s *Service) searchPage(ctx context.Context, user int64, f Filter, grant access, from, to time.Time) (Page, error) {
	page := Page{Items: []Row{}}
	scope := grant.scope
	if grant.owner == user {
		scope = 0
	}
	args := []any{f.Key, grant.owner, scope, from, to}
	if f.ModelsOnly {
		err := s.scanMatches(ctx, modelOptions, args, func(rows *sql.Rows) error {
			var model string
			if err := rows.Scan(&model); err != nil {
				return err
			}
			page.Models = append(page.Models, model)
			return nil
		})
		return page, err
	}
	args = append(args, strings.TrimSpace(f.Model), f.Thread, nil)
	term := strings.ToLower(strings.TrimSpace(f.Keyword))
	if term != "" {
		hits, err := s.matches(ctx, f.Key, args, term)
		if err != nil {
			return page, err
		}
		args[7] = pq.Array(hits)
	}
	query := matching + `, grouped AS (
 SELECT p.thread_id,CASE WHEN $7='' THEN 0 ELSE p.id END AS row_id,
 (array_agg(p.id ORDER BY p.activity DESC,p.id DESC))[1] AS latest,
 (array_agg(p.id ORDER BY p.created_at,p.id))[1] AS first_id,
 max(p.id) FILTER (WHERE p.renamed) AS custom_id,
 MAX(p.activity) AS activity,count(*) AS turns,sum(p.requests) AS requests,sum(p.pending) AS pending,sum(p.cost) AS cost,
 count(*) FILTER (WHERE p.state IN ('running','waiting')) AS open_turns,
 bool_or(p.state='running') AS running, bool_or(p.state='waiting') AS waiting, bool_or(p.state<>'complete') AS incomplete
 FROM per_turn p GROUP BY 1,2), selected AS (
 SELECT g.*,count(*) OVER() AS total,sum(g.turns) OVER() AS all_turns,
 sum(g.requests) OVER() AS all_requests,sum(g.cost) OVER() AS all_cost
 FROM grouped g ORDER BY g.activity DESC,g.latest DESC LIMIT 20 OFFSET $9)
 SELECT t.id,t.thread_id,COALESCE(c.custom_title,f.title),g.activity,t.expires_at,COALESCE(p.models,''),
 CASE WHEN g.running THEN 'running' WHEN g.waiting THEN 'waiting' WHEN p.state='interrupted' THEN 'interrupted' WHEN $7='' AND g.incomplete THEN 'partial' ELSE p.state END,t.ungrouped,g.turns,g.requests,g.pending,g.cost,t.prompt_object,COALESCE(t.reply_object,''),
 g.total,g.all_turns,g.all_requests,g.all_cost,g.open_turns
 FROM selected g JOIN conversation_turns t ON t.id=g.latest JOIN per_turn p ON p.id=g.latest
 JOIN conversation_turns f ON f.id=g.first_id LEFT JOIN conversation_turns c ON c.id=g.custom_id
 ORDER BY g.activity DESC,t.id DESC`
	var refs [][2]string
	err := s.scanMatches(ctx, query, append(args, (f.Page-1)*pageSize), func(rows *sql.Rows) error {
		var item Row
		var title []byte
		var names [2]string
		err := rows.Scan(&item.ID, &item.Thread, &title, &item.At, &item.Expires, &item.Model, &item.Status, &item.Ungrouped, &item.Turns, &item.Requests, &item.Pending, &item.Cost, &names[0], &names[1], &page.Total, &page.Turns, &page.Requests, &page.Cost, &item.OpenTurns)
		if err != nil {
			return err
		}
		plain, err := s.open(titleAAD(f.Key, item.Thread), title)
		if err != nil {
			return err
		}
		item.Title = string(plain)
		page.Items = append(page.Items, item)
		refs = append(refs, names)
		return nil
	})
	if err != nil {
		return Page{}, err
	}
	if f.Thread != "" {
		var group errgroup.Group
		group.SetLimit(4)
		for i, pair := range refs {
			group.Go(func() error {
				v, e := s.body(ctx, pair[0], pair[1])
				if e != nil {
					page.Items[i].Status = "unavailable"
					return nil
				}
				page.Items[i].MissingPrompt = v.MissingPrompt
				page.Items[i].Prompt = v.Prompt
				page.Items[i].Answer = v.Answer
				return nil
			})
		}
		if err := group.Wait(); err != nil {
			return Page{}, err
		}
	} else if user == grant.owner && term == "" {
		var total float64
		var n int
		err = s.db.QueryRowContext(ctx, `SELECT COALESCE(sum(actual_cost),0), count(*), max(created_at),
 count(*) FILTER (WHERE created_at < (SELECT consent_at FROM conversation_keys WHERE api_key_id=$1 AND user_id=$2 AND recording)
 AND NOT EXISTS (SELECT 1 FROM conversation_requests r JOIN conversation_turns t ON t.id=r.turn_id
 WHERE r.api_key_id=$1 AND r.request_id=u.request_id AND t.api_key_id=$1 AND t.expires_at>now()
 AND t.status IN ('complete','truncated','running','running_cut','interrupted')))
 FROM usage_logs u WHERE api_key_id=$1 AND user_id=$2 AND created_at>=$3 AND created_at<$4 AND ($5='' OR COALESCE(NULLIF(requested_model,''),model)=$5)`, f.Key, user, from, to, args[5]).Scan(&total, &n, &page.LastRequest, &page.BeforeRecording)
		if err != nil {
			return Page{}, err
		}
		other := max(0, total-page.Cost)
		page.Other = &other
		page.Unlinked = max(0, n-page.Requests)
		page.BeforeRecording = min(page.BeforeRecording, page.Unlinked)
		if args[5] == "" {
			page.Diagnostic = s.diagnostic(f.Key, grant.scope, grant.generation, from, to)
		}
	}
	return page, nil
}

// Rename is the only owner operation that modifies stored content. No title
// value, empty or missing, can select a destructive operation.
func (s *Service) Rename(ctx context.Context, user, key int64, thread, title string) error {
	if !threadPattern.MatchString(thread) || utf8.RuneCountInString(title) > 80 {
		return ErrInvalid
	}
	v := redact(title)
	if v == "" {
		return ErrInvalid
	}
	a, err := s.access(ctx, user, key)
	if err != nil || a.owner != user {
		return ErrDenied
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var id int64
	if err = tx.QueryRowContext(ctx, `SELECT user_id FROM conversation_accounts WHERE user_id=$1 AND enabled FOR UPDATE`, user).Scan(&id); err != nil {
		return ErrDenied
	}
	if err = tx.QueryRowContext(ctx, `SELECT api_key_id FROM conversation_keys WHERE user_id=$1 AND api_key_id=$2 AND allowed AND generation=$3 FOR UPDATE`, user, key, a.generation).Scan(&id); err != nil {
		return ErrDenied
	}
	res, err := tx.ExecContext(ctx, `UPDATE conversation_turns SET custom_title=$3 WHERE api_key_id=$1 AND thread_id=$2 AND expires_at>now()`, key, thread, s.seal(titleAAD(key, thread), []byte(v)))
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrDenied
	}
	return tx.Commit()
}
