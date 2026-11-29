package queries

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/umami-go/umami/internal/models"

	"github.com/jackc/pgx/v5/pgtype"
)

// Event-data read surface, ported from src/queries/sql/events/getEventData*.ts
// (relational branches).
//
// The wire shapes matter as much as the SQL: Prisma maps bigint → JSON number and
// numeric → JSON *string*, so `count(*)`/`total` are numbers while
// `number_value` (numeric(10,4)) is a string and `date_value` an ISO timestamp.

// EventDataRecord is one raw event_data row joined to its event name.
type EventDataRecord struct {
	WebsiteID   string          `json:"websiteId"`
	EventID     string          `json:"eventId"`
	EventName   *string         `json:"eventName"`
	DataKey     string          `json:"dataKey"`
	StringValue *string         `json:"stringValue"`
	NumberValue any             `json:"numberValue"`
	// Timestamps marshal through models.Time so they print like JS
	// Date#toISOString() ("...Z") whatever the server's TZ env var says.
	DateValue   *models.Time    `json:"dateValue"`
	DataType    int             `json:"dataType"`
	CreatedAt   models.Time     `json:"createdAt"`
}

const eventDataSelect = `event_data.website_id::text as "websiteId",
       event_data.website_event_id::text as "eventId",
       website_event.event_name as "eventName",
       event_data.data_key as "dataKey",
       event_data.string_value as "stringValue",
       event_data.number_value as "numberValue",
       event_data.date_value as "dateValue",
       event_data.data_type as "dataType",
       event_data.created_at as "createdAt"`

func scanEventDataRows(rows interface {
	Next() bool
	Scan(...any) error
	Err() error
}) ([]EventDataRecord, error) {
	out := []EventDataRecord{}
	for rows.Next() {
		var (
			r           EventDataRecord
			numberValue pgtype.Numeric
		)
		if err := rows.Scan(&r.WebsiteID, &r.EventID, &r.EventName, &r.DataKey, &r.StringValue,
			&numberValue, &r.DateValue, &r.DataType, &r.CreatedAt); err != nil {
			return nil, err
		}
		r.NumberValue = numericString(numberValue)
		out = append(out, r)
	}
	return out, rows.Err()
}

// EventData mirrors getEventData(): paged raw rows plus the unpaged count.
func (s *Store) EventData(ctx context.Context, websiteID string, f Filters, opt ListOptions) (map[string]any, error) {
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

	eventQuery := `
    select website_event.event_id
    from website_event
    join event_data on event_data.website_event_id = website_event.event_id
      and event_data.website_id = ` + websiteArg + `::uuid
      and event_data.created_at between ` + startArg + ` and ` + endArg + `
    ` + cohort + `
    ` + join + `
    where website_event.website_id = ` + websiteArg + `::uuid
      and website_event.created_at between ` + startArg + ` and ` + endArg + `
      ` + filterSQL + `
      ` + propertySQL + `
    group by website_event.event_id`

	count, err := s.pagedCount(ctx, eventQuery, b.Args(), 0)
	if err != nil {
		return nil, err
	}
	query := `
    with paged_events as (
      ` + eventQuery + `
      order by max(website_event.created_at) desc
      limit ` + strconvI(opt.Size()) + ` offset ` + strconvI(opt.Offset()) + `
    )
    select ` + eventDataSelect + `
    from event_data
    join website_event on website_event.event_id = event_data.website_event_id
      and website_event.website_id = ` + b.Add(websiteID) + `::uuid
      and website_event.created_at between ` + b.Add(f.StartDate) + ` and ` + b.Add(f.EndDate) + `
    join paged_events on paged_events.event_id = event_data.website_event_id
    where event_data.website_id = ` + b.Add(websiteID) + `::uuid
      and event_data.created_at between ` + b.Add(f.StartDate) + ` and ` + b.Add(f.EndDate) + `
    order by event_data.created_at desc`
	rows, err := s.Pool.Query(ctx, query, b.Args()...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	data, err := scanEventDataRows(rows)
	if err != nil {
		return nil, err
	}
	return map[string]any{"data": data, "count": count, "page": opt.PageNumber(), "pageSize": opt.Size()}, nil
}

// EventDataByID mirrors getEventDataById().
func (s *Store) EventDataByID(ctx context.Context, websiteID, eventID string) ([]EventDataRecord, error) {
	rows, err := s.Pool.Query(ctx, `
		select `+eventDataSelect+`
		from event_data
		join website_event on website_event.event_id = event_data.website_event_id
		  and website_event.website_id = $1::uuid
		where event_data.website_id = $1::uuid
		  and event_data.website_event_id = $2::uuid`, websiteID, eventID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanEventDataRows(rows)
}

// EventDataEventRow is one row of /event-data/events.
type EventDataEventRow struct {
	EventName     *string `json:"eventName"`
	PropertyName  string  `json:"propertyName"`
	DataType      int     `json:"dataType"`
	PropertyValue *string `json:"propertyValue,omitempty"`
	Total         int64   `json:"total"`
}

// EventDataEvents mirrors getEventDataEvents(): with an `event` filter it also
// breaks rows down per property value and drops the 500-row cap.
func (s *Store) EventDataEvents(ctx context.Context, websiteID string, f Filters, event string) ([]map[string]any, error) {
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

	var query string
	if event != "" {
		query = `
      select
        website_event.event_name as "eventName",
        event_data.data_key as "propertyName",
        event_data.data_type as "dataType",
        event_data.string_value as "propertyValue",
        count(*) as "total"
      from event_data
      inner join website_event
        on website_event.event_id = event_data.website_event_id
      ` + cohort + `
      ` + join + `
      where event_data.website_id = ` + websiteArg + `::uuid
        and event_data.created_at between ` + startArg + ` and ` + endArg + `
      ` + filterSQL + `
      ` + propertySQL + `
      group by website_event.event_name, event_data.data_key, event_data.data_type, event_data.string_value
      order by 1 asc, 2 asc, 3 asc, 5 desc`
	} else {
		query = `
    select
      website_event.event_name as "eventName",
      event_data.data_key as "propertyName",
      event_data.data_type as "dataType",
      count(*) as "total"
    from event_data
    inner join website_event
      on website_event.event_id = event_data.website_event_id
    ` + cohort + `
    ` + join + `
    where event_data.website_id = ` + websiteArg + `::uuid
      and event_data.created_at between ` + startArg + ` and ` + endArg + `
    ` + filterSQL + `
    ` + propertySQL + `
    group by website_event.event_name, event_data.data_key, event_data.data_type
    order by 1 asc, 2 asc
    limit 500`
	}
	rows, err := s.Pool.Query(ctx, query, b.Args()...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		row := map[string]any{}
		var (
			eventName     *string
			propertyName  string
			dataType      int
			propertyValue *string
			total         int64
		)
		if event != "" {
			if err := rows.Scan(&eventName, &propertyName, &dataType, &propertyValue, &total); err != nil {
				return nil, err
			}
		} else {
			if err := rows.Scan(&eventName, &propertyName, &dataType, &total); err != nil {
				return nil, err
			}
		}
		row["eventName"] = eventName
		row["propertyName"] = propertyName
		row["dataType"] = dataType
		if event != "" {
			row["propertyValue"] = propertyValue
		}
		row["total"] = total
		out = append(out, row)
	}
	return out, rows.Err()
}

// PropertyCountRow is the {propertyName,dataType,total} shape used by the
// fields / properties / stats endpoints.
type PropertyCountRow struct {
	EventName    *string `json:"eventName,omitempty"`
	PropertyName string  `json:"propertyName,omitempty"`
	DataType     int     `json:"dataType,omitempty"`
	Total        int64   `json:"total,omitempty"`
}

// EventDataFields mirrors getEventDataFields().
func (s *Store) EventDataFields(ctx context.Context, websiteID string, f Filters, eventName string) ([]map[string]any, error) {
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
	eventNameFilter := ""
	if eventName != "" {
		eventNameFilter = "and website_event.event_name = " + b.Add(eventName)
	}
	rows, err := s.Pool.Query(ctx, `
		select
		  data_key as "propertyName",
		  data_type as "dataType",
		  count(*) as "total"
		from event_data
		join website_event on website_event.event_id = event_data.website_event_id
		  and website_event.website_id = `+websiteArg+`::uuid
		  and website_event.created_at between `+startArg+` and `+endArg+`
		  `+eventNameFilter+`
		`+cohort+`
		`+join+`
		where event_data.website_id = `+websiteArg+`::uuid
		  and event_data.created_at between `+startArg+` and `+endArg+`
		`+filterSQL+`
		`+propertySQL+`
		group by data_key, data_type
		order by "total" desc, "propertyName" asc`, b.Args()...)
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

// EventDataProperties mirrors getEventDataProperties(). The reference passes a
// `propertyName` column override that no route can supply (the schema strips it),
// so the filter set never carries one; the override is kept for fidelity.
func (s *Store) EventDataProperties(ctx context.Context, websiteID string, f Filters) ([]map[string]any, error) {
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
	rows, err := s.Pool.Query(ctx, `
		select
		  website_event.event_name as "eventName",
		  event_data.data_key as "propertyName",
		  event_data.data_type as "dataType",
		  count(*) as "total"
		from event_data
		join website_event on website_event.event_id = event_data.website_event_id
		  and website_event.website_id = `+websiteArg+`::uuid
		  and website_event.created_at between `+startArg+` and `+endArg+`
		`+cohort+`
		`+join+`
		where event_data.website_id = `+websiteArg+`::uuid
		  and event_data.created_at between `+startArg+` and `+endArg+`
		`+filterSQL+`
		`+propertySQL+`
		group by website_event.event_name, event_data.data_key, event_data.data_type
		order by 4 desc
		limit 500`, b.Args()...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var eventName *string
		var name string
		var dataType int
		var total int64
		if err := rows.Scan(&eventName, &name, &dataType, &total); err != nil {
			return nil, err
		}
		out = append(out, map[string]any{
			"eventName": eventName, "propertyName": name, "dataType": dataType, "total": total,
		})
	}
	return out, rows.Err()
}

// EventDataStats mirrors getEventDataStats().
func (s *Store) EventDataStats(ctx context.Context, websiteID string, f Filters) (map[string]any, error) {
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
	var events, properties int64
	var records pgtype.Numeric
	err := s.Pool.QueryRow(ctx, `
		select
		  count(distinct t.website_event_id) as "events",
		  count(distinct t.data_key) as "properties",
		  sum(t.total) as "records"
		from (
		  select
		    website_event_id,
		    data_key,
		    count(*) as "total"
		  from event_data
		  join website_event on website_event.event_id = event_data.website_event_id
		    and website_event.website_id = `+websiteArg+`::uuid
		    and website_event.created_at between `+startArg+` and `+endArg+`
		  `+cohort+`
		  `+join+`
		  where event_data.website_id = `+websiteArg+`::uuid
		    and event_data.created_at between `+startArg+` and `+endArg+`
		  `+filterSQL+`
		  `+propertySQL+`
		  group by website_event_id, data_key
		  ) as t`, b.Args()...).Scan(&events, &properties, &records)
	if err != nil {
		return nil, err
	}
	// `sum(t.total)` is numeric, which Prisma serialises as a string.
	return map[string]any{"events": events, "properties": properties, "records": numericString(records)}, nil
}

// ValueTotal is the {value,total} shape of the values endpoints.
type ValueTotal struct {
	Value string `json:"value"`
	Total int64  `json:"total"`
}

// EventDataValues mirrors getEventDataValues().
func (s *Store) EventDataValues(ctx context.Context, websiteID string, f Filters, eventName, propertyName string, dataType *int) ([]map[string]any, error) {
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
	eventNameFilter := ""
	if eventName != "" {
		eventNameFilter = "and website_event.event_name = " + b.Add(eventName)
	}
	propertyArg := b.Add(propertyName)

	var query string
	if dataType != nil && *dataType == 5 {
		query = `
      select
        array_item.value as "value",
        count(*) as "total"
      from event_data
      join website_event on website_event.event_id = event_data.website_event_id
        and website_event.website_id = ` + websiteArg + `::uuid
        and website_event.created_at between ` + startArg + ` and ` + endArg + `
        and website_event.event_type = 2
        ` + eventNameFilter + `
      cross join lateral jsonb_array_elements_text(coalesce(event_data.string_value, '[]')::jsonb) as array_item(value)
      ` + cohort + `
      ` + join + `
      where event_data.website_id = ` + websiteArg + `::uuid
        and event_data.created_at between ` + startArg + ` and ` + endArg + `
        and event_data.data_key = ` + propertyArg + `
        and event_data.data_type = 5
      ` + filterSQL + `
      ` + propertySQL + `
      group by array_item.value
      order by 2 desc
      limit 100`
	} else {
		dataTypeFilter := ""
		if dataType != nil {
			dataTypeFilter = "and event_data.data_type = " + strconv.Itoa(*dataType)
		}
		query = `
    select
      case
        when data_type = 2 then replace(string_value, '.0000', '')
        when data_type = 4 then ` + dateSQL("date_value", "hour", "") + `
        else string_value
      end as "value",
      count(*) as "total"
    from event_data
    join website_event on website_event.event_id = event_data.website_event_id
      and website_event.website_id = ` + websiteArg + `::uuid
      and website_event.created_at between ` + startArg + ` and ` + endArg + `
      and website_event.event_type = 2
      ` + eventNameFilter + `
    ` + cohort + `
    ` + join + `
    where event_data.website_id = ` + websiteArg + `::uuid
      and event_data.created_at between ` + startArg + ` and ` + endArg + `
      and event_data.data_key = ` + propertyArg + `
      ` + dataTypeFilter + `
    ` + filterSQL + `
    ` + propertySQL + `
    group by value
    order by 2 desc
    limit 100`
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

// BuildPropertyListFilter mirrors getPropertyFilterQuery(): the `pf_`-prefixed
// filters render `and website_event.<event|session>_id in (select … )`.
func (b *SQLBuilder) BuildPropertyListFilter(filters []PropertyFilter, propertyType string, f *Filters) string {
	if len(filters) == 0 {
		return ""
	}
	table, column, outerColumn := "event_data", "website_event_id", "website_event.event_id"
	if propertyType != "event" {
		table, column, outerColumn = "session_data", "session_id", "website_event.session_id"
	}
	parts := []string{}
	for _, p := range filters {
		cond := b.propertyCondition(p, f.Timezone)
		if cond == "" {
			continue
		}
		keyArg := b.Add(p.Name)
		// The reference repeats the websiteId/date placeholders per filter, in this
		// textual order: website_id, [created_at], data_key, data_type, condition.
		websiteArg := b.Add(f.WebsiteID)
		datePart := ""
		if propertyType == "event" {
			datePart = "and created_at between " + b.Add(f.StartDate) + " and " + b.Add(f.EndDate)
		}
		parts = append(parts, `and `+outerColumn+` in (
      select `+column+`
      from `+table+`
      where website_id = `+websiteArg+`::uuid
        `+datePart+`
        and data_key = `+keyArg+`
        and data_type = `+strconv.Itoa(p.DataType)+`
        and `+cond+`
    )`)
	}
	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts, "\n")
}

func modelsTime(t time.Time) models.Time { return models.Time{T: t} }

// EventDataPivot mirrors getEventDataPivot(): one row per matching event with
// the property keys/values aggregated in key order, newest first.
func (s *Store) EventDataPivot(ctx context.Context, websiteID, eventName string, f Filters, pf []PropertyFilter) (map[string]any, error) {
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
	pfSQL := b.BuildPropertyListFilter(pf, "event", &f)
	eventArg := b.Add(eventName)

	eventQuery := `
    with paged_events as (
      select website_event.event_id, max(website_event.created_at) as sort_created_at
      from website_event
      join event_data on event_data.website_event_id = website_event.event_id
        and event_data.website_id = ` + websiteArg + `::uuid
        and event_data.created_at between ` + startArg + ` and ` + endArg + `
      ` + cohort + `
      ` + join + `
      where website_event.website_id = ` + websiteArg + `::uuid
        and website_event.created_at between ` + startArg + ` and ` + endArg + `
        and website_event.event_name = ` + eventArg + `
        ` + filterSQL + `
        ` + propertySQL + `
        ` + pfSQL + `
      group by website_event.event_id
    )`

	// pagedRawQuery wraps the *whole* statement (CTEs included) for the count and
	// appends limit/offset to it for the data page.
	fullQuery := eventQuery + `
    select
      website_event.event_id::text as "eventId",
      website_event.session_id::text as "sessionId",
      website_event.event_name as "eventName",
      website_event.url_path as "urlPath",
      max(website_event.created_at) as "createdAt",
      array_agg(event_data.data_key order by event_data.data_key asc) as "propertyKeys",
      array_agg(
        coalesce(
          case when event_data.data_type = 1 then event_data.string_value end,
          case when event_data.data_type = 2 then cast(event_data.number_value as varchar) end,
          case when event_data.data_type = 3 then event_data.string_value end,
          case when event_data.data_type = 4 then ` + dateStringSQL("event_data.date_value", f.Timezone) + ` end,
          case when event_data.data_type = 5 then event_data.string_value end,
          ''
        )
        order by event_data.data_key asc
      ) as "propertyValues"
    from event_data
    join website_event on website_event.event_id = event_data.website_event_id
      and website_event.website_id = ` + b.Add(websiteID) + `::uuid
    join paged_events on paged_events.event_id = event_data.website_event_id
    where event_data.website_id = ` + b.Add(websiteID) + `::uuid
      and event_data.created_at between ` + b.Add(f.StartDate) + ` and ` + b.Add(f.EndDate) + `
    group by
      website_event.event_id,
      website_event.session_id,
      website_event.event_name,
      website_event.url_path,
      paged_events.sort_created_at
    order by paged_events.sort_created_at desc`
	count, err := s.pagedCount(ctx, fullQuery, b.Args(), f.MaxResults)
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
	rows, err := s.Pool.Query(ctx, fullQuery+` limit `+strconv.Itoa(size)+` offset `+
		strconv.Itoa(size*(page-1)), b.Args()...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	data := []map[string]any{}
	for rows.Next() {
		var (
			eventID, sessionID string
			eventNameOut       *string
			urlPath            *string
			createdAt          time.Time
			propertyKeys       []string
			propertyValues     []string
		)
		if err := rows.Scan(&eventID, &sessionID, &eventNameOut, &urlPath, &createdAt,
			&propertyKeys, &propertyValues); err != nil {
			return nil, err
		}
		data = append(data, map[string]any{
			"eventId": eventID, "sessionId": sessionID, "eventName": eventNameOut,
			"urlPath": urlPath, "createdAt": modelsTime(createdAt),
			"propertyKeys": propertyKeys, "propertyValues": propertyValues,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// pagedRawQuery always reports isCapped (false without maxResults).
	return map[string]any{"data": data, "count": count, "page": page, "pageSize": size,
		"isCapped": f.MaxResults > 0 && count >= int64(f.MaxResults)}, nil
}

// EventDataArraySeries mirrors getEventDataArraySeries().
func (s *Store) EventDataArraySeries(ctx context.Context, websiteID, eventName, propertyName string, f Filters, pf []PropertyFilter) ([]SeriesPointXY, error) {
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
	pfSQL := b.BuildPropertyListFilter(pf, "event", &f)
	eventArg := b.Add(eventName)
	propertyArg := b.Add(propertyName)
	rows, err := s.Pool.Query(ctx, `
		select
		  array_item.value as x,
		  `+dateSQL("event_data.created_at", f.Unit, f.Timezone)+` as t,
		  count(*) as y
		from event_data
		join website_event on website_event.event_id = event_data.website_event_id
		  and website_event.website_id = `+websiteArg+`::uuid
		  and website_event.created_at between `+startArg+` and `+endArg+`
		  and website_event.event_type = 2
		  and website_event.event_name = `+eventArg+`
		cross join lateral jsonb_array_elements_text(coalesce(event_data.string_value, '[]')::jsonb) as array_item(value)
		`+cohort+`
		`+join+`
		where event_data.website_id = `+websiteArg+`::uuid
		  and event_data.created_at between `+startArg+` and `+endArg+`
		  and event_data.data_key = `+propertyArg+`
		  and event_data.data_type = 5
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

// EventDataDateSeries mirrors getEventDataDateSeries().
func (s *Store) EventDataDateSeries(ctx context.Context, websiteID, eventName, propertyName string, f Filters, pf []PropertyFilter) ([]SeriesPointY, error) {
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
	pfSQL := b.BuildPropertyListFilter(pf, "event", &f)
	eventArg := b.Add(eventName)
	propertyArg := b.Add(propertyName)
	rows, err := s.Pool.Query(ctx, `
		select
		  `+dateStringSQL("event_data.date_value", f.Timezone)+` as t,
		  count(*) as y
		from event_data
		join website_event on website_event.event_id = event_data.website_event_id
		  and website_event.website_id = `+websiteArg+`::uuid
		  and website_event.created_at between `+startArg+` and `+endArg+`
		  and website_event.event_type = 2
		  and website_event.event_name = `+eventArg+`
		`+cohort+`
		`+join+`
		where event_data.website_id = `+websiteArg+`::uuid
		  and event_data.created_at between `+startArg+` and `+endArg+`
		  and event_data.data_key = `+propertyArg+`
		  and event_data.data_type = 4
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

// EventDataPropertySeries mirrors getEventDataPropertySeries().
func (s *Store) EventDataPropertySeries(ctx context.Context, websiteID, eventName, propertyName string, f Filters, pf []PropertyFilter) ([]SeriesPointXY, error) {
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
	pfSQL := b.BuildPropertyListFilter(pf, "event", &f)
	eventArg := b.Add(eventName)
	propertyArg := b.Add(propertyName)
	rows, err := s.Pool.Query(ctx, `
		select
		  event_data.string_value as x,
		  `+dateSQL("event_data.created_at", f.Unit, f.Timezone)+` t,
		  count(*) y
		from event_data
		join website_event on website_event.event_id = event_data.website_event_id
		  and website_event.website_id = `+websiteArg+`::uuid
		  and website_event.created_at between `+startArg+` and `+endArg+`
		  and website_event.event_type = 2
		  and website_event.event_name = `+eventArg+`
		`+cohort+`
		`+join+`
		where event_data.website_id = `+websiteArg+`::uuid
		  and event_data.created_at between `+startArg+` and `+endArg+`
		  and event_data.data_key = `+propertyArg+`
		  and event_data.data_type in (1, 3)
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

// EventDataNumericSeries mirrors getEventDataNumericSeries().
func (s *Store) EventDataNumericSeries(ctx context.Context, websiteID, eventName, propertyName, metric string, f Filters, pf []PropertyFilter) ([]SeriesPointY, error) {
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
	pfSQL := b.BuildPropertyListFilter(pf, "event", &f)
	eventArg := b.Add(eventName)
	propertyArg := b.Add(propertyName)
	agg := "sum(cast(event_data.number_value as decimal))"
	switch metric {
	case "avg":
		agg = "avg(cast(event_data.number_value as decimal))"
	case "count":
		agg = "count(*)"
	}
	rows, err := s.Pool.Query(ctx, `
		select
		  `+dateSQL("event_data.created_at", f.Unit, f.Timezone)+` t,
		  `+agg+` y
		from event_data
		join website_event on website_event.event_id = event_data.website_event_id
		  and website_event.website_id = `+websiteArg+`::uuid
		  and website_event.created_at between `+startArg+` and `+endArg+`
		  and website_event.event_type = 2
		  and website_event.event_name = `+eventArg+`
		`+cohort+`
		`+join+`
		where event_data.website_id = `+websiteArg+`::uuid
		  and event_data.created_at between `+startArg+` and `+endArg+`
		  and event_data.data_key = `+propertyArg+`
		  and event_data.data_type = 2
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

// EventDataNumericStats mirrors getEventDataNumericStats().
func (s *Store) EventDataNumericStats(ctx context.Context, websiteID, eventName, propertyName string, f Filters, pf []PropertyFilter) (map[string]any, error) {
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
	pfSQL := b.BuildPropertyListFilter(pf, "event", &f)
	eventArg := b.Add(eventName)
	propertyArg := b.Add(propertyName)
	var total, average, maxV, minV pgtype.Numeric
	// percentile_cont is double precision, so median comes back as a float.
	var median pgtype.Float8
	err := s.Pool.QueryRow(ctx, `
		select
		  coalesce(sum(cast(event_data.number_value as decimal)), 0) as "total",
		  coalesce(avg(cast(event_data.number_value as decimal)), 0) as "average",
		  coalesce(percentile_cont(0.5) within group (order by event_data.number_value), 0) as "median",
		  coalesce(max(event_data.number_value), 0) as "max",
		  coalesce(min(event_data.number_value), 0) as "min"
		from event_data
		join website_event on website_event.event_id = event_data.website_event_id
		  and website_event.website_id = `+websiteArg+`::uuid
		  and website_event.created_at between `+startArg+` and `+endArg+`
		  and website_event.event_type = 2
		  and website_event.event_name = `+eventArg+`
		`+cohort+`
		`+join+`
		where event_data.website_id = `+websiteArg+`::uuid
		  and event_data.created_at between `+startArg+` and `+endArg+`
		  and event_data.data_key = `+propertyArg+`
		  and event_data.data_type = 2
		  `+filterSQL+`
		  `+propertySQL+`
		  `+pfSQL, b.Args()...).Scan(&total, &average, &median, &maxV, &minV)
	if err != nil {
		return nil, err
	}
	// `total` and `average` come from cast(.../decimal) so Prisma returns them as
	// strings; median/max/min over the numeric(10,4) column arrive as numbers.
	return map[string]any{
		"total": numericString(total), "average": numericString(average),
		"median": median.Float64, "max": numericString(maxV),
		"min": numericString(minV),
	}, nil
}
