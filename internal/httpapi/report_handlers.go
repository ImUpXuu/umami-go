package httpapi

import (
	"encoding/json"
	"log"
	"net/http"
	"net/url"

	"github.com/go-chi/chi/v5"

	"github.com/umami-go/umami/internal/httpx"
	"github.com/umami-go/umami/internal/queries"
)

// Funnel / goal create+read+update+delete and the stats routes, ported from
//   src/app/api/websites/[websiteId]/{funnels,goals}/**/route.ts

// handleCreateDefinition ports POST /{funnels,goals}.
func (s *Server) handleCreateDefinition(kind string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body := httpx.ReadJSONBody(r)
		if body == nil {
			body = map[string]any{}
		}
		t := newErrorTree()
		var name, description string
		var parameters []byte
		var valid bool
		if kind == "funnel" {
			name, description, parameters, valid = funnelBody(t, body)
		} else {
			name, description, parameters, valid = goalBody(t, body)
		}
		if !valid {
			writeTree(w, t)
			return
		}
		rc, ok := s.withAuth(w, r, false)
		if !ok {
			return
		}
		websiteID := chi.URLParam(r, "websiteId")
		allowed, err := s.checker().CanUpdateWebsite(r.Context(), rc.Auth, websiteID)
		if err != nil {
			httpx.ServerError(w, "")
			return
		}
		if !allowed {
			httpx.Unauthorized(w, nil)
			return
		}
		userID := ""
		if rc.Auth != nil && rc.Auth.User != nil {
			userID = rc.Auth.User.ID
		}
		row, err := s.Store.CreateReport(r.Context(), websiteID, userID, kind, name, description, parameters)
		if err != nil {
			log.Printf("create %s: %v", kind, err)
			httpx.ServerError(w, "")
			return
		}
		httpx.WriteJSON(w, 200, row)
	}
}

// reportLookup loads the report and applies the route's 404 condition: it must
// belong to the website and be of the expected type.
func (s *Server) reportLookup(w http.ResponseWriter, r *http.Request, kind string) (*queries.ReportRow, bool) {
	websiteID := chi.URLParam(r, "websiteId")
	reportID := chi.URLParam(r, kind+"Id")
	report, err := s.Store.GetReport(r.Context(), reportID)
	if err != nil {
		httpx.ServerError(w, "")
		return nil, false
	}
	if report == nil || report.WebsiteID != websiteID || report.Type != kind {
		httpx.NotFound(w, nil)
		return nil, false
	}
	return report, true
}

// handleGetDefinition ports GET /{funnels,goals}/{id}.
func (s *Server) handleGetDefinition(kind string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		rc, ok := s.withAuth(w, r, false)
		if !ok {
			return
		}
		report, ok := s.reportLookup(w, r, kind)
		if !ok {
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
}

// handleUpdateDefinition ports POST /{funnels,goals}/{id}.
func (s *Server) handleUpdateDefinition(kind string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body := httpx.ReadJSONBody(r)
		if body == nil {
			body = map[string]any{}
		}
		t := newErrorTree()
		var name, description string
		var parameters []byte
		var valid bool
		if kind == "funnel" {
			name, description, parameters, valid = funnelBody(t, body)
		} else {
			name, description, parameters, valid = goalBody(t, body)
		}
		if !valid {
			writeTree(w, t)
			return
		}
		rc, ok := s.withAuth(w, r, false)
		if !ok {
			return
		}
		report, ok := s.reportLookup(w, r, kind)
		if !ok {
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
		row, err := s.Store.UpdateReport(r.Context(), report.ID, report.Type, name, description, parameters)
		if err != nil {
			log.Printf("update %s: %v", kind, err)
			httpx.ServerError(w, "")
			return
		}
		httpx.WriteJSON(w, 200, row)
	}
}

// handleDeleteDefinition ports DELETE /{funnels,goals}/{id}.
func (s *Server) handleDeleteDefinition(kind string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		rc, ok := s.withAuth(w, r, false)
		if !ok {
			return
		}
		report, ok := s.reportLookup(w, r, kind)
		if !ok {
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
}

// savedStatsFilters validates savedStatsQuerySchema (analyticsParams plus the
// endAt >= startAt refinement) and resolves the filters under an explicit
// permission check the caller supplies.
func (s *Server) savedStatsFilters(w http.ResponseWriter, r *http.Request, access analyticsAccess) (queries.Filters, bool) {
	opts := analyticsQueryOpts{Mode: modeDateRange, Required: true}
	opts.NeedSortRefine = true
	f, _, ok := s.analyticsEndpoint(w, r, opts, access)
	return f, ok
}

// handleFunnelStats ports GET /funnels/stats.
func (s *Server) handleFunnelStats(w http.ResponseWriter, r *http.Request) {
	f, ok := s.savedStatsFilters(w, r, s.sectionAccess("funnels"))
	if !ok {
		return
	}
	params, ok := s.funnelParams(w, r)
	if !ok {
		return
	}
	data, err := s.Store.Funnel(ctxOf(r), chi.URLParam(r, "websiteId"), params, f)
	if err != nil {
		log.Printf("funnel stats: %v", err)
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, data)
}

// savedFunnelStats ports GET /funnels/{funnelId}/stats: the stored parameters
// must still parse, otherwise the route answers a bare 400.
func (s *Server) handleSavedFunnelStats(w http.ResponseWriter, r *http.Request) {
	f, ok := s.savedStatsFilters(w, r, s.sectionAccess("funnels"))
	if !ok {
		return
	}
	report, ok := s.reportLookup(w, r, "funnel")
	if !ok {
		return
	}
	rc, ok := s.withAuth(w, r, false)
	if !ok {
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
	params, valid := storedFunnelParams(report.Parameters)
	if !valid {
		httpx.BadRequest(w, nil)
		return
	}
	data, err := s.Store.Funnel(r.Context(), report.WebsiteID, params, f)
	if err != nil {
		log.Printf("saved funnel stats: %v", err)
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, data)
}

// storedFunnelParams validates a stored funnel parameters blob.
func storedFunnelParams(raw []byte) (queries.FunnelParameters, bool) {
	var body map[string]any
	if err := json.Unmarshal(raw, &body); err != nil {
		return queries.FunnelParameters{}, false
	}
	t := newErrorTree()
	cleaned := validateFunnelParameters(t, body)
	if !t.Empty() || cleaned == nil {
		return queries.FunnelParameters{}, false
	}
	var params queries.FunnelParameters
	if err := json.Unmarshal(cleaned, &params); err != nil {
		return queries.FunnelParameters{}, false
	}
	return params, true
}

// handleGoalStats ports GET /goals/stats.
func (s *Server) handleGoalStats(w http.ResponseWriter, r *http.Request) {
	f, ok := s.savedStatsFilters(w, r, s.sectionAccess("goals"))
	if !ok {
		return
	}
	params, ok := s.goalParams(w, r)
	if !ok {
		return
	}
	data, err := s.Store.Goal(ctxOf(r), chi.URLParam(r, "websiteId"), params, f)
	if err != nil {
		log.Printf("goal stats: %v", err)
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, data)
}

// handleSavedGoalStats ports GET /goals/{goalId}/stats.
func (s *Server) handleSavedGoalStats(w http.ResponseWriter, r *http.Request) {
	f, ok := s.savedStatsFilters(w, r, s.sectionAccess("goals"))
	if !ok {
		return
	}
	report, ok := s.reportLookup(w, r, "goal")
	if !ok {
		return
	}
	rc, ok := s.withAuth(w, r, false)
	if !ok {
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
	params, valid := storedGoalParams(report.Parameters)
	if !valid {
		httpx.BadRequest(w, nil)
		return
	}
	data, err := s.Store.Goal(r.Context(), report.WebsiteID, params, f)
	if err != nil {
		log.Printf("saved goal stats: %v", err)
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, data)
}

// storedGoalParams validates a stored goal parameters blob.
func storedGoalParams(raw []byte) (queries.GoalParameters, bool) {
	var body map[string]any
	if err := json.Unmarshal(raw, &body); err != nil {
		return queries.GoalParameters{}, false
	}
	t := newErrorTree()
	cleaned := validateGoalParameters(t, body)
	if !t.Empty() || cleaned == nil {
		return queries.GoalParameters{}, false
	}
	var params queries.GoalParameters
	if err := json.Unmarshal(cleaned, &params); err != nil {
		return queries.GoalParameters{}, false
	}
	return params, true
}

// funnelParams decodes window + steps from the query string.
func (s *Server) funnelParams(w http.ResponseWriter, r *http.Request) (queries.FunnelParameters, bool) {
	q := r.URL.Query()
	t := newErrorTree()
	var params queries.FunnelParameters
	if v, ok := coerceNumber(t, q, "window"); ok && v != nil {
		if *v <= 0 {
			t.child("window").Add("Too small: expected number to be >0")
		} else {
			params.Window = int(*v)
		}
	} else {
		t.child("window").Add("Invalid input: expected number, received undefined")
	}
	steps, valid := parseFunnelSteps(q, t)
	params.Steps = steps
	if !t.Empty() || !valid {
		writeTree(w, t)
		return queries.FunnelParameters{}, false
	}
	return params, true
}

// goalParams decodes type + value from the query string.
func (s *Server) goalParams(w http.ResponseWriter, r *http.Request) (queries.GoalParameters, bool) {
	q := r.URL.Query()
	t := newErrorTree()
	params := queries.GoalParameters{
		Type:  requiredEnumQuery(t, q, "type", []string{"path", "event"}),
		Value: optionalString(t, q, "value", 0),
	}
	if _, present := firstValueOf(q, "value"); !present {
		t.child("value").Add("Invalid input: expected string, received undefined")
	}
	if !t.Empty() {
		writeTree(w, t)
		return queries.GoalParameters{}, false
	}
	return params, true
}

// requiredEnumQuery is requiredEnum for the query string.
func requiredEnumQuery(t errorTree, q url.Values, key string, values []string) string {
	v, present := firstValueOf(q, key)
	if !present {
		t.child(key).Add("Invalid option: expected one of " + quotedChoices(values))
		return ""
	}
	for _, allowed := range values {
		if v == allowed {
			return v
		}
	}
	t.child(key).Add("Invalid option: expected one of " + quotedChoices(values))
	return ""
}

// parseFunnelSteps decodes `steps` (jsonQuery(funnelParametersSchema.shape.steps)).
func parseFunnelSteps(q url.Values, t errorTree) ([]queries.FunnelStep, bool) {
	raw, present := firstValueOf(q, "steps")
	if !present {
		t.child("steps").Add("Invalid input: expected array, received undefined")
		return nil, false
	}
	var decoded []any
	if err := json.Unmarshal([]byte(raw), &decoded); err != nil {
		t.child("steps").Add("Invalid JSON query parameter")
		return nil, false
	}
	node := t.child("steps")
	switch {
	case len(decoded) < 2:
		node.Add("Too small: expected array to have >=2 items")
		return nil, false
	case len(decoded) > 8:
		node.Add("Too big: expected array to have <=8 items")
		return nil, false
	}
	steps := make([]queries.FunnelStep, 0, len(decoded))
	for _, item := range decoded {
		itemNode := node.child("items")
		m, ok := item.(map[string]any)
		if !ok {
			itemNode.Add("Invalid input: expected object, received " + jsTypeNameOf(item))
			continue
		}
		step := queries.FunnelStep{
			Type:  requiredBodyEnum(itemNode, m, "type", []string{"path", "event"}),
			Value: optionalBodyString(itemNode, m, "value"),
		}
		if rawFilters, present := m["filters"]; present && rawFilters != nil {
			if arr, ok := rawFilters.([]any); ok {
				for _, f := range arr {
					fn := itemNode.child("filters").child("items")
					fm, ok := f.(map[string]any)
					if !ok {
						fn.Add("Invalid input: expected object, received " + jsTypeNameOf(f))
						continue
					}
					step.Filters = append(step.Filters, queries.FunnelStepFilter{
						Property: optionalBodyString(fn, fm, "property"),
						Operator: requiredBodyEnum(fn, fm, "operator",
							[]string{"eq", "neq", "c", "dnc"}),
						Value: optionalBodyString(fn, fm, "value"),
					})
				}
			}
		}
		steps = append(steps, step)
	}
	return steps, t.Empty()
}

// optionalBodyString reads a required z.string() field from a body object.
func optionalBodyString(t errorTree, body map[string]any, key string) string {
	v, present := body[key]
	if !present || v == nil {
		t.child(key).Add("Invalid input: expected string, received undefined")
		return ""
	}
	s, ok := v.(string)
	if !ok {
		t.child(key).Add("Invalid input: expected string, received " + jsTypeNameOf(v))
		return ""
	}
	return s
}

// validateGoalParameters mirrors goalParametersSchema.
func validateGoalParameters(t errorTree, obj map[string]any) []byte {
	out := map[string]any{
		"type":  requiredBodyEnum(t, obj, "type", []string{"path", "event"}),
		"value": optionalBodyString(t, obj, "value"),
	}
	if out["type"] == "" {
		return nil
	}
	encoded, err := json.Marshal(out)
	if err != nil {
		return nil
	}
	return encoded
}
