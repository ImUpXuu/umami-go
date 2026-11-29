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
)

// Expanded metrics (metrics/expanded) and channel attribution, ported from
// src/queries/sql/{getChannelMetrics,getChannelExpandedMetrics}.ts and the four
// *ExpandedMetrics files.
//
// The JSON types are part of the contract: a `sum(...)` over a bigint or numeric
// expression comes back from Prisma as a Decimal and serialises as a *string*,
// while `sum(case … then 1 else 0 end)` (int4) stays a bigint and serialises as a
// number. ExpandedRow keeps those fields as `any` so each query can pick.

// ExpandedRow is one row of /metrics/expanded.
type ExpandedRow struct {
	Name      string `json:"name"`
	Pageviews any    `json:"pageviews"`
	Visitors  int64  `json:"visitors"`
	Visits    int64  `json:"visits"`
	Bounces   any    `json:"bounces"`
	Totaltime any    `json:"totaltime"`
}

// Channel domain tables from src/lib/constants.ts.
var (
	paidAdParams    = []string{"ad_id=", "aid=", "dclid=", "epik=", "gclid=", "li_fat_id=", "msclkid=", "ob_click_id=", "pc_id=", "rdt_cid=", "scid=", "ttclid=", "twclid=", "utm_medium=cpc", "utm_medium=paid", "utm_medium=paid_social", "utm_source=google"}
	socialDomains   = []string{"bsky.app", "facebook.com", "fb.com", "ig.com", "instagram.com", "linkedin.", "news.ycombinator.com", "pinterest.", "reddit.", "snapchat.", "t.co", "threads.net", "tiktok.", "twitter.com", "x.com"}
	searchDomains   = []string{"baidu.com", "bing.com", "duckduckgo.com", "ecosia.org", "google.", "msn.com", "search.brave.com", "yandex."}
	llmDomains      = []string{"chatgpt.com", "claude.ai", "copilot.microsoft.com", "gemini.google.com", "meta.ai", "perplexity.ai"}
	shoppingDomains = []string{"alibaba.com", "aliexpress.com", "amazon.", "bestbuy.com", "ebay.com", "etsy.com", "newegg.com", "target.com", "walmart.com"}
	emailDomains    = []string{"gmail.", "hotmail.", "mail.yahoo.", "outlook.", "proton.me", "protonmail."}
	videoDomains    = []string{"twitch.", "youtube."}
)

// escapePostgresLikeValue mirrors escapePostgresLikeValue: escape LIKE
// wildcards, then SQL quotes.
func escapePostgresLikeValue(val string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`, `'`, `''`)
	return r.Replace(val)
}

// likeClause mirrors toPostgresLikeClause / toPostgresPositionClause.
func likeClause(column string, arr []string) string {
	parts := make([]string, len(arr))
	for i, val := range arr {
		parts[i] = fmt.Sprintf("%s ilike '%%%s%%'", column, escapePostgresLikeValue(val))
	}
	return strings.Join(parts, " OR\n  ")
}

// channelCase builds the CASE expression both channel queries share.
func channelCase(nameColumn string) string {
	return `case
            when referrer_domain = '' and url_query = '' then 'direct'
            when ` + likeClause("url_query", paidAdParams) + ` then 'paidAds'
            when ` + likeClause("utm_medium", []string{"referral", "app", "link"}) + ` then 'referral'
            when utm_medium ilike '%affiliate%' then 'affiliate'
            when utm_medium ilike '%sms%' or utm_source ilike '%sms%' then 'sms'
            when ` + likeClause("referrer_domain", llmDomains) + ` then 'llm'
            when ` + likeClause("referrer_domain", searchDomains) + ` or utm_medium ilike '%organic%' then concat(prefix, 'Search')
            when ` + likeClause("referrer_domain", socialDomains) + ` then concat(prefix, 'Social')
            when ` + likeClause("referrer_domain", emailDomains) + ` or utm_medium ilike '%mail%' then 'email'
            when ` + likeClause("referrer_domain", shoppingDomains) + ` or utm_medium ilike '%shop%' then concat(prefix, 'Shopping')
            when ` + likeClause("referrer_domain", videoDomains) + ` or utm_medium ilike '%video%' then concat(prefix, 'Video')
            when referrer_domain != regexp_replace(hostname, '^www.', '') and referrer_domain != '' then 'referral'
            else '' end as "` + nameColumn + `"`
}

// ChannelMetrics mirrors getChannelMetrics(): distinct sessions per channel of
// each visit's first event.
func (s *Store) ChannelMetrics(ctx context.Context, websiteID string, f Filters) ([]MetricPoint, error) {
	f.WebsiteID = websiteID
	b := &SQLBuilder{}
	websiteArg := b.Add(websiteID)
	startArg := b.Add(f.StartDate)
	endArg := b.Add(f.EndDate)
	cohort := b.BuildCohortQuery(&f)
	excludeBounce := excludeBounceSQL(b, websiteID, f)
	join := ""
	if f.NeedsJoinSession(false) {
		join = joinSessionSQL
	}
	filterSQL := b.BuildFilterQuery(&f)
	propertySQL := b.BuildPropertyFilterQuery(&f)
	query := `
    WITH prefix AS (
      select case when website_event.utm_medium LIKE 'p%' OR
          website_event.utm_medium LIKE '%ppc%' OR
          website_event.utm_medium LIKE '%retargeting%' OR
          website_event.utm_medium LIKE '%paid%' then 'paid' else 'organic' end prefix,
          website_event.referrer_domain,
          website_event.url_query,
          website_event.utm_medium,
          website_event.utm_source,
          website_event.session_id,
          website_event.visit_id,
          website_event.event_id,
          website_event.created_at,
          website_event.hostname
      from website_event
      ` + cohort + `
      ` + excludeBounce + `
      ` + join + `
      where website_event.website_id = ` + websiteArg + `::uuid
        and website_event.event_type NOT IN (2, 5)
        and website_event.created_at between ` + startArg + ` and ` + endArg + `
        ` + filterSQL + `
        ` + propertySQL + `),

    channels as (
      select ` + channelCase("x") + `,
          session_id,
          visit_id,
          event_id,
          created_at
      from prefix),

    visit_channels as (
      select
        session_id,
        visit_id,
        coalesce(nullif(x, ''), 'direct') as x
      from (
        select
          x,
          session_id,
          visit_id,
          row_number() over (
            partition by session_id, visit_id
            order by case when x != '' then 0 else 1 end, created_at, event_id
          ) as row_num
        from channels
      ) as ranked_channels
      where row_num = 1)

    select x, count(distinct session_id) y
    from visit_channels
    group by x
    order by y desc`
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

// ChannelExpandedMetrics mirrors getChannelExpandedMetrics().
func (s *Store) ChannelExpandedMetrics(ctx context.Context, websiteID string, f Filters) ([]ExpandedRow, error) {
	f.WebsiteID = websiteID
	b := &SQLBuilder{}
	websiteArg := b.Add(websiteID)
	startArg := b.Add(f.StartDate)
	endArg := b.Add(f.EndDate)
	cohort := b.BuildCohortQuery(&f)
	excludeBounce := excludeBounceSQL(b, websiteID, f)
	join := ""
	if f.NeedsJoinSession(false) {
		join = joinSessionSQL
	}
	filterSQL := b.BuildFilterQuery(&f)
	propertySQL := b.BuildPropertyFilterQuery(&f)

	needsBounceEvents := !f.ExcludeBounce
	bounceQuery := `sum(case when visit_stats.c = 1 and coalesce(visit_events.has_custom_event, 0) = 0 then 1 else 0 end) as "bounces",`
	visitEventsQuery := ""
	visitEventsJoin := ""
	if needsBounceEvents {
		visitEventsQuery = `,

      visit_events as (
        select
          session_id,
          visit_id,
          1 as has_custom_event
        from website_event
        where website_id = ` + websiteArg + `::uuid
          and created_at between ` + startArg + ` and ` + endArg + `
          and event_type = 2
        group by session_id, visit_id)`
		visitEventsJoin = `left join visit_events
        on visit_events.session_id = visit_stats.session_id
        and visit_events.visit_id = visit_stats.visit_id`
	} else {
		bounceQuery = `0 as "bounces",`
	}

	query := `
      WITH prefix AS (
        select case when website_event.utm_medium LIKE 'p%' OR
            website_event.utm_medium LIKE '%ppc%' OR
            website_event.utm_medium LIKE '%retargeting%' OR
            website_event.utm_medium LIKE '%paid%' then 'paid' else 'organic' end prefix,
            website_event.referrer_domain,
            website_event.url_query,
            website_event.utm_medium,
            website_event.utm_source,
            website_event.session_id,
            website_event.visit_id,
            website_event.hostname,
            website_event.event_id,
            website_event.created_at
        from website_event
        ` + cohort + `
        ` + excludeBounce + `
        ` + join + `
        where website_event.website_id = ` + websiteArg + `::uuid
          and website_event.event_type NOT IN (2, 5)
          and website_event.created_at between ` + startArg + ` and ` + endArg + `
          ` + filterSQL + `
          ` + propertySQL + `),

      channels as (
        select ` + channelCase("name") + `,
            session_id,
            visit_id,
            event_id,
            created_at
        from prefix),

      visit_channels as (
        select
          session_id,
          visit_id,
          coalesce(nullif(name, ''), 'direct') as "name"
        from (
          select
            name,
            session_id,
            visit_id,
            row_number() over (
              partition by session_id, visit_id
              order by case when name != '' then 0 else 1 end, created_at, event_id
            ) as row_num
          from channels
        ) as ranked_channels
        where row_num = 1),

      visit_stats as (
        select
          session_id,
          visit_id,
          count(*) as c,
          min(created_at) as min_time,
          max(created_at) as max_time
        from prefix
        group by session_id, visit_id)` + visitEventsQuery + `

      select
        visit_channels.name,
        sum(visit_stats.c) as "pageviews",
        count(distinct visit_stats.session_id) as "visitors",
        count(distinct visit_stats.visit_id) as "visits",
        ` + bounceQuery + `
        sum(floor(extract(epoch from (visit_stats.max_time - visit_stats.min_time)))) as "totaltime"
      from visit_stats
      join visit_channels
        on visit_channels.session_id = visit_stats.session_id
        and visit_channels.visit_id = visit_stats.visit_id
      ` + visitEventsJoin + `
      group by visit_channels.name
      order by visitors desc, visits desc`

	rows, err := s.Pool.Query(ctx, query, b.Args()...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanExpandedNumeric(rows)
}

// PageviewExpandedMetrics mirrors getPageviewExpandedMetrics().
func (s *Store) PageviewExpandedMetrics(ctx context.Context, websiteID, typeName string, f Filters, limit, offset int) ([]ExpandedRow, error) {
	f.WebsiteID = websiteID
	column := FilterColumns[typeName]
	if column == "" {
		column = typeName
	}
	if typeName == "fullPath" {
		column = "url_path"
	}
	b := &SQLBuilder{}
	websiteArg := b.Add(websiteID)
	startArg := b.Add(f.StartDate)
	endArg := b.Add(f.EndDate)
	cohort := b.BuildCohortQuery(&f)
	excludeBounce := excludeBounceSQL(b, websiteID, f)
	join := ""
	if SessionColumns[typeName] || f.NeedsJoinSession(false) {
		join = joinSessionSQL
	}
	filterSQL := b.BuildFilterQuery(&f)
	propertySQL := b.BuildPropertyFilterQuery(&f)

	fullPathSearch := ""
	if typeName == "fullPath" && f.Search != "" {
		fullPathSearch = `and (case when website_event.url_query != '' then website_event.url_path || '?' || website_event.url_query else website_event.url_path end) ilike ` + b.Add("%"+f.Search+"%")
	}
	excludeDomain := ""
	if column == "referrer_domain" {
		excludeDomain = `and website_event.referrer_domain != regexp_replace(website_event.hostname, '^www.', '')
      and website_event.referrer_domain != ''`
		if typeName == "domain" {
			column = groupedReferrerSQL()
		}
	}
	entryExit := ""
	if typeName == "entry" || typeName == "exit" {
		agg := "min"
		if typeName == "exit" {
			agg = "max"
		}
		entryExit = `
      join (
        select visit_id,
            ` + agg + `(created_at) target_created_at
        from website_event
        where website_event.website_id = ` + websiteArg + `::uuid
          and website_event.created_at between ` + startArg + ` and ` + endArg + `
          and website_event.event_type NOT IN (2, 5)
        group by visit_id
      ) x
      on x.visit_id = website_event.visit_id
          and x.target_created_at = website_event.created_at
    `
	}
	selectColumn := column
	groupColumn := column
	if typeName == "fullPath" {
		selectColumn = `case when website_event.url_query != '' then website_event.url_path || '?' || website_event.url_query else website_event.url_path end`
		groupColumn = selectColumn
	}

	query := `
    select
      name,
      sum(t.c) as "pageviews",
      count(distinct t.session_id) as "visitors",
      count(distinct t.visit_id) as "visits",
      0 as "bounces",
      0 as "totaltime"
    from (
      select
        ` + selectColumn + ` as "name",
        website_event.session_id,
        website_event.visit_id,
        count(*) as "c"
      from website_event
      ` + cohort + `
      ` + excludeBounce + `
      ` + join + `
      ` + entryExit + `
      where website_event.website_id = ` + websiteArg + `::uuid
      and website_event.created_at between ` + startArg + ` and ` + endArg + `
      and website_event.event_type NOT IN (2, 5)
        ` + excludeDomain + `
        ` + fullPathSearch + `
        ` + filterSQL + `
        ` + propertySQL + `
      group by ` + groupColumn + `, website_event.session_id, website_event.visit_id
    ) as t
    where name != ''
    group by name
    order by visitors desc, visits desc
    limit ` + strconv.Itoa(limit) + ` offset ` + strconv.Itoa(offset)

	rows, err := s.Pool.Query(ctx, query, b.Args()...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanExpandedZero(rows)
}

// SessionExpandedMetrics mirrors getSessionExpandedMetrics().
func (s *Store) SessionExpandedMetrics(ctx context.Context, websiteID, typeName string, f Filters, limit, offset int) ([]ExpandedRow, error) {
	f.WebsiteID = websiteID
	column := FilterColumns[typeName]
	if column == "" {
		column = typeName
	}
	b := &SQLBuilder{}
	websiteArg := b.Add(websiteID)
	startArg := b.Add(f.StartDate)
	endArg := b.Add(f.EndDate)
	cohort := b.BuildCohortQuery(&f)
	excludeBounce := excludeBounceSQL(b, websiteID, f)
	join := ""
	if SessionColumns[typeName] || f.NeedsJoinSession(false) {
		join = joinSessionSQL
	}
	filterSQL := b.BuildFilterQuery(&f)
	propertySQL := b.BuildPropertyFilterQuery(&f)
	includeCountry := column == "city" || column == "region"
	// `includeCountry` selects the session's own country column; it lives on the
	// session table, not on website_event (getSessionExpandedMetrics emits a bare
	// `country,`).
	countryColumn := "country"
	if typeName == "language" {
		column = "lower(left(session.language, 2))"
	} else if SessionColumns[typeName] {
		column = "session." + column
	} else {
		column = "website_event." + column
	}

	needsBounceEvents := !f.ExcludeBounce
	bounceQuery := `sum(case when t.c = 1 and coalesce(e.has_custom_event, 0) = 0 then 1 else 0 end) as "bounces",`
	visitEventsJoin := ""
	if needsBounceEvents {
		visitEventsJoin = `left join (
      select session_id, visit_id, 1 as "has_custom_event"
      from website_event
      where website_id = ` + websiteArg + `::uuid
        and created_at between ` + startArg + ` and ` + endArg + `
        and event_type = 2
      group by 1, 2
    ) as e
      on e.session_id = t.session_id
      and e.visit_id = t.visit_id`
	} else {
		bounceQuery = `0 as "bounces",`
	}
	countrySelect := ""
	countryGroup := ""
	if includeCountry {
		countrySelect = countryColumn + ","
		countryGroup = ", " + countryColumn
	}

	query := `
    select
      name,
      ` + countrySelect + `
      sum(t.c) as "pageviews",
      count(distinct t.session_id) as "visitors",
      count(distinct t.visit_id) as "visits",
      ` + bounceQuery + `
      sum(floor(extract(epoch from (t.max_time - t.min_time)))) as "totaltime"
    from (
      select
        ` + column + ` as "name",
        ` + countrySelect + `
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
        and website_event.event_type NOT IN (2, 5)
        ` + filterSQL + `
        ` + propertySQL + `
      group by name, website_event.session_id, website_event.visit_id
      ` + countryGroup + `
    ) as t
    ` + visitEventsJoin + `
    where name != ''
    group by name
    ` + countryGroup + `
    order by visitors desc, visits desc
    limit ` + strconv.Itoa(limit) + ` offset ` + strconv.Itoa(offset)

	rows, err := s.Pool.Query(ctx, query, b.Args()...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	if includeCountry {
		return scanExpandedCountry(rows)
	}
	return scanExpandedSession(rows)
}

// EventExpandedMetrics mirrors getEventExpandedMetrics().
func (s *Store) EventExpandedMetrics(ctx context.Context, websiteID, typeName string, f Filters, limit, offset int) ([]ExpandedRow, error) {
	f.WebsiteID = websiteID
	if f.EventType == nil {
		t := 2
		f.EventType = &t
	}
	column := FilterColumns[typeName]
	if column == "" {
		column = typeName
	}
	b := &SQLBuilder{}
	websiteArg := b.Add(websiteID)
	startArg := b.Add(f.StartDate)
	endArg := b.Add(f.EndDate)
	cohort := b.BuildCohortQuery(&f)
	join := ""
	if SessionColumns[typeName] || f.NeedsJoinSession(false) {
		join = joinSessionSQL
	}
	filterSQL := b.BuildFilterQuery(&f) + "\n" + eventTypeClause(b, f.EventType)
	propertySQL := b.BuildPropertyFilterQuery(&f)
	col := "website_event." + column
	if SessionColumns[typeName] {
		col = "session." + column
	}

	query := `
    select
      name,
      sum(t.c) as "pageviews",
      count(distinct t.session_id) as "visitors",
      count(distinct t.visit_id) as "visits",
      sum(case when t.c = 1 then 1 else 0 end) as "bounces",
      sum(floor(extract(epoch from (t.max_time - t.min_time)))) as "totaltime"
    from (
      select
        ` + col + ` as "name",
        website_event.session_id,
        website_event.visit_id,
        count(*) as "c",
        min(website_event.created_at) as "min_time",
        max(website_event.created_at) as "max_time"
      from website_event
      ` + cohort + `
      ` + join + `
      where website_event.website_id = ` + websiteArg + `::uuid
        and website_event.created_at between ` + startArg + ` and ` + endArg + `
        ` + filterSQL + `
        ` + propertySQL + `
      group by name, website_event.session_id, website_event.visit_id
    ) as t
    where name != ''
    group by name
    order by visitors desc, visits desc
    limit ` + strconv.Itoa(limit) + ` offset ` + strconv.Itoa(offset)

	rows, err := s.Pool.Query(ctx, query, b.Args()...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanExpandedSession(rows)
}

// numericText scans a numeric column and renders it the way Prisma's Decimal
// serialises: as a JSON string (e.g. "38"), which is what `sum(bigint)` and
// `sum(floor(extract(epoch …)))` produce.
func numericText(n pgtype.Numeric) any {
	if !n.Valid {
		return nil
	}
	b, err := json.Marshal(n)
	if err != nil {
		return nil
	}
	return string(b)
}

// scanExpandedNumeric reads name, pageviews(numeric), visitors, visits,
// bounces(int), totaltime(numeric).
func scanExpandedNumeric(rows pgx.Rows) ([]ExpandedRow, error) {
	out := []ExpandedRow{}
	for rows.Next() {
		var (
			name      string
			pageviews pgtype.Numeric
			visitors  int64
			visits    int64
			bounces   int64
			totaltime pgtype.Numeric
		)
		if err := rows.Scan(&name, &pageviews, &visitors, &visits, &bounces, &totaltime); err != nil {
			return nil, err
		}
		out = append(out, ExpandedRow{
			Name: name, Pageviews: numericText(pageviews), Visitors: visitors,
			Visits: visits, Bounces: bounces, Totaltime: numericText(totaltime),
		})
	}
	return out, rows.Err()
}

// scanExpandedZero reads name, pageviews(numeric), visitors, visits and the two
// literal integer zeros the pageview variant selects.
func scanExpandedZero(rows pgx.Rows) ([]ExpandedRow, error) {
	out := []ExpandedRow{}
	for rows.Next() {
		var (
			name      string
			pageviews pgtype.Numeric
			visitors  int64
			visits    int64
			bounces   int64
			totaltime int64
		)
		if err := rows.Scan(&name, &pageviews, &visitors, &visits, &bounces, &totaltime); err != nil {
			return nil, err
		}
		out = append(out, ExpandedRow{
			Name: name, Pageviews: numericText(pageviews), Visitors: visitors,
			Visits: visits, Bounces: bounces, Totaltime: totaltime,
		})
	}
	return out, rows.Err()
}

// scanExpandedCountry reads the session variant's extra leading country column.
func scanExpandedCountry(rows pgx.Rows) ([]ExpandedRow, error) {
	out := []ExpandedRow{}
	for rows.Next() {
		var (
			name      string
			country   *string
			pageviews pgtype.Numeric
			visitors  int64
			visits    int64
			bounces   int64
			totaltime pgtype.Numeric
		)
		if err := rows.Scan(&name, &country, &pageviews, &visitors, &visits, &bounces, &totaltime); err != nil {
			return nil, err
		}
		out = append(out, ExpandedRow{
			Name: name, Pageviews: numericText(pageviews), Visitors: visitors,
			Visits: visits, Bounces: bounces, Totaltime: numericText(totaltime),
		})
	}
	return out, rows.Err()
}

// scanExpandedSession reads the session variant (bounces is `sum(case … 1 else 0)`
// over an integer literal, so it stays a JSON number).
func scanExpandedSession(rows pgx.Rows) ([]ExpandedRow, error) {
	out := []ExpandedRow{}
	for rows.Next() {
		var (
			name      string
			pageviews pgtype.Numeric
			visitors  int64
			visits    int64
			bounces   int64
			totaltime pgtype.Numeric
		)
		if err := rows.Scan(&name, &pageviews, &visitors, &visits, &bounces, &totaltime); err != nil {
			return nil, err
		}
		out = append(out, ExpandedRow{
			Name: name, Pageviews: numericText(pageviews), Visitors: visitors,
			Visits: visits, Bounces: bounces, Totaltime: numericText(totaltime),
		})
	}
	return out, rows.Err()
}

// groupedReferrerSQL mirrors toPostgresGroupedReferrer(GROUPED_DOMAINS).
func groupedReferrerSQL() string {
	groups := []struct {
		domain string
		match  []string
	}{
		{"baidu.com", []string{"baidu."}},
		{"bing.com", []string{"bing."}},
		{"brave.com", []string{"brave."}},
		{"chatgpt.com", []string{"chatgpt."}},
		{"duckduckgo.com", []string{"duckduckgo."}},
		{"facebook.com", []string{"facebook."}},
		{"github.com", []string{"github."}},
		{"google.com", []string{"google."}},
		{"news.ycombinator.com", []string{"news.ycombinator.com"}},
		{"instagram.com", []string{"instagram.", "ig.com"}},
		{"linkedin.com", []string{"linkedin."}},
		{"pinterest.com", []string{"pinterest."}},
		{"reddit.com", []string{"reddit."}},
		{"snapchat.com", []string{"snapchat."}},
		{"twitter.com", []string{"twitter.", "t.co", "x.com"}},
		{"yahoo.com", []string{"yahoo."}},
		{"yandex.ru", []string{"yandex."}},
	}
	var b strings.Builder
	b.WriteString("CASE\n")
	for _, g := range groups {
		parts := make([]string, len(g.match))
		for i, m := range g.match {
			parts[i] = fmt.Sprintf("referrer_domain ilike '%%%s%%'", strings.ReplaceAll(m, "'", "''"))
		}
		fmt.Fprintf(&b, "WHEN %s THEN '%s'\n", strings.Join(parts, " OR\n  "), g.domain)
	}
	b.WriteString("  ELSE 'Other'\nEND")
	return b.String()
}

// WeeklyTraffic mirrors getWeeklyTraffic(): a 7×24 grid of distinct sessions
// bucketed by (extract(dow), HH24) in the requested timezone.
func (s *Store) WeeklyTraffic(ctx context.Context, websiteID string, f Filters) ([][]int64, error) {
	f.WebsiteID = websiteID
	b := &SQLBuilder{}
	websiteArg := b.Add(websiteID)
	startArg := b.Add(f.StartDate)
	endArg := b.Add(f.EndDate)
	cohort := b.BuildCohortQuery(&f)
	excludeBounce := excludeBounceSQL(b, websiteID, f)
	join := ""
	if f.NeedsJoinSession(false) {
		join = joinSessionSQL
	}
	filterSQL := b.BuildFilterQuery(&f)
	propertySQL := b.BuildPropertyFilterQuery(&f)
	tz := "UTC"
	if f.Timezone != "" && !IsUTCTimezone(f.Timezone) {
		tz = f.Timezone
	}
	query := `
		select
			concat(extract(dow from (website_event.created_at at time zone '` + tz + `')), ':', to_char((website_event.created_at at time zone '` + tz + `'), 'HH24')) as time,
			count(distinct website_event.session_id) as value
		from website_event
		` + cohort + `
		` + excludeBounce + `
		` + join + `
		where website_event.website_id = ` + websiteArg + `::uuid
		  and website_event.created_at between ` + startArg + ` and ` + endArg + `
		  and website_event.event_type NOT IN (2, 5)
		  ` + filterSQL + `
		  ` + propertySQL + `
		group by time
		order by 1`
	rows, err := s.Pool.Query(ctx, query, b.Args()...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	counts := map[string]int64{}
	for rows.Next() {
		var key string
		var value int64
		if err := rows.Scan(&key, &value); err != nil {
			return nil, err
		}
		counts[key] = value
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	grid := make([][]int64, 7)
	for day := 0; day < 7; day++ {
		grid[day] = make([]int64, 24)
		for hour := 0; hour < 24; hour++ {
			grid[day][hour] = counts[strconv.Itoa(day)+":"+padTwo(hour)]
		}
	}
	return grid, nil
}

func padTwo(n int) string {
	if n < 10 {
		return "0" + strconv.Itoa(n)
	}
	return strconv.Itoa(n)
}

// EventSeries mirrors getEventStats(): per-event time series for custom events,
// optionally limited to the `limit` most frequent event names.
func (s *Store) EventSeries(ctx context.Context, websiteID string, f Filters, limit int) ([]EventSeriesPoint, error) {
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
	limitQuery := ""
	if limit > 0 {
		limitQuery = `and event_name in (
		select event_name
		from website_event
		where website_id = ` + b.Add(websiteID) + `::uuid
		  and created_at between ` + b.Add(f.StartDate) + ` and ` + b.Add(f.EndDate) + `
		  and event_type = 2
		group by event_name
		order by count(*) desc
		limit ` + strconv.Itoa(limit) + `
	)`
	}
	query := `
		select
			event_name x,
			` + dateBucketSQL(f.Unit, f.Timezone) + ` t,
			count(*) y
		from website_event
		` + cohort + `
		` + join + `
		where website_event.website_id = ` + websiteArg + `::uuid
		  and website_event.created_at between ` + startArg + ` and ` + endArg + `
		  and website_event.event_type = 2
		  ` + filterSQL + `
		  ` + propertySQL + `
		  ` + limitQuery + `
		group by 1, 2
		order by 2`
	rows, err := s.Pool.Query(ctx, query, b.Args()...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []EventSeriesPoint{}
	for rows.Next() {
		var p EventSeriesPoint
		if err := rows.Scan(&p.X, &p.T, &p.Y); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// EventSeriesPoint is one {x,t,y} row of /events/series.
type EventSeriesPoint struct {
	X string `json:"x"`
	T string `json:"t"`
	Y int64  `json:"y"`
}

// StartOfMonth / EndOfMonth expose the date helpers to the HTTP layer.
func StartOfMonth(t time.Time) time.Time { return startOfMonth(t, t.Location()) }

// EndOfMonth mirrors date-fns endOfMonth in the time's own location.
func EndOfMonth(t time.Time) time.Time { return endOfMonth(t, t.Location()) }
