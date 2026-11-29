package queries

import (
	"context"
	"sort"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/umami-go/umami/internal/models"
)

// WebsiteSessions mirrors getWebsiteSessions(): paged session rows grouped by
// (session, hostname), newest activity first. The reference's GROUP BY includes
// website_event.hostname, so a session whose events span two hostnames appears
// twice — reproduced rather than "fixed".
func (s *Store) WebsiteSessions(ctx context.Context, websiteID string, f Filters, opt ListOptions) (map[string]any, error) {
	f.WebsiteID = websiteID
	search := opt.Search
	b := &SQLBuilder{}
	websiteArg := b.Add(websiteID)
	startArg := b.Add(f.StartDate)
	endArg := b.Add(f.EndDate)
	cohort := b.BuildCohortQuery(&f)
	filterSQL := b.BuildFilterQuery(&f)
	propertySQL := b.BuildPropertyFilterQuery(&f)
	searchSQL := ""
	if search != "" {
		// The reference interpolates `%${search}%` without escaping LIKE wildcards.
		arg := b.Add("%" + search + "%")
		searchSQL = `and (distinct_id ilike ` + arg + `
           or city ilike ` + arg + `
           or browser ilike ` + arg + `
           or os ilike ` + arg + `
           or device ilike ` + arg + `)`
	}
	query := `
    select
      session.session_id::text as "id",
      session.website_id::text as "websiteId",
      website_event.hostname,
      session.browser,
      session.os,
      session.device,
      session.screen,
      session.language,
      session.country,
      session.region,
      session.city,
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
    where website_event.website_id = ` + websiteArg + `::uuid
      and website_event.event_type != 5
      and website_event.created_at between ` + startArg + ` and ` + endArg + `
      ` + filterSQL + `
      ` + propertySQL + `
      ` + searchSQL + `
    group by session.session_id,
      session.website_id,
      website_event.hostname,
      session.browser,
      session.os,
      session.device,
      session.screen,
      session.language,
      session.country,
      session.region,
      session.city
    order by max(website_event.created_at) desc, session.session_id`

	// The count wraps the unpaged query (pagedRawQuery's contract).
	count, err := s.pagedCount(ctx, query, b.Args(), f.MaxResults)
	if err != nil {
		return nil, err
	}
	query += ` limit ` + strconvI(opt.Size()) + ` offset ` + strconvI(opt.Offset())

	rows, err := s.Pool.Query(ctx, query, b.Args()...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	data := []map[string]any{}
	for rows.Next() {
		var (
			id, websiteIDOut                                    string
			hostname, browser, osName, device, screen, language *string
			country, region, city                               *string
			firstAt, lastAt, createdAt                          *time.Time
			visits, views, events                               int64
		)
		if err := rows.Scan(&id, &websiteIDOut, &hostname, &browser, &osName, &device, &screen,
			&language, &country, &region, &city, &firstAt, &lastAt, &visits, &views, &events,
			&createdAt); err != nil {
			return nil, err
		}
		data = append(data, map[string]any{
			"id": id, "websiteId": websiteIDOut, "hostname": hostname,
			"browser": browser, "os": osName, "device": device, "screen": screen,
			"language": language, "country": country, "region": region, "city": city,
			"firstAt": timePtr(firstAt), "lastAt": timePtr(lastAt), "visits": visits,
			"views": views, "events": events, "createdAt": timePtr(createdAt),
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return pageResult(data, count, opt, f.MaxResults), nil
}

// WebsiteEvents mirrors getWebsiteEvents(): paged event rows with hasData,
// counting over the same where clause (optionally capped by maxResults).
func (s *Store) WebsiteEvents(ctx context.Context, websiteID string, f Filters, opt ListOptions) (map[string]any, error) {
	f.WebsiteID = websiteID
	search := opt.Search
	b := &SQLBuilder{}
	websiteArg := b.Add(websiteID)
	startArg := b.Add(f.StartDate)
	endArg := b.Add(f.EndDate)
	cohort := b.BuildCohortQuery(&f)
	filterSQL := b.BuildFilterQuery(&f)
	propertySQL := b.BuildPropertyFilterQuery(&f)
	join := ""
	if f.NeedsJoinSession(false) {
		join = joinSessionSQL
	}
	searchSQL := ""
	if search != "" {
		arg := b.Add("%" + search + "%")
		searchSQL = `and ((event_name ilike ` + arg + ` and event_type = 2)
           or (url_path ilike ` + arg + ` and event_type = 1))`
	}

	eventQuery := `
    select
      website_event.event_id,
      website_event.created_at
    from website_event
    ` + cohort + `
    ` + join + `
    where website_event.website_id = ` + websiteArg + `::uuid
      and website_event.event_type != 5
      and website_event.created_at between ` + startArg + ` and ` + endArg + `
      ` + filterSQL + `
      ` + propertySQL + `
      ` + searchSQL

	count, err := s.pagedCount(ctx, eventQuery, b.Args(), f.MaxResults)
	if err != nil {
		return nil, err
	}

	data := []map[string]any{}
	query := `
    with paged_events as (
      ` + eventQuery + `
      order by created_at desc
      limit ` + strconvI(opt.Size()) + ` offset ` + strconvI(opt.Offset()) + `
    ),
    paged_event_data as (
      select distinct event_data.website_event_id as event_id
      from event_data
      join paged_events on paged_events.event_id = event_data.website_event_id
      where event_data.website_id = ` + b.Add(websiteID) + `::uuid
        and event_data.created_at between ` + b.Add(f.StartDate) + ` and ` + b.Add(f.EndDate) + `
    )
    select
      website_event.event_id::text as "id",
      website_event.website_id::text as "websiteId",
      website_event.session_id::text as "sessionId",
      website_event.visit_id::text as "visitId",
      website_event.created_at as "createdAt",
      website_event.hostname,
      website_event.url_path as "urlPath",
      website_event.url_query as "urlQuery",
      website_event.referrer_path as "referrerPath",
      website_event.referrer_query as "referrerQuery",
      website_event.referrer_domain as "referrerDomain",
      session.country as country,
      session.city as city,
      session.device as device,
      session.os as os,
      session.browser as browser,
      website_event.page_title as "pageTitle",
      website_event.event_type as "eventType",
      website_event.event_name as "eventName",
      (paged_event_data.event_id is not null) as "hasData"
    from paged_events
    join website_event on website_event.event_id = paged_events.event_id
    left join session on session.session_id = website_event.session_id
      and session.website_id = website_event.website_id
    left join paged_event_data on paged_event_data.event_id = website_event.event_id
    order by paged_events.created_at desc`
	rows, err := s.Pool.Query(ctx, query, b.Args()...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var (
			id, websiteIDOut, sessionID, visitID   string
			createdAt                              time.Time
			hostname, urlPath, urlQuery            *string
			refPath, refQuery, refDomain           *string
			country, city, device, osName, browser *string
			pageTitle, eventName                   *string
			eventType                              int
			hasData                                bool
		)
		if err := rows.Scan(&id, &websiteIDOut, &sessionID, &visitID, &createdAt, &hostname,
			&urlPath, &urlQuery, &refPath, &refQuery, &refDomain, &country, &city, &device,
			&osName, &browser, &pageTitle, &eventType, &eventName, &hasData); err != nil {
			return nil, err
		}
		data = append(data, map[string]any{
			"id": id, "websiteId": websiteIDOut, "sessionId": sessionID, "visitId": visitID,
			"createdAt": models.Time{T: createdAt}, "hostname": hostname, "urlPath": urlPath,
			"urlQuery": urlQuery, "referrerPath": refPath, "referrerQuery": refQuery,
			"referrerDomain": refDomain, "country": country, "city": city,
			"device": device, "os": osName, "browser": browser, "pageTitle": pageTitle,
			"eventType": eventType, "eventName": eventName, "hasData": hasData,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return pageResult(data, count, opt, f.MaxResults), nil
}

// pagedCount mirrors pagedRawQuery's count subquery, including the maxResults
// cap (which truncates the *count* only).
func (s *Store) pagedCount(ctx context.Context, query string, args []any, maxResults int) (int64, error) {
	countQuery := `select count(*) as num from (` + query + `) t`
	if maxResults > 0 {
		countQuery = `select count(*) as num from (select 1 from (` + query + `) t limit ` + strconvI(maxResults) + `) t2`
	}
	var count int64
	if err := s.Pool.QueryRow(ctx, countQuery, args...).Scan(&count); err != nil {
		return 0, err
	}
	return count, nil
}

// pageResult assembles the PageResult envelope; isCapped only appears when
// maxResults was supplied.
func pageResult(data []map[string]any, count int64, opt ListOptions, maxResults int) map[string]any {
	out := map[string]any{
		"data": data, "count": count, "page": opt.PageNumber(), "pageSize": opt.Size(),
		"isCapped": maxResults > 0 && count >= int64(maxResults),
	}
	return out
}

// ReplayRow is a single recorded visit.
type ReplayRow struct {
	WebsiteID  string
	SessionID  string
	VisitID    string
	ChunkIndex int
	Events     []byte
	EventCount int
	StartedAt  time.Time
	EndedAt    time.Time
}

func (s *Store) CreateReplay(ctx context.Context, r ReplayRow) error {
	_, err := s.Pool.Exec(ctx, `
		insert into session_replay (replay_id, website_id, session_id, visit_id, chunk_index,
			events, event_count, started_at, ended_at, created_at)
		values ($1,$2,$3,$4,$5,$6,$7,$8,$9, now())`,
		newUUIDString(), r.WebsiteID, r.SessionID, r.VisitID, r.ChunkIndex, r.Events,
		r.EventCount, r.StartedAt, r.EndedAt)
	return err
}

// ReplayListOptions carries the replay-specific cursor: minDuration (seconds,
// from replayParams) bounds `having (endedAt-startedAt) >= n * 1000`.
type ReplayListOptions struct {
	ListOptions
	MinDuration *int64
}

// WebsiteReplays mirrors getSessionReplays(): one row per visit with the chunk
// stats. Filters/segments/property filters, search and minDuration all land in
// the same statement the reference builds (parseFilters + pagedRawQuery).
func (s *Store) WebsiteReplays(ctx context.Context, websiteID string, f Filters, opt ReplayListOptions) (map[string]any, error) {
	b := &SQLBuilder{}
	websiteArg := b.Add(websiteID)
	startArg := b.Add(f.StartDate)
	endArg := b.Add(f.EndDate)
	cohort := b.BuildCohortQuery(&f)
	filterSQL := b.BuildFilterQuery(&f)
	propertySQL := b.BuildPropertyFilterQuery(&f)

	// joinQuery: the reference only joins website_event when a filter or cohort
	// is present, and the join's ON clause carries the visit id.
	joinSQL := ""
	if filterSQL != "" || cohort != "" || propertySQL != "" {
		joinSQL = `join (select distinct website_event.website_id, website_event.session_id, website_event.visit_id
               from website_event
               ` + joinSessionSQL + `
               ` + cohort + `
               where website_event.website_id = ` + websiteArg + `::uuid
                  and website_event.created_at between ` + startArg + ` and ` + endArg + `
                  ` + filterSQL + `
                  ` + propertySQL + `) website_event
        on website_event.website_id = sr.website_id
          and website_event.session_id = sr.session_id
          and website_event.visit_id = sr.visit_id`
	}

	searchSQL := ""
	if opt.Search != "" {
		arg := b.Add("%" + opt.Search + "%")
		searchSQL = `and (session.distinct_id ilike ` + arg + `
           or session.city ilike ` + arg + `
           or session.browser ilike ` + arg + `
           or session.os ilike ` + arg + `
           or session.device ilike ` + arg + `)`
	}

	havingSQL := ""
	if opt.MinDuration != nil && *opt.MinDuration > 0 {
		havingSQL = `having extract(epoch from max(sr.ended_at) - min(sr.started_at)) * 1000 >= ` +
			b.Add(*opt.MinDuration*1000)
	}

	query := `
    select
      sr.visit_id::text,
      sr.session_id::text,
      sr.website_id::text,
      session.browser, session.os, session.device, session.country, session.city,
      sum(sr.event_count)::bigint, count(sr.replay_id)::bigint,
      min(sr.started_at), max(sr.ended_at),
      (extract(epoch from max(sr.ended_at) - min(sr.started_at)) * 1000)::bigint,
      max(sr.created_at)
    from session_replay sr
    join session on session.session_id = sr.session_id and session.website_id = sr.website_id
    ` + joinSQL + `
    where sr.website_id = ` + websiteArg + `::uuid
      and sr.created_at between ` + startArg + ` and ` + endArg + `
      ` + searchSQL + `
    group by sr.visit_id, sr.session_id, sr.website_id, session.browser, session.os,
      session.device, session.country, session.city
    ` + havingSQL + `
    order by max(sr.created_at) desc`

	count, err := s.pagedCount(ctx, query, b.Args(), f.MaxResults)
	if err != nil {
		return nil, err
	}
	query += ` limit ` + strconvI(opt.Size()) + ` offset ` + strconvI(opt.Offset())
	rows, err := s.Pool.Query(ctx, query, b.Args()...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	data := []map[string]any{}
	for rows.Next() {
		var (
			visitID, sessionID, websiteID2         string
			browser, osName, device, country, city *string
			eventCount, chunkCount, duration       int64
			startedAt, endedAt, createdAt          *time.Time
		)
		if err := rows.Scan(&visitID, &sessionID, &websiteID2, &browser, &osName, &device, &country, &city,
			&eventCount, &chunkCount, &startedAt, &endedAt, &duration, &createdAt); err != nil {
			return nil, err
		}
		data = append(data, map[string]any{
			"id": visitID, "sessionId": sessionID, "websiteId": websiteID2,
			"browser": browser, "os": osName, "device": device, "country": country, "city": city,
			"eventCount": eventCount, "chunkCount": chunkCount,
			"startedAt": timePtr(startedAt), "endedAt": timePtr(endedAt), "duration": duration, "createdAt": timePtr(createdAt),
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return pageResult(data, count, opt.ListOptions, f.MaxResults), nil
}

// HeatmapClick / HeatmapScroll rows for /api/record.
type HeatmapRow struct {
	WebsiteID                                                         string
	SessionID                                                         string
	VisitID                                                           string
	URLPath                                                           string
	EventType                                                         int
	X, Y, PageX, PageY, PageW, PageH, ViewportW, ViewportH, ScrollPct *int
	CreatedAt                                                         time.Time
}

func (s *Store) CreateHeatmapEvent(ctx context.Context, h HeatmapRow) error {
	_, err := s.Pool.Exec(ctx, `
		insert into heatmap_event (heatmap_event_id, website_id, session_id, visit_id, url_path,
			event_type, x, y, page_x, page_y, page_w, viewport_w, viewport_h, page_h, scroll_pct, created_at)
		values ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16)`,
		newUUIDString(), h.WebsiteID, h.SessionID, h.VisitID, h.URLPath, h.EventType,
		h.X, h.Y, h.PageX, h.PageY, h.PageW, h.ViewportW, h.ViewportH, h.PageH, h.ScrollPct, h.CreatedAt)
	return err
}

// SavedReplays mirrors getSavedReplays(): pagedQuery over sessionReplaySaved,
// ordered createdAt desc, with Prisma-style `contains` search and the echoed
// `search` key an explicit Prisma findMany cannot produce.
func (s *Store) SavedReplays(ctx context.Context, websiteID string, opt ListOptions) (map[string]any, error) {
	where := `where website_id = $1::uuid`
	args := []any{websiteID}
	if opt.Search != "" {
		where += ` and name ilike $2`
		args = append(args, "%"+opt.Search+"%")
	}
	rows, err := s.Pool.Query(ctx, `
		select saved_replay_id::text, name, website_id::text, visit_id::text, created_at
		from session_replay_saved `+where+`
		order by created_at desc limit $`+strconvI(len(args)+1)+` offset $`+strconvI(len(args)+2),
		append(args, opt.Size(), opt.Offset())...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	data := []map[string]any{}
	for rows.Next() {
		var id, name, wid, vid string
		var created *time.Time
		if err := rows.Scan(&id, &name, &wid, &vid, &created); err != nil {
			return nil, err
		}
		data = append(data, map[string]any{
			"id": id, "name": name, "websiteId": wid, "visitId": vid, "createdAt": timePtr(created),
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var count int64
	if err := s.Pool.QueryRow(ctx, `select count(*) from session_replay_saved `+where, args...).Scan(&count); err != nil {
		return nil, err
	}
	out := map[string]any{"data": data, "count": count, "page": opt.PageNumber(), "pageSize": opt.Size()}
	if opt.Search != "" {
		out["search"] = opt.Search
	}
	return out, nil
}

func (s *Store) IsReplaySaved(ctx context.Context, websiteID, visitID string) (bool, error) {
	var exists bool
	err := s.Pool.QueryRow(ctx, `
		select exists(select 1 from session_replay_saved where website_id = $1::uuid and visit_id = $2::uuid)`,
		websiteID, visitID).Scan(&exists)
	return exists, err
}

func (s *Store) SaveReplay(ctx context.Context, websiteID, visitID, name string) error {
	if name == "" {
		name = "Saved replay"
	}
	_, err := s.Pool.Exec(ctx, `
		insert into session_replay_saved (saved_replay_id, name, website_id, visit_id, created_at, updated_at)
		values ($1, $2, $3::uuid, $4::uuid, now(), now())`,
		newUUIDString(), name, websiteID, visitID)
	return err
}

func (s *Store) UnsaveReplay(ctx context.Context, websiteID, visitID string) error {
	_, err := s.Pool.Exec(ctx, `
		delete from session_replay_saved where website_id = $1::uuid and visit_id = $2::uuid`,
		websiteID, visitID)
	return err
}

// SessionReplays mirrors getSessionReplays(..., sessionId): same statement as
// WebsiteReplays with the session bound and the filter/cohort join kept.
func (s *Store) SessionReplays(ctx context.Context, websiteID, sessionID string, f Filters, opt ReplayListOptions) (map[string]any, error) {
	b := &SQLBuilder{}
	websiteArg := b.Add(websiteID)
	startArg := b.Add(f.StartDate)
	endArg := b.Add(f.EndDate)
	sessionArg := b.Add(sessionID)
	cohort := b.BuildCohortQuery(&f)
	filterSQL := b.BuildFilterQuery(&f)
	propertySQL := b.BuildPropertyFilterQuery(&f)

	joinSQL := ""
	if filterSQL != "" || cohort != "" || propertySQL != "" {
		joinSQL = `join (select distinct website_event.website_id, website_event.session_id, website_event.visit_id
               from website_event
               ` + joinSessionSQL + `
               ` + cohort + `
               where website_event.website_id = ` + websiteArg + `::uuid
                  and website_event.created_at between ` + startArg + ` and ` + endArg + `
                  ` + filterSQL + `
                  ` + propertySQL + `) website_event
        on website_event.website_id = sr.website_id
          and website_event.session_id = sr.session_id
          and website_event.visit_id = sr.visit_id`
	}

	searchSQL := ""
	if opt.Search != "" {
		arg := b.Add("%" + opt.Search + "%")
		searchSQL = `and (session.distinct_id ilike ` + arg + `
           or session.city ilike ` + arg + `
           or session.browser ilike ` + arg + `
           or session.os ilike ` + arg + `
           or session.device ilike ` + arg + `)`
	}
	havingSQL := ""
	if opt.MinDuration != nil && *opt.MinDuration > 0 {
		havingSQL = `having extract(epoch from max(sr.ended_at) - min(sr.started_at)) * 1000 >= ` +
			b.Add(*opt.MinDuration*1000)
	}

	query := `
    select
      sr.visit_id::text,
      sr.session_id::text,
      sr.website_id::text,
      session.browser, session.os, session.device, session.country, session.city,
      sum(sr.event_count)::bigint, count(sr.replay_id)::bigint,
      min(sr.started_at), max(sr.ended_at),
      (extract(epoch from max(sr.ended_at) - min(sr.started_at)) * 1000)::bigint,
      max(sr.created_at)
    from session_replay sr
    join session on session.session_id = sr.session_id and session.website_id = sr.website_id
    ` + joinSQL + `
    where sr.website_id = ` + websiteArg + `::uuid
      and sr.created_at between ` + startArg + ` and ` + endArg + `
      and sr.session_id = ` + sessionArg + `::uuid
      ` + searchSQL + `
    group by sr.visit_id, sr.session_id, sr.website_id, session.browser, session.os,
      session.device, session.country, session.city
    ` + havingSQL + `
    order by max(sr.created_at) desc`

	count, err := s.pagedCount(ctx, query, b.Args(), f.MaxResults)
	if err != nil {
		return nil, err
	}
	query += ` limit ` + strconvI(opt.Size()) + ` offset ` + strconvI(opt.Offset())
	rows, err := s.Pool.Query(ctx, query, b.Args()...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	data := []map[string]any{}
	for rows.Next() {
		var (
			visitID, sid, wid                      string
			browser, osName, device, country, city *string
			eventCount, chunkCount, duration       int64
			startedAt, endedAt, createdAt          *time.Time
		)
		if err := rows.Scan(&visitID, &sid, &wid, &browser, &osName, &device, &country, &city,
			&eventCount, &chunkCount, &startedAt, &endedAt, &duration, &createdAt); err != nil {
			return nil, err
		}
		data = append(data, map[string]any{
			"id": visitID, "sessionId": sid, "websiteId": wid, "browser": browser, "os": osName,
			"device": device, "country": country, "city": city, "eventCount": eventCount,
			"chunkCount": chunkCount, "startedAt": timePtr(startedAt), "endedAt": timePtr(endedAt),
			"duration": duration, "createdAt": timePtr(createdAt),
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return pageResult(data, count, opt.ListOptions, f.MaxResults), nil
}

// timePtr wraps a *time.Time as the ISO-millisecond JSON shape.
func timePtr(t *time.Time) any {
	if t == nil {
		return nil
	}
	return models.Time{T: *t}
}

// ReplayDistinctIDs mirrors getReplayDistinctIds(): per visit, the linked
// distinct ids take precedence over the session's own id, and the result is
// sorted. Every requested visit id gets an entry ([]string{} when unknown).
func (s *Store) ReplayDistinctIDs(ctx context.Context, websiteID string, visitIDs []string) (map[string][]string, error) {
	out := make(map[string][]string, len(visitIDs))
	if len(visitIDs) == 0 {
		return out, nil
	}
	parsed := make([]pgtype.UUID, 0, len(visitIDs))
	for _, id := range visitIDs {
		var u pgtype.UUID
		if err := u.Scan(id); err == nil {
			parsed = append(parsed, u)
		}
	}
	linked := make(map[string]map[string]bool, len(visitIDs))
	own := make(map[string]map[string]bool, len(visitIDs))
	rows, err := s.Pool.Query(ctx, `
		select distinct sr.visit_id::text, session_link.distinct_id, true as linked
		from session_replay sr
		join session_link on session_link.website_id = sr.website_id
		  and session_link.session_id = sr.session_id
		where sr.website_id = $1::uuid and sr.visit_id = any($2::uuid[])
		union
		select distinct sr.visit_id::text, session.distinct_id, false as linked
		from session_replay sr
		join session on session.website_id = sr.website_id
		  and session.session_id = sr.session_id
		where sr.website_id = $1::uuid and sr.visit_id = any($2::uuid[])
		  and session.distinct_id <> ''`, websiteID, parsed)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var (
			visitID, distinctID string
			isLinked            bool
		)
		if err := rows.Scan(&visitID, &distinctID, &isLinked); err != nil {
			return nil, err
		}
		target := own
		if isLinked {
			target = linked
		}
		if target[visitID] == nil {
			target[visitID] = map[string]bool{}
		}
		target[visitID][distinctID] = true
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, visitID := range visitIDs {
		set := linked[visitID]
		if len(set) == 0 {
			set = own[visitID]
		}
		ids := make([]string, 0, len(set))
		for id := range set {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		out[visitID] = ids
	}
	return out, nil
}
