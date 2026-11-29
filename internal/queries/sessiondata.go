package queries

import (
	"context"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/umami-go/umami/internal/models"
)

// Session-data read surface, ported from src/queries/sql/sessions/getSessionData*.ts
// (relational branches). Session properties live in `session_data`; each query
// first narrows the session set with the usual analytics filters and then joins
// the property rows for those sessions.

// SeriesPointXY is the {x,t,y} shape of the property series endpoints.
type SeriesPointXY struct {
	X string `json:"x"`
	T string `json:"t"`
	Y int64  `json:"y"`
}

// SeriesPointY is the {t,y} shape of the date-series and numeric-series
// endpoints. `y` is an `any` because the numeric series returns a Decimal (JSON
// string) while the date series returns a count (JSON number).
type SeriesPointY struct {
	T string `json:"t"`
	Y any    `json:"y"`
}

// sessionFilterCTE renders the shared `filtered_sessions` CTE body (without the
// leading WITH). The reference spells it out in each query; keeping one helper
// keeps the placeholder order identical.
func (b *SQLBuilder) filteredSessions(websiteID string, f *Filters) string {
	websiteArg := b.Add(websiteID)
	startArg := b.Add(f.StartDate)
	endArg := b.Add(f.EndDate)
	cohort := b.BuildCohortQuery(f)
	join := ""
	if f.NeedsJoinSession(false) {
		join = joinSessionSQL
	}
	filterSQL := b.BuildFilterQuery(f)
	propertySQL := b.BuildPropertyFilterQuery(f)
	return `select distinct website_event.session_id, website_event.website_id
      from website_event
      ` + cohort + `
      ` + join + `
      where website_event.website_id = ` + websiteArg + `::uuid
        and website_event.created_at between ` + startArg + ` and ` + endArg + `
        and website_event.event_type != 5
        ` + filterSQL + `
        ` + propertySQL + `
    `
}

// SessionDataValues mirrors getSessionDataValues().
func (s *Store) SessionDataValues(ctx context.Context, websiteID string, f Filters, propertyName string, dataType *int) ([]map[string]any, error) {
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
	propertyArg := b.Add(propertyName)

	var query string
	if dataType != nil && *dataType == 5 {
		query = `
      select
        array_item.value as "value",
        count(*) as "total"
      from website_event
      ` + cohort + `
      ` + join + `
      join session_data
          on session_data.session_id = website_event.session_id
            and session_data.website_id = website_event.website_id
      cross join lateral jsonb_array_elements_text(coalesce(session_data.string_value, '[]')::jsonb) as array_item(value)
      where website_event.website_id = ` + websiteArg + `::uuid
        and website_event.created_at between ` + startArg + ` and ` + endArg + `
        and website_event.event_type != 5
        and session_data.data_key = ` + propertyArg + `
        and session_data.data_type = 5
      ` + filterSQL + `
      ` + propertySQL + `
      group by array_item.value
      order by 2 desc
      limit 500`
	} else {
		dataTypeFilter := ""
		if dataType != nil {
			dataTypeFilter = "and session_data.data_type = " + strconv.Itoa(*dataType)
		}
		query = `
    select
      case
        when data_type = 2 then replace(string_value, '.0000', '')
        when data_type = 4 then ` + dateSQL("date_value", "hour", "") + `
        else string_value
      end as "value",
      count(*) as "total"
    from website_event
    ` + cohort + `
    ` + join + `
    join session_data
        on session_data.session_id = website_event.session_id
          and session_data.website_id = website_event.website_id
    where website_event.website_id = ` + websiteArg + `::uuid
      and website_event.created_at between ` + startArg + ` and ` + endArg + `
      and website_event.event_type != 5
      and session_data.data_key = ` + propertyArg + `
      ` + dataTypeFilter + `
    ` + filterSQL + `
    ` + propertySQL + `
    group by value
    order by 2 desc
    limit 500`
	}
	rows, err := s.Pool.Query(ctx, query, b.Args()...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var value *string
		var total int64
		if err := rows.Scan(&value, &total); err != nil {
			return nil, err
		}
		out = append(out, map[string]any{"value": value, "total": total})
	}
	return out, rows.Err()
}

// SessionDataProperties mirrors getSessionDataProperties().
func (s *Store) SessionDataProperties(ctx context.Context, websiteID string, f Filters, pf []PropertyFilter, propertyName string) ([]map[string]any, error) {
	f.WebsiteID = websiteID
	b := &SQLBuilder{}
	// The reference places the `pf_` filters inside filtered_sessions, so their
	// placeholders bind before `propertyName` which appears later in the text.
	filtered := b.filteredSessions(websiteID, &f)
	pfSQL := b.BuildPropertyListFilter(pf, "session", &f)
	propertyFilter := ""
	if propertyName != "" {
		propertyFilter = "where session_data.data_key = " + b.Add(propertyName)
	}
	rows, err := s.Pool.Query(ctx, `
		with filtered_sessions as (
		  `+filtered+`
		  `+pfSQL+`
		),
		selected_property_sessions as (
		  select distinct session_data.session_id, session_data.website_id
		  from session_data
		  join filtered_sessions
		    on filtered_sessions.session_id = session_data.session_id
		    and filtered_sessions.website_id = session_data.website_id
		  `+propertyFilter+`
		)
		select
		  data_key as "propertyName",
		  data_type as "dataType",
		  count(distinct session_data.session_id) as "total"
		from selected_property_sessions
		join session_data
		    on session_data.session_id = selected_property_sessions.session_id
		      and session_data.website_id = selected_property_sessions.website_id
		group by 1, 2
		order by 3 desc, 1 asc
		limit 500`, b.Args()...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var name string
		var dataType int
		var total int64
		if err := rows.Scan(&name, &dataType, &total); err != nil {
			return nil, err
		}
		out = append(out, map[string]any{"propertyName": name, "dataType": dataType, "total": total})
	}
	return out, rows.Err()
}

// SessionDataActivityStats mirrors getSessionDataActivityStats(): per property
// value, the session activity roll-up.
func (s *Store) SessionDataActivityStats(ctx context.Context, websiteID string, f Filters, propertyName string, pf []PropertyFilter) ([]map[string]any, error) {
	f.WebsiteID = websiteID
	b := &SQLBuilder{}
	filtered := b.filteredSessions(websiteID, &f)
	pfSQL := b.BuildPropertyListFilter(pf, "session", &f)
	propertyArg := b.Add(propertyName)
	websiteArg := b.Add(websiteID)
	startArg := b.Add(f.StartDate)
	endArg := b.Add(f.EndDate)
	rows, err := s.Pool.Query(ctx, `
		with filtered_sessions as (
		  `+filtered+`
		  `+pfSQL+`
		),
		session_rollup as (
		  select
		    website_event.session_id,
		    website_event.visit_id,
		    count(*) as activity,
		    sum(case when website_event.event_type = 1 then 1 else 0 end) as views,
		    sum(case when website_event.event_type = 2 then 1 else 0 end) as events,
		    min(website_event.created_at) as min_time,
		    max(website_event.created_at) as max_time
		  from website_event
		  join filtered_sessions
		    on filtered_sessions.session_id = website_event.session_id
		    and filtered_sessions.website_id = website_event.website_id
		  where website_event.website_id = `+websiteArg+`::uuid
		    and website_event.created_at between `+startArg+` and `+endArg+`
		    and website_event.event_type != 5
		  group by website_event.session_id, website_event.visit_id
		),
		session_stats as (
		  select
		    session_id,
		    count(*) as visits,
		    sum(activity) as activity,
		    sum(views) as views,
		    sum(events) as events
		  from session_rollup
		  group by session_id
		),
		property_values as (
		  select
		    session_data.session_id,
		    session_data.string_value as value
		  from session_data
		  join filtered_sessions
		    on filtered_sessions.session_id = session_data.session_id
		    and filtered_sessions.website_id = session_data.website_id
		  where session_data.website_id = `+websiteArg+`::uuid
		    and session_data.data_key = `+propertyArg+`
		    and session_data.data_type = 1
		    and coalesce(session_data.string_value, '') != ''
		)
		select
		  property_values.value as label,
		  coalesce(sum(session_stats.activity), 0) as activity,
		  count(distinct property_values.session_id) as sessions,
		  coalesce(sum(session_stats.visits), 0) as visits,
		  coalesce(sum(session_stats.views), 0) as views,
		  coalesce(sum(session_stats.events), 0) as events
		from property_values
		join session_stats on session_stats.session_id = property_values.session_id
		group by property_values.value
		order by activity desc, property_values.value asc
		limit 100`, b.Args()...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var label *string
		var activity, visits, views, events pgtype.Numeric
		var sessions int64
		if err := rows.Scan(&label, &activity, &sessions, &visits, &views, &events); err != nil {
			return nil, err
		}
		// The sums/coalesces are numeric (Prisma → string); sessions is a count.
		out = append(out, map[string]any{
			"label": label, "activity": numericString(activity), "sessions": sessions,
			"visits": numericString(visits), "views": numericString(views),
			"events": numericString(events),
		})
	}
	return out, rows.Err()
}

// SessionDataArraySeries mirrors getSessionDataArraySeries().
func (s *Store) SessionDataArraySeries(ctx context.Context, websiteID, propertyName string, f Filters, pf []PropertyFilter) ([]SeriesPointXY, error) {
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
	pfSQL := b.BuildPropertyListFilter(pf, "session", &f)
	propertyArg := b.Add(propertyName)
	rows, err := s.Pool.Query(ctx, `
		select
		  array_item.value as x,
		  `+dateSQL("session_data.created_at", f.Unit, f.Timezone)+` as t,
		  count(distinct session_data.session_id) as y
		from website_event
		`+cohort+`
		`+join+`
		join session_data
		  on session_data.session_id = website_event.session_id
		    and session_data.website_id = website_event.website_id
		cross join lateral jsonb_array_elements_text(coalesce(session_data.string_value, '[]')::jsonb) as array_item(value)
		where website_event.website_id = `+websiteArg+`::uuid
		  and website_event.created_at between `+startArg+` and `+endArg+`
		  and website_event.event_type != 5
		  and session_data.data_key = `+propertyArg+`
		  and session_data.data_type = 5
		  `+filterSQL+`
		  `+propertySQL+`
		  `+pfSQL+`
		group by 1, 2
		order by 2`, b.Args()...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanSeriesXY(rows)
}

// SessionDataDateSeries mirrors getSessionDataDateSeries().
func (s *Store) SessionDataDateSeries(ctx context.Context, websiteID, propertyName string, f Filters, pf []PropertyFilter) ([]SeriesPointY, error) {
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
	pfSQL := b.BuildPropertyListFilter(pf, "session", &f)
	propertyArg := b.Add(propertyName)
	rows, err := s.Pool.Query(ctx, `
		select
		  `+dateStringSQL("session_data.date_value", f.Timezone)+` as t,
		  count(distinct session_data.session_id) as y
		from website_event
		`+cohort+`
		`+join+`
		join session_data
		  on session_data.session_id = website_event.session_id
		    and session_data.website_id = website_event.website_id
		where website_event.website_id = `+websiteArg+`::uuid
		  and website_event.created_at between `+startArg+` and `+endArg+`
		  and website_event.event_type != 5
		  and session_data.data_key = `+propertyArg+`
		  and session_data.data_type = 4
		  `+filterSQL+`
		  `+propertySQL+`
		  `+pfSQL+`
		group by 1
		order by 1`, b.Args()...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SeriesPointY{}
	for rows.Next() {
		var p SeriesPointY
		if err := rows.Scan(&p.T, &p.Y); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// SessionDataPropertySeries mirrors getSessionDataPropertySeries().
func (s *Store) SessionDataPropertySeries(ctx context.Context, websiteID, propertyName string, f Filters, pf []PropertyFilter) ([]SeriesPointXY, error) {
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
	pfSQL := b.BuildPropertyListFilter(pf, "session", &f)
	propertyArg := b.Add(propertyName)
	rows, err := s.Pool.Query(ctx, `
		select
		  session_data.string_value as x,
		  `+dateSQL("session_data.created_at", f.Unit, f.Timezone)+` t,
		  count(distinct session_data.session_id) y
		from website_event
		`+cohort+`
		`+join+`
		join session_data
		  on session_data.session_id = website_event.session_id
		    and session_data.website_id = website_event.website_id
		where website_event.website_id = `+websiteArg+`::uuid
		  and website_event.created_at between `+startArg+` and `+endArg+`
		  and website_event.event_type != 5
		  and session_data.data_key = `+propertyArg+`
		  and session_data.data_type in (1, 3)
		  `+filterSQL+`
		  `+propertySQL+`
		  `+pfSQL+`
		group by 1, 2
		order by 2`, b.Args()...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanSeriesXY(rows)
}

// SessionDataNumericSeries mirrors getSessionDataNumericSeries().
func (s *Store) SessionDataNumericSeries(ctx context.Context, websiteID, propertyName, metric string, f Filters, pf []PropertyFilter) ([]SeriesPointY, error) {
	f.WebsiteID = websiteID
	b := &SQLBuilder{}
	pfSQL := b.BuildPropertyListFilter(pf, "session", &f)
	filtered := b.filteredSessions(websiteID, &f)
	agg := "sum(cast(session_data.number_value as decimal))"
	switch metric {
	case "avg":
		agg = "avg(cast(session_data.number_value as decimal))"
	case "count":
		agg = "count(distinct session_data.session_id)"
	}
	propertyArg := b.Add(propertyName)
	websiteArg := b.Add(websiteID)
	rows, err := s.Pool.Query(ctx, `
		with filtered_sessions as (
		  `+filtered+`
		  `+pfSQL+`
		)
		select
		  `+dateSQL("session_data.created_at", f.Unit, f.Timezone)+` t,
		  `+agg+` y
		from session_data
		join filtered_sessions
		  on filtered_sessions.session_id = session_data.session_id
		    and filtered_sessions.website_id = session_data.website_id
		where session_data.website_id = `+websiteArg+`::uuid
		  and session_data.data_key = `+propertyArg+`
		  and session_data.data_type = 2
		group by 1
		order by 1`, b.Args()...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SeriesPointY{}
	for rows.Next() {
		var t string
		var y pgtype.Numeric
		if err := rows.Scan(&t, &y); err != nil {
			return nil, err
		}
		// sum/avg are Decimal → JSON string; the `count` metric is a bigint → number.
		if metric == "count" {
			out = append(out, SeriesPointY{T: t, Y: numericAsNumber(y)})
		} else {
			out = append(out, SeriesPointY{T: t, Y: numericAsString(y)})
		}
	}
	return out, rows.Err()
}

// SessionDataNumericStats mirrors getSessionDataNumericStats().
func (s *Store) SessionDataNumericStats(ctx context.Context, websiteID, propertyName string, f Filters, pf []PropertyFilter) (map[string]any, error) {
	f.WebsiteID = websiteID
	b := &SQLBuilder{}
	pfSQL := b.BuildPropertyListFilter(pf, "session", &f)
	filtered := b.filteredSessions(websiteID, &f)
	propertyArg := b.Add(propertyName)
	websiteArg := b.Add(websiteID)
	var total, average, median, maxV, minV pgtype.Numeric
	err := s.Pool.QueryRow(ctx, `
		with filtered_sessions as (
		  `+filtered+`
		  `+pfSQL+`
		)
		select
		  coalesce(sum(cast(session_data.number_value as decimal)), 0) as "total",
		  coalesce(avg(cast(session_data.number_value as decimal)), 0) as "average",
		  coalesce(percentile_cont(0.5) within group (order by session_data.number_value), 0) as "median",
		  coalesce(max(session_data.number_value), 0) as "max",
		  coalesce(min(session_data.number_value), 0) as "min"
		from session_data
		join filtered_sessions
		  on filtered_sessions.session_id = session_data.session_id
		    and filtered_sessions.website_id = session_data.website_id
		where session_data.website_id = `+websiteArg+`::uuid
		  and session_data.data_key = `+propertyArg+`
		  and session_data.data_type = 2`, b.Args()...).
		Scan(&total, &average, &median, &maxV, &minV)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"total": numericString(total), "average": numericString(average),
		"median": numericAsFloat(median), "max": numericString(maxV),
		"min": numericString(minV),
	}, nil
}

// scanSeriesXY scans the {x,t,y} rows.
func scanSeriesXY(rows interface {
	Next() bool
	Scan(...any) error
	Err() error
}) ([]SeriesPointXY, error) {
	out := []SeriesPointXY{}
	for rows.Next() {
		var p SeriesPointXY
		if err := rows.Scan(&p.X, &p.T, &p.Y); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// numericAsString renders a Decimal-valued aggregate the way Prisma does: a JSON
// string (property series/aggregates over numeric columns).
func numericAsString(n pgtype.Numeric) any {
	if !n.Valid {
		return "0"
	}
	v, err := n.Value()
	if err != nil {
		return "0"
	}
	switch t := v.(type) {
	case string:
		return canonicalDecimal(t)
	}
	return "0"
}

// numericAsFloat renders a numeric aggregate as a JSON number (the routes that
// expose these fields coerce with Number()).
func numericAsFloat(n pgtype.Numeric) any {
	if !n.Valid {
		return 0
	}
	f, err := n.Float64Value()
	if err != nil {
		return 0
	}
	return f.Float64
}

// numericAsNumber renders a numeric aggregate as an integer-valued JSON number,
// truncating fractions the way the reference's Number(y) does for counts.
func numericAsNumber(n pgtype.Numeric) int64 {
	v := numericAsFloat(n)
	if f, ok := v.(float64); ok {
		return int64(f)
	}
	return 0
}

var _ = time.Now

// SessionDataPivot mirrors getSessionDataPivot(): one row per session whose
// latest property rows are pivoted into parallel key/value arrays.
func (s *Store) SessionDataPivot(ctx context.Context, websiteID, propertyName string, f Filters, pf []PropertyFilter) (map[string]any, error) {
	f.WebsiteID = websiteID
	b := &SQLBuilder{}
	filtered := b.filteredSessions(websiteID, &f)
	pfSQL := b.BuildPropertyListFilter(pf, "session", &f)
	propertyArg := b.Add(propertyName)
	websiteArg := b.Add(websiteID)
	body := `
    with filtered_sessions as (
      ` + filtered + `
      ` + pfSQL + `
    ),
    latest_session_properties as (
      select
        ranked.session_id,
        ranked.distinct_id,
        ranked.created_at,
        ranked.data_key,
        ranked.data_type,
        ranked.string_value,
        ranked.number_value,
        ranked.date_value
      from (
        select
          session_data.session_id,
          session_data.distinct_id,
          session_data.created_at,
          session_data.data_key,
          session_data.data_type,
          session_data.string_value,
          session_data.number_value,
          session_data.date_value,
          row_number() over (
            partition by session_data.session_id, session_data.data_key
            order by session_data.created_at desc, session_data.session_data_id desc
          ) as row_num
        from session_data
        join filtered_sessions
          on filtered_sessions.session_id = session_data.session_id
        where session_data.website_id = ` + websiteArg + `::uuid
      ) ranked
      where ranked.row_num = 1
    ),
    paged_sessions as (
      select
        latest_session_properties.session_id,
        latest_session_properties.created_at as sort_created_at
      from latest_session_properties
      where latest_session_properties.data_key = ` + propertyArg + `
    )
    select
      latest_session_properties.session_id::text as "sessionId",
      coalesce(max(latest_session_properties.distinct_id), '') as "distinctId",
      max(latest_session_properties.created_at) as "createdAt",
      array_agg(latest_session_properties.data_key order by latest_session_properties.data_key asc) as "propertyKeys",
      array_agg(
        coalesce(
          case when latest_session_properties.data_type = 1 then latest_session_properties.string_value end,
          case when latest_session_properties.data_type = 2 then cast(latest_session_properties.number_value as varchar) end,
          case when latest_session_properties.data_type = 3 then latest_session_properties.string_value end,
          case when latest_session_properties.data_type = 4 then ` + dateStringSQL("latest_session_properties.date_value", f.Timezone) + ` end,
          case when latest_session_properties.data_type = 5 then latest_session_properties.string_value end,
          ''
        )
        order by latest_session_properties.data_key asc
      ) as "propertyValues"
    from latest_session_properties
    join paged_sessions
      on paged_sessions.session_id = latest_session_properties.session_id
    group by latest_session_properties.session_id, paged_sessions.sort_created_at
    order by paged_sessions.sort_created_at desc`
	count, err := s.pagedCount(ctx, body, b.Args(), f.MaxResults)
	if err != nil {
		return nil, err
	}
	size := 20
	if f.PageSize > 0 {
		size = f.PageSize
	}
	page := 1
	if f.Page > 0 {
		page = f.Page
	}
	rows, err := s.Pool.Query(ctx, body+` limit `+strconv.Itoa(size)+` offset `+strconv.Itoa(size*(page-1)), b.Args()...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	data := []map[string]any{}
	for rows.Next() {
		var (
			sessionID, distinctID string
			createdAt             time.Time
			propertyKeys          []string
			propertyValues        []string
		)
		if err := rows.Scan(&sessionID, &distinctID, &createdAt, &propertyKeys, &propertyValues); err != nil {
			return nil, err
		}
		data = append(data, map[string]any{
			"sessionId": sessionID, "distinctId": distinctID,
			"createdAt": models.Time{T: createdAt}, "propertyKeys": propertyKeys,
			"propertyValues": propertyValues,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return map[string]any{"data": data, "count": count, "page": page, "pageSize": size,
		"isCapped": f.MaxResults > 0 && count >= int64(f.MaxResults)}, nil
}
