package httpapi

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/umami-go/umami/internal/httpx"
	"github.com/umami-go/umami/internal/ingest"
	"github.com/umami-go/umami/internal/queries"
)

// Performance / revenue / UTM / attribution / breakdown / retention / journeys
// handlers, ported from the matching route files.
//
// The performance/utm/attribution/breakdown/retention/journey family uses
// analyticsSchema (required int startAt/endAt + refine), while the revenue family
// uses withDateRange (float bounds, period, compare).

// analyticsSchemaOpts is the shared shape of the analyticsSchema routes.
func analyticsSchemaOpts() analyticsQueryOpts {
	return analyticsQueryOpts{Mode: modeAnalytics}
}

// handlePerformanceStats ports GET /performance/stats.
func (s *Server) handlePerformanceStats(w http.ResponseWriter, r *http.Request) {
	opts := analyticsSchemaOpts()
	f, _, ok := s.analyticsEndpoint(w, r, opts, s.sectionAccess("performance"))
	if !ok {
		return
	}
	summary, err := s.Store.PerformanceStats(ctxOf(r), chi.URLParam(r, "websiteId"), f, "")
	if err != nil {
		log.Printf("performance stats: %v", err)
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, summary)
}

// handlePerformanceChart ports GET /performance/chart.
func (s *Server) handlePerformanceChart(w http.ResponseWriter, r *http.Request) {
	opts := analyticsSchemaOpts()
	opts.NeedMetricEnum = true
	opts.MetricChoices = []string{"lcp", "inp", "cls", "fcp", "ttfb"}
	f, p, ok := s.analyticsEndpoint(w, r, opts, s.sectionAccess("performance"))
	if !ok {
		return
	}
	chart, err := s.Store.PerformanceChart(ctxOf(r), chi.URLParam(r, "websiteId"), f, p.MetricNamed)
	if err != nil {
		log.Printf("performance chart: %v", err)
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, map[string]any{"chart": chart})
}

// handlePerformanceMetrics ports GET /performance/metrics.
func (s *Server) handlePerformanceMetrics(w http.ResponseWriter, r *http.Request) {
	opts := analyticsSchemaOpts()
	opts.NeedMetricEnum = true
	opts.MetricChoices = []string{"lcp", "inp", "cls", "fcp", "ttfb"}
	opts.NeedPerfType = true
	opts.NeedBoundedLimit = true
	q := r.URL.Query()
	t := newErrorTree()
	if !validatePerfMetricsOptions(t, q) {
		writeTree(w, t)
		return
	}
	f, p, ok := s.analyticsEndpoint(w, r, opts, s.sectionAccess("performance"))
	if !ok {
		return
	}
	columns := map[string]string{"path": "url_path", "title": "page_title",
		"device": "device", "browser": "browser"}
	column := columns[p.PerfType]
	limit := 500
	if p.BoundedLimit != nil {
		limit = *p.BoundedLimit
	} else if p.PerfType == "device" {
		limit = -1 // no LIMIT clause
	}
	rows, err := s.Store.PerformanceMetrics(ctxOf(r), chi.URLParam(r, "websiteId"), f,
		p.MetricNamed, column, limit)
	if err != nil {
		log.Printf("performance metrics: %v", err)
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, rows)
}

// validatePerfMetricsOptions validates `type` (required enum) and `limit`
// (int 1..500) for /performance/metrics.
func validatePerfMetricsOptions(t errorTree, q url.Values) bool {
	requiredEnumQuery(t, q, "type", []string{"path", "title", "device", "browser"})
	if v, ok := coerceIntParam(t, q, "limit"); ok && v != nil {
		if *v < 1 {
			t.child("limit").Add("Too small: expected number to be >=1")
		} else if *v > 500 {
			t.child("limit").Add("Too big: expected number to be <=500")
		}
	}
	return t.Empty()
}

// handleUTMMetrics ports GET /utm/metrics.
func (s *Server) handleUTMMetrics(w http.ResponseWriter, r *http.Request) {
	opts := analyticsSchemaOpts()
	q := r.URL.Query()
	t := newErrorTree()
	utmType := requiredEnumQuery(t, q, "type",
		[]string{"utm_source", "utm_medium", "utm_campaign", "utm_term", "utm_content"})
	if !t.Empty() {
		writeTree(w, t)
		return
	}
	f, _, ok := s.analyticsEndpoint(w, r, opts, s.sectionAccess("utm"))
	if !ok {
		return
	}
	rows, err := s.Store.UTMMetrics(ctxOf(r), chi.URLParam(r, "websiteId"), f, utmType)
	if err != nil {
		log.Printf("utm metrics: %v", err)
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, rows)
}

// handleAttribution ports GET /attribution.
func (s *Server) handleAttribution(w http.ResponseWriter, r *http.Request) {
	opts := analyticsSchemaOpts()
	q := r.URL.Query()
	t := newErrorTree()
	model := requiredEnumQuery(t, q, "model", []string{"first-click", "last-click"})
	attributionType := requiredEnumQuery(t, q, "type", []string{"path", "event"})
	step := optionalString(t, q, "step", 0)
	if _, present := firstValueOf(q, "step"); !present {
		t.child("step").Add("Invalid input: expected string, received undefined")
	}
	optionalString(t, q, "currency", 0)
	if !t.Empty() {
		writeTree(w, t)
		return
	}
	f, _, ok := s.analyticsEndpoint(w, r, opts, s.sectionAccess("attribution"))
	if !ok {
		return
	}
	data, err := s.Store.Attribution(ctxOf(r), chi.URLParam(r, "websiteId"), f, model,
		attributionType, step)
	if err != nil {
		log.Printf("attribution: %v", err)
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, data)
}

// handleBreakdown ports GET /breakdown.
func (s *Server) handleBreakdown(w http.ResponseWriter, r *http.Request) {
	opts := analyticsSchemaOpts()
	fields, okFields := parseBreakdownFields(w, r)
	if !okFields {
		return
	}
	f, _, ok := s.analyticsEndpoint(w, r, opts, s.sectionAccess("breakdown"))
	if !ok {
		return
	}
	rows, err := s.Store.Breakdown(ctxOf(r), chi.URLParam(r, "websiteId"), f, fields)
	if errors.Is(err, queries.ErrEmptyFields) {
		writeEmptyServerError(w)
		return
	}
	if err != nil {
		log.Printf("breakdown: %v", err)
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, rows)
}

// breakdownFields mirrors fieldsParam.
var breakdownFields = []string{
	"path", "referrer", "title", "query", "os", "browser", "device", "country",
	"region", "city", "tag", "hostname", "distinctId", "language", "event",
	"utmSource", "utmMedium", "utmCampaign", "utmContent", "utmTerm",
}

// parseBreakdownFields decodes the `fields` JSON query parameter.
func parseBreakdownFields(w http.ResponseWriter, r *http.Request) ([]string, bool) {
	q := r.URL.Query()
	t := newErrorTree()
	raw, present := firstValueOf(q, "fields")
	if !present {
		t.child("fields").Add("Invalid input: expected string, received undefined")
		writeTree(w, t)
		return nil, false
	}
	var decoded []any
	if err := json.Unmarshal([]byte(raw), &decoded); err != nil {
		t.child("fields").Add("Invalid JSON query parameter")
		writeTree(w, t)
		return nil, false
	}
	fields := make([]string, 0, len(decoded))
	// zod reports per-item errors under properties.fields.items[i].
	fieldsNode := t.child("fields")
	for range decoded {
		fieldsNode.ErrTree.Items = append(fieldsNode.ErrTree.Items, ingest.NewErrTree())
	}
	for i, item := range decoded {
		items := errorTree{fieldsNode.ErrTree.Items[i]}
		name, ok := item.(string)
		if !ok {
			items.Add("Invalid input: expected string, received " + jsTypeNameOf(item))
			continue
		}
		valid := false
		for _, allowed := range breakdownFields {
			if name == allowed {
				valid = true
				break
			}
		}
		if !valid {
			items.Add("Invalid option: expected one of " + quotedChoices(breakdownFields))
			continue
		}
		fields = append(fields, name)
	}
	if !t.Empty() {
		writeTree(w, t)
		return nil, false
	}
	return fields, true
}

// handleRetention ports GET /retention.
func (s *Server) handleRetention(w http.ResponseWriter, r *http.Request) {
	f, _, ok := s.analyticsEndpoint(w, r, analyticsSchemaOpts(), s.sectionAccess("retention"))
	if !ok {
		return
	}
	rows, err := s.Store.Retention(ctxOf(r), chi.URLParam(r, "websiteId"), f)
	if err != nil {
		log.Printf("retention: %v", err)
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, rows)
}

// handleJourneys ports GET /journeys.
func (s *Server) handleJourneys(w http.ResponseWriter, r *http.Request) {
	opts := analyticsSchemaOpts()
	q := r.URL.Query()
	t := newErrorTree()
	steps := 0
	if v, ok := coerceIntParam(t, q, "steps"); ok && v != nil {
		if *v < 2 {
			t.child("steps").Add("Too small: expected number to be >=2")
		} else if *v > 7 {
			t.child("steps").Add("Too big: expected number to be <=7")
		} else {
			steps = int(*v)
		}
	} else {
		t.child("steps").Add("Invalid input: expected number, received undefined")
	}
	startStep := optionalString(t, q, "startStep", 0)
	endStep := optionalString(t, q, "endStep", 0)
	if !t.Empty() {
		writeTree(w, t)
		return
	}
	f, _, ok := s.analyticsEndpoint(w, r, opts, s.sectionAccess("journeys"))
	if !ok {
		return
	}
	rows, err := s.Store.Journey(ctxOf(r), chi.URLParam(r, "websiteId"), f, steps, startStep, endStep)
	if err != nil {
		log.Printf("journeys: %v", err)
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, rows)
}

// revenueOpts is withDateRange({currency, ...filterParams}).
func revenueOpts() analyticsQueryOpts {
	return analyticsQueryOpts{Mode: modeDateRange, Required: true}
}

// requireCurrency validates the mandatory `currency` string.
func requireCurrency(t errorTree, q url.Values) string {
	v, present := firstValueOf(q, "currency")
	if !present {
		t.child("currency").Add("Invalid input: expected string, received undefined")
		return ""
	}
	return v
}

// handleRevenueChart ports GET /revenue/chart.
func (s *Server) handleRevenueChart(w http.ResponseWriter, r *http.Request) {
	opts := revenueOpts()
	q := r.URL.Query()
	t := newErrorTree()
	currency := requireCurrency(t, q)
	if !t.Empty() {
		writeTree(w, t)
		return
	}
	f, _, ok := s.analyticsEndpoint(w, r, opts, s.sectionAccess("revenue"))
	if !ok {
		return
	}
	chart, err := s.Store.RevenueChart(ctxOf(r), chi.URLParam(r, "websiteId"), f, currency)
	if err != nil {
		log.Printf("revenue chart: %v", err)
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, map[string]any{"chart": chart})
}

// handleRevenueMetrics ports GET /revenue/metrics.
func (s *Server) handleRevenueMetrics(w http.ResponseWriter, r *http.Request) {
	opts := revenueOpts()
	q := r.URL.Query()
	t := newErrorTree()
	currency := requireCurrency(t, q)
	metricType := requiredEnumQuery(t, q, "type",
		[]string{"country", "region", "referrer", "channel"})
	if !t.Empty() {
		writeTree(w, t)
		return
	}
	f, _, ok := s.analyticsEndpoint(w, r, opts, s.sectionAccess("revenue"))
	if !ok {
		return
	}
	rows, err := s.Store.RevenueMetrics(ctxOf(r), chi.URLParam(r, "websiteId"), f, currency, metricType)
	if err != nil {
		log.Printf("revenue metrics: %v", err)
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, rows)
}

// handleRevenueSessions ports GET /revenue/sessions (rows permission).
func (s *Server) handleRevenueSessions(w http.ResponseWriter, r *http.Request) {
	opts := revenueOpts()
	opts.NeedPaging = true
	opts.NeedSearch = true
	q := r.URL.Query()
	t := newErrorTree()
	currency := requireCurrency(t, q)
	if !t.Empty() {
		writeTree(w, t)
		return
	}
	f, p, ok := s.analyticsEndpoint(w, r, opts, s.sectionRowsAccess("revenue"))
	if !ok {
		return
	}
	page, err := s.Store.RevenueSessions(ctxOf(r), chi.URLParam(r, "websiteId"), f, currency,
		listOptionsFor(p))
	if err != nil {
		log.Printf("revenue sessions: %v", err)
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, page)
}

// handleRevenueStats ports GET /revenue/stats (always includes a comparison).
func (s *Server) handleRevenueStats(w http.ResponseWriter, r *http.Request) {
	opts := revenueOpts()
	q := r.URL.Query()
	t := newErrorTree()
	currency := requireCurrency(t, q)
	if !t.Empty() {
		writeTree(w, t)
		return
	}
	f, _, ok := s.analyticsEndpoint(w, r, opts, s.sectionAccess("revenue"))
	if !ok {
		return
	}
	websiteID := chi.URLParam(r, "websiteId")
	stats, err := s.Store.RevenueStats(ctxOf(r), websiteID, f, currency)
	if err != nil {
		log.Printf("revenue stats: %v", err)
		httpx.ServerError(w, "")
		return
	}
	now := time.Now()
	_, cmpStart, cmpEnd, _ := queries.CompareDate(orDefault(f.Compare, "prev"),
		f.StartDate.(time.Time), f.EndDate.(time.Time), &now)
	cf := f
	cf.StartDate, cf.EndDate = cmpStart, cmpEnd
	comparison, err := s.Store.RevenueStats(ctxOf(r), websiteID, cf, currency)
	if err != nil {
		log.Printf("revenue stats comparison: %v", err)
		httpx.ServerError(w, "")
		return
	}
	stats["comparison"] = comparison
	httpx.WriteJSON(w, 200, stats)
}

var _ = strings.TrimSpace

// handleHeatmaps ports GET /api/websites/{id}/heatmaps (heatmapQuerySchema:
// analyticsParams plus urlPath/mode, bearer only).
func (s *Server) handleHeatmaps(w http.ResponseWriter, r *http.Request) {
	opts := analyticsSchemaOpts()
	q := r.URL.Query()
	t := newErrorTree()
	urlPath := optionalString(t, q, "urlPath", 500)
	mode := optionalEnum(t, q, "mode", []string{"click", "scroll"})
	if !t.Empty() {
		writeTree(w, t)
		return
	}
	access := func(rc *requestContext, websiteID string) (bool, error) {
		return s.checker().CanViewAuthenticatedWebsite(rc.Ctx, rc.Auth, websiteID)
	}
	f, _, ok := s.analyticsEndpoint(w, r, opts, access)
	if !ok {
		return
	}
	data, err := s.Store.Heatmap(ctxOf(r), chi.URLParam(r, "websiteId"), f, urlPath, mode)
	if err != nil {
		log.Printf("heatmaps: %v", err)
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, data)
}
