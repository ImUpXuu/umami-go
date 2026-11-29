package queries

import (
	"context"
	"strconv"
	"strings"
)

// Heatmap read path, ported from src/queries/sql/heatmap/getHeatmap.ts
// (relational branch). Only the aggregate shapes are implemented here: the
// snapshot resolver mirrors getIframeSnapshot's URL building.

const (
	heatmapPointLimit = 5000
	heatmapPageLimit  = 100
	scrollBucketSize  = 10
)

// HeatmapPage is one row of `pages`.
type HeatmapPage struct {
	URLPath  string `json:"urlPath"`
	Count    int64  `json:"count"`
	Sessions int64  `json:"sessions"`
}

// HeatmapPoint is one click-density bucket.
type HeatmapPoint struct {
	X         int   `json:"x"`
	Y         int   `json:"y"`
	PageX     int   `json:"pageX"`
	PageY     int   `json:"pageY"`
	PageW     int   `json:"pageW"`
	PageH     int   `json:"pageH"`
	ViewportW int   `json:"viewportW"`
	ViewportH int   `json:"viewportH"`
	Count     int64 `json:"count"`
}

// HeatmapScrollBucket is one depth bucket.
type HeatmapScrollBucket struct {
	Depth     int   `json:"depth"`
	Sessions  int64 `json:"sessions"`
	PageW     int   `json:"pageW"`
	PageH     int   `json:"pageH"`
	ViewportW int   `json:"viewportW"`
	ViewportH int   `json:"viewportH"`
}

// HeatmapScroll is the scroll block of the response.
type HeatmapScroll struct {
	Buckets       []HeatmapScrollBucket `json:"buckets"`
	TotalSessions int64                 `json:"totalSessions"`
	PageW         *int                  `json:"pageW"`
	PageH         *int                  `json:"pageH"`
	ViewportW     *int                  `json:"viewportW"`
	ViewportH     *int                  `json:"viewportH"`
}

// HeatmapSnapshot is the iframe snapshot descriptor.
type HeatmapSnapshot struct {
	Kind      string `json:"kind"`
	ID        string `json:"id"`
	URL       string `json:"url"`
	PageW     int    `json:"pageW"`
	PageH     int    `json:"pageH"`
	ViewportW int    `json:"viewportW"`
	ViewportH int    `json:"viewportH"`
}

// HeatmapResult is the /heatmaps payload.
type HeatmapResult struct {
	Mode     string           `json:"mode"`
	Pages    []HeatmapPage    `json:"pages"`
	Points   []HeatmapPoint   `json:"points"`
	Snapshot *HeatmapSnapshot `json:"snapshot"`
	Scroll   HeatmapScroll    `json:"scroll"`
}

// heatmapContext renders the filtered_visits join and the path filter.
func (b *SQLBuilder) heatmapContext(f *Filters) (joinSQL, filterSQL string) {
	pathFilters := []Filter{}
	other := *f
	other.Items = nil
	for _, item := range f.Items {
		if item.Name == "path" {
			pathFilters = append(pathFilters, item)
			continue
		}
		other.Items = append(other.Items, item)
	}
	// The path filter applies to h.url_path rather than website_event.url_path.
	var pathClauses []string
	for _, item := range pathFilters {
		var clause string
		switch item.Operator {
		case OpEquals:
			clause = "h.url_path = ANY(" + b.Add(stringSlice(item.Values)) + ")"
		case OpNotEquals:
			clause = "h.url_path != ALL(" + b.Add(stringSlice(item.Values)) + ")"
		case OpContains:
			clause = "h.url_path ilike " + b.Add("%"+firstValue(item.Values)+"%")
		case OpNotContains:
			clause = "h.url_path not ilike " + b.Add("%"+firstValue(item.Values)+"%")
		case OpRegex:
			clause = "h.url_path ~* " + b.Add(firstValue(item.Values))
		case OpNotRegex:
			clause = "h.url_path !~* " + b.Add(firstValue(item.Values))
		}
		if clause != "" {
			pathClauses = append(pathClauses, clause)
		}
	}
	if len(pathClauses) > 0 {
		if f.Match == "any" {
			filterSQL = "and (\n        " + strings.Join(pathClauses, "\n        or ") + "\n      )"
		} else {
			filterSQL = "and " + strings.Join(pathClauses, "\n      and ")
		}
	}

	otherFilter := b.BuildFilterQuery(&other)
	otherProperty := b.BuildPropertyFilterQuery(&other)
	cohort := b.BuildCohortQuery(&other)
	exclude := excludeBounceSQL(b, other.WebsiteID, other)
	if otherFilter == "" && otherProperty == "" && cohort == "" && exclude == "" {
		return "", filterSQL
	}
	memberJoin := ""
	if other.NeedsJoinSession(false) {
		memberJoin = joinSessionSQL
	}
	websiteArg := b.Add(other.WebsiteID)
	startArg := b.Add(other.StartDate)
	endArg := b.Add(other.EndDate)
	joinSQL = `
    inner join (
      select distinct website_event.website_id, website_event.session_id, website_event.visit_id
      from website_event
      ` + memberJoin + `
      ` + cohort + `
      ` + exclude + `
      where website_event.website_id = ` + websiteArg + `::uuid
        and website_event.created_at between ` + startArg + ` and ` + endArg + `
        ` + otherFilter + `
        ` + otherProperty + `
    ) filtered_visits
      on filtered_visits.website_id = h.website_id
      and filtered_visits.session_id = h.session_id
      and filtered_visits.visit_id = h.visit_id
    `
	return joinSQL, filterSQL
}

// Heatmap mirrors getHeatmap().
func (s *Store) Heatmap(ctx context.Context, websiteID string, f Filters, urlPath, mode string) (*HeatmapResult, error) {
	if mode == "" {
		mode = "click"
	}
	eventType := 1
	if mode == "scroll" {
		eventType = 2
	}
	f.WebsiteID = websiteID
	b := &SQLBuilder{}
	joinSQL, filterSQL := b.heatmapContext(&f)
	websiteArg := b.Add(websiteID)
	eventArg := b.Add(int64(eventType))
	startArg := b.Add(f.StartDate)
	endArg := b.Add(f.EndDate)
	pageFilter := `
      and x is not null
      and y is not null
      and page_x is not null
      and page_y is not null
      and page_w is not null
      and page_h is not null
      and viewport_w is not null
      and viewport_h is not null`
	if mode == "scroll" {
		pageFilter = `
      and scroll_pct is not null
      and page_w is not null
      and page_h is not null
      and viewport_w is not null
      and viewport_h is not null`
	}

	rows, err := s.Pool.Query(ctx, `
    select
      h.url_path as "urlPath",
      count(*)::int as count,
      count(distinct h.visit_id)::int as sessions
    from heatmap_event h
    `+joinSQL+`
    where h.website_id = `+websiteArg+`::uuid
      and h.event_type = `+eventArg+`
      and h.created_at between `+startArg+` and `+endArg+`
      `+filterSQL+`
      `+pageFilter+`
    group by h.url_path
    order by sessions desc, count desc
    limit `+strconv.Itoa(heatmapPageLimit), b.Args()...)
	if err != nil {
		return nil, err
	}
	pages := []HeatmapPage{}
	for rows.Next() {
		var p HeatmapPage
		if err := rows.Scan(&p.URLPath, &p.Count, &p.Sessions); err != nil {
			rows.Close()
			return nil, err
		}
		pages = append(pages, p)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	result := &HeatmapResult{Mode: mode, Pages: pages, Points: []HeatmapPoint{},
		Scroll: HeatmapScroll{Buckets: []HeatmapScrollBucket{}}}

	if urlPath == "" {
		return result, nil
	}

	if mode == "scroll" {
		urlArg := b.Add(urlPath)
		rows, err := s.Pool.Query(ctx, `
      select
        (floor(max_pct / `+strconv.Itoa(scrollBucketSize)+`) * `+strconv.Itoa(scrollBucketSize)+`)::int as depth,
        count(*)::int as sessions,
        page_w::int as "pageW",
        page_h::int as "pageH",
        viewport_w::int as "viewportW",
        viewport_h::int as "viewportH"
      from (
        select
          h.visit_id,
          max(h.scroll_pct) as max_pct,
          (mode() within group (order by h.page_w))::int as page_w,
          (mode() within group (order by h.page_h))::int as page_h,
          (mode() within group (order by h.viewport_w))::int as viewport_w,
          (mode() within group (order by h.viewport_h))::int as viewport_h
        from heatmap_event h
        `+joinSQL+`
        where h.website_id = `+websiteArg+`::uuid
          and h.event_type = `+eventArg+`
          and h.url_path = `+urlArg+`
          and h.created_at between `+startArg+` and `+endArg+`
          `+filterSQL+`
          and h.scroll_pct is not null
          and h.page_w is not null
          and h.page_h is not null
          and h.viewport_w is not null
          and h.viewport_h is not null
        group by h.visit_id
      ) per_session
      group by depth, page_w, page_h, viewport_w, viewport_h
      order by depth`, b.Args()...)
		if err != nil {
			return nil, err
		}
		buckets := []HeatmapScrollBucket{}
		for rows.Next() {
			var bucket HeatmapScrollBucket
			if err := rows.Scan(&bucket.Depth, &bucket.Sessions, &bucket.PageW, &bucket.PageH,
				&bucket.ViewportW, &bucket.ViewportH); err != nil {
				rows.Close()
				return nil, err
			}
			buckets = append(buckets, bucket)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
		result.Scroll.Buckets = buckets
		for _, bucket := range buckets {
			result.Scroll.TotalSessions += bucket.Sessions
		}
		if viewport := pickScrollViewport(buckets); viewport != nil {
			result.Scroll.PageW = &viewport.pageW
			result.Scroll.PageH = &viewport.pageH
			result.Scroll.ViewportW = &viewport.width
			result.Scroll.ViewportH = &viewport.height
		}
		result.Snapshot = iframeSnapshot(ctx, s, websiteID, urlPath, result.Scroll.ViewportW,
			result.Scroll.ViewportH, result.Scroll.PageW, result.Scroll.PageH)
		return result, nil
	}

	urlArg := b.Add(urlPath)
	rows, err = s.Pool.Query(ctx, `
    select
      h.x::int,
      h.y::int,
      h.page_x::int as "pageX",
      h.page_y::int as "pageY",
      h.page_w::int as "pageW",
      h.page_h::int as "pageH",
      h.viewport_w::int as "viewportW",
      h.viewport_h::int as "viewportH",
      count(*)::int as count
    from heatmap_event h
    `+joinSQL+`
    where h.website_id = `+websiteArg+`::uuid
      and h.event_type = `+eventArg+`
      and h.url_path = `+urlArg+`
      and h.created_at between `+startArg+` and `+endArg+`
      `+filterSQL+`
      and h.x is not null
      and h.y is not null
      and h.page_x is not null
      and h.page_y is not null
      and h.page_w is not null
      and h.page_h is not null
      and h.viewport_w is not null
      and h.viewport_h is not null
    group by
      h.x, h.y, h.page_x, h.page_y, h.page_w, h.page_h, h.viewport_w, h.viewport_h
    order by count desc
    limit `+strconv.Itoa(heatmapPointLimit), b.Args()...)
	if err != nil {
		return nil, err
	}
	points := []HeatmapPoint{}
	for rows.Next() {
		var p HeatmapPoint
		if err := rows.Scan(&p.X, &p.Y, &p.PageX, &p.PageY, &p.PageW, &p.PageH, &p.ViewportW,
			&p.ViewportH, &p.Count); err != nil {
			rows.Close()
			return nil, err
		}
		points = append(points, p)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	result.Points = points
	viewport := pickPointViewport(points)
	if viewport != nil {
		result.Snapshot = iframeSnapshot(ctx, s, websiteID, urlPath, &viewport.width,
			&viewport.height, &viewport.pageW, &viewport.pageH)
	}
	return result, nil
}

type heatmapViewport struct {
	width, height  int
	pageW, pageH   int
}

// pickPointViewport mirrors pickSnapshotViewport(): the most frequent viewport,
// with the widest page width and the taller of the modal page height and the
// deepest page Y.
func pickPointViewport(points []HeatmapPoint) *heatmapViewport {
	type bucket struct {
		width, height int
		count         int64
		maxPageW      int
		maxPageY      int
		pageHCounts   map[int]int64
	}
	order := []string{}
	buckets := map[string]*bucket{}
	for _, p := range points {
		key := strconv.Itoa(p.ViewportW) + "x" + strconv.Itoa(p.ViewportH)
		entry, ok := buckets[key]
		if !ok {
			entry = &bucket{width: p.ViewportW, height: p.ViewportH,
				maxPageW: p.PageW, maxPageY: p.PageY, pageHCounts: map[int]int64{}}
			buckets[key] = entry
			order = append(order, key)
		}
		entry.count += p.Count
		if p.PageW > entry.maxPageW {
			entry.maxPageW = p.PageW
		}
		if p.PageY > entry.maxPageY {
			entry.maxPageY = p.PageY
		}
		entry.pageHCounts[p.PageH] += p.Count
	}
	var best *bucket
	for _, key := range order {
		entry := buckets[key]
		if best == nil || entry.count > best.count {
			best = entry
		}
	}
	if best == nil {
		return nil
	}
	commonPageH, commonCount := 0, int64(0)
	for pageH, count := range best.pageHCounts {
		if count > commonCount || (count == commonCount && pageH > commonPageH) {
			commonPageH, commonCount = pageH, count
		}
	}
	pageH := commonPageH
	if ceil := (best.maxPageY + 1); ceil > pageH {
		pageH = ceil
	}
	return &heatmapViewport{width: best.width, height: best.height,
		pageW: best.maxPageW, pageH: pageH}
}

// pickScrollViewport mirrors pickScrollSnapshotViewport().
func pickScrollViewport(buckets []HeatmapScrollBucket) *heatmapViewport {
	type bucket struct {
		width, height  int
		sessions       int64
		maxPageW       int
		maxPageH       int
	}
	order := []string{}
	seen := map[string]*bucket{}
	for _, b := range buckets {
		key := strconv.Itoa(b.ViewportW) + "x" + strconv.Itoa(b.ViewportH)
		entry, ok := seen[key]
		if !ok {
			seen[key] = &bucket{width: b.ViewportW, height: b.ViewportH, sessions: b.Sessions,
				maxPageW: b.PageW, maxPageH: b.PageH}
			order = append(order, key)
			continue
		}
		entry.sessions += b.Sessions
		if b.PageW > entry.maxPageW {
			entry.maxPageW = b.PageW
		}
		if b.PageH > entry.maxPageH {
			entry.maxPageH = b.PageH
		}
	}
	var best *bucket
	for _, key := range order {
		entry := seen[key]
		if best == nil || entry.sessions > best.sessions {
			best = entry
		}
	}
	if best == nil {
		return nil
	}
	return &heatmapViewport{width: best.width, height: best.height,
		pageW: best.maxPageW, pageH: best.maxPageH}
}

// iframeSnapshot mirrors getIframeSnapshot(): an iframe descriptor only when the
// viewport and page dimensions are known and the website has a usable domain.
func iframeSnapshot(ctx context.Context, s *Store, websiteID, urlPath string, viewportW, viewportH, pageW, pageH *int) *HeatmapSnapshot {
	if urlPath == "" || viewportW == nil || pageW == nil || pageH == nil || *pageW == 0 || *pageH == 0 || *viewportW == 0 {
		return nil
	}
	website, err := s.GetWebsite(ctx, websiteID)
	if err != nil || website == nil {
		return nil
	}
	domain := ""
	if website.Domain != nil {
		domain = strings.Split(*website.Domain, ",")[0]
		domain = strings.TrimSpace(domain)
	}
	url := heatmapPageURL(domain, urlPath)
	if url == "" {
		return nil
	}
	height := *viewportH
	if height == 0 {
		height = *pageH
		if height < 640 {
			height = 640
		}
		if height > 1080 {
			height = 1080
		}
	}
	return &HeatmapSnapshot{
		Kind: "iframe", ID: "iframe:" + websiteID + ":" + urlPath + ":" +
			strconv.Itoa(*viewportW) + "x" + strconv.Itoa(height),
		URL: url, PageW: *pageW, PageH: *pageH, ViewportW: *viewportW, ViewportH: height,
	}
}

// heatmapPageURL mirrors buildHeatmapPageUrl().
func heatmapPageURL(domain, urlPath string) string {
	if domain == "" {
		return ""
	}
	host := domain
	protocol := "https"
	if strings.HasPrefix(host, "http://") || strings.HasPrefix(host, "https://") {
		scheme := strings.SplitN(host, "://", 2)
		protocol = scheme[0]
		host = scheme[1]
	} else if strings.HasPrefix(host, "localhost") || strings.HasPrefix(host, "127.0.0.1") ||
		strings.HasPrefix(host, "[::1]") {
		protocol = "http"
	}
	path := urlPath
	if path == "" {
		path = "/"
	}
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	return protocol + "://" + strings.TrimSuffix(host, "/") + path
}
