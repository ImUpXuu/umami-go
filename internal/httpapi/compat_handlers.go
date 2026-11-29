package httpapi

import (
	"encoding/json"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/umami-go/umami/internal/httpx"
	"github.com/umami-go/umami/internal/queries"
)

// Compat report API, ported from src/app/(compat)/compat/api/reports/**.
//
// The legacy shape is POST /api/reports/{type} with
//   {websiteId, type, filters:{startAt,endAt,timezone,unit,...}, parameters:{startDate,endDate,...}}
// The per-type handlers map that onto the same query functions the new-style GET
// endpoints use, so results are identical field for field.

// compatFilters converts the JSON `filters` object into query values and runs
// getQueryFilters over it (including the resetAt clamp).
func (s *Server) compatFilters(r *http.Request, websiteID string, filters map[string]any) (queries.Filters, bool) {
	values := url.Values{}
	for key, raw := range filters {
		switch v := raw.(type) {
		case string:
			values.Set(key, v)
		case float64:
			values.Set(key, strconv.FormatFloat(v, 'f', -1, 64))
		case bool:
			values.Set(key, strconv.FormatBool(v))
		}
	}
	p, t := validateAnalyticsQuery(values, analyticsQueryOpts{Mode: modeDateRange, Required: false})
	if !t.Empty() {
		return queries.Filters{}, false
	}
	f, err := s.buildFilters(r.Context(), p, values, websiteID)
	if err != nil {
		return queries.Filters{}, false
	}
	return f, true
}

// compatParameters reads a JSON `parameters` object as numbers/strings.
func compatParameters(body map[string]any) map[string]any {
	params, _ := body["parameters"].(map[string]any)
	if params == nil {
		return map[string]any{}
	}
	return params
}

// compatDate applies setWebsiteDate()'s resetAt clamp to parameters.startDate.
func (s *Server) compatDate(r *http.Request, websiteID string, params map[string]any) time.Time {
	raw, _ := params["startDate"].(string)
	start, ok := parseJSDate(strings.TrimSpace(raw))
	if !ok {
		return time.Time{}
	}
	if website, err := s.Store.GetWebsite(r.Context(), websiteID); err == nil && website != nil {
		if website.ResetAt != nil && website.ResetAt.T.After(start) {
			start = website.ResetAt.T
		}
	}
	return start
}

// compatNumber reads a numeric parameter, defaulting to 0.
func compatNumber(params map[string]any, key string) float64 {
	if v, ok := params[key].(float64); ok {
		return v
	}
	return 0
}

// compatString reads a string parameter.
func compatString(params map[string]any, key string) string {
	if v, ok := params[key].(string); ok {
		return v
	}
	return ""
}

// handleCompatReportFor binds the run handler to one report type.
func (s *Server) handleCompatReportFor(reportType string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s.compatReport(w, r, reportType)
	}
}

// compatReport runs the legacy POST /api/reports/{type}.
func (s *Server) compatReport(w http.ResponseWriter, r *http.Request, reportType string) {
	body := httpx.ReadJSONBody(r)
	if body == nil {
		body = map[string]any{}
	}
	t := newErrorTree()
	if !compatRunValidator(t, reportType, body) {
		writeTree(w, t)
		return
	}
	rc, ok := s.withAuth(w, r, false)
	if !ok {
		return
	}
	websiteID, _ := body["websiteId"].(string)
	section := queries.ReportSection(reportType)
	var allowed bool
	var err error
	if section != "" {
		allowed, err = s.checker().CanViewWebsiteSection(r.Context(), rc.Auth, websiteID, section)
	} else {
		allowed, err = s.checker().CanViewAuthenticatedWebsite(r.Context(), rc.Auth, websiteID)
	}
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if !allowed {
		httpx.Unauthorized(w, nil)
		return
	}
	filtersRaw, _ := body["filters"].(map[string]any)
	filters, ok := s.compatFilters(r, websiteID, filtersRaw)
	if !ok {
		writeEmptyServerError(w)
		return
	}
	params := compatParameters(body)
	// The type functions destructure startDate/endDate from `parameters`, so the
	// parameters dates (already clamped by setWebsiteDate) win over `filters`.
	if start := s.compatDate(r, websiteID, params); !start.IsZero() {
		filters.StartDate = start
	}
	if raw, ok := params["endDate"].(string); ok {
		if end, valid := parseJSDate(strings.TrimSpace(raw)); valid {
			filters.EndDate = end
		}
	}
	if tz := compatString(params, "timezone"); tz != "" {
		filters.Timezone = queries.NormalizeTimezone(tz)
	}
	if unit := compatString(params, "unit"); unit != "" {
		filters.Unit = unit
	}

	switch reportType {
	case "attribution":
		data, err := s.Store.Attribution(r.Context(), websiteID, filters,
			compatString(params, "model"), compatString(params, "type"), compatString(params, "step"))
		s.writeCompatResult(w, "attribution", data, err)
	case "breakdown":
		fields, ok := compatFieldList(params["fields"])
		if !ok {
			httpx.BadRequest(w, nil)
			return
		}
		data, err := s.Store.Breakdown(r.Context(), websiteID, filters, fields)
		s.writeCompatResult(w, "breakdown", data, err)
	case "retention":
		data, err := s.Store.Retention(r.Context(), websiteID, filters)
		s.writeCompatResult(w, "retention", data, err)
	case "journey":
		steps := int(compatNumber(params, "steps"))
		data, err := s.Store.Journey(r.Context(), websiteID, filters, steps,
			compatString(params, "startStep"), compatString(params, "endStep"))
		s.writeCompatResult(w, "journey", data, err)
	case "funnel":
		funnel, ok := compatFunnel(params)
		if !ok {
			httpx.BadRequest(w, nil)
			return
		}
		data, err := s.Store.Funnel(r.Context(), websiteID, funnel, filters)
		s.writeCompatResult(w, "funnel", data, err)
	case "goal":
		data, err := s.Store.Goal(r.Context(), websiteID, queries.GoalParameters{
			Type: compatString(params, "type"), Value: compatString(params, "value")}, filters)
		s.writeCompatResult(w, "goal", data, err)
	case "performance":
		s.compatPerformance(w, r, websiteID, filters, params)
	case "revenue":
		s.compatRevenue(w, r, websiteID, filters, params)
	case "utm":
		s.compatUTM(w, r, websiteID, filters)
	case "heatmap":
		data, err := s.Store.Heatmap(r.Context(), websiteID, filters,
			compatString(params, "urlPath"), compatString(params, "mode"))
		s.writeCompatResult(w, "heatmap", data, err)
	default:
		httpx.NotFound(w, nil)
	}
}

// writeCompatResult is the shared tail.
func (s *Server) writeCompatResult(w http.ResponseWriter, label string, data any, err error) {
	if err != nil {
		log.Printf("compat %s: %v", label, err)
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, data)
}

// compatFieldList converts a JSON array into the breakdown field list.
func compatFieldList(raw any) ([]string, bool) {
	arr, ok := raw.([]any)
	if !ok {
		return nil, false
	}
	out := make([]string, 0, len(arr))
	for _, item := range arr {
		name, ok := item.(string)
		if !ok {
			return nil, false
		}
		out = append(out, name)
	}
	return out, true
}

// compatFunnel converts the stored funnel parameters.
func compatFunnel(params map[string]any) (queries.FunnelParameters, bool) {
	out := queries.FunnelParameters{Window: int(compatNumber(params, "window"))}
	steps, ok := params["steps"].([]any)
	if !ok {
		return out, false
	}
	for _, raw := range steps {
		step, ok := raw.(map[string]any)
		if !ok {
			return out, false
		}
		entry := queries.FunnelStep{Type: compatString(step, "type"), Value: compatString(step, "value")}
		if rawFilters, ok := step["filters"].([]any); ok {
			for _, rf := range rawFilters {
				fm, ok := rf.(map[string]any)
				if !ok {
					continue
				}
				entry.Filters = append(entry.Filters, queries.FunnelStepFilter{
					Property: compatString(fm, "property"),
					Operator: compatString(fm, "operator"),
					Value:    compatString(fm, "value"),
				})
			}
		}
		out.Steps = append(out.Steps, entry)
	}
	return out, true
}

// compatPerformance mirrors the compat performance route: chart + summary + the
// four metric tables.
func (s *Server) compatPerformance(w http.ResponseWriter, r *http.Request, websiteID string, f queries.Filters, params map[string]any) {
	metric := compatString(params, "metric")
	chart, err := s.Store.PerformanceChart(r.Context(), websiteID, f, metric)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	summary, err := s.Store.PerformanceStats(r.Context(), websiteID, f, metric)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	pages, err := s.Store.PerformanceMetrics(r.Context(), websiteID, f, metric, "url_path", 500)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	titles, err := s.Store.PerformanceMetrics(r.Context(), websiteID, f, metric, "page_title", 500)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	devices, err := s.Store.PerformanceMetrics(r.Context(), websiteID, f, metric, "device", -1)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	browsers, err := s.Store.PerformanceMetrics(r.Context(), websiteID, f, metric, "browser", 500)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, map[string]any{
		"chart": chart, "summary": summary, "pages": pages, "pageTitles": titles,
		"devices": devices, "browsers": browsers,
	})
}

// compatRevenue mirrors the compat revenue route.
func (s *Server) compatRevenue(w http.ResponseWriter, r *http.Request, websiteID string, f queries.Filters, params map[string]any) {
	currency := compatString(params, "currency")
	chart, err := s.Store.RevenueChart(r.Context(), websiteID, f, currency)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	stats, err := s.Store.RevenueStats(r.Context(), websiteID, f, currency)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	now := time.Now()
	_, cmpStart, cmpEnd, _ := queries.CompareDate(orDefault(f.Compare, "prev"),
		f.StartDate.(time.Time), f.EndDate.(time.Time), &now)
	cf := f
	cf.StartDate, cf.EndDate = cmpStart, cmpEnd
	comparison, err := s.Store.RevenueStats(r.Context(), websiteID, cf, currency)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	stats["comparison"] = comparison
	country, err := s.Store.RevenueMetrics(r.Context(), websiteID, f, currency, "country")
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	region, err := s.Store.RevenueMetrics(r.Context(), websiteID, f, currency, "region")
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	referrer, err := s.Store.RevenueMetrics(r.Context(), websiteID, f, currency, "referrer")
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	channel, err := s.Store.RevenueMetrics(r.Context(), websiteID, f, currency, "channel")
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, map[string]any{
		"chart": chart, "total": stats, "country": country, "region": region,
		"referrer": referrer, "channel": channel,
	})
}

// utmReportParams mirrors UTM_PARAMS.
var utmReportParams = []string{"utm_campaign", "utm_content", "utm_medium", "utm_source", "utm_term"}

// compatUTM mirrors the compat UTM route: one list per utm_* column.
func (s *Server) compatUTM(w http.ResponseWriter, r *http.Request, websiteID string, f queries.Filters) {
	out := map[string]any{}
	for _, column := range utmReportParams {
		rows, err := s.Store.UTMMetrics(r.Context(), websiteID, f, column)
		if err != nil {
			httpx.ServerError(w, "")
			return
		}
		out[column] = rows
	}
	httpx.WriteJSON(w, 200, out)
}

// handleCompatReportList ports GET /api/reports.
func (s *Server) handleCompatReportList(w http.ResponseWriter, r *http.Request) {
	rc, ok := s.withAuth(w, r, false)
	if !ok {
		return
	}
	q := r.URL.Query()
	t := newErrorTree()
	websiteID := ""
	if _, present := firstValueOf(q, "websiteId"); !present {
		t.child("websiteId").Add("Invalid UUID")
	} else {
		websiteID, _ = firstValueOf(q, "websiteId")
		if !isZodUUIDString(websiteID) {
			t.child("websiteId").Add("Invalid UUID")
		}
	}
	reportType := optionalEnum(t, q, "type", reportTypes)
	page := positiveInt(t, q, "page")
	pageSize := positiveInt(t, q, "pageSize")
	if !t.Empty() {
		writeTree(w, t)
		return
	}
	section := queries.ReportSection(reportType)
	var allowed bool
	var err error
	if section != "" {
		allowed, err = s.checker().CanViewWebsiteSection(r.Context(), rc.Auth, websiteID, section)
	} else {
		allowed, err = s.checker().CanViewAuthenticatedWebsite(r.Context(), rc.Auth, websiteID)
	}
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if !allowed {
		httpx.Unauthorized(w, nil)
		return
	}
	opt := queries.ListOptions{Page: 1, PageSize: 20}
	if page > 0 {
		opt.Page = page
	}
	if pageSize > 0 {
		opt.PageSize = pageSize
	}
	rows, err := s.Store.ReportList(r.Context(), websiteID, reportType, opt)
	if err != nil {
		log.Printf("compat report list: %v", err)
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, rows)
}

// handleWebsiteReportsCompat ports GET /api/websites/{websiteId}/reports
// (rewritten to the compat tree): types are optional, no deletedAt filter, and
// share tokens are rejected.
func (s *Server) handleWebsiteReportsCompat(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	t := newErrorTree()
	reportType := optionalEnum(t, q, "type", reportTypes)
	page := positiveInt(t, q, "page")
	pageSize := positiveInt(t, q, "pageSize")
	search := optionalString(t, q, "search", 0)
	if !t.Empty() {
		writeTree(w, t)
		return
	}
	rc, ok := s.withAuth(w, r, false)
	if !ok {
		return
	}
	websiteID := chi.URLParam(r, "websiteId")
	allowed, err := s.checker().CanViewAuthenticatedWebsite(r.Context(), rc.Auth, websiteID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if !allowed {
		httpx.Unauthorized(w, nil)
		return
	}
	opt := queries.ListOptions{Page: 1, PageSize: 20, Search: search}
	if page > 0 {
		opt.Page = page
	}
	if pageSize > 0 {
		opt.PageSize = pageSize
	}
	rows, err := s.Store.ReportList(r.Context(), websiteID, reportType, opt)
	if err != nil {
		log.Printf("website reports: %v", err)
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, rows)
}

// reportTypes mirrors reportTypeParam.
var reportTypes = []string{"attribution", "breakdown", "funnel", "goal", "heatmap",
	"journey", "performance", "retention", "revenue", "utm"}

// handleCompatGetReport ports GET /api/reports/{reportId}.
func (s *Server) handleCompatGetReport(w http.ResponseWriter, r *http.Request) {
	rc, ok := s.withAuth(w, r, false)
	if !ok {
		return
	}
	report, err := s.Store.GetReport(r.Context(), chi.URLParam(r, "reportId"))
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if report == nil {
		httpx.NotFound(w, nil)
		return
	}
	allowed, err := s.checker().CanViewReport(r.Context(), rc.Auth, report.Type,
		report.WebsiteID, report.UserID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if !allowed {
		httpx.Unauthorized(w, nil)
		return
	}
	httpx.WriteJSON(w, 200, report)
}

// handleCompatCreateReport ports POST /api/reports (reportSchema).
func (s *Server) handleCompatCreateReport(w http.ResponseWriter, r *http.Request) {
	body := httpx.ReadJSONBody(r)
	if body == nil {
		body = map[string]any{}
	}
	rc, ok := s.withAuth(w, r, false)
	if !ok {
		return
	}
	websiteID, _ := body["websiteId"].(string)
	name := compatString(body, "name")
	description := compatString(body, "description")
	reportType := compatString(body, "type")
	t := newErrorTree()
	if !isZodUUIDString(websiteID) {
		t.child("websiteId").Add("Invalid UUID")
	}
	if reportType == "" {
		t.child("type").Add("Invalid option: expected one of " + quotedChoices(reportTypes))
	} else if !containsString(reportTypes, reportType) {
		t.child("type").Add("Invalid input: expected " + reportType)
	}
	if _, present := body["name"]; !present || body["name"] == nil {
		t.child("name").Add("Invalid input: expected string, received undefined")
	} else if len([]rune(name)) > 200 {
		t.child("name").Add("Too big: expected string to have <=200 characters")
	}
	if v, present := body["description"]; present && v != nil {
		if str, ok := v.(string); ok {
			if len([]rune(str)) > 500 {
				t.child("description").Add("Too big: expected string to have <=500 characters")
			}
		} else {
			t.child("description").Add("Invalid input: expected string, received " + jsTypeNameOf(v))
		}
	}
	if v, present := body["parameters"]; !present || v == nil {
		t.child("parameters").Add("Invalid input: expected object, received undefined")
	} else if _, ok := v.(map[string]any); !ok {
		t.child("parameters").Add("Invalid input: expected object, received " + jsTypeNameOf(v))
	}
	if !t.Empty() {
		writeTree(w, t)
		return
	}
	allowed, err := s.checker().CanUpdateWebsite(r.Context(), rc.Auth, websiteID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if !allowed {
		httpx.Unauthorized(w, nil)
		return
	}
	params, err2 := json.Marshal(compatParameters(body))
	if err2 != nil {
		httpx.ServerError(w, "")
		return
	}
	userID := ""
	if rc.Auth != nil && rc.Auth.User != nil {
		userID = rc.Auth.User.ID
	}
	row, err := s.Store.CreateReport(r.Context(), websiteID, userID, reportType, name, description, params)
	if err != nil {
		log.Printf("compat create report: %v", err)
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, row)
}

// handleCompatUpdateReport ports POST /api/reports/{reportId} (body.websiteId is
// ignored, type is updated).
func (s *Server) handleCompatUpdateReport(w http.ResponseWriter, r *http.Request) {
	body := httpx.ReadJSONBody(r)
	if body == nil {
		body = map[string]any{}
	}
	t := newErrorTree()
	websiteID, _ := body["websiteId"].(string)
	if !isZodUUIDString(websiteID) {
		t.child("websiteId").Add("Invalid UUID")
	}
	reportType, _ := body["type"].(string)
	if reportType == "" {
		t.child("type").Add("Invalid option: expected one of " + quotedChoices(reportTypes))
	} else if !containsString(reportTypes, reportType) {
		t.child("type").Add("Invalid input: expected " + reportType)
	}
	if _, present := body["name"]; !present || body["name"] == nil {
		t.child("name").Add("Invalid input: expected string, received undefined")
	} else if len([]rune(compatString(body, "name"))) > 200 {
		t.child("name").Add("Too big: expected string to have <=200 characters")
	}
	if v, present := body["parameters"]; !present || v == nil {
		t.child("parameters").Add("Invalid input: expected object, received undefined")
	} else if _, ok := v.(map[string]any); !ok {
		t.child("parameters").Add("Invalid input: expected object, received " + jsTypeNameOf(v))
	}
	if !t.Empty() {
		writeTree(w, t)
		return
	}
	rc, ok := s.withAuth(w, r, false)
	if !ok {
		return
	}
	report, err := s.Store.GetReport(r.Context(), chi.URLParam(r, "reportId"))
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if report == nil {
		httpx.NotFound(w, nil)
		return
	}
	allowed, err := s.checker().CanUpdateReport(r.Context(), rc.Auth, report.WebsiteID, report.UserID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if !allowed {
		httpx.Unauthorized(w, nil)
		return
	}
	params, err2 := json.Marshal(compatParameters(body))
	if err2 != nil {
		httpx.ServerError(w, "")
		return
	}
	row, err := s.Store.UpdateReport(r.Context(), report.ID, compatString(body, "type"),
		compatString(body, "name"), compatString(body, "description"), params)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, row)
}

// handleCompatDeleteReport ports DELETE /api/reports/{reportId}.
func (s *Server) handleCompatDeleteReport(w http.ResponseWriter, r *http.Request) {
	rc, ok := s.withAuth(w, r, false)
	if !ok {
		return
	}
	report, err := s.Store.GetReport(r.Context(), chi.URLParam(r, "reportId"))
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if report == nil {
		httpx.NotFound(w, nil)
		return
	}
	allowed, err := s.checker().CanDeleteReport(r.Context(), rc.Auth, report.WebsiteID, report.UserID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if !allowed {
		httpx.Unauthorized(w, nil)
		return
	}
	if err := s.Store.DeleteReport(r.Context(), report.ID); err != nil {
		httpx.ServerError(w, "")
		return
	}
	httpx.OK(w)
}

// compatRunValidator validates reportResultSchema for one report type and returns
// the extracted parameters. A nil error tree means the body is valid.
func compatRunValidator(t errorTree, reportType string, body map[string]any) bool {
	bodyType, _ := body["type"].(string)
	if bodyType != reportType {
		t.ErrTree.Add("Invalid discriminator value. Expected '" + reportType + "'")
		return false
	}
	websiteID, _ := body["websiteId"].(string)
	if !isZodUUIDString(websiteID) {
		t.child("websiteId").Add("Invalid UUID")
	}
	if filters, ok := body["filters"]; !ok || filters == nil {
		t.child("filters").Add("Invalid input: expected object, received undefined")
	} else if _, ok := filters.(map[string]any); !ok {
		t.child("filters").Add("Invalid input: expected object, received " + jsTypeNameOf(filters))
	}
	rawParams, ok := body["parameters"]
	if !ok || rawParams == nil {
		t.child("parameters").Add("Invalid input: expected object, received undefined")
		return t.Empty()
	}
	params, ok := rawParams.(map[string]any)
	if !ok {
		t.child("parameters").Add("Invalid input: expected object, received " + jsTypeNameOf(rawParams))
		return t.Empty()
	}
	// Every type schema requires startDate/endDate.
	for _, key := range []string{"startDate", "endDate"} {
		v, present := params[key]
		if !present || v == nil {
			t.child("parameters").child(key).Add("Invalid input: expected date, received Date")
			continue
		}
		if s, ok := v.(string); ok {
			if _, valid := parseJSDate(strings.TrimSpace(s)); !valid {
				t.child("parameters").child(key).Add("Invalid input: expected date, received Date")
			}
		} else {
			t.child("parameters").child(key).Add("Invalid input: expected date, received Date")
		}
	}
	node := t.child("parameters")
	switch reportType {
	case "attribution":
		requiredBodyEnum(node, params, "model", []string{"first-click", "last-click"})
		requiredBodyEnum(node, params, "type", []string{"path", "event"})
		optionalBodyString(node, params, "step")
		if v, present := params["currency"]; present && v != nil {
			if _, ok := v.(string); !ok {
				node.child("currency").Add("Invalid input: expected string, received " + jsTypeNameOf(v))
			}
		}
		if v, present := params["step"]; !present || v == nil {
			node.child("step").Add("Invalid input: expected string, received undefined")
		}
	case "breakdown":
		raw, present := params["fields"]
		if !present || raw == nil {
			node.child("fields").Add("Invalid input: expected array, received undefined")
			break
		}
		arr, ok := raw.([]any)
		if !ok {
			node.child("fields").Add("Invalid input: expected array, received " + jsTypeNameOf(raw))
			break
		}
		for _, item := range arr {
			name, ok := item.(string)
			if !ok {
				node.child("fields").Add("Invalid option: expected one of " + quotedChoices(breakdownFields))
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
				node.child("fields").Add("Invalid option: expected one of " + quotedChoices(breakdownFields))
			}
		}
	case "funnel":
		validateFunnelParameters(node, params)
	case "goal":
		validateGoalParameters(node, params)
	case "journey":
		if v, ok := params["steps"].(float64); ok {
			if v < 2 {
				node.child("steps").Add("Too small: expected number to be >=2")
			} else if v > 7 {
				node.child("steps").Add("Too big: expected number to be <=7")
			}
		} else if _, present := params["steps"]; !present || params["steps"] == nil {
			node.child("steps").Add("Invalid input: expected number, received undefined")
		}
		for _, key := range []string{"startStep", "endStep"} {
			if v, present := params[key]; present && v != nil {
				if _, ok := v.(string); !ok {
					node.child(key).Add("Invalid input: expected string, received " + jsTypeNameOf(v))
				}
			}
		}
	case "performance":
		if v, present := params["metric"]; present && v != nil {
			if s, ok := v.(string); !ok || !containsString([]string{"lcp", "inp", "cls", "fcp", "ttfb"}, s) {
				node.child("metric").Add("Invalid option: expected one of " + quotedChoices([]string{"lcp", "inp", "cls", "fcp", "ttfb"}))
			}
		}
		if v, present := params["unit"]; present && v != nil {
			if s, ok := v.(string); !ok || !containsString([]string{"year", "month", "hour", "day", "minute"}, s) {
				node.child("unit").Add("Invalid unit")
			}
		}
	case "revenue":
		if v, present := params["currency"]; !present || v == nil {
			node.child("currency").Add("Invalid input: expected string, received undefined")
		} else if _, ok := v.(string); !ok {
			node.child("currency").Add("Invalid input: expected string, received " + jsTypeNameOf(v))
		}
		if v, present := params["compare"]; present && v != nil {
			if s, ok := v.(string); !ok || !containsString([]string{"prev", "yoy"}, s) {
				node.child("compare").Add("Invalid option: expected one of " + quotedChoices([]string{"prev", "yoy"}))
			}
		}
	case "heatmap":
		if v, present := params["mode"]; present && v != nil {
			if s, ok := v.(string); !ok || !containsString([]string{"click", "scroll"}, s) {
				node.child("mode").Add("Invalid option: expected one of " + quotedChoices([]string{"click", "scroll"}))
			}
		}
	}
	return t.Empty()
}

func containsString(values []string, v string) bool {
	for _, item := range values {
		if item == v {
			return true
		}
	}
	return false
}
