package queries

import (
	"context"
	"fmt"
	"strings"
)

// MetricPoint is the {x,y} shape every ranked metric endpoint returns.
type MetricPoint struct {
	X string `json:"x"`
	Y int64  `json:"y"`
}

// PageviewMetrics mirrors getPageviewMetrics().
func (s *Store) PageviewMetrics(ctx context.Context, websiteID string, typeName string, f Filters, limit, offset int) ([]MetricPoint, error) {
	f.WebsiteID = websiteID
	column, ok := FilterColumns[typeName]
	if !ok {
		column = typeName
	}
	b := &SQLBuilder{}
	websiteArg := b.Add(websiteID)
	startArg := b.Add(f.StartDate)
	endArg := b.Add(f.EndDate)
	cohort := b.BuildCohortQuery(&f)
	filterSQL := b.BuildFilterQuery(&f)
	propertySQL := b.BuildPropertyFilterQuery(&f)
	excludeBounce := excludeBounceSQL(b, websiteID, f)
	join := ""
	if SessionColumns[typeName] {
		join = joinSessionSQL
	} else if f.NeedsJoinSession(false) {
		join = joinSessionSQL
	}

	selectColumn := "website_event." + column
	if SessionColumns[typeName] {
		selectColumn = "session." + column
	}
	fullPathSearch := ""
	if typeName == "fullPath" {
		selectColumn = `case when website_event.url_query != '' then website_event.url_path || '?' || website_event.url_query else website_event.url_path end`
		if f.Search != "" {
			fullPathSearch = `and (case when website_event.url_query != '' then website_event.url_path || '?' || website_event.url_query else website_event.url_path end) ilike ` + b.Add("%"+f.Search+"%")
		}
	}

	entryExit := ""
	excludeDomain := ""
	columnRef := selectColumn
	if column == "referrer_domain" {
		excludeDomain = `and website_event.referrer_domain != regexp_replace(website_event.hostname, '^www.', '')
      and website_event.referrer_domain != ''`
	}
	if typeName == "entry" || typeName == "exit" {
		order := "asc"
		if typeName == "exit" {
			order = "desc"
		}
		entryExit = fmt.Sprintf(`
      join (
        select distinct on (visit_id)
          visit_id,
          url_path,
          url_query
        from website_event
        where website_event.website_id = %s::uuid
          and website_event.created_at between %s and %s
          and website_event.event_type NOT IN (2, 5)
        order by visit_id, created_at %s
      ) x
      on x.visit_id = website_event.visit_id
    `, websiteArg, startArg, endArg, order)
		columnRef = "x." + column
	}

	query := fmt.Sprintf(`
    select %s x,
      count(distinct website_event.session_id) as y
    from website_event
    %s
    %s
    %s
    %s
    where website_event.website_id = %s::uuid
      and website_event.created_at between %s and %s
      and website_event.event_type NOT IN (2, 5)
      and %s != ''
      %s
      %s
      %s
      %s
    group by 1
    order by 2 desc
    limit %d
    offset %d
    `, columnRef, cohort, excludeBounce, join, entryExit, websiteArg, startArg, endArg,
		columnRef, excludeDomain, fullPathSearch, filterSQL, propertySQL, limit, offset)

	rows, err := s.Pool.Query(ctx, query, b.Args()...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []MetricPoint{}
	for rows.Next() {
		var p MetricPoint
		if err := rows.Scan(&p.X, &p.Y); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// SessionMetrics mirrors getSessionMetrics().
func (s *Store) SessionMetrics(ctx context.Context, websiteID string, typeName string, f Filters, limit, offset int) ([]MetricPoint, error) {
	f.WebsiteID = websiteID
	column, ok := FilterColumns[typeName]
	if !ok {
		column = typeName
	}
	b := &SQLBuilder{}
	websiteArg := b.Add(websiteID)
	startArg := b.Add(f.StartDate)
	endArg := b.Add(f.EndDate)
	cohort := b.BuildCohortQuery(&f)
	filterSQL := b.BuildFilterQuery(&f)
	propertySQL := b.BuildPropertyFilterQuery(&f)
	excludeBounce := excludeBounceSQL(b, websiteID, f)
	join := ""
	if SessionColumns[typeName] {
		join = joinSessionSQL
	} else if f.NeedsJoinSession(false) {
		join = joinSessionSQL
	}
	includeCountry := column == "city" || column == "region"
	selectColumn := "session." + column
	if typeName == "language" {
		selectColumn = "lower(left(session.language, 2))"
	}
	extra := ""
	groupExtra := ""
	if includeCountry {
		// A bare `country` resolves to session.country (website_event has no such
		// column), matching getSessionMetrics.
		extra = ", country"
		groupExtra = ", 3"
	}
	query := fmt.Sprintf(`
    select
      %s x,
      count(distinct website_event.session_id) y
      %s
    from website_event
    %s
    %s
    %s
    where website_event.website_id = %s::uuid
      and website_event.created_at between %s and %s
      and website_event.event_type NOT IN (2, 5)
      and %s != ''
      %s
      %s
    group by 1
    %s
    order by 2 desc
    limit %d
    offset %d
    `, selectColumn, extra, cohort, excludeBounce, join, websiteArg, startArg, endArg,
		selectColumn, filterSQL, propertySQL, groupExtra, limit, offset)

	rows, err := s.Pool.Query(ctx, query, b.Args()...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []MetricPoint{}
	for rows.Next() {
		var p MetricPoint
		if includeCountry {
			var country *string
			if err := rows.Scan(&p.X, &p.Y, &country); err != nil {
				return nil, err
			}
		} else if err := rows.Scan(&p.X, &p.Y); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// EventMetrics mirrors getEventMetrics(): count(*) of custom events per value.
func (s *Store) EventMetrics(ctx context.Context, websiteID string, typeName string, f Filters, limit, offset int) ([]MetricPoint, error) {
	f.WebsiteID = websiteID
	if f.EventType == nil {
		t := 2
		f.EventType = &t
	}
	column, ok := FilterColumns[typeName]
	if !ok {
		column = typeName
	}
	b := &SQLBuilder{}
	websiteArg := b.Add(websiteID)
	startArg := b.Add(f.StartDate)
	endArg := b.Add(f.EndDate)
	cohort := b.BuildCohortQuery(&f)
	filterSQL := b.BuildFilterQuery(&f)
	filterSQL += "\n" + eventTypeClause(b, f.EventType)
	propertySQL := b.BuildPropertyFilterQuery(&f)
	join := ""
	if SessionColumns[typeName] || f.NeedsJoinSession(false) {
		join = joinSessionSQL
	}
	selectColumn := "website_event." + column
	if SessionColumns[typeName] {
		selectColumn = "session." + column
	}
	query := fmt.Sprintf(`
    select %s x,
      count(*) as y
    from website_event
    %s
    %s
    where website_event.website_id = %s::uuid
      and website_event.created_at between %s and %s
      %s
      %s
    group by 1
    order by 2 desc
    limit %d
    offset %d
    `, selectColumn, cohort, join, websiteArg, startArg, endArg, filterSQL, propertySQL, limit, offset)

	rows, err := s.Pool.Query(ctx, query, b.Args()...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []MetricPoint{}
	for rows.Next() {
		var p MetricPoint
		if err := rows.Scan(&p.X, &p.Y); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// eventTypeClause renders the eventType filter that the reference injects via
// filters.eventType (mapFilter's eventType branch is always an AND clause).
func eventTypeClause(b *SQLBuilder, eventType *int) string {
	if eventType == nil {
		return ""
	}
	return "and website_event.event_type = ANY(" + b.Add([]int64{int64(*eventType)}) + "::int[])"
}

// ValuesData mirrors getValues(): top-10 [{value,count}] for a column.
func (s *Store) ValuesData(ctx context.Context, websiteID, column string, f Filters, search string) ([]ValueCount, error) {
	b := &SQLBuilder{}
	table := "website_event"
	if SessionDBColumns[column] {
		table = "session"
	}
	websiteArg := b.Add(websiteID)
	dateCol := table + ".created_at"
	// The reference orders ties by the group key (getValues adds `order by 2 desc`
	// only, but Postgres then returns ties in whatever order the aggregate
	// produced; the deterministic secondary key keeps runs comparable).
	dateArg := dateCol
	startArg := b.Add(f.StartDate)
	endArg := b.Add(f.EndDate)
	where := ""
	if search != "" {
		terms := strings.Split(search, ",")
		if len(terms) > 5 {
			terms = terms[:5]
		}
		var clauses []string
		for _, t := range terms {
			arg := b.Add("%" + escapeLike(t) + "%")
			clauses = append(clauses, fmt.Sprintf("%s.%s ilike %s", table, column, arg))
		}
		where = " and (" + strings.Join(clauses, " or ") + ")"
	}
	if column == "referrer_domain" {
		where += ` and website_event.referrer_domain != regexp_replace(website_event.hostname, '^www.', '') and website_event.referrer_domain != ''`
	}
	query := fmt.Sprintf(`
		select %s.%s as value, count(*) as count
		from %s
		where %s.website_id = %s::uuid
		  and %s between %s and %s
		  %s
		group by 1
		order by 2 desc, 1
		limit 10`, table, column, table, table, websiteArg, dateArg, startArg, endArg, where)
	rows, err := s.Pool.Query(ctx, query, b.Args()...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ValueCount{}
	for rows.Next() {
		// The route filters null values out (`values.filter(n => n?.value != null)`),
		// so scan the column as nullable and drop them here.
		var value *string
		var count int64
		if err := rows.Scan(&value, &count); err != nil {
			return nil, err
		}
		if value == nil {
			continue
		}
		out = append(out, ValueCount{Value: *value, Count: count})
	}
	return out, rows.Err()
}

type ValueCount struct {
	Value string `json:"value"`
	Count int64  `json:"count"`
}

// SessionDBColumns mirrors SESSION_DB_COLUMNS in getValues.ts (session columns
// without `screen`, which has no mapping).
var SessionDBColumns = map[string]bool{
	"os": true, "browser": true, "device": true, "country": true,
	"region": true, "city": true, "language": true, "distinct_id": true,
}
