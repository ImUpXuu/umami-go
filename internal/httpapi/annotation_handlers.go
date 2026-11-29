package httpapi

import (
	"encoding/json"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/umami-go/umami/internal/httpx"
	"github.com/umami-go/umami/internal/models"
	"github.com/umami-go/umami/internal/queries"
)

// Annotations and segments, ported from
//   src/app/api/websites/[websiteId]/annotations/{route,[annotationId]/route}.ts
//   src/app/api/websites/[websiteId]/segments/{route,[segmentId]/route}.ts
//
// Notable reference behaviour reproduced here rather than fixed:
//   - no route checks that the website exists (an admin gets 200, a
//     non-admin gets 401 because the permission lookup finds nothing);
//   - path ids are not validated, so a malformed uuid reaches the SQL cast and
//     surfaces as a 500;
//   - annotation DELETE is guarded by canUpdateWebsite while segment DELETE uses
//     canDeleteWebsite.

// annotationBody validates annotationSchema: date (coerced), allDay (default
// true), note (1..500).
func annotationBody(t errorTree, body map[string]any) (time.Time, bool, string, bool) {
	var date time.Time
	dateOK := false
	raw, present := body["date"]
	if present && raw != nil {
		if s, ok := raw.(string); ok {
			if ts, ok := parseJSDate(strings.TrimSpace(s)); ok {
				date, dateOK = ts, true
			}
		}
	}
	if !dateOK {
		t.child("date").Add("Invalid input: expected date, received Date")
	}
	allDay := true
	if v, present := body["allDay"]; present && v != nil {
		b, ok := v.(bool)
		if !ok {
			t.child("allDay").Add("Invalid input: expected boolean, received " + jsTypeNameOf(v))
		} else {
			allDay = b
		}
	}
	note := ""
	if v, present := body["note"]; present && v != nil {
		s, ok := v.(string)
		if !ok {
			t.child("note").Add("Invalid input: expected string, received " + jsTypeNameOf(v))
		} else if len([]rune(s)) < 1 {
			t.child("note").Add("Too small: expected string to have >=1 characters")
		} else if len([]rune(s)) > 500 {
			t.child("note").Add("Too big: expected string to have <=500 characters")
		} else {
			note = s
		}
	} else {
		t.child("note").Add("Invalid input: expected string, received undefined")
	}
	return date, allDay, note, t.Empty()
}

func jsTypeNameOf(v any) string {
	switch v.(type) {
	case string:
		return "string"
	case float64, int, int64:
		return "number"
	case bool:
		return "boolean"
	case []any:
		return "array"
	case map[string]any:
		return "object"
	}
	return "unknown"
}

// handleListAnnotations ports GET /api/websites/{id}/annotations.
func (s *Server) handleListAnnotations(w http.ResponseWriter, r *http.Request) {
	// withPeriodDateRange({startAt, endAt, search, paging}, false): no filter
	// params, and a half-specified range is still reported.
	opts := analyticsQueryOpts{Mode: modePeriod, Required: false, NeedSearch: true,
		NeedPaging: true, NoTimezone: true, NoFilterParams: true}
	p, t := validateAnalyticsQuery(r.URL.Query(), opts)
	if !t.Empty() {
		writeTree(w, t)
		return
	}
	rc, ok := s.withAuth(w, r, false)
	if !ok {
		return
	}
	websiteID := chi.URLParam(r, "websiteId")
	allowed, err := s.checker().CanViewSharedWebsiteFilters(r.Context(), rc.Auth, websiteID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if !allowed {
		httpx.Unauthorized(w, nil)
		return
	}
	var startDate, endDate *time.Time
	if p.Period != "" {
		st, en, ok := queries.PeriodRange(p.Period, "UTC", time.Now())
		if ok {
			startDate, endDate = &st, &en
		}
	} else if p.startAt != nil && p.endAt != nil {
		st := time.UnixMilli(int64(*p.startAt)).UTC()
		en := time.UnixMilli(int64(*p.endAt)).UTC()
		startDate, endDate = &st, &en
	}
	opt := listOptionsFor(p)
	page, err := s.Store.WebsiteAnnotations(r.Context(), websiteID, opt, startDate, endDate, p.Search)
	if err != nil {
		log.Printf("annotations: %v", err)
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, page)
}

// handleCreateAnnotation ports POST /api/websites/{id}/annotations.
func (s *Server) handleCreateAnnotation(w http.ResponseWriter, r *http.Request) {
	body := httpx.ReadJSONBody(r)
	if body == nil {
		body = map[string]any{}
	}
	t := newErrorTree()
	date, allDay, note, valid := annotationBody(t, body)
	if !valid {
		writeTree(w, t)
		return
	}
	rc, ok := s.withAuth(w, r, false)
	if !ok {
		return
	}
	websiteID := chi.URLParam(r, "websiteId")
	allowed, err := s.canUpdateWebsite(r.Context(), rc.Auth, websiteID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if !allowed {
		httpx.Unauthorized(w, nil)
		return
	}
	var userID *string
	if rc.Auth != nil && rc.Auth.User != nil {
		id := rc.Auth.User.ID
		userID = &id
	}
	row, err := s.Store.CreateAnnotation(r.Context(), websiteID, userID, date, allDay, note)
	if err != nil {
		log.Printf("create annotation: %v", err)
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, row)
}

// handleGetAnnotation ports GET /api/websites/{id}/annotations/{annotationId}.
func (s *Server) handleGetAnnotation(w http.ResponseWriter, r *http.Request) {
	if !requirePathUUID(w, chi.URLParam(r, "annotationId")) {
		return
	}
	rc, ok := s.withAuth(w, r, false)
	if !ok {
		return
	}
	websiteID := chi.URLParam(r, "websiteId")
	annotationID := chi.URLParam(r, "annotationId")
	allowed, err := s.checker().CanViewSharedWebsiteFilters(r.Context(), rc.Auth, websiteID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if !allowed {
		httpx.Unauthorized(w, nil)
		return
	}
	row, err := s.Store.GetWebsiteAnnotation(r.Context(), websiteID, annotationID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if row == nil {
		httpx.NotFound(w, nil)
		return
	}
	httpx.WriteJSON(w, 200, row)
}

// handleUpdateAnnotation ports POST /api/websites/{id}/annotations/{annotationId}.
func (s *Server) handleUpdateAnnotation(w http.ResponseWriter, r *http.Request) {
	if !requirePathUUID(w, chi.URLParam(r, "annotationId")) {
		return
	}
	body := httpx.ReadJSONBody(r)
	if body == nil {
		body = map[string]any{}
	}
	t := newErrorTree()
	date, allDay, note, valid := annotationBody(t, body)
	if !valid {
		writeTree(w, t)
		return
	}
	rc, ok := s.withAuth(w, r, false)
	if !ok {
		return
	}
	websiteID := chi.URLParam(r, "websiteId")
	annotationID := chi.URLParam(r, "annotationId")
	allowed, err := s.canUpdateWebsite(r.Context(), rc.Auth, websiteID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if !allowed {
		httpx.Unauthorized(w, nil)
		return
	}
	existing, err := s.Store.GetWebsiteAnnotation(r.Context(), websiteID, annotationID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if existing == nil {
		httpx.NotFound(w, nil)
		return
	}
	row, err := s.Store.UpdateAnnotation(r.Context(), annotationID, date, allDay, note)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, row)
}

// handleDeleteAnnotation ports DELETE /api/websites/{id}/annotations/{annotationId}.
func (s *Server) handleDeleteAnnotation(w http.ResponseWriter, r *http.Request) {
	if !requirePathUUID(w, chi.URLParam(r, "annotationId")) {
		return
	}
	rc, ok := s.withAuth(w, r, false)
	if !ok {
		return
	}
	websiteID := chi.URLParam(r, "websiteId")
	annotationID := chi.URLParam(r, "annotationId")
	allowed, err := s.canUpdateWebsite(r.Context(), rc.Auth, websiteID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if !allowed {
		httpx.Unauthorized(w, nil)
		return
	}
	existing, err := s.Store.GetWebsiteAnnotation(r.Context(), websiteID, annotationID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if existing == nil {
		httpx.NotFound(w, nil)
		return
	}
	if err := s.Store.DeleteAnnotation(r.Context(), annotationID); err != nil {
		httpx.ServerError(w, "")
		return
	}
	httpx.OK(w)
}

// segmentOperatorChoices mirrors operatorParam.
var segmentOperatorChoices = []string{
	"eq", "neq", "s", "ns", "c", "dnc", "re", "nre", "t", "f", "gt", "lt", "gte",
	"lte", "bf", "af",
}

// segmentBody validates the segment create/update schema and returns the
// zod-stripped parameters JSON (unknown keys dropped, defaults absent).
func segmentBody(t errorTree, body map[string]any) (string, string, []byte, bool) {
	segmentType := optionalBodyEnum(t, body, "type", []string{"segment", "cohort"})
	name := ""
	if v, present := body["name"]; present && v != nil {
		s, ok := v.(string)
		switch {
		case !ok:
			t.child("name").Add("Invalid input: expected string, received " + jsTypeNameOf(v))
		case len([]rune(s)) < 1:
			t.child("name").Add("Too small: expected string to have >=1 characters")
		case len([]rune(s)) > 200:
			t.child("name").Add("Too big: expected string to have <=200 characters")
		default:
			name = s
		}
	} else {
		t.child("name").Add("Invalid input: expected string, received undefined")
	}

	parameters := []byte("{}")
	raw, present := body["parameters"]
	if !present || raw == nil {
		t.child("parameters").Add("Invalid input: expected object, received undefined")
		if present {
			t.child("parameters").Errors = []string{"Invalid input: expected object, received null"}
		}
	} else if obj, ok := raw.(map[string]any); !ok {
		t.child("parameters").Add("Invalid input: expected object, received " + jsTypeNameOf(raw))
	} else {
		cleaned := validateSegmentParams(t, obj)
		if cleaned != nil {
			parameters = cleaned
		}
	}
	return segmentType, name, parameters, t.Empty()
}

// validateSegmentParams walks segmentParamSchema and returns the stripped JSON.
func validateSegmentParams(t errorTree, obj map[string]any) []byte {
	out := map[string]any{}
	if raw, present := obj["filters"]; present && raw != nil {
		arr, ok := raw.([]any)
		if !ok {
			t.child("parameters").child("filters").Add("Invalid input: expected array, received " + jsTypeNameOf(raw))
		} else {
			cleaned := make([]any, 0, len(arr))
			for i, item := range arr {
				node := t.child("parameters").child("filters")
				m, ok := item.(map[string]any)
				if !ok {
					node.child("items").Add("Invalid input: expected object, received " + jsTypeNameOf(item))
					continue
				}
				filter := map[string]any{}
				if v, present := m["name"]; !present || v == nil {
					node.child("items").child("name").Add("Invalid input: expected string, received undefined")
				} else if s, ok := v.(string); ok {
					filter["name"] = s
				} else {
					node.child("items").child("name").Add("Invalid input: expected string, received " + jsTypeNameOf(v))
				}
				if op := bodyEnum(node.child("items"), m, "operator", segmentOperatorChoices); op != "" {
					filter["operator"] = op
				}
				if v, present := m["value"]; !present || v == nil {
					node.child("items").child("value").Add("Invalid input: expected string, received undefined")
				} else if s, ok := v.(string); ok {
					filter["value"] = s
				} else {
					node.child("items").child("value").Add("Invalid input: expected string, received " + jsTypeNameOf(v))
				}
				_ = i
				cleaned = append(cleaned, filter)
			}
			out["filters"] = cleaned
		}
	}
	if raw, present := obj["sessionPropertyFilters"]; present && raw != nil {
		arr, ok := raw.([]any)
		if !ok {
			t.child("parameters").child("sessionPropertyFilters").Add("Invalid input: expected array, received " + jsTypeNameOf(raw))
		} else {
			cleaned := make([]any, 0, len(arr))
			for _, item := range arr {
				node := t.child("parameters").child("sessionPropertyFilters").child("items")
				m, ok := item.(map[string]any)
				if !ok {
					node.Add("Invalid input: expected object, received " + jsTypeNameOf(item))
					continue
				}
				pf := map[string]any{}
				if v, present := m["propertyName"]; present && v != nil {
					if s, ok := v.(string); ok {
						if len([]rune(s)) < 1 {
							node.child("propertyName").Add("Too small: expected string to have >=1 characters")
						} else if len([]rune(s)) > 500 {
							node.child("propertyName").Add("Too big: expected string to have <=500 characters")
						} else {
							pf["propertyName"] = s
						}
					} else {
						node.child("propertyName").Add("Invalid input: expected string, received " + jsTypeNameOf(v))
					}
				} else {
					node.child("propertyName").Add("Invalid input: expected string, received undefined")
				}
				if v, present := m["dataType"]; present && v != nil {
					if n, ok := v.(float64); ok && n >= 1 && n <= 5 && n == float64(int(n)) {
						pf["dataType"] = int(n)
					} else {
						for _, lit := range []string{"1", "2", "3", "4", "5"} {
							node.child("dataType").Add("Invalid input: expected " + lit)
						}
					}
				} else {
					ts := []string{"1", "2", "3", "4", "5"}
					for _, lit := range ts {
						node.child("dataType").Add("Invalid input: expected " + lit)
					}
				}
				if op := bodyEnum(node, m, "operator", segmentOperatorChoices); op != "" {
					pf["operator"] = op
				}
				if v, present := m["value"]; present && v != nil {
					if s, ok := v.(string); ok {
						pf["value"] = s
					} else {
						node.child("value").Add("Invalid input: expected string, received " + jsTypeNameOf(v))
					}
				} else {
					node.child("value").Add("Invalid input: expected string, received undefined")
				}
				cleaned = append(cleaned, pf)
			}
			out["sessionPropertyFilters"] = cleaned
		}
	}
	if v := optionalBodyEnum(t.child("parameters"), obj, "match", []string{"all", "any"}); v != "" {
		out["match"] = v
	}
	if v, present := obj["dateRange"]; present && v != nil {
		if s, ok := v.(string); ok {
			out["dateRange"] = s
		} else {
			t.child("parameters").child("dateRange").Add("Invalid input: expected string, received " + jsTypeNameOf(v))
		}
	}
	if raw, present := obj["action"]; present && raw != nil {
		if m, ok := raw.(map[string]any); ok {
			node := t.child("parameters").child("action")
			action := map[string]any{}
			if v := optionalBodyEnum(node, m, "type", []string{"path", "event"}); v != "" {
				action["type"] = v
			}
			if v, present := m["value"]; present && v != nil {
				if s, ok := v.(string); ok {
					action["value"] = s
				} else {
					node.child("value").Add("Invalid input: expected string, received " + jsTypeNameOf(v))
				}
			} else {
				node.child("value").Add("Invalid input: expected string, received undefined")
			}
			out["action"] = action
		} else {
			t.child("parameters").child("action").Add("Invalid input: expected object, received " + jsTypeNameOf(raw))
		}
	}
	encoded, err := json.Marshal(out)
	if err != nil {
		return nil
	}
	return encoded
}

// optionalBodyEnum validates z.enum(...).optional() over a JSON body object.
func optionalBodyEnum(t errorTree, body map[string]any, key string, values []string) string {
	v, present := body[key]
	if !present || v == nil {
		return ""
	}
	s, ok := v.(string)
	if !ok {
		t.child(key).Add("Invalid option: expected one of " + quotedChoices(values))
		return ""
	}
	for _, allowed := range values {
		if s == allowed {
			return s
		}
	}
	t.child(key).Add("Invalid option: expected one of " + quotedChoices(values))
	return ""
}

// bodyEnum validates a required enum field.
func bodyEnum(t errorTree, body map[string]any, key string, values []string) string {
	v, present := body[key]
	if !present || v == nil {
		t.child(key).Add("Invalid option: expected one of " + quotedChoices(values))
		return ""
	}
	s, ok := v.(string)
	if !ok {
		t.child(key).Add("Invalid option: expected one of " + quotedChoices(values))
		return ""
	}
	for _, allowed := range values {
		if s == allowed {
			return s
		}
	}
	t.child(key).Add("Invalid option: expected one of " + quotedChoices(values))
	return ""
}

// cohortCheck reproduces the two route-level cohort 400s, which run before the
// permission check.
func cohortCheck(segmentType string, parameters []byte) (string, bool) {
	if segmentType != "cohort" {
		return "", true
	}
	var params segmentParams
	_ = json.Unmarshal(parameters, &params)
	if len(params.SessionPropertyFilters) > 0 {
		return "Session property filters are only supported for segments.", false
	}
	if params.Action == nil || params.Action.Type == "" || params.Action.Value == "" || params.DateRange == "" {
		return "Cohorts require an action type, action value, and date range.", false
	}
	return "", true
}

// handleListSegments ports GET /api/websites/{id}/segments.
func (s *Server) handleListSegments(w http.ResponseWriter, r *http.Request) {
	t := newErrorTree()
	q := r.URL.Query()
	var segmentType string
	if _, present := firstValueOf(q, "type"); !present {
		t.child("type").Add(`Invalid option: expected one of "segment"|"cohort"`)
	} else {
		segmentType = optionalEnum(t, q, "type", []string{"segment", "cohort"})
	}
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
	allowed, err := s.checker().CanViewSharedWebsiteFilters(r.Context(), rc.Auth, websiteID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if !allowed {
		httpx.Unauthorized(w, nil)
		return
	}
	// The reference always runs pagedQuery with DEFAULT_PAGE_SIZE and page 1;
	// page/pageSize are not part of this schema.
	opt := queries.ListOptions{Page: 1, PageSize: 20, Search: search}
	page, err := s.Store.WebsiteSegments(r.Context(), websiteID, segmentType, opt)
	if err != nil {
		log.Printf("segments: %v", err)
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, page)
}

// handleCreateSegment ports POST /api/websites/{id}/segments.
func (s *Server) handleCreateSegment(w http.ResponseWriter, r *http.Request) {
	// parseRequest validates the body before authenticating.
	body := httpx.ReadJSONBody(r)
	if body == nil {
		body = map[string]any{}
	}
	t := newErrorTree()
	segmentType, name, parameters, valid := segmentBody(t, body)
	if !valid {
		writeTree(w, t)
		return
	}
	rc, ok := s.withAuth(w, r, false)
	if !ok {
		return
	}
	websiteID := chi.URLParam(r, "websiteId")
	if msg, ok := cohortCheck(segmentType, parameters); !ok {
		httpx.BadRequest(w, httpx.ErrorBody{"message": msg})
		return
	}
	allowed, err := s.canUpdateWebsite(r.Context(), rc.Auth, websiteID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if !allowed {
		httpx.Unauthorized(w, nil)
		return
	}
	row, err := s.Store.CreateSegment(r.Context(), websiteID, segmentType, name, parameters)
	if err != nil {
		log.Printf("create segment: %v", err)
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, row)
}

// handleGetSegment ports GET /api/websites/{id}/segments/{segmentId}.
func (s *Server) handleGetSegment(w http.ResponseWriter, r *http.Request) {
	if !requirePathUUID(w, chi.URLParam(r, "segmentId")) {
		return
	}
	rc, ok := s.withAuth(w, r, false)
	if !ok {
		return
	}
	websiteID := chi.URLParam(r, "websiteId")
	segmentID := chi.URLParam(r, "segmentId")
	allowed, err := s.checker().CanViewSharedWebsiteFilters(r.Context(), rc.Auth, websiteID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if !allowed {
		httpx.Unauthorized(w, nil)
		return
	}
	row, err := s.Store.GetWebsiteSegment(r.Context(), websiteID, segmentID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if row == nil {
		httpx.NotFound(w, nil)
		return
	}
	httpx.WriteJSON(w, 200, row)
}

// handleUpdateSegment ports POST /api/websites/{id}/segments/{segmentId}.
func (s *Server) handleUpdateSegment(w http.ResponseWriter, r *http.Request) {
	if !requirePathUUID(w, chi.URLParam(r, "segmentId")) {
		return
	}
	body := httpx.ReadJSONBody(r)
	if body == nil {
		body = map[string]any{}
	}
	t := newErrorTree()
	segmentType, name, parameters, valid := segmentBody(t, body)
	if !valid {
		writeTree(w, t)
		return
	}
	rc, ok := s.withAuth(w, r, false)
	if !ok {
		return
	}
	websiteID := chi.URLParam(r, "websiteId")
	segmentID := chi.URLParam(r, "segmentId")
	if msg, ok := cohortCheck(segmentType, parameters); !ok {
		httpx.BadRequest(w, httpx.ErrorBody{"message": msg})
		return
	}
	allowed, err := s.canUpdateWebsite(r.Context(), rc.Auth, websiteID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if !allowed {
		httpx.Unauthorized(w, nil)
		return
	}
	existing, err := s.Store.GetWebsiteSegment(r.Context(), websiteID, segmentID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if existing == nil {
		httpx.NotFound(w, nil)
		return
	}
	row, err := s.Store.UpdateSegment(r.Context(), segmentID, segmentType, name, parameters)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, row)
}

// handleDeleteSegment ports DELETE /api/websites/{id}/segments/{segmentId}.
func (s *Server) handleDeleteSegment(w http.ResponseWriter, r *http.Request) {
	if !requirePathUUID(w, chi.URLParam(r, "segmentId")) {
		return
	}
	rc, ok := s.withAuth(w, r, false)
	if !ok {
		return
	}
	websiteID := chi.URLParam(r, "websiteId")
	segmentID := chi.URLParam(r, "segmentId")
	allowed, err := s.canDeleteWebsite(r.Context(), rc.Auth, websiteID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if !allowed {
		httpx.Unauthorized(w, nil)
		return
	}
	existing, err := s.Store.GetWebsiteSegment(r.Context(), websiteID, segmentID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if existing == nil {
		httpx.NotFound(w, nil)
		return
	}
	if err := s.Store.DeleteSegment(r.Context(), segmentID); err != nil {
		httpx.ServerError(w, "")
		return
	}
	httpx.OK(w)
}

var _ = models.Time{}
var _ = strings.TrimSpace
