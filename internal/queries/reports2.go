package queries

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
)

// Performance / revenue / UTM / attribution / breakdown, ported from
//   src/queries/sql/performance/**, src/queries/sql/revenue/**
//   src/queries/sql/{utm,attribution,breakdown}/**

// ErrEmptyFields signals the breakdown endpoint's empty-fields SQL failure.
var ErrEmptyFields = errors.New("breakdown: no fields")

// PerformanceVital is one {p50,p75,p95} triple.
type PerformanceVital struct {
	P50 float64 `json:"p50"`
	P75 float64 `json:"p75"`
	P95 float64 `json:"p95"`
}

// PerformanceSummary is the /performance/stats payload.
type PerformanceSummary struct {
	LCP   PerformanceVital `json:"lcp"`
	INP   PerformanceVital `json:"inp"`
	CLS   PerformanceVital `json:"cls"`
	FCP   PerformanceVital `json:"fcp"`
	TTFB  PerformanceVital `json:"ttfb"`
	Count int64            `json:"count"`
}

// PerformanceChartPoint is one bucket of /performance/chart.
type PerformanceChartPoint struct {
	T   string  `json:"t"`
	P50 float64 `json:"p50"`
	P75 float64 `json:"p75"`
	P95 float64 `json:"p95"`
}

// PerformanceMetricRow is one row of /performance/metrics.
type PerformanceMetricRow struct {
	Name  *string `json:"name"`
	P50   float64 `json:"p50"`
	P75   float64 `json:"p75"`
	P95   float64 `json:"p95"`
	Count int64   `json:"count"`
}

// performanceFilterSQL builds the shared fragments once per request.
func (s *Store) performanceQuery(websiteID string, f *Filters, extra string) (*SQLBuilder, string) {
	f.WebsiteID = websiteID
	b := &SQLBuilder{}
	websiteArg := b.Add(websiteID)
	startArg := b.Add(f.StartDate)
	endArg := b.Add(f.EndDate)
	cohort := b.BuildCohortQuery(f)
	join := ""
	if f.NeedsJoinSession(false) || extra == "session" {
		join = joinSessionSQL
	}
	filterSQL := b.BuildFilterQuery(f)
	propertySQL := b.BuildPropertyFilterQuery(f)
	return b, `from website_event
    ` + cohort + `
    ` + join + `
    where website_event.website_id = ` + websiteArg + `::uuid
      and website_event.event_type = 5
      and website_event.created_at between ` + startArg + ` and ` + endArg + `
      ` + filterSQL + `
      ` + propertySQL
}

// PerformanceChart mirrors getPerformanceChart().
func (s *Store) PerformanceChart(ctx context.Context, websiteID string, f Filters, metric string) ([]PerformanceChartPoint, error) {
	if metric == "" {
		metric = "lcp"
	}
	b, from := s.performanceQuery(websiteID, &f, "")
	rows, err := s.Pool.Query(ctx, `select
      `+dateSQL("website_event.created_at", f.Unit, f.Timezone)+` t,
      percentile_cont(0.5) within group (order by `+metric+`) as p50,
      percentile_cont(0.75) within group (order by `+metric+`) as p75,
      percentile_cont(0.95) within group (order by `+metric+`) as p95
    `+from+`
    group by t
    order by t`, b.Args()...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PerformanceChartPoint{}
	for rows.Next() {
		var p PerformanceChartPoint
		var p50, p75, p95 pgtype.Float8
		if err := rows.Scan(&p.T, &p50, &p75, &p95); err != nil {
			return nil, err
		}
		p.P50, p.P75, p.P95 = p50.Float64, p75.Float64, p95.Float64
		out = append(out, p)
	}
	return out, rows.Err()
}

// PerformanceStats mirrors getPerformanceStats().
func (s *Store) PerformanceStats(ctx context.Context, websiteID string, f Filters, metric string) (*PerformanceSummary, error) {
	if metric == "" {
		metric = "lcp"
	}
	b, from := s.performanceQuery(websiteID, &f, "")
	var (
		lcp50, lcp75, lcp95 pgtype.Float8
		inp50, inp75, inp95 pgtype.Float8
		cls50, cls75, cls95 pgtype.Float8
		fcp50, fcp75, fcp95 pgtype.Float8
		ttfb50, ttfb75, ttfb95 pgtype.Float8
		count               int64
	)
	err := s.Pool.QueryRow(ctx, `select
      percentile_cont(0.5) within group (order by lcp) as lcp_p50,
      percentile_cont(0.75) within group (order by lcp) as lcp_p75,
      percentile_cont(0.95) within group (order by lcp) as lcp_p95,
      percentile_cont(0.5) within group (order by inp) as inp_p50,
      percentile_cont(0.75) within group (order by inp) as inp_p75,
      percentile_cont(0.95) within group (order by inp) as inp_p95,
      percentile_cont(0.5) within group (order by cls) as cls_p50,
      percentile_cont(0.75) within group (order by cls) as cls_p75,
      percentile_cont(0.95) within group (order by cls) as cls_p95,
      percentile_cont(0.5) within group (order by fcp) as fcp_p50,
      percentile_cont(0.75) within group (order by fcp) as fcp_p75,
      percentile_cont(0.95) within group (order by fcp) as fcp_p95,
      percentile_cont(0.5) within group (order by ttfb) as ttfb_p50,
      percentile_cont(0.75) within group (order by ttfb) as ttfb_p75,
      percentile_cont(0.95) within group (order by ttfb) as ttfb_p95,
      count(`+metric+`) as count
    `+from, b.Args()...).
		Scan(&lcp50, &lcp75, &lcp95, &inp50, &inp75, &inp95, &cls50, &cls75, &cls95,
			&fcp50, &fcp75, &fcp95, &ttfb50, &ttfb75, &ttfb95, &count)
	if err != nil {
		return nil, err
	}
	return &PerformanceSummary{
		LCP:   PerformanceVital{lcp50.Float64, lcp75.Float64, lcp95.Float64},
		INP:   PerformanceVital{inp50.Float64, inp75.Float64, inp95.Float64},
		CLS:   PerformanceVital{cls50.Float64, cls75.Float64, cls95.Float64},
		FCP:   PerformanceVital{fcp50.Float64, fcp75.Float64, fcp95.Float64},
		TTFB:  PerformanceVital{ttfb50.Float64, ttfb75.Float64, ttfb95.Float64},
		Count: count,
	}, nil
}

// PerformanceMetrics mirrors getPerformanceMetrics(); `limit` of -1 means no
// LIMIT clause (the device type uses it).
func (s *Store) PerformanceMetrics(ctx context.Context, websiteID string, f Filters, metric, column string, limit int) ([]PerformanceMetricRow, error) {
	if metric == "" {
		metric = "lcp"
	}
	extra := ""
	if SessionColumns[column] {
		extra = "session"
	}
	b, from := s.performanceQuery(websiteID, &f, extra)
	limitSQL := ""
	if limit >= 0 {
		limitSQL = "limit " + strconv.Itoa(limit)
	}
	rows, err := s.Pool.Query(ctx, `select
      `+column+` as "name",
      percentile_cont(0.5) within group (order by `+metric+`) as p50,
      percentile_cont(0.75) within group (order by `+metric+`) as p75,
      percentile_cont(0.95) within group (order by `+metric+`) as p95,
      count(`+metric+`) as count
    `+from+`
    group by `+column+`
    order by p75 desc
    `+limitSQL, b.Args()...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PerformanceMetricRow{}
	for rows.Next() {
		var r PerformanceMetricRow
		var p50, p75, p95 pgtype.Float8
		if err := rows.Scan(&r.Name, &p50, &p75, &p95, &r.Count); err != nil {
			return nil, err
		}
		r.P50, r.P75, r.P95 = p50.Float64, p75.Float64, p95.Float64
		out = append(out, r)
	}
	return out, rows.Err()
}

// revenueFilteredCTEs renders the shared filtered_sessions/filtered_revenue pair.
func (b *SQLBuilder) revenueFilteredCTEs(websiteID string, f *Filters, currency string) string {
	websiteArg := b.Add(websiteID)
	startArg := b.Add(f.StartDate)
	endArg := b.Add(f.EndDate)
	currencyArg := b.Add(currency)
	cohort := b.BuildCohortQuery(f)
	join := ""
	if f.NeedsJoinSession(false) {
		join = joinSessionSQL
	}
	filterSQL := b.BuildFilterQuery(f)
	propertySQL := b.BuildPropertyFilterQuery(f)
	return `filtered_sessions as (
    select distinct website_event.website_id, website_event.session_id
    from website_event
    ` + cohort + `
    ` + join + `
    where website_event.website_id = ` + websiteArg + `::uuid
      and website_event.event_type != 5
    and website_event.created_at between ` + startArg + ` and ` + endArg + `
    ` + filterSQL + `
    ` + propertySQL + `
  ),
  filtered_revenue as (
    select revenue.website_id, revenue.session_id, revenue.event_id, revenue.event_name,
      revenue.created_at, revenue.revenue
    from revenue
    join filtered_sessions
      on filtered_sessions.website_id = revenue.website_id
     and filtered_sessions.session_id = revenue.session_id
    where revenue.website_id = ` + websiteArg + `::uuid
      and revenue.created_at between ` + startArg + ` and ` + endArg + `
      and upper(revenue.currency) = ` + currencyArg + `
  )`
}

// RevenueChartPoint is one row of /revenue/chart.
type RevenueChartPoint struct {
	X     *string `json:"x"`
	T     string  `json:"t"`
	Y     any     `json:"y"`
	Count int64   `json:"count"`
}

// RevenueChart mirrors getRevenueChart().
func (s *Store) RevenueChart(ctx context.Context, websiteID string, f Filters, currency string) ([]RevenueChartPoint, error) {
	f.WebsiteID = websiteID
	b := &SQLBuilder{}
	ctes := b.revenueFilteredCTEs(websiteID, &f, currency)
	rows, err := s.Pool.Query(ctx, `with `+ctes+`
    select
      filtered_revenue.event_name x,
      `+dateSQL("filtered_revenue.created_at", f.Unit, f.Timezone)+` t,
      sum(filtered_revenue.revenue) y,
      count(case when filtered_revenue.revenue > 0 then 1 end) count
    from filtered_revenue
    group by x, t
    order by t`, b.Args()...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RevenueChartPoint{}
	for rows.Next() {
		var p RevenueChartPoint
		var y pgtype.Numeric
		if err := rows.Scan(&p.X, &p.T, &y, &p.Count); err != nil {
			return nil, err
		}
		p.Y = numericString(y)
		out = append(out, p)
	}
	return out, rows.Err()
}

// SessionRevenueRow is one row of /revenue/sessions.
type SessionRevenueRow struct {
	ID        string      `json:"id"`
	WebsiteID string      `json:"websiteId"`
	Hostname  *string     `json:"hostname"`
	Browser   *string     `json:"browser"`
	OS        *string     `json:"os"`
	Device    *string     `json:"device"`
	Screen    *string     `json:"screen"`
	Language  *string     `json:"language"`
	Country   *string     `json:"country"`
	Region    *string     `json:"region"`
	City      *string     `json:"city"`
	FirstAt   any         `json:"firstAt"`
	LastAt    any         `json:"lastAt"`
	Visits    int64       `json:"visits"`
	Views     int64       `json:"views"`
	Events    int64       `json:"events"`
	CreatedAt any         `json:"createdAt"`
}

// RevenueSessions mirrors getRevenueSessions().
func (s *Store) RevenueSessions(ctx context.Context, websiteID string, f Filters, currency string, opt ListOptions) (map[string]any, error) {
	f.WebsiteID = websiteID
	b := &SQLBuilder{}
	websiteArg := b.Add(websiteID)
	startArg := b.Add(f.StartDate)
	endArg := b.Add(f.EndDate)
	currencyArg := b.Add(currency)
	cohort := b.BuildCohortQuery(&f)
	filterSQL := b.BuildFilterQuery(&f)
	propertySQL := b.BuildPropertyFilterQuery(&f)
	searchSQL := ""
	if opt.Search != "" {
		arg := b.Add("%" + opt.Search + "%")
		searchSQL = `and (session.browser ilike ` + arg + ` or session.os ilike ` + arg +
			` or session.device ilike ` + arg + ` or session.city ilike ` + arg + `)`
	}
	query := `
    select
      session.session_id::text as "id",
      session.website_id::text as "websiteId",
      max(website_event.hostname) as hostname,
      session.browser, session.os, session.device, session.screen,
      session.language, session.country, session.region, session.city,
      min(website_event.created_at) as "firstAt",
      max(website_event.created_at) as "lastAt",
      count(distinct website_event.visit_id) as "visits",
      sum(case when website_event.event_type = 1 then 1 else 0 end) as "views",
      sum(case when website_event.event_type = 2 then 1 else 0 end) as "events",
      max(website_event.created_at) as "createdAt"
    from website_event
    ` + cohort + `
    join session on session.session_id = website_event.session_id
                 and session.website_id = website_event.website_id
    join (
      select distinct session_id from revenue
      where website_id = ` + websiteArg + `::uuid
        and revenue.created_at between ` + startArg + ` and ` + endArg + `
        and upper(currency) = ` + currencyArg + `
    ) rev on rev.session_id = website_event.session_id
    where website_event.website_id = ` + websiteArg + `::uuid
      and website_event.event_type != 5
      and website_event.created_at between ` + startArg + ` and ` + endArg + `
      ` + filterSQL + `
      ` + propertySQL + `
      ` + searchSQL + `
    group by session.session_id, session.website_id, session.browser, session.os,
      session.device, session.screen, session.language, session.country,
      session.region, session.city
    order by max(website_event.created_at) desc`
	count, err := s.pagedCount(ctx, query, b.Args(), f.MaxResults)
	if err != nil {
		return nil, err
	}
	rows, err := s.Pool.Query(ctx, query+` limit `+strconv.Itoa(opt.Size())+` offset `+
		strconv.Itoa(opt.Offset()), b.Args()...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	data := []SessionRevenueRow{}
	for rows.Next() {
		var (
			r                          SessionRevenueRow
			firstAt, lastAt, createdAt *time.Time
			views, events              int64
		)
		if err := rows.Scan(&r.ID, &r.WebsiteID, &r.Hostname, &r.Browser, &r.OS, &r.Device,
			&r.Screen, &r.Language, &r.Country, &r.Region, &r.City, &firstAt, &lastAt,
			&r.Visits, &views, &events, &createdAt); err != nil {
			return nil, err
		}
		r.FirstAt = timePtr(firstAt)
		r.LastAt = timePtr(lastAt)
		r.CreatedAt = timePtr(createdAt)
		r.Views, r.Events = views, events
		data = append(data, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return map[string]any{"data": data, "count": count, "page": opt.PageNumber(),
		"pageSize": opt.Size(), "isCapped": f.MaxResults > 0 && count >= int64(f.MaxResults)}, nil
}

// RevenueStats mirrors getRevenueStats(): the raw aggregates plus average/arpu.
func (s *Store) RevenueStats(ctx context.Context, websiteID string, f Filters, currency string) (map[string]any, error) {
	f.WebsiteID = websiteID
	b := &SQLBuilder{}
	ctes := b.revenueFilteredCTEs(websiteID, &f, currency)
	var sum pgtype.Numeric
	var count, uniqueCount, totalSessions int64
	err := s.Pool.QueryRow(ctx, `with `+ctes+`
    select
      sum(filtered_revenue.revenue) as sum,
      count(case when filtered_revenue.revenue > 0 then 1 end) as count,
      count(distinct filtered_revenue.session_id) as unique_count,
      (select count(*) from filtered_sessions) as total_sessions
    from filtered_revenue`, b.Args()...).
		Scan(&sum, &count, &uniqueCount, &totalSessions)
	if err != nil {
		return nil, err
	}
	out := revenueStatsJSON(sum, count, uniqueCount, totalSessions)
	return out, nil
}

// revenueStatsJSON builds the {sum,count,unique_count,total_sessions,average,arpu}
// object; `average` and `arpu` use JS's Number() over the string sum.
func revenueStatsJSON(sum pgtype.Numeric, count, uniqueCount, totalSessions int64) map[string]any {
	sumValue := numericString(sum)
	average := any(0)
	arpu := any(0)
	if sumValue != nil {
		if s, ok := sumValue.(string); ok {
			if fv, err := strconv.ParseFloat(s, 64); err == nil {
				if count > 0 {
					average = fv / float64(count)
				}
				if totalSessions > 0 {
					arpu = fv / float64(totalSessions)
				}
			}
		}
	}
	return map[string]any{
		"sum": sumValue, "count": count, "unique_count": uniqueCount,
		"total_sessions": totalSessions, "average": average, "arpu": arpu,
	}
}

// UTMRow is one row of /utm/metrics.
type UTMRow struct {
	UTM   string `json:"utm"`
	Views int64  `json:"views"`
}

// UTMMetrics mirrors getUTM(): page views per utm_* value, top 50.
func (s *Store) UTMMetrics(ctx context.Context, websiteID string, f Filters, column string) ([]UTMRow, error) {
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
	eventTypeArg := b.Add([]int64{1})
	rows, err := s.Pool.Query(ctx, `
		select website_event.`+column+` utm, count(*) as views
		from website_event
		`+cohort+`
		`+join+`
		where website_event.website_id = `+websiteArg+`::uuid
		  and website_event.created_at between `+startArg+` and `+endArg+`
		  and coalesce(website_event.`+column+`, '') != ''
		  and website_event.event_type = ANY(`+eventTypeArg+`::int[])
		  `+filterSQL+`
		  `+propertySQL+`
		group by 1
		order by 2 desc
		limit 50`, b.Args()...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []UTMRow{}
	for rows.Next() {
		var r UTMRow
		if err := rows.Scan(&r.UTM, &r.Views); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// BreakdownRow is one row of /breakdown: the requested dimensions plus the
// aggregates. `views`/`totaltime` are numeric (JSON strings).
type BreakdownRow = map[string]any

// Breakdown mirrors getBreakdown().
func (s *Store) Breakdown(ctx context.Context, websiteID string, f Filters, fields []string) ([]map[string]any, error) {
	if len(fields) == 0 {
		// `select ,` — the reference's SQL is malformed for an empty field list and
		// Next answers a bare 500.
		return nil, ErrEmptyFields
	}
	f.WebsiteID = websiteID
	b := &SQLBuilder{}
	websiteArg := b.Add(websiteID)
	startArg := b.Add(f.StartDate)
	endArg := b.Add(f.EndDate)
	cohort := b.BuildCohortQuery(&f)
	join := ""
	needsSession := false
	for _, name := range fields {
		if SessionColumns[name] {
			needsSession = true
		}
	}
	if needsSession || f.NeedsJoinSession(false) {
		join = joinSessionSQL
	}
	excludeBounce := excludeBounceSQL(b, websiteID, f)
	filterSQL := b.BuildFilterQuery(&f)
	propertySQL := b.BuildPropertyFilterQuery(&f)
	eventTypeArg := b.Add([]int64{1})

	selectFields := make([]string, 0, len(fields))
	byName := make([]string, 0, len(fields))
	for _, name := range fields {
		selectFields = append(selectFields, FilterColumns[name]+` as "`+name+`"`)
		byName = append(byName, `"`+name+`"`)
	}
	fieldSelect := strings.Join(selectFields, ",")
	fieldGroup := strings.Join(byName, ",")

	needsBounceEvents := !f.ExcludeBounce
	bounceQuery := `sum(case when t.c = 1 and coalesce(e.has_custom_event, 0) = 0 then 1 else 0 end) as "bounces",`
	visitEventsJoin := ""
	if needsBounceEvents {
		visitEventsJoin = `left join (
      select session_id, visit_id, 1 as "has_custom_event"
      from website_event
      where website_id = ` + b.Add(websiteID) + `::uuid
        and created_at between ` + b.Add(f.StartDate) + ` and ` + b.Add(f.EndDate) + `
        and event_type = 2
      group by 1, 2
    ) as e
      on e.session_id = t.session_id
      and e.visit_id = t.visit_id`
	} else {
		bounceQuery = `0 as "bounces",`
	}
	query := `
    select
      sum(t.c) as "views",
      count(distinct t.session_id) as "visitors",
      count(distinct t.visit_id) as "visits",
      ` + bounceQuery + `
      sum(floor(extract(epoch from (t.max_time - t.min_time)))) as "totaltime",
      ` + fieldGroup + `
    from (
      select
        ` + fieldSelect + `,
        website_event.session_id,
        website_event.visit_id,
        count(*) as "c",
        min(website_event.created_at) as "min_time",
        max(website_event.created_at) as "max_time"
      from website_event
      ` + cohort + `
      ` + excludeBounce + `
      ` + join + `
      where website_event.website_id = ` + websiteArg + `::uuid
        and website_event.created_at between ` + startArg + ` and ` + endArg + `
        and website_event.event_type = ANY(` + eventTypeArg + `::int[])
        ` + filterSQL + `
        ` + propertySQL + `
      group by ` + fieldGroup + `, website_event.session_id, website_event.visit_id
    ) as t
    ` + visitEventsJoin + `
    group by ` + fieldGroup + `
    order by 2 desc, 1 desc
    limit 500`
	rows, err := s.Pool.Query(ctx, query, b.Args()...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []map[string]any{}
	cols := rows.FieldDescriptions()
	for rows.Next() {
		values, err := rows.Values()
		if err != nil {
			return nil, err
		}
		row := map[string]any{}
		for i, col := range cols {
			row[string(col.Name)] = normaliseAggregate(string(col.Name), values[i])
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

// normaliseAggregate maps the aggregate columns to Prisma's JSON types (numeric
// → string) and leaves the dimension values untouched.
// channelCaseWithDefault is channelCase with the revenue endpoint's 'unknown'
// fallback instead of the analytics path's ''.
func channelCaseWithDefault(fallback string) string {
	return strings.Replace(channelCase("name"), "else '' end", "else '"+fallback+"' end", 1)
}

func normaliseAggregate(column string, value any) any {
	switch column {
	case "views", "totaltime":
		if n, ok := value.(pgtype.Numeric); ok {
			return numericString(n)
		}
		return value
	}
	return value
}

var _ = json.Marshal

// AttributionResult is the /attribution payload.
type AttributionResult struct {
	Referrer    json.RawMessage `json:"referrer"`
	PaidAds     json.RawMessage `json:"paidAds"`
	UTMSource   json.RawMessage `json:"utm_source"`
	UTMMedium   json.RawMessage `json:"utm_medium"`
	UTMCampaign json.RawMessage `json:"utm_campaign"`
	UTMContent  json.RawMessage `json:"utm_content"`
	UTMTerm     json.RawMessage `json:"utm_term"`
	Total       json.RawMessage `json:"total"`
}

// Attribution mirrors getAttribution(): one JSON object assembled in SQL.
func (s *Store) Attribution(ctx context.Context, websiteID string, f Filters, model, stepsType, step string) (*AttributionResult, error) {
	f.WebsiteID = websiteID
	b := &SQLBuilder{}
	websiteArg := b.Add(websiteID)
	startArg := b.Add(f.StartDate)
	endArg := b.Add(f.EndDate)
	column := "event_name"
	eventType := int64(2)
	if stepsType == "path" {
		column = "url_path"
		eventType = 1
	}
	cohort := b.BuildCohortQuery(&f)
	join := ""
	if f.NeedsJoinSession(false) {
		join = joinSessionSQL
	}
	filterSQL := b.BuildFilterQuery(&f)
	propertySQL := b.BuildPropertyFilterQuery(&f)
	eventTypeArg := b.Add([]int64{eventType})
	stepArg := b.Add(step)

	eventQuery := `WITH events AS (
        select distinct
            website_event.session_id,
            max(website_event.created_at) max_dt
        from website_event
        ` + cohort + `
        ` + join + `
        where website_event.website_id = ` + websiteArg + `::uuid
          and website_event.created_at between ` + startArg + ` and ` + endArg + `
          and website_event.` + column + ` = ` + stepArg + `
          and website_event.event_type = ANY(` + eventTypeArg + `::int[])
          ` + filterSQL + `
          ` + propertySQL + `
        group by 1),`

	modelQuery := `
    model AS (select e.session_id,
        min(we.created_at) created_at
    from events e
    join website_event we
    on we.session_id = e.session_id
    where we.website_id = ` + websiteArg + `::uuid
          and we.created_at between ` + startArg + ` and ` + endArg + `
    group by e.session_id)`
	if model != "first-click" {
		modelQuery = `
    model AS (select e.session_id,
        max(we.created_at) created_at
    from events e
    join website_event we
    on we.session_id = e.session_id
    where we.website_id = ` + websiteArg + `::uuid
          and we.created_at between ` + startArg + ` and ` + endArg + `
          and we.created_at < e.max_dt
    group by e.session_id)`
	}

	utmQuery := func(utmColumn string) string {
		return `
    select
        coalesce(we.` + utmColumn + `, '') as "name",
        count(distinct we.session_id) as "value"
    from model m
    join website_event we
    on we.created_at = m.created_at
        and we.session_id = m.session_id
    where we.website_id = ` + websiteArg + `::uuid
          and we.created_at between ` + startArg + ` and ` + endArg + `
          and we.` + utmColumn + ` != ''
    group by 1
    order by 2 desc
    limit 20`
	}

	referrerQuery := `
    select coalesce(we.referrer_domain, '') as "name",
        count(distinct we.session_id) value
    from model m
    join website_event we
    on we.created_at = m.created_at
        and we.session_id = m.session_id
    join session s
    on s.session_id = m.session_id
    where we.website_id = ` + websiteArg + `::uuid
          and we.created_at between ` + startArg + ` and ` + endArg + `
          and we.referrer_domain != regexp_replace(we.hostname, '^www.', '')
          and we.referrer_domain != ''
    group by 1
    order by 2 desc
    limit 20`

	paidAdsQuery := `
    WITH results AS (
    select case
            when coalesce(gclid, '') != '' then 'Google Ads'
            when coalesce(fbclid, '') != '' then 'Facebook / Meta'
            when coalesce(msclkid, '') != '' then 'Microsoft Ads'
            when coalesce(ttclid, '') != '' then 'TikTok Ads'
            when coalesce(li_fat_id, '') != '' then 'LinkedIn Ads'
            when coalesce(twclid, '') != '' then 'Twitter Ads (X)'
            else ''
          end as "name",
        count(distinct we.session_id) as "value"
    from model m
    join website_event we
    on we.created_at = m.created_at
        and we.session_id = m.session_id
    where we.website_id = ` + websiteArg + `::uuid
          and we.created_at between ` + startArg + ` and ` + endArg + `
    group by 1
    order by 2 desc
    limit 20)
    SELECT *
    FROM results
    WHERE name != ''`

	dimensionCTEs := `
    referrer AS (` + referrerQuery + `
    ),
    paidAds AS (` + paidAdsQuery + `
    ),
    utm_source AS (` + utmQuery("utm_source") + `
    ),
    utm_medium AS (` + utmQuery("utm_medium") + `
    ),
    utm_campaign AS (` + utmQuery("utm_campaign") + `
    ),
    utm_content AS (` + utmQuery("utm_content") + `
    ),
    utm_term AS (` + utmQuery("utm_term") + `
    )`

	totalQuery := `
    select
        count(*) as "pageviews",
        count(distinct website_event.session_id) as "visitors",
        count(distinct website_event.visit_id) as "visits"
    from website_event
    ` + join + `
    ` + cohort + `
    where website_event.website_id = ` + websiteArg + `::uuid
        and website_event.created_at between ` + startArg + ` and ` + endArg + `
        and website_event.` + column + ` = ` + b.Add(step) + `
        and website_event.event_type = ANY(` + b.Add([]int64{eventType}) + `::int[])
        ` + filterSQL + `
        ` + propertySQL

	jsonDimensions := `` +
		`        'referrer', coalesce((select json_agg(dim_row order by dim_row.value desc) from referrer dim_row), '[]'::json),` + "\n" +
		`        'paidAds', coalesce((select json_agg(dim_row order by dim_row.value desc) from paidAds dim_row), '[]'::json),` + "\n" +
		`        'utm_source', coalesce((select json_agg(dim_row order by dim_row.value desc) from utm_source dim_row), '[]'::json),` + "\n" +
		`        'utm_medium', coalesce((select json_agg(dim_row order by dim_row.value desc) from utm_medium dim_row), '[]'::json),` + "\n" +
		`        'utm_campaign', coalesce((select json_agg(dim_row order by dim_row.value desc) from utm_campaign dim_row), '[]'::json),` + "\n" +
		`        'utm_content', coalesce((select json_agg(dim_row order by dim_row.value desc) from utm_content dim_row), '[]'::json),` + "\n" +
		`        'utm_term', coalesce((select json_agg(dim_row order by dim_row.value desc) from utm_term dim_row), '[]'::json),` + "\n" +
		`        'total', (select row_to_json(total_row) from total total_row)`

	query := eventQuery + "\n    " + modelQuery + `,
    ` + dimensionCTEs + `,
    total AS (` + totalQuery + `
    )
    select json_build_object(
` + jsonDimensions + `
    ) as result`
	var raw []byte
	if err := s.Pool.QueryRow(ctx, query, b.Args()...).Scan(&raw); err != nil {
		return nil, err
	}
	var result AttributionResult
	if err := json.Unmarshal(raw, &result); err != nil {
		return nil, err
	}
	return &result, nil
}

// RevenueMetricRow is one row of /revenue/metrics.
type RevenueMetricRow = map[string]any

// RevenueMetrics mirrors getRevenueMetrics() for the four supported types.
func (s *Store) RevenueMetrics(ctx context.Context, websiteID string, f Filters, currency, metricType string) ([]map[string]any, error) {
	f.WebsiteID = websiteID
	b := &SQLBuilder{}
	websiteArg := b.Add(websiteID)
	startArg := b.Add(f.StartDate)
	endArg := b.Add(f.EndDate)
	currencyArg := b.Add(currency)
	cohort := b.BuildCohortQuery(&f)
	join := ""
	if f.NeedsJoinSession(false) {
		join = joinSessionSQL
	}
	filterSQL := b.BuildFilterQuery(&f)
	propertySQL := b.BuildPropertyFilterQuery(&f)

	filteredSessions := `filtered_sessions as (
      select distinct website_event.website_id, website_event.session_id
      from website_event
      ` + cohort + `
      ` + join + `
      where website_event.website_id = ` + websiteArg + `::uuid
        and website_event.event_type != 5
        and website_event.created_at between ` + startArg + ` and ` + endArg + `
        ` + filterSQL + `
        ` + propertySQL + `
    )`
	filteredRevenue := `filtered_revenue as (
      select revenue.website_id, revenue.session_id, revenue.created_at, revenue.revenue
      from revenue
      join filtered_sessions
        on filtered_sessions.website_id = revenue.website_id
       and filtered_sessions.session_id = revenue.session_id
      where revenue.website_id = ` + websiteArg + `::uuid
        and revenue.created_at between ` + startArg + ` and ` + endArg + `
        and upper(revenue.currency) = ` + currencyArg + `
    )`

	var query string
	switch metricType {
	case "country":
		query = `with ` + filteredSessions + `, ` + filteredRevenue + `
      select
        session.country as "name",
        sum(filtered_revenue.revenue) as "value"
      from filtered_revenue
      join session
        on session.website_id = filtered_revenue.website_id
          and session.session_id = filtered_revenue.session_id
      group by session.country
      order by value desc`
	case "region":
		query = `with ` + filteredSessions + `, ` + filteredRevenue + `
      select
        session.country,
        session.region as "name",
        sum(filtered_revenue.revenue) as "value"
      from filtered_revenue
      join session
        on session.website_id = filtered_revenue.website_id
          and session.session_id = filtered_revenue.session_id
      group by session.country, session.region
      order by value desc`
	default:
		events := `events as (
        select
          revenue.website_id,
          revenue.session_id,
          sum(revenue.revenue) as "value"
        from revenue
        join filtered_sessions
          on filtered_sessions.website_id = revenue.website_id
         and filtered_sessions.session_id = revenue.session_id
        where revenue.website_id = ` + websiteArg + `::uuid
          and revenue.created_at between ` + startArg + ` and ` + endArg + `
          and upper(revenue.currency) = ` + currencyArg + `
        group by revenue.website_id, revenue.session_id)`
		revenueData := `revenue_data as (
        select
          e.website_id,
          e.session_id,
          e.value,
          we.min_date as created_at
        from events e
        join (
          select session_id, min(created_at) as min_date
          from website_event
          where website_id = ` + websiteArg + `::uuid
            and created_at between ` + startArg + ` and ` + endArg + `
          group by session_id
        ) we on we.session_id = e.session_id)`
		if metricType == "referrer" {
			query = `with ` + filteredSessions + `, ` + events + `, ` + revenueData + `
      select
        we.referrer_domain as "name",
        sum(revenue_data.value) as "value"
      from revenue_data
      join (
        select website_id, session_id, referrer_domain, created_at
        from website_event
        where website_id = ` + websiteArg + `::uuid
          and created_at between ` + startArg + ` and ` + endArg + `) we
      on we.website_id = revenue_data.website_id
        and we.session_id = revenue_data.session_id
        and we.created_at = revenue_data.created_at
      group by we.referrer_domain
      order by value desc`
		} else {
			// The channel branch reuses the channel CASE from getChannelMetrics but
			// ends in 'unknown' rather than ''.
			prefix := `revenue_prefix as (
      select
        case when we.utm_medium ilike '%cp%' OR
              we.utm_medium ilike '%ppc%' OR
              we.utm_medium ilike '%retargeting%' OR
              we.utm_medium ilike '%paid%' then 'paid' else 'organic' end AS prefix,
        coalesce(we.referrer_domain, '') as referrer_domain,
        coalesce(we.url_query, '') as url_query,
        we.utm_medium,
        we.utm_source,
        we.hostname,
        r.value
      from revenue_data r
      join (
        select website_id, session_id, referrer_domain, url_query, utm_medium, utm_source, hostname, created_at
        from website_event
        where website_id = ` + websiteArg + `::uuid
          and created_at between ` + startArg + ` and ` + endArg + `) we
      on we.website_id = r.website_id
        and we.session_id = r.session_id
        and we.created_at = r.created_at)`
			channelCase := channelCaseWithDefault("unknown")
			query = `with ` + filteredSessions + `, ` + events + `, ` + revenueData + `, ` + prefix + `,
    channels AS (
      select
        ` + channelCase + `,
        value
      from revenue_prefix)
    select name, sum(value) as value
    from channels
    group by name
    order by value desc`
		}
	}

	rows, err := s.Pool.Query(ctx, query, b.Args()...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []map[string]any{}
	cols := rows.FieldDescriptions()
	for rows.Next() {
		values, err := rows.Values()
		if err != nil {
			return nil, err
		}
		row := map[string]any{}
		for i, col := range cols {
			if string(col.Name) == "value" {
				if n, ok := values[i].(pgtype.Numeric); ok {
					row["value"] = numericString(n)
					continue
				}
			}
			row[string(col.Name)] = values[i]
		}
		out = append(out, row)
	}
	return out, rows.Err()
}
