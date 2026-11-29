package httpapi

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/umami-go/umami/internal/httpx"
	"github.com/umami-go/umami/internal/queries"
)

// Analytics read endpoints, ported from src/app/api/websites/[websiteId]/**.
//
// Every handler validates the query with the same schema shape the route
// declares, then delegates to the queries package. The reference resolves the
// comparison window with getCompareDate(..., new Date()) for /stats and
// /events/stats, and without a `now` for /pageviews.

// analyticsOptions for the common withDateRange({...filterParams}) routes.
var analyticsDateRange = analyticsQueryOpts{Mode: modeDateRange, Required: true}

// handleWebsiteStats ports GET /api/websites/{id}/stats.
func (s *Server) handleWebsiteStats(w http.ResponseWriter, r *http.Request) {
	f, _, ok := s.analyticsEndpoint(w, r, analyticsDateRange, s.sectionAccess("overview", "compare"))
	if !ok {
		return
	}
	websiteID := chi.URLParam(r, "websiteId")
	stats, err := s.Store.WebsiteStats(r.Context(), queries.StatsQuery{WebsiteID: websiteID, Filters: f})
	if err != nil {
		log.Printf("stats: %v", err)
		httpx.ServerError(w, "")
		return
	}
	now := time.Now()
	_, cmpStart, cmpEnd, _ := queries.CompareDate(orDefault(f.Compare, "prev"),
		f.StartDate.(time.Time), f.EndDate.(time.Time), &now)
	cf := f
	cf.StartDate = cmpStart
	cf.EndDate = cmpEnd
	cmp, err := s.Store.WebsiteStats(r.Context(), queries.StatsQuery{WebsiteID: websiteID, Filters: cf})
	if err != nil {
		log.Printf("stats comparison: %v", err)
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, map[string]any{
		"pageviews": stats.Pageviews, "visitors": stats.Visitors, "visits": stats.Visits,
		"bounces": stats.Bounces, "totaltime": stats.Totaltime,
		"comparison": map[string]any{
			"pageviews": cmp.Pageviews, "visitors": cmp.Visitors, "visits": cmp.Visits,
			"bounces": cmp.Bounces, "totaltime": cmp.Totaltime,
		},
	})
}

// handleWebsitePageviews ports GET /api/websites/{id}/pageviews.
func (s *Server) handleWebsitePageviews(w http.ResponseWriter, r *http.Request) {
	f, _, ok := s.analyticsEndpoint(w, r, analyticsDateRange, s.sectionAccess("overview", "compare"))
	if !ok {
		return
	}
	websiteID := chi.URLParam(r, "websiteId")
	views, err := s.Store.PageviewSeries(r.Context(), websiteID, f)
	if err != nil {
		log.Printf("pageviews: %v", err)
		httpx.ServerError(w, "")
		return
	}
	sessions, err := s.Store.SessionSeries(r.Context(), websiteID, f)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if f.Compare != "" {
		_, cmpStart, cmpEnd, _ := queries.CompareDate(f.Compare,
			f.StartDate.(time.Time), f.EndDate.(time.Time), nil)
		cf := f
		cf.StartDate = cmpStart
		cf.EndDate = cmpEnd
		cv, err := s.Store.PageviewSeries(r.Context(), websiteID, cf)
		if err != nil {
			httpx.ServerError(w, "")
			return
		}
		cs, err := s.Store.SessionSeries(r.Context(), websiteID, cf)
		if err != nil {
			httpx.ServerError(w, "")
			return
		}
		httpx.WriteJSON(w, 200, map[string]any{
			"pageviews": views, "sessions": sessions,
			"startDate": f.StartDate, "endDate": f.EndDate,
			"compare": map[string]any{
				"pageviews": cv, "sessions": cs, "startDate": cmpStart, "endDate": cmpEnd,
			},
		})
		return
	}
	httpx.WriteJSON(w, 200, map[string]any{"pageviews": views, "sessions": sessions})
}

// handleWebsiteMetrics ports GET /api/websites/{id}/metrics and
// /metrics/expanded. Expanded rows carry the breakdown totals instead of `y`.
func (s *Server) handleWebsiteMetrics(w http.ResponseWriter, r *http.Request) {
	opts := analyticsDateRange
	opts.NeedType = true
	opts.NeedLimit = true
	opts.NeedSearch = true
	f, p, ok := s.analyticsEndpoint(w, r, opts, s.sectionAccess(
		"overview", "events", "sessions", "compare", "breakdown", "utm", "attribution"))
	if !ok {
		return
	}
	websiteID := chi.URLParam(r, "websiteId")
	typeName := p.Type
	// `if (search) filters[type] = 'c.' + search` — the value goes through
	// parseFilterValue on its way into SQL.
	if p.Search != "" {
		column, known := queries.FilterColumns[typeName]
		if known {
			f.Items = append(f.Items, queries.Filter{Name: typeName, Column: column,
				Operator: queries.OpContains, Values: []string{p.Search}, ParamName: typeName})
		}
	}
	limit, offset := 500, 0
	if p.Limit != nil {
		limit = int(*p.Limit)
	}
	if p.Offset != nil {
		offset = int(*p.Offset)
	}

	switch {
	case queries.SessionColumns[typeName]:
		points, err := s.Store.SessionMetrics(r.Context(), websiteID, typeName, f, limit, offset)
		writeMetricResult(w, points, err)
	case typeName == "event":
		points, err := s.Store.EventMetrics(r.Context(), websiteID, typeName, f, limit, offset)
		writeMetricResult(w, points, err)
	case typeName == "channel":
		points, err := s.Store.ChannelMetrics(r.Context(), websiteID, f)
		writeMetricResult(w, points, err)
	case queries.EventColumns[typeName]:
		points, err := s.Store.PageviewMetrics(r.Context(), websiteID, typeName, f, limit, offset)
		writeMetricResult(w, points, err)
	default:
		httpx.BadRequest(w, nil)
	}
}

// handleWebsiteMetricsExpanded ports GET /api/websites/{id}/metrics/expanded.
func (s *Server) handleWebsiteMetricsExpanded(w http.ResponseWriter, r *http.Request) {
	opts := analyticsDateRange
	opts.NeedType = true
	opts.NeedLimit = true
	opts.NeedSearch = true
	f, p, ok := s.analyticsEndpoint(w, r, opts, s.sectionAccess("overview", "compare"))
	if !ok {
		return
	}
	websiteID := chi.URLParam(r, "websiteId")
	var err error
	typeName := p.Type
	if p.Search != "" {
		if column, known := queries.FilterColumns[typeName]; known {
			f.Items = append(f.Items, queries.Filter{Name: typeName, Column: column,
				Operator: queries.OpContains, Values: []string{p.Search}, ParamName: typeName})
		}
	}
	limit, offset := 500, 0
	if p.Limit != nil {
		limit = int(*p.Limit)
	}
	if p.Offset != nil {
		offset = int(*p.Offset)
	}

	var rows []queries.ExpandedRow
	switch {
	case queries.SessionColumns[typeName]:
		rows, err = s.Store.SessionExpandedMetrics(r.Context(), websiteID, typeName, f, limit, offset)
	case typeName == "event":
		rows, err = s.Store.EventExpandedMetrics(r.Context(), websiteID, typeName, f, limit, offset)
	case typeName == "channel":
		rows, err = s.Store.ChannelExpandedMetrics(r.Context(), websiteID, f)
	case queries.EventColumns[typeName]:
		rows, err = s.Store.PageviewExpandedMetrics(r.Context(), websiteID, typeName, f, limit, offset)
	default:
		httpx.BadRequest(w, nil)
		return
	}
	if err != nil {
		log.Printf("metrics expanded: %v", err)
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, rows)
}

func writeMetricResult(w http.ResponseWriter, points []queries.MetricPoint, err error) {
	if err != nil {
		log.Printf("metrics: %v", err)
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, points)
}

// handleWebsiteValues ports GET /api/websites/{id}/values.
func (s *Server) handleWebsiteValues(w http.ResponseWriter, r *http.Request) {
	// The route's schema declares only type + search + withDateRange: no filter
	// params, so `segment`/`eventType`/`match` are stripped before getQueryFilters.
	opts := analyticsDateRange
	opts.TypeEnum = []string{
		"path", "referrer", "title", "query", "os", "browser", "device", "country",
		"region", "city", "tag", "hostname", "distinctId", "language", "event",
		"utmSource", "utmMedium", "utmCampaign", "utmContent", "utmTerm",
	}
	opts.NeedSearch = true
	opts.NoFilterParams = true
	p, ok := s.validateAnalytics(w, r, opts)
	if !ok {
		return
	}
	rc, ok := s.withAuth(w, r, false)
	if !ok {
		return
	}
	websiteID := chi.URLParam(r, "websiteId")
	allowed, err := s.checker().CanViewWebsiteSection(r.Context(), rc.Auth, websiteID,
		"overview", "events", "sessions", "compare", "breakdown", "utm", "attribution")
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if !allowed {
		httpx.Unauthorized(w, nil)
		return
	}
	typeName := p.Type
	// distinctId values identify individual visitors: shares need the Sessions
	// section for them.
	if typeName == "distinctId" {
		allowed, err := s.checker().CanViewWebsiteSection(r.Context(), rc.Auth, websiteID, "sessions")
		if err != nil {
			httpx.ServerError(w, "")
			return
		}
		if !allowed {
			httpx.Unauthorized(w, nil)
			return
		}
	}
	column, known := queries.FilterColumns[typeName]
	if !known {
		httpx.BadRequest(w, nil)
		return
	}
	f, ok := s.resolveFilters(w, r, websiteID, p)
	if !ok {
		return
	}
	values, err := s.Store.ValuesData(r.Context(), websiteID, column, f, p.Search)
	if err != nil {
		log.Printf("values: %v", err)
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, values)
}

// handleWebsiteSessions ports GET /api/websites/{id}/sessions.
func (s *Server) handleWebsiteSessions(w http.ResponseWriter, r *http.Request) {
	s.sessionOrEventList(w, r, "sessions")
}

// handleWebsiteEvents ports GET /api/websites/{id}/events.
func (s *Server) handleWebsiteEvents(w http.ResponseWriter, r *http.Request) {
	s.sessionOrEventList(w, r, "events")
}

func (s *Server) sessionOrEventList(w http.ResponseWriter, r *http.Request, kind string) {
	opts := analyticsDateRange
	opts.NeedPaging = true
	opts.NeedSearch = true
	access := s.sectionAccess("sessions")
	if kind == "events" {
		// /events uses canViewWebsiteSectionRows: board shares cannot read rows.
		access = func(rc *requestContext, websiteID string) (bool, error) {
			return s.checker().CanViewWebsiteSectionRows(rc.Ctx, rc.Auth, websiteID, "events")
		}
	}
	f, p, ok := s.analyticsEndpoint(w, r, opts, access)
	if !ok {
		return
	}
	websiteID := chi.URLParam(r, "websiteId")
	opt := listOptionsFor(p)
	var page map[string]any
	var err error
	if kind == "events" {
		page, err = s.Store.WebsiteEvents(ctxOf(r), websiteID, f, opt)
	} else {
		page, err = s.Store.WebsiteSessions(ctxOf(r), websiteID, f, opt)
	}
	if err != nil {
		log.Printf("list %s: %v", kind, err)
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, page)
}

// handleWebsiteExport ports GET /api/websites/{id}/export: a ZIP of seven CSVs,
// base64 encoded inside `{zip}`.
func (s *Server) handleWebsiteExport(w http.ResponseWriter, r *http.Request) {
	// export declares withDateRange({ ...pagingParams }): page/pageSize/maxResults
	// are accepted, filter params are not.
	opts := analyticsDateRange
	opts.NeedPaging = true
	opts.NoFilterParams = true
	access := func(rc *requestContext, websiteID string) (bool, error) {
		return s.checker().CanViewAuthenticatedWebsite(rc.Ctx, rc.Auth, websiteID)
	}
	f, p, ok := s.analyticsEndpoint(w, r, opts, access)
	if !ok {
		return
	}
	websiteID := chi.URLParam(r, "websiteId")
	if p.PageSize > 0 {
		f.PageSize = p.PageSize
	}
	if p.MaxResults > 0 {
		f.MaxResults = p.MaxResults
	}

	datasets := []struct {
		name string
		fn   func() ([][2]string, error)
	}{
		{"events.csv", func() ([][2]string, error) { return s.metricCSV(r, websiteID, "event", f) }},
		{"pages.csv", func() ([][2]string, error) { return s.metricCSV(r, websiteID, "path", f) }},
		{"referrers.csv", func() ([][2]string, error) { return s.metricCSV(r, websiteID, "referrer", f) }},
		{"browsers.csv", func() ([][2]string, error) { return s.metricCSV(r, websiteID, "browser", f) }},
		{"os.csv", func() ([][2]string, error) { return s.metricCSV(r, websiteID, "os", f) }},
		{"devices.csv", func() ([][2]string, error) { return s.metricCSV(r, websiteID, "device", f) }},
		{"countries.csv", func() ([][2]string, error) { return s.metricCSV(r, websiteID, "country", f) }},
	}

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, ds := range datasets {
		rows, err := ds.fn()
		if err != nil {
			log.Printf("export %s: %v", ds.name, err)
			httpx.ServerError(w, "")
			return
		}
		fw, err := zw.Create(ds.name)
		if err != nil {
			httpx.ServerError(w, "")
			return
		}
		_, _ = fw.Write([]byte(csvOf(rows)))
	}
	if err := zw.Close(); err != nil {
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, map[string]any{"zip": base64.StdEncoding.EncodeToString(buf.Bytes())})
}

// metricCSV renders one export sheet: the metric endpoint's rows, sanitized.
func (s *Server) metricCSV(r *http.Request, websiteID, typeName string, f queries.Filters) ([][2]string, error) {
	var points []queries.MetricPoint
	var err error
	switch {
	case queries.SessionColumns[typeName]:
		points, err = s.Store.SessionMetrics(r.Context(), websiteID, typeName, f, 500, 0)
	case typeName == "event":
		points, err = s.Store.EventMetrics(r.Context(), websiteID, typeName, f, 500, 0)
	case queries.EventColumns[typeName]:
		points, err = s.Store.PageviewMetrics(r.Context(), websiteID, typeName, f, 500, 0)
	default:
		points, err = s.Store.PageviewMetrics(r.Context(), websiteID, typeName, f, 500, 0)
	}
	if err != nil {
		return nil, err
	}
	out := make([][2]string, 0, len(points))
	for _, p := range points {
		out = append(out, [2]string{sanitizeCSVValue(p.X), itoa(p.Y)})
	}
	return out, nil
}

// csvFormulaTriggers mirrors the export's FORMULA_TRIGGERS set.
const csvFormulaTriggers = "=+-@\t\r"

// sanitizeCSVValue prefixes a formula-triggering first character with a quote.
func sanitizeCSVValue(v string) string {
	if v != "" && strings.ContainsRune(csvFormulaTriggers, rune(v[0])) {
		return "'" + v
	}
	return v
}

// csvOf reproduces Papa.unparse({header:true, skipEmptyLines:true}) for two
// columns named x,y. Papa does not end the output with a newline.
func csvOf(rows [][2]string) string {
	if len(rows) == 0 {
		return ""
	}
	lines := make([]string, 0, len(rows)+1)
	lines = append(lines, "x,y")
	for _, row := range rows {
		lines = append(lines, csvCell(row[0])+","+csvCell(row[1]))
	}
	return strings.Join(lines, "\r\n")
}

func csvCell(v string) string {
	if strings.ContainsAny(v, ",\"\r\n") {
		return `"` + strings.ReplaceAll(v, `"`, `""`) + `"`
	}
	return v
}

func itoa(n int64) string { return queries.Itoa(n) }

func orDefault(v, def string) string {
	if v == "" {
		return def
	}
	return v
}
