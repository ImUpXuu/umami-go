package queries

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/umami-go/umami/internal/models"
)

// SessionDetail mirrors getWebsiteSession(): the session row joined to its
// events, with views/events/totaltime coming from numeric aggregates (Prisma
// turns those into JSON strings, hence `any`).
func (s *Store) SessionDetail(ctx context.Context, websiteID, sessionID string) (map[string]any, error) {
	var (
		id, websiteIDOut                                string
		distinctID, browser, osName, device, screen     *string
		language, country, region, city, referrerDomain *string
		firstAt, lastAt                                 *time.Time
		visits                                          int64
		views, events, totaltime                        pgtype.Numeric
	)
	err := s.Pool.QueryRow(ctx, `
		select id,
			distinct_id as "distinctId",
			website_id,
			browser,
			os,
			device,
			screen,
			language,
			country,
			region,
			city,
			(select first_event.referrer_domain
			 from website_event first_event
			 where first_event.website_id = $1::uuid
			   and first_event.session_id = $2::uuid
			   and first_event.event_type != 5
			   and first_event.referrer_domain is not null
			   and first_event.referrer_domain != ''
			   and first_event.referrer_domain != regexp_replace(first_event.hostname, '^www.', '')
			 order by first_event.created_at, first_event.event_id
			 limit 1) as "referrerDomain",
			min(min_time) as "firstAt",
			max(max_time) as "lastAt",
			count(distinct visit_id) as visits,
			sum(views) as views,
			sum(events) as events,
			sum(floor(extract(epoch from (max_time - min_time)))) as totaltime
		from (select
				session.session_id as id,
				session.distinct_id,
				website_event.visit_id,
				session.website_id,
				session.browser,
				session.os,
				session.device,
				session.screen,
				session.language,
				session.country,
				session.region,
				session.city,
				min(website_event.created_at) as min_time,
				max(website_event.created_at) as max_time,
				sum(case when website_event.event_type = 1 then 1 else 0 end) as views,
				sum(case when website_event.event_type = 2 then 1 else 0 end) as events
		from session
		join website_event on website_event.session_id = session.session_id
		where session.website_id = $1::uuid
		  and session.session_id = $2::uuid
		  and website_event.event_type != 5
		group by session.session_id, session.distinct_id, visit_id, session.website_id,
			session.browser, session.os, session.device, session.screen, session.language,
			session.country, session.region, session.city) t
		group by id, distinct_id, website_id, browser, os, device, screen, language,
			country, region, city`, websiteID, sessionID).
		Scan(&id, &distinctID, &websiteIDOut, &browser, &osName, &device, &screen, &language,
			&country, &region, &city, &referrerDomain, &firstAt, &lastAt, &visits, &views, &events,
			&totaltime)
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	out := map[string]any{
		"id": id, "websiteId": websiteIDOut,
		"browser": browser, "os": osName, "device": device, "screen": screen,
		"language": language, "country": country, "region": region, "city": city,
		"referrerDomain": referrerDomain, "firstAt": timePtr(firstAt), "lastAt": timePtr(lastAt),
		"visits": visits, "views": numericText(views), "events": numericText(events),
		"totaltime": numericText(totaltime),
	}
	if distinctID != nil {
		out["distinctId"] = *distinctID
	}
	return out, nil
}

// LinkedDistinctIDs mirrors getLinkedDistinctIds(): distinct ids linked to the
// session, in no particular order.
func (s *Store) LinkedDistinctIDs(ctx context.Context, websiteID, sessionID string) ([]string, error) {
	rows, err := s.Pool.Query(ctx, `
		select distinct distinct_id
		from session_link
		where website_id = $1::uuid and session_id = $2::uuid`, websiteID, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// SessionExists reports whether a session row exists for the website.
func (s *Store) SessionExists(ctx context.Context, websiteID, sessionID string) (bool, error) {
	var n int
	err := s.Pool.QueryRow(ctx, `select 1 from session where website_id = $1::uuid and session_id = $2::uuid`, websiteID, sessionID).Scan(&n)
	if err != nil {
		return false, nil
	}
	return true, nil
}

// SessionProperties mirrors getSessionData(sessionId).
func (s *Store) SessionProperties(ctx context.Context, websiteID, sessionID string) ([]map[string]any, error) {
	rows, err := s.Pool.Query(ctx, `
		select website_id::text, session_id::text, data_key, data_type, string_value,
			number_value, date_value, created_at
		from session_data where website_id = $1::uuid and session_id = $2::uuid
		order by data_key asc`, websiteID, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var (
			wid, sid, key string
			dataType      int
			strVal        *string
			numVal        pgtype.Numeric
			dateVal       *models.Time
			created       *models.Time
		)
		if err := rows.Scan(&wid, &sid, &key, &dataType, &strVal, &numVal, &dateVal, &created); err != nil {
			return nil, err
		}
		out = append(out, map[string]any{
			"websiteId": wid, "sessionId": sid, "dataKey": key, "dataType": dataType,
			"stringValue": trimNumber0000(strVal), "numberValue": numericString(numVal),
			"dateValue": dateVal, "createdAt": created,
		})
	}
	return out, rows.Err()
}

// trimNumber0000 mirrors `replace(string_value, '.0000', ”)`: every occurrence,
// not just a trailing one.
func trimNumber0000(s *string) *string {
	if s == nil {
		return nil
	}
	v := strings.ReplaceAll(*s, ".0000", "")
	return &v
}

func numericString(n pgtype.Numeric) any {
	if !n.Valid {
		return nil
	}
	// Prisma's Decimal serialises canonicalised: numeric(10,4)'s trailing zeros
	// are dropped ("2.0000" → "2"), which is what the reference's JSON shows.
	v, err := n.Value()
	if err != nil {
		return nil
	}
	switch t := v.(type) {
	case string:
		return canonicalDecimal(t)
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64)
	}
	return fmt.Sprint(v)
}

// canonicalDecimal drops the trailing fractional zeros Prisma's Decimal#toString
// omits ("2.0000" → "2").
func canonicalDecimal(v string) string {
	if !strings.Contains(v, ".") {
		return v
	}
	v = strings.TrimRight(v, "0")
	return strings.TrimSuffix(v, ".")
}

// SessionActivity mirrors getSessionActivity(): up to 500 events, newest first.
func (s *Store) SessionActivity(ctx context.Context, websiteID string, sessionIDs []string, start, end time.Time) ([]map[string]any, error) {
	rows, err := s.Pool.Query(ctx, `
		select website_event.created_at, website_event.url_path, website_event.url_query,
			website_event.referrer_domain, website_event.event_id::text, website_event.event_type,
			website_event.event_name, website_event.visit_id::text, website_event.hostname,
			exists(select 1 from event_data d where d.website_event_id = website_event.event_id
				and d.website_id = website_event.website_id
				and d.created_at between $3 and $4) as has_data
		from website_event
		where website_event.website_id = $1::uuid
		  and website_event.session_id = any($2::uuid[])
		  and website_event.created_at between $3 and $4
		  and website_event.event_type != 5
		order by website_event.created_at desc
		limit 500`, websiteID, sessionIDs, start, end)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var (
			createdAt                                     time.Time
			urlPath                                       string
			urlQuery, referrerDomain, eventName, hostname *string
			eventID, visitID                              string
			eventType                                     int
			hasData                                       bool
		)
		if err := rows.Scan(&createdAt, &urlPath, &urlQuery, &referrerDomain, &eventID, &eventType,
			&eventName, &visitID, &hostname, &hasData); err != nil {
			return nil, err
		}
		out = append(out, map[string]any{
			"createdAt": models.Time{T: createdAt}, "urlPath": urlPath, "urlQuery": urlQuery,
			"referrerDomain": referrerDomain, "eventId": eventID, "eventType": eventType,
			"eventName": eventName, "visitId": visitID, "hostname": hostname, "hasData": hasData,
		})
	}
	return out, rows.Err()
}

// SessionLink is one row of getLinkedSessionIds(): the session and the earliest
// link creation time.
type SessionLink struct {
	SessionID string
	CreatedAt time.Time
}

// LinkedSessionIDs mirrors getLinkedSessionIds().
func (s *Store) LinkedSessionIDs(ctx context.Context, websiteID, distinctID string) ([]SessionLink, error) {
	rows, err := s.Pool.Query(ctx, `
		select session_id::text, min(created_at) as "createdAt"
		from session_link
		where website_id = $1::uuid and distinct_id = $2
		group by session_id`, websiteID, distinctID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SessionLink{}
	for rows.Next() {
		var link SessionLink
		if err := rows.Scan(&link.SessionID, &link.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, link)
	}
	return out, rows.Err()
}

// SessionStats mirrors getWebsiteSessionStats(): every column wrapped in
// {value}. The reference's SQL keeps custom events in the row set (only
// performance is excluded) and counts countries off the joined session table.
func (s *Store) SessionStats(ctx context.Context, websiteID string, f Filters) (map[string]any, error) {
	f.WebsiteID = websiteID
	b := &SQLBuilder{}
	websiteArg := b.Add(websiteID)
	startArg := b.Add(f.StartDate)
	endArg := b.Add(f.EndDate)
	cohort := b.BuildCohortQuery(&f)
	filterSQL := b.BuildFilterQuery(&f)
	propertySQL := b.BuildPropertyFilterQuery(&f)
	query := `
		select
			sum(case when website_event.event_type = 1 then 1 else 0 end) as pageviews,
			count(distinct website_event.session_id) as visitors,
			count(distinct website_event.visit_id) as visits,
			count(distinct session.country) as countries,
			sum(case when website_event.event_type = 2 then 1 else 0 end) as events
		from website_event
		` + cohort + `
		join session on website_event.session_id = session.session_id
			and website_event.website_id = session.website_id
		where website_event.website_id = ` + websiteArg + `::uuid
		  and website_event.created_at between ` + startArg + ` and ` + endArg + `
		  and website_event.event_type != 5
		  ` + filterSQL + `
		  ` + propertySQL
	var pv, uv, vis, countries, ev pgtype.Numeric
	if err := s.Pool.QueryRow(ctx, query, b.Args()...).Scan(&pv, &uv, &vis, &countries, &ev); err != nil {
		return nil, err
	}
	wrap := func(n pgtype.Numeric) map[string]any { return map[string]any{"value": numericNumber(n)} }
	return map[string]any{
		"pageviews": wrap(pv), "visitors": wrap(uv), "visits": wrap(vis),
		"countries": wrap(countries), "events": wrap(ev),
	}, nil
}

// numericNumber mirrors the stats route's `Number(x) || 0`.
func numericNumber(n pgtype.Numeric) int64 {
	if !n.Valid {
		return 0
	}
	i, err := n.Int64Value()
	if err != nil || i.Int64 == 0 {
		f, ferr := n.Float64Value()
		if ferr != nil {
			return 0
		}
		return int64(f.Float64)
	}
	return i.Int64
}

// EventStats mirrors getWebsiteEventStats() (Postgres): custom events only.
func (s *Store) EventStats(ctx context.Context, websiteID string, f Filters) (map[string]any, error) {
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
	query := `
		select
			cast(count(*) as bigint) as events,
			count(distinct website_event.session_id) as visitors,
			count(distinct website_event.visit_id) as visits,
			count(distinct website_event.event_name) as "uniqueEvents"
		from website_event
		` + cohort + `
		` + join + `
		where website_event.website_id = ` + websiteArg + `::uuid
		  and website_event.created_at between ` + startArg + ` and ` + endArg + `
		  and website_event.event_type = 2
		  ` + filterSQL + `
		  ` + propertySQL
	var ev, uv, vis, uniq int64
	if err := s.Pool.QueryRow(ctx, query, b.Args()...).Scan(&ev, &uv, &vis, &uniq); err != nil {
		return nil, err
	}
	return map[string]any{"events": ev, "visitors": uv, "visits": vis, "uniqueEvents": uniq}, nil
}

// DeleteSession mirrors the relational session delete: every row that belongs to
// the session goes, including its replay and heatmap data.
func (s *Store) DeleteSession(ctx context.Context, websiteID, sessionID string) error {
	steps := []string{
		`delete from session_replay where website_id = $1 and session_id = $2`,
		`delete from heatmap_event where website_id = $1 and session_id = $2`,
		`delete from revenue where website_id = $1 and session_id = $2`,
		`delete from event_data where website_id = $1 and website_event_id in
			(select event_id from website_event where website_id = $1 and session_id = $2)`,
		`delete from session_data where website_id = $1 and session_id = $2`,
		`delete from session_link where website_id = $1 and session_id = $2`,
		`delete from website_event where website_id = $1 and session_id = $2`,
		`delete from session where website_id = $1 and session_id = $2`,
	}
	for _, q := range steps {
		if _, err := s.Pool.Exec(ctx, q, websiteID, sessionID); err != nil {
			return err
		}
	}
	return nil
}

// RealtimeEvent is one row of getRealtimeActivity().
type RealtimeEvent struct {
	SessionID      string
	EventName      *string
	CreatedAt      time.Time
	Browser        *string
	OS             *string
	Device         *string
	Country        *string
	URLPath        string
	ReferrerDomain *string
	Hostname       *string
}

// RealtimeData mirrors getRealtimeData(): the activity log (newest first) plus
// the country/url/referrer counters and the pageview/session series over the
// same window.
func (s *Store) RealtimeData(ctx context.Context, websiteID string, f Filters) (map[string]any, error) {
	f.WebsiteID = websiteID
	b := &SQLBuilder{}
	websiteArg := b.Add(websiteID)
	startArg := b.Add(f.StartDate)
	endArg := b.Add(f.EndDate)
	cohort := b.BuildCohortQuery(&f)
	filterSQL := b.BuildFilterQuery(&f)
	propertySQL := b.BuildPropertyFilterQuery(&f)
	rows, err := s.Pool.Query(ctx, `
		select
			website_event.session_id::text as "sessionId",
			website_event.event_name as "eventName",
			website_event.created_at as "createdAt",
			session.browser,
			session.os,
			session.device,
			session.country,
			website_event.url_path as "urlPath",
			website_event.referrer_domain as "referrerDomain",
			website_event.hostname
		from website_event
		`+cohort+`
		inner join session
		  on session.session_id = website_event.session_id
		    and session.website_id = website_event.website_id
		where website_event.website_id = `+websiteArg+`::uuid
		  and website_event.event_type != 5
		  `+filterSQL+`
		  `+propertySQL+`
		  and website_event.created_at between `+startArg+` and `+endArg+`
		order by website_event.created_at desc
		limit 100`, b.Args()...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	activity := []RealtimeEvent{}
	for rows.Next() {
		var e RealtimeEvent
		if err := rows.Scan(&e.SessionID, &e.EventName, &e.CreatedAt, &e.Browser, &e.OS,
			&e.Device, &e.Country, &e.URLPath, &e.ReferrerDomain, &e.Hostname); err != nil {
			return nil, err
		}
		activity = append(activity, e)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	pageviews, err := s.PageviewSeries(ctx, websiteID, f)
	if err != nil {
		return nil, err
	}
	sessions, err := s.SessionSeries(ctx, websiteID, f)
	if err != nil {
		return nil, err
	}
	return buildRealtime(activity, pageviews, sessions), nil
}

// buildRealtime ports the reduce() in getRealtimeData. The activity array is
// reversed before folding, so `events` lists the oldest entry first; the
// `__type: 'session'` row is only emitted for the first event of each session.
func buildRealtime(activity []RealtimeEvent, pageviews, sessions []SeriesPoint) map[string]any {
	countries := map[string]int64{}
	urls := map[string]int64{}
	referrers := map[string]int64{}
	events := []map[string]any{}
	uniques := map[string]bool{}

	increment := func(m map[string]int64, key string) {
		if key != "" {
			m[key]++
		}
	}
	base := func(e RealtimeEvent) map[string]any {
		out := map[string]any{
			"sessionId": e.SessionID, "eventName": e.EventName,
			"createdAt": models.Time{T: e.CreatedAt}, "browser": e.Browser, "os": e.OS,
			"device": e.Device, "country": e.Country, "urlPath": e.URLPath,
			"referrerDomain": e.ReferrerDomain, "hostname": e.Hostname,
		}
		if e.Country != nil {
			out["country"] = *e.Country
		}
		return out
	}
	for i := len(activity) - 1; i >= 0; i-- {
		e := activity[i]
		if !uniques[e.SessionID] {
			uniques[e.SessionID] = true
			if e.Country != nil {
				increment(countries, *e.Country)
			}
			row := base(e)
			row["__type"] = "session"
			events = append(events, row)
		}
		increment(urls, e.URLPath)
		if e.ReferrerDomain != nil {
			increment(referrers, *e.ReferrerDomain)
		}
		row := base(e)
		if e.EventName != nil {
			row["__type"] = "event"
		} else {
			row["__type"] = "pageview"
		}
		events = append(events, row)
	}
	// The reference reverses the accumulated list at the end.
	for i, j := 0, len(events)-1; i < j; i, j = i+1, j-1 {
		events[i], events[j] = events[j], events[i]
	}

	var viewsTotal, visitorsTotal int64
	for _, p := range pageviews {
		viewsTotal += p.Y
	}
	for _, p := range sessions {
		visitorsTotal += p.Y
	}
	eventCount := int64(0)
	for _, e := range activity {
		if e.EventName != nil {
			eventCount++
		}
	}
	return map[string]any{
		"countries": countries,
		"urls":      urls,
		"referrers": referrers,
		"events":    events,
		"series":    map[string]any{"views": pageviews, "visitors": sessions},
		"totals": map[string]any{
			"views": viewsTotal, "visitors": visitorsTotal,
			"events": eventCount, "countries": int64(len(countries)),
		},
		"timestamp": timeNowMilli(),
	}
}

// ReplayChunkOptions mirrors GetReplayChunksOptions: `until` (endAt) bounds
// started_at, chunkIndex bounds chunk_index, both inclusive.
type ReplayChunkOptions struct {
	Until    *time.Time
	ChunkIdx *int64
}

// ReplayChunk is one decoded recording chunk.
type ReplayChunk struct {
	SessionID  string
	ChunkIndex int
	Events     []any
	EventCount int
	StartedAt  time.Time
	EndedAt    time.Time
}

// GetReplayChunks mirrors getReplayChunks(): gunzip every chunk in
// chunk_index order. Truncation by until/chunkIndex happens in SQL; eventIndex
// is applied by the handler.
func (s *Store) GetReplayChunks(ctx context.Context, websiteID, visitID string, opt ReplayChunkOptions) ([]ReplayChunk, error) {
	query := `
		select session_id::text, chunk_index, events, event_count, started_at, ended_at
		from session_replay where website_id = $1::uuid and visit_id = $2::uuid`
	args := []any{websiteID, visitID}
	if opt.Until != nil {
		args = append(args, *opt.Until)
		query += ` and started_at <= $` + strconvI(len(args))
	}
	if opt.ChunkIdx != nil {
		args = append(args, *opt.ChunkIdx)
		query += ` and chunk_index <= $` + strconvI(len(args))
	}
	query += ` order by chunk_index asc`
	rows, err := s.Pool.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	chunks := []ReplayChunk{}
	for rows.Next() {
		var (
			c       ReplayChunk
			data    []byte
			chunkID int
		)
		if err := rows.Scan(&c.SessionID, &chunkID, &data, &c.EventCount, &c.StartedAt, &c.EndedAt); err != nil {
			return nil, err
		}
		c.ChunkIndex = chunkID
		var events []any
		if zr, err := gzipReader(data); err == nil {
			_ = json.NewDecoder(zr).Decode(&events)
			_ = zr.Close()
		}
		if events == nil {
			events = []any{}
		}
		c.Events = events
		chunks = append(chunks, c)
	}
	return chunks, rows.Err()
}
