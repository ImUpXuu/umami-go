package queries

import (
	"context"
	"time"
)

// StatsQuery is the port of getWebsiteStats() (relational branch), including the
// two variants the reference keeps: with and without event-column filters.
type StatsQuery struct {
	WebsiteID string
	Filters   Filters
}

type Stats struct {
	Pageviews int64 `json:"pageviews"`
	Visitors  int64 `json:"visitors"`
	Visits    int64 `json:"visits"`
	Bounces   int64 `json:"bounces"`
	Totaltime int64 `json:"totaltime"`
}

// WebsiteStats mirrors getWebsiteStats(). hasEventFilters is
// `EVENT_COLUMNS.some(item => Object.keys(filters).includes(item)) ||
// !!filters.eventPropertyFilters?.length`, i.e. raw query keys again.
func (s *Store) WebsiteStats(ctx context.Context, q StatsQuery) (*Stats, error) {
	f := q.Filters
	f.WebsiteID = q.WebsiteID
	hasEventFilters := f.HasEventColumn() || len(f.EventPropertyFilters) > 0

	b := &SQLBuilder{}
	websiteArg := b.Add(q.WebsiteID)
	startArg := b.Add(f.StartDate)
	endArg := b.Add(f.EndDate)
	join := ""
	if f.NeedsJoinSession(false) {
		join = joinSessionSQL
	}
	cohort := b.BuildCohortQuery(&f)
	filterSQL := b.BuildFilterQuery(&f)
	propertySQL := b.BuildPropertyFilterQuery(&f)
	excludeBounce := excludeBounceSQL(b, q.WebsiteID, f)

	var query string
	if !hasEventFilters {
		query = `
		select
			cast(coalesce(sum(t.c), 0) as bigint) as pageviews,
			count(distinct t.session_id) as visitors,
			count(distinct t.visit_id) as visits,
			` + bounceExpr(f.ExcludeBounce) + ` as bounces,
			cast(coalesce(sum(floor(extract(epoch from (t.max_time - t.min_time)))), 0) as bigint) as totaltime
		from (
			select
				website_event.session_id,
				website_event.visit_id,
				sum(case when website_event.event_type not in (2, 5) then 1 else 0 end) as c,
				min(case when website_event.event_type not in (2, 5) then website_event.created_at end) as min_time,
				max(case when website_event.event_type not in (2, 5) then website_event.created_at end) as max_time,
				max(case when website_event.event_type = 2 then 1 else 0 end) as has_custom_event
			from website_event
			` + cohort + `
			` + excludeBounce + `
			` + join + `
			where website_event.website_id = ` + websiteArg + `::uuid
			  and website_event.created_at between ` + startArg + ` and ` + endArg + `
			  and website_event.event_type != 5
			  ` + filterSQL + `
			  ` + propertySQL + `
			group by 1, 2
			having sum(case when website_event.event_type not in (2, 5) then 1 else 0 end) > 0
		) as t`
	} else {
		visitJoin := ""
		if !f.ExcludeBounce {
			visitJoin = `
			left join (
				select session_id, visit_id, 1 as has_custom_event
				from website_event
				where website_id = ` + websiteArg + `::uuid
				  and created_at between ` + startArg + ` and ` + endArg + `
				  and event_type = 2
				group by 1, 2
			) as e on e.session_id = t.session_id and e.visit_id = t.visit_id`
		}
		query = `
		select
			cast(coalesce(sum(t.c), 0) as bigint) as pageviews,
			count(distinct t.session_id) as visitors,
			count(distinct t.visit_id) as visits,
			coalesce(sum(case when t.c = 1 and coalesce(e.has_custom_event, 0) = 0 then 1 else 0 end), 0) as bounces,
			cast(coalesce(sum(floor(extract(epoch from (t.max_time - t.min_time)))), 0) as bigint) as totaltime
		from (
			select website_event.session_id, website_event.visit_id,
				count(*) as c,
				min(website_event.created_at) as min_time,
				max(website_event.created_at) as max_time
			from website_event
			` + cohort + `
			` + excludeBounce + `
			` + join + `
			where website_event.website_id = ` + websiteArg + `::uuid
			  and website_event.created_at between ` + startArg + ` and ` + endArg + `
			  and website_event.event_type NOT IN (2, 5)
			  ` + filterSQL + `
			  ` + propertySQL + `
			group by 1, 2
		) as t` + visitJoin
	}

	var st Stats
	err := s.Pool.QueryRow(ctx, query, b.Args()...).Scan(&st.Pageviews, &st.Visitors, &st.Visits, &st.Bounces, &st.Totaltime)
	if err != nil {
		return nil, err
	}
	return &st, nil
}

func bounceExpr(excludeBounce bool) string {
	if excludeBounce {
		return "0"
	}
	return "coalesce(sum(case when t.c = 1 and t.has_custom_event = 0 then 1 else 0 end), 0)"
}

const joinSessionSQL = `inner join session on website_event.session_id = session.session_id and website_event.website_id = session.website_id`

// PageviewSeries mirrors getPageviewStats(): [{x,y}] buckets of counted events.
func (s *Store) PageviewSeries(ctx context.Context, websiteID string, f Filters) ([]SeriesPoint, error) {
	return s.seriesQuery(ctx, websiteID, f, "count(*)::bigint")
}

// SessionSeries mirrors getSessionStats(): [{x,y}] buckets of distinct sessions.
func (s *Store) SessionSeries(ctx context.Context, websiteID string, f Filters) ([]SeriesPoint, error) {
	return s.seriesQuery(ctx, websiteID, f, "count(distinct website_event.session_id)::bigint")
}

type SeriesPoint struct {
	X string `json:"x"`
	Y int64  `json:"y"`
}

func (s *Store) seriesQuery(ctx context.Context, websiteID string, f Filters, metric string) ([]SeriesPoint, error) {
	f.WebsiteID = websiteID
	b := &SQLBuilder{}
	websiteArg := b.Add(websiteID)
	startArg := b.Add(f.StartDate)
	endArg := b.Add(f.EndDate)
	cohort := b.BuildCohortQuery(&f)
	filterSQL := b.BuildFilterQuery(&f)
	propertySQL := b.BuildPropertyFilterQuery(&f)
	excludeBounce := excludeBounceSQL(b, websiteID, f)
	bucket := dateBucketSQL(f.Unit, f.Timezone)
	join := ""
	if f.NeedsJoinSession(false) {
		join = joinSessionSQL
	}
	query := `
		select ` + bucket + ` x, ` + metric + ` y
		from website_event
		` + cohort + `
		` + excludeBounce + `
		` + join + `
		where website_event.website_id = ` + websiteArg + `::uuid
		  and website_event.created_at between ` + startArg + ` and ` + endArg + `
		  and website_event.event_type not in (2, 5)
		  ` + filterSQL + `
		  ` + propertySQL + `
		group by 1
		order by 1`
	rows, err := s.Pool.Query(ctx, query, b.Args()...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SeriesPoint{}
	for rows.Next() {
		var p SeriesPoint
		if err := rows.Scan(&p.X, &p.Y); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// excludeBounceSQL mirrors getExcludeBounceQuery().
func excludeBounceSQL(b *SQLBuilder, websiteID string, f Filters) string {
	if !f.ExcludeBounce {
		return ""
	}
	w := b.Add(websiteID)
	s := b.Add(f.StartDate)
	e := b.Add(f.EndDate)
	return `join (
		select session_id, visit_id
		from website_event
		where website_id = ` + w + `::uuid
		  and created_at between ` + s + ` and ` + e + `
		  and event_type != 5
		group by session_id, visit_id
		having sum(case when event_type not in (2, 5) then 1 else 0 end) > 1
		  or (
			sum(case when event_type not in (2, 5) then 1 else 0 end) = 1
			and sum(case when event_type = 2 then 1 else 0 end) > 0
		  )
	) excludeBounce
	on excludeBounce.session_id = website_event.session_id
	and excludeBounce.visit_id = website_event.visit_id`
}

// dateBucketSQL mirrors prisma.getDateSQL: to_char(date_trunc(unit, ts at time
// zone tz), <format with literal Z>). The timezone string is passed through as
// the request gave it (after TIMEZONE_LEGACY normalization), so PostgreSQL's own
// interpretation of e.g. "CST" is what labels the bucket.
func dateBucketSQL(unit, timezone string) string {
	return dateSQL("website_event.created_at", unit, timezone)
}

// dateSQL mirrors getDateSQL(field, unit, timezone).
func dateSQL(field, unit, timezone string) string {
	tz := "UTC"
	if timezone != "" && !IsUTCTimezone(timezone) {
		tz = timezone
	}
	format := map[string]string{
		"minute": `YYYY-MM-DD"T"HH24:MI:00"Z"`,
		"hour":   `YYYY-MM-DD"T"HH24:00:00"Z"`,
		"day":    `YYYY-MM-DD"T"HH24:00:00"Z"`,
		"month":  `YYYY-MM-01"T"HH24:00:00"Z"`,
		"year":   `YYYY-01-01"T"HH24:00:00"Z"`,
	}[unit]
	if format == "" {
		format = `YYYY-MM-DD"T"HH24:00:00"Z"`
		unit = "day"
	}
	return `to_char(date_trunc('` + unit + `', ` + field + ` at time zone '` + tz + `'), '` + format + `')`
}

var _ = time.Now

// dateStringSQL mirrors getDateStringSQL(field, unit, timezone); the 'second'
// unit is the only format the reference uses on this path.
func dateStringSQL(field, timezone string) string {
	tz := "UTC"
	if timezone != "" && !IsUTCTimezone(timezone) {
		tz = timezone
	}
	return `to_char(` + field + ` at time zone '` + tz + `', 'YYYY-MM-DD"T"HH24:MI:SS"Z"')`
}
