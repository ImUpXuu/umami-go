package queries

import (
	"context"
	"encoding/json"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/umami-go/umami/internal/models"
)

// Report definitions (funnels / goals) and the funnel / goal / retention /
// journey calculations, ported from
//   src/queries/prisma/report.ts, src/queries/sql/funnels/getFunnel.ts,
//   src/queries/sql/goals/getGoal.ts, src/queries/sql/retention/getRetention.ts,
//   src/queries/sql/journeys/getJourney.ts

// ReportRow is one stored funnel/goal definition.
type ReportRow struct {
	ID          string          `json:"id"`
	UserID      string          `json:"userId"`
	WebsiteID   string          `json:"websiteId"`
	Type        string          `json:"type"`
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
	CreatedAt   *models.Time    `json:"createdAt"`
	UpdatedAt   *models.Time    `json:"updatedAt"`
}

const reportCols = `report_id::text, user_id::text, website_id::text, type, name, description,
	parameters, created_at, updated_at`

// reportColsFrom qualifies reportCols with a table alias for joined queries.
func reportColsFrom(table string) string {
	return table + `.report_id::text, ` + table + `.user_id::text, ` + table + `.website_id::text, ` +
		table + `.type, ` + table + `.name, ` + table + `.description, ` + table + `.parameters, ` +
		table + `.created_at, ` + table + `.updated_at`
}

func scanReport(row pgx.Row) (*ReportRow, error) {
	var r ReportRow
	if err := row.Scan(&r.ID, &r.UserID, &r.WebsiteID, &r.Type, &r.Name, &r.Description,
		&r.Parameters, &r.CreatedAt, &r.UpdatedAt); err != nil {
		if err == pgx.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	return &r, nil
}

// ReportSection mirrors getReportSection(): the share section a report type maps
// to, or "" when the type has no section (heatmap).
func ReportSection(reportType string) string {
	switch reportType {
	case "attribution", "breakdown", "performance", "retention", "revenue", "utm":
		return reportType
	case "funnel":
		return "funnels"
	case "goal":
		return "goals"
	case "journey":
		return "journeys"
	}
	return ""
}

// ReportList mirrors getReports() without a fixed website/type: the legacy
// /api/reports list, ordered by name asc, id asc.
func (s *Store) ReportList(ctx context.Context, websiteID, reportType string, opt ListOptions) (map[string]any, error) {
	b := &SQLBuilder{}
	where := "1 = 1"
	if websiteID != "" {
		where += " and website_id = " + b.Add(websiteID)
	}
	if reportType != "" {
		where += " and type = " + b.Add(reportType)
	}
	rows, err := s.Pool.Query(ctx, `select `+reportCols+` from report where `+where+`
		order by name asc, report_id asc limit $`+strconv.Itoa(len(b.Args())+1)+
		` offset $`+strconv.Itoa(len(b.Args())+2), append(b.Args(), opt.Size(), opt.Offset())...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	data := []*ReportRow{}
	for rows.Next() {
		r, err := scanReport(rows)
		if err != nil {
			return nil, err
		}
		data = append(data, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var count int64
	if err := s.Pool.QueryRow(ctx, `select count(*) from report where `+where, b.Args()...).Scan(&count); err != nil {
		return nil, err
	}
	return map[string]any{"data": data, "count": count, "page": opt.PageNumber(),
		"pageSize": opt.Size()}, nil
}

// GetReport mirrors report.findUnique({ where: { id } }).
func (s *Store) GetReport(ctx context.Context, reportID string) (*ReportRow, error) {
	return scanReport(s.Pool.QueryRow(ctx, `select `+reportCols+` from report where report_id = $1`, reportID))
}

// GetWebsiteReport mirrors report.findFirst({ where: { id, websiteId, type } }).
func (s *Store) GetWebsiteReport(ctx context.Context, websiteID, reportType, reportID string) (*ReportRow, error) {
	return scanReport(s.Pool.QueryRow(ctx, `select `+reportCols+` from report
		where report_id = $1 and website_id = $2 and type = $3`, reportID, websiteID, reportType))
}

// WebsiteReports mirrors getReports() for the definition list endpoints.
//
// The reference's criteria include the relation filter `website: { deletedAt:
// null }`, so a report whose website row is missing or soft-deleted is not
// listed; and getReports' search spans name, description, type and the
// user.username / website.name / website.domain relations. Both matter: a
// report row can outlive its website (report.website_id has no foreign key in
// the migrations).
func (s *Store) WebsiteReports(ctx context.Context, websiteID, reportType string, opt ListOptions) (map[string]any, error) {
	b := &SQLBuilder{}
	from := `report
		join website on website.website_id = report.website_id
		join "user" on "user".user_id = report.user_id`
	where := `report.website_id = ` + b.Add(websiteID) + ` and report.type = ` + b.Add(reportType) +
		` and website.deleted_at is null and "user".deleted_at is null`
	if opt.Search != "" {
		arg := b.Add("%" + opt.Search + "%")
		where += ` and (report.name ilike ` + arg + ` or report.description ilike ` + arg +
			` or report.type ilike ` + arg + ` or "user".username ilike ` + arg +
			` or website.name ilike ` + arg + ` or website.domain ilike ` + arg + `)`
	}
	rows, err := s.Pool.Query(ctx, `select `+reportColsFrom("report")+` from `+from+` where `+where+`
		order by report.name asc, report.report_id asc limit $`+strconv.Itoa(len(b.Args())+1)+
		` offset $`+strconv.Itoa(len(b.Args())+2), append(b.Args(), opt.Size(), opt.Offset())...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	data := []*ReportRow{}
	for rows.Next() {
		r, err := scanReport(rows)
		if err != nil {
			return nil, err
		}
		data = append(data, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var count int64
	if err := s.Pool.QueryRow(ctx, `select count(*) from `+from+` where `+where, b.Args()...).Scan(&count); err != nil {
		return nil, err
	}
	page := map[string]any{"data": data, "count": count, "page": opt.PageNumber(), "pageSize": opt.Size()}
	if opt.Search != "" {
		page["search"] = opt.Search
	}
	return page, nil
}

// CreateReport mirrors report.create({ data }) with description defaulting to ''.
func (s *Store) CreateReport(ctx context.Context, websiteID, userID, reportType, name, description string, parameters []byte) (*ReportRow, error) {
	return scanReport(s.Pool.QueryRow(ctx, `insert into report
		(report_id, user_id, website_id, type, name, description, parameters, created_at, updated_at)
		values ($1, $2, $3, $4, $5, $6, $7, now(), now()) returning `+reportCols,
		newUUIDString(), userID, websiteID, reportType, name, description, parameters))
}

// UpdateReport mirrors report.update({ where: { id }, data }); websiteId and
// userId are never editable.
func (s *Store) UpdateReport(ctx context.Context, reportID, reportType, name, description string, parameters []byte) (*ReportRow, error) {
	return scanReport(s.Pool.QueryRow(ctx, `update report
		set type = $2, name = $3, description = $4, parameters = $5, updated_at = now()
		where report_id = $1 returning `+reportCols,
		reportID, reportType, name, description, parameters))
}

// DeleteReport mirrors report.delete({ where: { id } }).
func (s *Store) DeleteReport(ctx context.Context, reportID string) error {
	_, err := s.Pool.Exec(ctx, `delete from report where report_id = $1`, reportID)
	return err
}

// ---- funnel ---------------------------------------------------------------

// FunnelStep is one stored funnel step.
type FunnelStep struct {
	Type    string             `json:"type"`
	Value   string             `json:"value"`
	Filters []FunnelStepFilter `json:"filters,omitempty"`
}

type FunnelStepFilter struct {
	Property string `json:"property"`
	Operator string `json:"operator"`
	Value    string `json:"value"`
}

// FunnelParameters are the stored funnel parameters.
type FunnelParameters struct {
	Window int          `json:"window"`
	Steps  []FunnelStep `json:"steps"`
}

// FunnelResult is one row of the funnel response. Dropoff and Remaining are
// `any` because 1 - visitors/previous is NaN when previous is 0, and
// JSON.stringify turns NaN into null (Go's encoder rejects it).
type FunnelResult struct {
	Type      string `json:"type"`
	Value     string `json:"value"`
	Visitors  int64  `json:"visitors"`
	Previous  int64  `json:"previous"`
	Dropped   int64  `json:"dropped"`
	Dropoff   any    `json:"dropoff"`
	Remaining any    `json:"remaining"`
}

// jsRatio mirrors a JS division: a non-finite result becomes JSON null.
func jsRatio(numerator, denominator float64) any {
	v := numerator / denominator
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return nil
	}
	return v
}

// wildcardMatch mirrors getWildcardMatch: a value containing `*` becomes a LIKE
// pattern with escaped wildcards, everything else an exact comparison.
func wildcardMatch(value string) (operator, param string) {
	if !strings.Contains(value, "*") {
		return "=", value
	}
	return "like", strings.ReplaceAll(escapeLike(value), "*", "%")
}

// Funnel mirrors getFunnel() (relational branch): a chain of level CTEs where
// each level reaches the next within `window` minutes of the previous one.
func (s *Store) Funnel(ctx context.Context, websiteID string, params FunnelParameters, f Filters) ([]FunnelResult, error) {
	f.WebsiteID = websiteID
	b := &SQLBuilder{}
	websiteArg := b.Add(websiteID)
	startArg := b.Add(f.StartDate)
	endArg := b.Add(f.EndDate)
	cohort := b.BuildCohortQuery(&f)
	join := ""
	if f.NeedsJoinSession(false) {
		join = joinSessionSQL
	}
	filterSQL := b.BuildFilterQuery(&f)
	propertySQL := b.BuildPropertyFilterQuery(&f)

	var levelOne, levelQuery, sumQuery strings.Builder
	for i, step := range params.Steps {
		level := i + 1
		column := "event_name"
		if step.Type == "path" {
			column = "url_path"
		}
		operator, value := wildcardMatch(step.Value)
		valueArg := b.Add(value)
		exists := ""
		if step.Type != "path" && len(step.Filters) > 0 {
			exists = funnelStepFilters(b, i, step.Filters, level, websiteID, f)
		}
		if level == 1 {
			levelOne.WriteString(`
          WITH level1 AS (
            select distinct website_event.session_id, website_event.created_at
            from website_event
            ` + cohort + `
            ` + join + `
            where website_event.website_id = ` + websiteArg + `::uuid
              and website_event.created_at between ` + startArg + ` and ` + endArg + `
              and ` + column + ` ` + operator + ` ` + valueArg + `
              ` + filterSQL + `
              ` + propertySQL + `
              ` + exists + `
          )`)
		} else {
			levelQuery.WriteString(`
          , level` + strconv.Itoa(level) + ` AS (
            select distinct we.session_id, we.created_at
            from level` + strconv.Itoa(i) + ` l
            join website_event we
                on l.session_id = we.session_id
            where we.website_id = ` + websiteArg + `::uuid
                and we.created_at between l.created_at and l.created_at + interval '` +
				strconv.Itoa(params.Window) + ` minute'
                and we.` + column + ` ` + operator + ` ` + valueArg + `
                and we.created_at >= ` + startArg + `
                and we.created_at <= ` + endArg + `
                ` + exists + `
          )`)
		}
		startSum := ""
		if i > 0 {
			startSum = "union "
		}
		sumQuery.WriteString("\n" + startSum + "select " + strconv.Itoa(level) +
			" as level, count(distinct(session_id)) as count from level" + strconv.Itoa(level))
	}
	query := levelOne.String() + levelQuery.String() + sumQuery.String() + "\n ORDER BY level"
	rows, err := s.Pool.Query(ctx, query, b.Args()...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	counts := map[int]int64{}
	for rows.Next() {
		var level int
		var count int64
		if err := rows.Scan(&level, &count); err != nil {
			return nil, err
		}
		counts[level] = count
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	first := counts[1]
	out := make([]FunnelResult, 0, len(params.Steps))
	for i, step := range params.Steps {
		visitors := counts[i+1]
		previous := int64(0)
		if i > 0 {
			previous = counts[i]
		}
		dropped := int64(0)
		if previous > 0 {
			dropped = previous - visitors
		}
		out = append(out, FunnelResult{
			Type: step.Type, Value: step.Value, Visitors: visitors, Previous: previous,
			Dropped:   dropped,
			Dropoff:   jsRatio(float64(previous-visitors), float64(previous)),
			Remaining: jsRatio(float64(visitors), float64(first)),
		})
	}
	return out, nil
}

// funnelStepFilters renders the per-step `event_data` exists clause.
func funnelStepFilters(b *SQLBuilder, stepIndex int, filters []FunnelStepFilter, level int, websiteID string, f Filters) string {
	parts := []string{}
	alias := "we"
	if level == 1 {
		alias = "website_event"
	}
	for i, filter := range filters {
		keyArg := b.Add(filter.Property)
		op, val := "=", filter.Value
		switch filter.Operator {
		case "neq":
			op = "!="
		case "c":
			op, val = "ilike", "%"+val+"%"
		case "dnc":
			op, val = "not ilike", "%"+val+"%"
		}
		valArg := b.Add(val)
		websiteArg := b.Add(websiteID)
		startArg := b.Add(f.StartDate)
		endArg := b.Add(f.EndDate)
		parts = append(parts, `and exists (
          select 1 from event_data _ed`+strconv.Itoa(stepIndex)+`_`+strconv.Itoa(i)+`
          where _ed`+strconv.Itoa(stepIndex)+`_`+strconv.Itoa(i)+`.website_event_id = `+alias+`.event_id
            and _ed`+strconv.Itoa(stepIndex)+`_`+strconv.Itoa(i)+`.website_id = `+websiteArg+`::uuid
            and _ed`+strconv.Itoa(stepIndex)+`_`+strconv.Itoa(i)+`.created_at between `+startArg+` and `+endArg+`
            and _ed`+strconv.Itoa(stepIndex)+`_`+strconv.Itoa(i)+`.data_key = `+keyArg+`
            and case when _ed`+strconv.Itoa(stepIndex)+`_`+strconv.Itoa(i)+`.data_type = 2 then replace(_ed`+strconv.Itoa(stepIndex)+`_`+strconv.Itoa(i)+`.string_value, '.0000', '') else _ed`+strconv.Itoa(stepIndex)+`_`+strconv.Itoa(i)+`.string_value end `+op+` `+valArg+`
        )`)
	}
	return strings.Join(parts, "\n")
}

// ---- goal -----------------------------------------------------------------

// GoalParameters are the stored goal parameters.
type GoalParameters struct {
	Type  string `json:"type"`
	Value string `json:"value"`
}

// Goal mirrors getGoal(): `{num, total}` where total counts every session in the
// window (the goal's own event_type filter removed).
func (s *Store) Goal(ctx context.Context, websiteID string, params GoalParameters, f Filters) (map[string]any, error) {
	f.WebsiteID = websiteID
	b := &SQLBuilder{}
	column := "event_name"
	eventType := 2
	if params.Type == "path" {
		column = "url_path"
		eventType = 1
	}
	operator, value := wildcardMatch(params.Value)
	valueArg := b.Add(value)

	websiteArg := b.Add(websiteID)
	startArg := b.Add(f.StartDate)
	endArg := b.Add(f.EndDate)
	cohort := b.BuildCohortQuery(&f)
	join := ""
	if f.NeedsJoinSession(false) {
		join = joinSessionSQL
	}
	filterSQL := b.BuildFilterQuery(&f)
	propertySQL := b.BuildPropertyFilterQuery(&f)
	// The reference strips every line containing event_type out of filterQuery to
	// build the total.
	noEventType := stripEventTypeLines(filterSQL)
	eventTypeClause := "and website_event.event_type = " + b.Add(int64(eventType))

	var num, total int64
	err := s.Pool.QueryRow(ctx, `
    select count(distinct website_event.session_id) as num,
    (
      select count(distinct website_event.session_id)
      from website_event
      `+cohort+`
      `+join+`
      where website_event.website_id = `+websiteArg+`::uuid
        and website_event.created_at between `+startArg+` and `+endArg+`
        `+noEventType+`
        `+propertySQL+`
    ) as total
    from website_event
    `+cohort+`
    `+join+`
    where website_event.website_id = `+websiteArg+`::uuid
      and `+column+` `+operator+` `+valueArg+`
      and website_event.created_at between `+startArg+` and `+endArg+`
      `+filterSQL+`
      `+propertySQL+`
      `+eventTypeClause+``, b.Args()...).Scan(&num, &total)
	if err != nil {
		return nil, err
	}
	return map[string]any{"num": num, "total": total}, nil
}

func stripEventTypeLines(filterSQL string) string {
	lines := strings.Split(filterSQL, "\n")
	kept := lines[:0]
	for _, line := range lines {
		if strings.Contains(line, "event_type") {
			continue
		}
		kept = append(kept, line)
	}
	return strings.TrimSpace(strings.Join(kept, "\n"))
}

// ---- retention ------------------------------------------------------------

// RetentionRow is one cell of the retention matrix.
type RetentionRow struct {
	Date           string  `json:"date"`
	Day            int     `json:"day"`
	Visitors       int64   `json:"visitors"`
	ReturnVisitors int64   `json:"returnVisitors"`
	Percentage     float64 `json:"percentage"`
}

// Retention mirrors getRetention(): cohort retention by day bucket.
func (s *Store) Retention(ctx context.Context, websiteID string, f Filters) ([]RetentionRow, error) {
	f.WebsiteID = websiteID
	b := &SQLBuilder{}
	websiteArg := b.Add(websiteID)
	startArg := b.Add(f.StartDate)
	endArg := b.Add(f.EndDate)
	cohort := b.BuildCohortQuery(&f)
	join := ""
	if f.NeedsJoinSession(false) {
		join = joinSessionSQL
	}
	filterSQL := b.BuildFilterQuery(&f)
	propertySQL := b.BuildPropertyFilterQuery(&f)
	cohortDate := dateSQL("website_event.created_at", "day", f.Timezone)
	activityDate := dateSQL("created_at", "day", f.Timezone)
	rows, err := s.Pool.Query(ctx, `
    WITH cohort_items AS (
      select
        min(`+cohortDate+`) as cohort_date,
        website_event.session_id
      from website_event
      `+cohort+`
      `+join+`
      where website_event.website_id = `+websiteArg+`::uuid
        and website_event.created_at between `+startArg+` and `+endArg+`
        `+filterSQL+`
        `+propertySQL+`
      group by website_event.session_id
    ),
    user_activities AS (
      select distinct
        website_event.session_id,
        (`+activityDate+`)::date - (cohort_items.cohort_date)::date as day_number
      from website_event
      join cohort_items
      on website_event.session_id = cohort_items.session_id
      where website_id = `+websiteArg+`::uuid
          and created_at between `+startArg+` and `+endArg+`
      ),
    cohort_size as (
      select cohort_date,
        count(*) as visitors
      from cohort_items
      group by 1
      order by 1
    ),
    cohort_date as (
      select
        c.cohort_date,
        a.day_number,
        count(*) as visitors
      from user_activities a
      join cohort_items c
      on a.session_id = c.session_id
      group by 1, 2
    )
    select
      c.cohort_date::text as date,
      c.day_number as day,
      s.visitors,
      c.visitors as "returnVisitors",
      c.visitors::float * 100 / s.visitors as percentage
    from cohort_date c
    join cohort_size s
    on c.cohort_date = s.cohort_date
    where c.day_number <= 31
    order by 1, 2`, b.Args()...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RetentionRow{}
	for rows.Next() {
		var r RetentionRow
		var percentage pgtype.Float8
		if err := rows.Scan(&r.Date, &r.Day, &r.Visitors, &r.ReturnVisitors, &percentage); err != nil {
			return nil, err
		}
		r.Percentage = percentage.Float64
		out = append(out, r)
	}
	return out, rows.Err()
}


// ---- journey --------------------------------------------------------------

// JourneyResult is one row of the journey response.
type JourneyResult struct {
	Items []*string `json:"items"`
	Count int64     `json:"count"`
}

// Journey mirrors getJourney(): sequences of up to `steps` distinct events per
// visit, collapsed for consecutive duplicates.
func (s *Store) Journey(ctx context.Context, websiteID string, f Filters, steps int, startStep, endStep string) ([]JourneyResult, error) {
	f.WebsiteID = websiteID
	b := &SQLBuilder{}
	websiteArg := b.Add(websiteID)
	startArg := b.Add(f.StartDate)
	endArg := b.Add(f.EndDate)
	cohort := b.BuildCohortQuery(&f)
	join := ""
	if f.NeedsJoinSession(false) {
		join = joinSessionSQL
	}
	filterSQL := b.BuildFilterQuery(&f)
	propertySQL := b.BuildPropertyFilterQuery(&f)

	var selectQuery, maxQuery, groupByQuery strings.Builder
	for i := 1; i <= steps; i++ {
		comma := ""
		if i < steps {
			comma = ","
		}
		selectQuery.WriteString("s.e" + strconv.Itoa(i) + ",")
		maxQuery.WriteString("\nmax(CASE WHEN event_number = " + strconv.Itoa(i) +
			` THEN "event" ELSE NULL END) AS e` + strconv.Itoa(i) + comma)
		groupByQuery.WriteString("s.e" + strconv.Itoa(i) + comma + " ")
	}
	sequence := `
    sequences as (
          select ` + selectQuery.String() + `
          count(*) count
      FROM (
        select visit_id,
            ` + maxQuery.String() + `
        FROM events
        group by visit_id) s
      group by ` + groupByQuery.String() + `)
    `
	startStepQuery := ""
	if startStep != "" {
		startStepQuery = "and e1 = " + b.Add(startStep)
	}
	endStepQuery := ""
	if endStep != "" {
		arg := b.Add(endStep)
		var sb strings.Builder
		for i := 1; i < steps; i++ {
			prefix := "\nor "
			if i == 1 {
				prefix = "and ("
			}
			sb.WriteString(prefix + "(e" + strconv.Itoa(i) + " = " + arg + " and e" +
				strconv.Itoa(i+1) + " is null) ")
		}
		sb.WriteString("\nor (e" + strconv.Itoa(steps) + " = " + arg + "))")
		endStepQuery = sb.String()
	}
	rows, err := s.Pool.Query(ctx, `
    WITH events AS (
      select distinct
          website_event.visit_id,
          website_event.referrer_path,
          coalesce(nullIf(website_event.event_name, ''), website_event.url_path) "event",
          row_number() OVER (PARTITION BY visit_id ORDER BY website_event.created_at) AS event_number
      from website_event
      `+cohort+`
      `+join+`
      where website_event.website_id = `+websiteArg+`::uuid
        and website_event.created_at between `+startArg+` and `+endArg+`
        `+filterSQL+`
        `+propertySQL+`),
    `+sequence+`
    select *
    from sequences
    where 1 = 1
    `+startStepQuery+`
    `+endStepQuery+`
    order by count desc
    limit 100`, b.Args()...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []JourneyResult{}
	for rows.Next() {
		// The reference always reads e1..e7 and pads the missing columns with
		// `undefined`, which is distinct from SQL NULL under !== — so a run of
		// trailing undefineds collapses to one entry that JSON turns into null.
		type slot struct {
			value   *string
			present bool
		}
		slots := make([]slot, 7)
		var count int64
		scanDest := make([]any, 0, steps+1)
		for i := 0; i < steps; i++ {
			slots[i].present = true
			scanDest = append(scanDest, &slots[i].value)
		}
		scanDest = append(scanDest, &count)
		if err := rows.Scan(scanDest...); err != nil {
			return nil, err
		}
		items := []*string{}
		for i, slot := range slots {
			if i > 0 {
				prev := slots[i-1]
				same := prev.present == slot.present
				if same && slot.present {
					same = (prev.value == nil && slot.value == nil) ||
						(prev.value != nil && slot.value != nil && *prev.value == *slot.value)
				}
				if same {
					continue
				}
			}
			items = append(items, slot.value)
		}
		out = append(out, JourneyResult{Items: items, Count: count})
	}
	return out, rows.Err()
}

var _ = time.Now
