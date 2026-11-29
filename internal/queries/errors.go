package queries

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/umami-go/umami/internal/models"
)

// Error tracking rows and queries. Ported from src/queries/sql/errors/{store,query}.ts.
// The tables come from the vendored 27_add_error_tracking migration.

// ErrorIssueRow is an `error_issue` insert.
type ErrorIssueRow struct {
	ID              string
	WebsiteID       string
	Fingerprint     string
	GroupingVersion int
	Title           string
}

// ErrorEventRow is an `error_event` insert. CreatedAt is the client event time;
// ReceivedAt is the server clock.
type ErrorEventRow struct {
	WebsiteID   string
	EventID     string
	IssueID     string
	SessionID   string
	VisitID     string
	CreatedAt   time.Time
	ReceivedAt  time.Time
	Name        string
	Message     string
	Stack       string
	Frames      json.RawMessage
	Tags        json.RawMessage
	Handled     bool
	URLPath     string
	Release     string
	Environment string
	Browser     string
	OS          string
	Device      string
}

// SaveError ports saveError(): one transaction, both inserts ON CONFLICT DO
// NOTHING. An existing issue keeps its title/status/resolved_at; a retried
// eventId is silently dropped.
func (s *Store) SaveError(ctx context.Context, issue ErrorIssueRow, event ErrorEventRow) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `
		insert into error_issue (issue_id, website_id, fingerprint, grouping_version, title)
		values ($1,$2,$3,$4,$5)
		on conflict (website_id, grouping_version, fingerprint) do nothing`,
		issue.ID, issue.WebsiteID, issue.Fingerprint, issue.GroupingVersion, issue.Title); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		insert into error_event (
			website_id, event_id, issue_id, session_id, visit_id, created_at, received_at,
			name, message, stack, frames, tags, handled, url_path, release, environment,
			browser, os, device)
		values ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19)
		on conflict (website_id, event_id) do nothing`,
		event.WebsiteID, event.EventID, event.IssueID, event.SessionID, event.VisitID,
		event.CreatedAt, event.ReceivedAt, event.Name, event.Message, event.Stack,
		string(event.Frames), string(event.Tags), event.Handled, event.URLPath,
		event.Release, event.Environment, event.Browser, event.OS, event.Device); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// ConsumeErrorQuota ports consumeErrorQuota(): per-website fixed minute buckets,
// counter clamped at limit+1.
func (s *Store) ConsumeErrorQuota(ctx context.Context, websiteID string, limit int) (int, error) {
	var count int
	err := s.Pool.QueryRow(ctx, `
		insert into error_rate_limit (website_id, bucket, count)
		values ($1::uuid, date_trunc('minute', now()), 1)
		on conflict (website_id) do update set
			bucket = excluded.bucket,
			count = case when error_rate_limit.bucket = excluded.bucket
				then least(error_rate_limit.count + 1, $2 + 1) else 1 end
		returning count`, websiteID, limit).Scan(&count)
	return count, err
}

// ErrorIssueRowOut is one `error_issue` row as the API serialises it.
type ErrorIssueRowOut struct {
	ID              string       `json:"id"`
	WebsiteID       string       `json:"websiteId"`
	Fingerprint     string       `json:"fingerprint"`
	GroupingVersion int          `json:"groupingVersion"`
	Title           string       `json:"title"`
	Status          string       `json:"status"`
	ResolvedAt      *models.Time `json:"resolvedAt"`
	CreatedAt       *models.Time `json:"createdAt"`
}

const errorIssueColumns = `issue_id::text, website_id::text, fingerprint, grouping_version,
	title, status, resolved_at, created_at`

// GetErrorIssue ports the issue lookup of errorAccess(); nil when absent.
func (s *Store) GetErrorIssue(ctx context.Context, websiteID, issueID string) (*ErrorIssueRowOut, error) {
	var it ErrorIssueRowOut
	err := s.Pool.QueryRow(ctx, `select `+errorIssueColumns+`
		from error_issue where issue_id = $1::uuid and website_id = $2::uuid`,
		issueID, websiteID,
	).Scan(&it.ID, &it.WebsiteID, &it.Fingerprint, &it.GroupingVersion, &it.Title,
		&it.Status, &it.ResolvedAt, &it.CreatedAt)
	if err == pgx.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &it, nil
}

// GetErrorIssuesByID loads several issue rows (the list endpoint's second pass).
func (s *Store) GetErrorIssuesByID(ctx context.Context, websiteID string, ids []string) (map[string]ErrorIssueRowOut, error) {
	out := map[string]ErrorIssueRowOut{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.Pool.Query(ctx, `select `+errorIssueColumns+`
		from error_issue where website_id = $1::uuid and issue_id = any($2::uuid[])`,
		websiteID, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var it ErrorIssueRowOut
		if err := rows.Scan(&it.ID, &it.WebsiteID, &it.Fingerprint, &it.GroupingVersion,
			&it.Title, &it.Status, &it.ResolvedAt, &it.CreatedAt); err != nil {
			return nil, err
		}
		out[it.ID] = it
	}
	return out, rows.Err()
}

// ErrorIssueIDsByStatus is the extra round-trip the status filter performs.
func (s *Store) ErrorIssueIDsByStatus(ctx context.Context, websiteID, status string) ([]string, error) {
	rows, err := s.Pool.Query(ctx,
		`select issue_id::text from error_issue where website_id = $1::uuid and status = $2`,
		websiteID, status)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// UpdateErrorIssueStatus ports the PATCH handler's updateMany.
func (s *Store) UpdateErrorIssueStatus(ctx context.Context, websiteID, issueID, status string, resolvedAt *time.Time) error {
	_, err := s.Pool.Exec(ctx, `
		update error_issue set status = $3, resolved_at = $4
		where issue_id = $1::uuid and website_id = $2::uuid`,
		issueID, websiteID, status, resolvedAt)
	return err
}

// ErrorFilter is the validated query of the error read endpoints.
type ErrorFilter struct {
	StartAt     int64 // unix ms
	EndAt       int64
	Status      string
	Search      string
	Release     string
	Environment string
	Browser     string
	URLPath     string
	Page        int
	PageSize    int
	Value       string // values endpoints only
}

// errorFrom builds queryContext()'s `from error_event where ...` fragment and its
// argument list, in the reference's construction order: websiteId, resetAt,
// startAt, endAt, then the equality filters, search, status, issueId.
func errorFrom(f *ErrorFilter, issueID string, statusIDs []string) (string, []any) {
	args := []any{"", time.UnixMilli(0).UTC()}
	conditions := []string{"website_id = $1::uuid", "created_at > $2"}
	if f != nil {
		args = append(args, time.UnixMilli(f.StartAt).UTC(), time.UnixMilli(f.EndAt).UTC())
		conditions = append(conditions, "created_at between $3 and $4")
		equalities := []struct{ value, column string }{
			{f.Release, "release"},
			{f.Environment, "environment"},
			{f.Browser, "browser"},
			{f.URLPath, "url_path"},
		}
		for _, e := range equalities {
			if e.value == "" {
				continue
			}
			args = append(args, e.value)
			conditions = append(conditions, fmt.Sprintf("%s = $%d", e.column, len(args)))
		}
		if f.Search != "" {
			args = append(args, strings.ToLower(f.Search))
			conditions = append(conditions,
				fmt.Sprintf("position($%d in lower(name || ': ' || message)) > 0", len(args)))
		}
		if f.Status != "" {
			args = append(args, strings.Join(statusIDs, ","))
			conditions = append(conditions,
				fmt.Sprintf("issue_id::text = any(string_to_array($%d, ','))", len(args)))
		}
	}
	if issueID != "" {
		args = append(args, issueID)
		conditions = append(conditions, fmt.Sprintf("issue_id = $%d::uuid", len(args)))
	}
	return "from error_event where " + strings.Join(conditions, " and "), args
}

// ErrorIssueAgg is one grouped row of getErrorIssues.
type ErrorIssueAgg struct {
	ID          string
	Occurrences int
	Visits      int
	FirstSeen   *models.Time
	LastSeen    *models.Time
}

// GetErrorIssueAggregates ports getErrorIssues()'s grouping query.
func (s *Store) GetErrorIssueAggregates(ctx context.Context, websiteID string, f *ErrorFilter, statusIDs []string) ([]ErrorIssueAgg, int, error) {
	from, args := errorFrom(f, "", statusIDs)
	args[0] = websiteID
	grouping := `select issue_id::text as id, count(*) as occurrences,
		count(distinct visit_id) as visits, min(created_at) as first_seen, max(created_at) as last_seen ` +
		from + ` group by issue_id`
	limitArgs := append(append([]any{}, args...), f.PageSize, (f.Page-1)*f.PageSize)
	rows, err := s.Pool.Query(ctx, grouping+
		fmt.Sprintf(` order by last_seen desc, id limit $%d offset $%d`, len(args)+1, len(args)+2),
		limitArgs...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []ErrorIssueAgg{}
	for rows.Next() {
		var a ErrorIssueAgg
		if err := rows.Scan(&a.ID, &a.Occurrences, &a.Visits, &a.FirstSeen, &a.LastSeen); err != nil {
			return nil, 0, err
		}
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	var count int
	if err := s.Pool.QueryRow(ctx, `select count(*) as count from (`+grouping+`) issues`, args...).Scan(&count); err != nil {
		return nil, 0, err
	}
	return out, count, nil
}

// ErrorStats holds getErrorStats()'s totals.
type ErrorStats struct {
	Occurrences int
	Visits      int
	Issues      int
	FirstSeen   *models.Time
	LastSeen    *models.Time
	Series      []ErrorSeriesPoint
}

// ErrorSeriesPoint is one day bucket.
type ErrorSeriesPoint struct {
	Date        string `json:"date"`
	Occurrences int    `json:"occurrences"`
}

// GetErrorStats ports getErrorStats(): totals plus UTC-day buckets.
func (s *Store) GetErrorStats(ctx context.Context, websiteID string, f *ErrorFilter, issueID string, statusIDs []string) (ErrorStats, error) {
	from, args := errorFrom(f, issueID, statusIDs)
	args[0] = websiteID

	var out ErrorStats
	if err := s.Pool.QueryRow(ctx, `select count(*) as occurrences,
		count(distinct visit_id) as visits, count(distinct issue_id) as issues,
		min(created_at) as first_seen, max(created_at) as last_seen `+from, args...,
	).Scan(&out.Occurrences, &out.Visits, &out.Issues, &out.FirstSeen, &out.LastSeen); err != nil {
		return ErrorStats{}, err
	}
	day := "to_char(created_at at time zone 'UTC', 'YYYY-MM-DD')"
	rows, err := s.Pool.Query(ctx, `select `+day+` as date, count(*) as occurrences `+from+
		` group by `+day+` order by `+day, args...)
	if err != nil {
		return ErrorStats{}, err
	}
	defer rows.Close()
	out.Series = []ErrorSeriesPoint{}
	for rows.Next() {
		var p ErrorSeriesPoint
		if err := rows.Scan(&p.Date, &p.Occurrences); err != nil {
			return ErrorStats{}, err
		}
		out.Series = append(out.Series, p)
	}
	return out, rows.Err()
}

// ErrorValue is one `{value,count}` pair.
type ErrorValue struct {
	Value string `json:"value"`
	Count int    `json:"count"`
}

// ErrorValueColumns is VALUE_COLUMNS.
var ErrorValueColumns = map[string]string{
	"release": "release", "environment": "environment",
	"browser": "browser", "urlPath": "url_path",
}

// GetErrorValues ports getErrorValues(): the field's own filter is excluded so
// every value stays selectable.
func (s *Store) GetErrorValues(ctx context.Context, websiteID string, f *ErrorFilter, issueID, valueType string) ([]ErrorValue, error) {
	column, ok := ErrorValueColumns[valueType]
	if !ok {
		return nil, nil
	}
	// Copy the filter with the column's own equality dropped.
	self := *f
	switch valueType {
	case "release":
		self.Release = ""
	case "environment":
		self.Environment = ""
	case "browser":
		self.Browser = ""
	case "urlPath":
		self.URLPath = ""
	}
	from, args := errorFrom(&self, issueID, nil)
	args[0] = websiteID
	search := ""
	if f.Value != "" {
		args = append(args, strings.ToLower(f.Value))
		search = fmt.Sprintf(" and position($%d in lower(%s)) > 0", len(args), column)
	}
	rows, err := s.Pool.Query(ctx, `select `+column+` as value, count(*) as count `+from+
		` and `+column+` != ''`+search+` group by `+column+
		` order by count desc, `+column+` limit 100`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ErrorValue{}
	for rows.Next() {
		var v ErrorValue
		if err := rows.Scan(&v.Value, &v.Count); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// ErrorEventListItem is one row of getErrorEvents (no stack/frames/tags).
type ErrorEventListItem struct {
	ID          string       `json:"id"`
	CreatedAt   *models.Time `json:"createdAt"`
	Name        string       `json:"name"`
	Message     string       `json:"message"`
	Handled     bool         `json:"handled"`
	Release     string       `json:"release"`
	Environment string       `json:"environment"`
	Browser     string       `json:"browser"`
	OS          string       `json:"os"`
	Device      string       `json:"device"`
	URLPath     string       `json:"urlPath"`
	SessionID   string       `json:"sessionId"`
	VisitID     string       `json:"visitId"`
}

// ErrorEventDetail is getErrorEvent()'s row (frames/tags + replayId).
type ErrorEventDetail struct {
	ErrorEventListItem
	Stack    string          `json:"stack"`
	Frames   json.RawMessage `json:"frames"`
	Tags     json.RawMessage `json:"tags"`
	ReplayID *string         `json:"replayId"`
}

// GetErrorEvents ports getErrorEvents().
func (s *Store) GetErrorEvents(ctx context.Context, websiteID, issueID string, f *ErrorFilter, statusIDs []string) ([]ErrorEventListItem, int, error) {
	from, args := errorFrom(f, issueID, statusIDs)
	args[0] = websiteID
	limitArgs := append(append([]any{}, args...), f.PageSize, (f.Page-1)*f.PageSize)
	rows, err := s.Pool.Query(ctx, `select event_id::text as id, created_at, name, message, handled,
		release, environment, browser, os, device, url_path, session_id::text, visit_id::text `+from+
		fmt.Sprintf(` order by created_at desc, event_id limit $%d offset $%d`, len(args)+1, len(args)+2),
		limitArgs...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	data := []ErrorEventListItem{}
	for rows.Next() {
		var e ErrorEventListItem
		if err := rows.Scan(&e.ID, &e.CreatedAt, &e.Name, &e.Message, &e.Handled, &e.Release,
			&e.Environment, &e.Browser, &e.OS, &e.Device, &e.URLPath, &e.SessionID, &e.VisitID); err != nil {
			return nil, 0, err
		}
		data = append(data, e)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	var count int
	if err := s.Pool.QueryRow(ctx, `select count(*) as count `+from, args...).Scan(&count); err != nil {
		return nil, 0, err
	}
	return data, count, nil
}

// GetErrorEvent ports getErrorEvent(): no date filter, only resetAt + issue + event id.
func (s *Store) GetErrorEvent(ctx context.Context, websiteID, issueID, eventID string) (*ErrorEventDetail, error) {
	from, args := errorFrom(nil, issueID, nil)
	args[0] = websiteID
	args = append(args, eventID)
	rows, err := s.Pool.Query(ctx, `select event_id::text as id, created_at, name, message, stack,
		frames, tags, handled, release, environment, browser, os, device, url_path,
		session_id::text, visit_id::text `+from+
		fmt.Sprintf(" and event_id = $%d::uuid limit 1", len(args)), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	if !rows.Next() {
		return nil, rows.Err()
	}
	var e ErrorEventDetail
	var frames, tags []byte
	if err := rows.Scan(&e.ID, &e.CreatedAt, &e.Name, &e.Message, &e.Stack, &frames, &tags,
		&e.Handled, &e.Release, &e.Environment, &e.Browser, &e.OS, &e.Device, &e.URLPath,
		&e.SessionID, &e.VisitID); err != nil {
		return nil, err
	}
	e.Frames = json.RawMessage(frames)
	e.Tags = json.RawMessage(tags)

	// Replay existence: the reference reports replayId = visitId.
	var visitID string
	err = s.Pool.QueryRow(ctx, `
		select visit_id::text from session_replay
		where website_id = $1::uuid and session_id = $2::uuid and visit_id = $3::uuid
			and started_at <= $4 and ended_at >= $4 limit 1`,
		websiteID, e.SessionID, e.VisitID, e.CreatedAt.T).Scan(&visitID)
	if err == nil {
		v := e.VisitID
		e.ReplayID = &v
	} else if err != pgx.ErrNoRows {
		return nil, err
	}
	return &e, nil
}

// WebsiteResetAt is the `created_at > resetAt` bound the error queries use.
func WebsiteResetAt(w *models.Website) time.Time {
	if w != nil && w.ResetAt != nil {
		return w.ResetAt.T
	}
	return time.UnixMilli(0).UTC()
}
