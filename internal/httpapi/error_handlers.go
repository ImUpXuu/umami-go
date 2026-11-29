package httpapi

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/umami-go/umami/internal/auth"
	"github.com/umami-go/umami/internal/httpx"
	"github.com/umami-go/umami/internal/ingest"
	"github.com/umami-go/umami/internal/models"
	"github.com/umami-go/umami/internal/queries"
)

// Error-tracking read endpoints, ported from
// src/app/api/websites/[websiteId]/errors/** plus src/lib/errors/access.ts.
//
// Access order (errorAccess), which the tests pin:
//  1. every path param must pass z.uuid(), else a bare 400;
//  2. the query/body schema is validated — 400 before authentication;
//  3. authentication (401), then permission (401, never 403);
//  4. the website must exist and not be soft-deleted (404);
//  5. an issueId must exist inside the website (404).

// errorAccessResult is the shared prelude result.
type errorAccessResult struct {
	Website *models.Website
	Issue   *queries.ErrorIssueRowOut
	Filter  *queries.ErrorFilter
	Auth    *auth.Auth
}

// ---- zod-ish query validation ---------------------------------------------

// errorTree wraps ingest.ErrTree with the accessors the query validators need.
type errorTree struct{ *ingest.ErrTree }

func newErrorTree() errorTree { return errorTree{ingest.NewErrTree()} }

func (t errorTree) child(key string) errorTree { return errorTree{t.ErrTree.Child(key)} }

func writeTree(w http.ResponseWriter, t errorTree) {
	body := httpx.ErrorBody{"errors": []string{}}
	if len(t.ErrTree.Errors) > 0 {
		body["errors"] = t.ErrTree.Errors
	}
	if props := t.ErrTree.Prune().Properties; len(props) > 0 {
		body["properties"] = props
	}
	httpx.BadRequest(w, body)
}

// coerceInt mirrors z.coerce.number().int() over a query string: absent means
// "no value", a non-numeric string reports NaN the way zod does.
func coerceInt(t errorTree, q url.Values, key string) (int64, bool, bool) {
	raw, present := "", false
	if vs, ok := q[key]; ok && len(vs) > 0 {
		raw, present = vs[len(vs)-1], true
	}
	if !present {
		t.child(key).Add("Invalid input: expected number, received NaN")
		return 0, false, true
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, true, false // Number('') === 0
	}
	f, err := strconv.ParseFloat(trimmed, 64)
	if err != nil {
		t.child(key).Add("Invalid input: expected number, received NaN")
		return 0, false, true
	}
	if f != float64(int64(f)) {
		t.child(key).Add("Invalid input: expected int, received number")
		return 0, false, true
	}
	return int64(f), true, false
}

// boundedInt validates a required coerced integer with min/max.
func boundedInt(t errorTree, q url.Values, key string, min, max int64) (int64, bool) {
	v, ok, reported := coerceInt(t, q, key)
	if !ok {
		return 0, false
	}
	_ = reported
	if v < min {
		t.child(key).Add(fmt.Sprintf("Too small: expected number to be >=%d", min))
		return 0, false
	}
	if v > max {
		t.child(key).Add(fmt.Sprintf("Too big: expected number to be <=%d", max))
		return 0, false
	}
	return v, true
}

// optionalBoundedInt validates a defaulted coerced integer with min/max.
func optionalBoundedInt(t errorTree, q url.Values, key string, def, min, max int64) int64 {
	if _, present := q[key]; !present {
		return def
	}
	v, ok, _ := coerceInt(t, q, key)
	if !ok {
		return def
	}
	if v < min {
		t.child(key).Add(fmt.Sprintf("Too small: expected number to be >=%d", min))
		return def
	}
	if v > max {
		t.child(key).Add(fmt.Sprintf("Too big: expected number to be <=%d", max))
		return def
	}
	return v
}

// optionalString validates z.string().max(n).optional().
func optionalString(t errorTree, q url.Values, key string, max int) string {
	vs, present := q[key]
	if !present || len(vs) == 0 {
		return ""
	}
	v := vs[len(vs)-1]
	if max > 0 && len([]rune(v)) > max {
		t.child(key).Add(fmt.Sprintf("Too big: expected string to have <=%d characters", max))
		return ""
	}
	return v
}

// optionalEnum validates z.enum(values).optional().
func optionalEnum(t errorTree, q url.Values, key string, values []string) string {
	vs, present := q[key]
	if !present || len(vs) == 0 {
		return ""
	}
	v := vs[len(vs)-1]
	for _, allowed := range values {
		if v == allowed {
			return v
		}
	}
	t.child(key).Add("Invalid option: expected one of " + quotedChoices(values))
	return ""
}

func quotedChoices(values []string) string {
	parts := make([]string, len(values))
	for i, v := range values {
		parts[i] = `"` + v + `"`
	}
	return strings.Join(parts, "|")
}

// errorDateFilter validates the shared date range of errorQuerySchema.
func errorDateFilter(t errorTree, q url.Values) (startAt, endAt int64, ok bool) {
	startAt, okStart := boundedInt(t, q, "startAt", 0, 4102444800000)
	endAt, okEnd := boundedInt(t, q, "endAt", 0, 4102444800000)
	if okStart && okEnd && endAt < startAt {
		t.ErrTree.Add("The end of the date range must follow its start.")
		return 0, 0, false
	}
	return startAt, endAt, okStart && okEnd
}

// errorFilterFromQuery validates errorQuerySchema (page/pageSize included).
func errorFilterFromQuery(w http.ResponseWriter, r *http.Request) (*queries.ErrorFilter, bool) {
	q := r.URL.Query()
	t := newErrorTree()
	f := &queries.ErrorFilter{Page: 1, PageSize: 25}
	startAt, endAt, okRange := errorDateFilter(t, q)
	f.StartAt, f.EndAt = startAt, endAt
	f.Status = optionalEnum(t, q, "status", []string{"unresolved", "resolved", "ignored"})
	f.Search = optionalString(t, q, "search", 200)
	f.Release = optionalString(t, q, "release", 100)
	f.Environment = optionalString(t, q, "environment", 50)
	f.Browser = optionalString(t, q, "browser", 50)
	f.URLPath = optionalString(t, q, "urlPath", 500)
	f.Page = int(optionalBoundedInt(t, q, "page", 1, 1, 10000))
	f.PageSize = int(optionalBoundedInt(t, q, "pageSize", 25, 1, 100))
	if !okRange || !t.Empty() {
		writeTree(w, t)
		return nil, false
	}
	return f, true
}

// errorValuesFilter validates errorValuesQuerySchema (the type enum plus the
// shared filters, no paging).
func errorValuesFilter(w http.ResponseWriter, r *http.Request) (*queries.ErrorFilter, string, bool) {
	q := r.URL.Query()
	t := newErrorTree()
	f := &queries.ErrorFilter{}
	startAt, endAt, okRange := errorDateFilter(t, q)
	f.StartAt, f.EndAt = startAt, endAt
	valueType := ""
	if _, present := q["type"]; !present {
		t.child("type").Add(`Invalid option: expected one of "release"|"environment"|"browser"|"urlPath"`)
	} else {
		valueType = optionalEnum(t, q, "type", []string{"release", "environment", "browser", "urlPath"})
	}
	f.Status = optionalEnum(t, q, "status", []string{"unresolved", "resolved", "ignored"})
	f.Search = optionalString(t, q, "search", 200)
	f.Release = optionalString(t, q, "release", 100)
	f.Environment = optionalString(t, q, "environment", 50)
	f.Browser = optionalString(t, q, "browser", 50)
	f.URLPath = optionalString(t, q, "urlPath", 500)
	f.Value = optionalString(t, q, "value", 500)
	if !okRange || !t.Empty() {
		writeTree(w, t)
		return nil, "", false
	}
	return f, valueType, true
}

// ---- shared access prelude -------------------------------------------------

// errorAccess runs errorAccess()'s order. ok=false means a response was written.
// withQuery=false skips query validation (the event-detail endpoint has no
// schema); filter may be supplied by the values endpoints.
func (s *Server) errorAccess(w http.ResponseWriter, r *http.Request, write bool, filter *queries.ErrorFilter) (*errorAccessResult, bool) {
	websiteID := chi.URLParam(r, "websiteId")
	issueID := chi.URLParam(r, "issueId")
	eventID := chi.URLParam(r, "eventId")
	for _, v := range []string{websiteID, issueID, eventID} {
		if v != "" && !ingest.IsZodUUID(v) {
			httpx.BadRequest(w, nil)
			return nil, false
		}
	}

	rc, ok := s.withAuth(w, r, false)
	if !ok {
		return nil, false
	}
	var allowed bool
	var err error
	if write {
		allowed, err = s.checker().CanUpdateWebsite(r.Context(), rc.Auth, websiteID)
	} else {
		allowed, err = s.checker().CanViewAuthenticatedWebsite(r.Context(), rc.Auth, websiteID)
	}
	if err != nil {
		httpx.ServerError(w, "")
		return nil, false
	}
	if !allowed {
		httpx.Unauthorized(w, nil)
		return nil, false
	}
	website, err := s.Store.GetWebsite(r.Context(), websiteID)
	if err != nil {
		httpx.ServerError(w, "")
		return nil, false
	}
	if website == nil || website.DeletedAt != nil {
		httpx.NotFound(w, nil)
		return nil, false
	}
	res := &errorAccessResult{Website: website, Filter: filter, Auth: rc.Auth}
	if issueID != "" {
		issue, err := s.Store.GetErrorIssue(r.Context(), websiteID, issueID)
		if err != nil {
			httpx.ServerError(w, "")
			return nil, false
		}
		if issue == nil {
			httpx.NotFound(w, nil)
			return nil, false
		}
		res.Issue = issue
	}
	return res, true
}

// statusIssueIDs performs the extra round-trip the status filter uses.
func (s *Server) statusIssueIDs(r *http.Request, f *queries.ErrorFilter, websiteID string) []string {
	if f == nil || f.Status == "" {
		return nil
	}
	ids, err := s.Store.ErrorIssueIDsByStatus(r.Context(), websiteID, f.Status)
	if err != nil {
		return nil
	}
	return ids
}

// ---- handlers --------------------------------------------------------------

func (s *Server) handleErrorIssues(w http.ResponseWriter, r *http.Request) {
	f, ok := errorFilterFromQuery(w, r)
	if !ok {
		return
	}
	acc, ok := s.errorAccess(w, r, false, f)
	if !ok {
		return
	}
	agg, count, err := s.Store.GetErrorIssueAggregates(r.Context(), acc.Website.ID, f,
		s.statusIssueIDs(r, f, acc.Website.ID))
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	ids := make([]string, 0, len(agg))
	for _, a := range agg {
		ids = append(ids, a.ID)
	}
	byID, err := s.Store.GetErrorIssuesByID(r.Context(), acc.Website.ID, ids)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	data := []map[string]any{}
	for _, a := range agg {
		issue, exists := byID[a.ID]
		if !exists {
			continue // orphan aggregates are dropped, as in the reference
		}
		data = append(data, map[string]any{
			"id": issue.ID, "websiteId": issue.WebsiteID, "fingerprint": issue.Fingerprint,
			"groupingVersion": issue.GroupingVersion, "title": issue.Title, "status": issue.Status,
			"resolvedAt": issue.ResolvedAt, "createdAt": issue.CreatedAt,
			"occurrences": a.Occurrences, "visits": a.Visits,
			"firstSeen": a.FirstSeen, "lastSeen": a.LastSeen,
		})
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"data": data, "count": count, "page": f.Page, "pageSize": f.PageSize,
	})
}

func (s *Server) handleErrorStats(w http.ResponseWriter, r *http.Request) {
	f, ok := errorFilterFromQuery(w, r)
	if !ok {
		return
	}
	acc, ok := s.errorAccess(w, r, false, f)
	if !ok {
		return
	}
	stats, err := s.Store.GetErrorStats(r.Context(), acc.Website.ID, f, "",
		s.statusIssueIDs(r, f, acc.Website.ID))
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, errorStatsBody(stats))
}

func errorStatsBody(stats queries.ErrorStats) map[string]any {
	first, last := stats.FirstSeen, stats.LastSeen
	if stats.Occurrences == 0 {
		first, last = nil, nil
	}
	return map[string]any{
		"occurrences": stats.Occurrences,
		"visits":      stats.Visits,
		"issues":      stats.Issues,
		"firstSeen":   first,
		"lastSeen":    last,
		"series":      stats.Series,
	}
}

func (s *Server) handleErrorValues(w http.ResponseWriter, r *http.Request) {
	f, valueType, ok := errorValuesFilter(w, r)
	if !ok {
		return
	}
	acc, ok := s.errorAccess(w, r, false, f)
	if !ok {
		return
	}
	issueID := ""
	if acc.Issue != nil {
		issueID = acc.Issue.ID
	}
	values, err := s.Store.GetErrorValues(r.Context(), acc.Website.ID, f, issueID, valueType)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, values)
}

func (s *Server) handleErrorIssue(w http.ResponseWriter, r *http.Request) {
	f, ok := errorFilterFromQuery(w, r)
	if !ok {
		return
	}
	acc, ok := s.errorAccess(w, r, false, f)
	if !ok {
		return
	}
	stats, err := s.Store.GetErrorStats(r.Context(), acc.Website.ID, f, acc.Issue.ID,
		s.statusIssueIDs(r, f, acc.Website.ID))
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	// canUpdate is recomputed with a write check, as the reference does.
	canUpdate, err := s.checker().CanUpdateWebsite(r.Context(), acc.Auth, acc.Website.ID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	body := errorStatsBody(stats)
	body["id"] = acc.Issue.ID
	body["websiteId"] = acc.Issue.WebsiteID
	body["fingerprint"] = acc.Issue.Fingerprint
	body["groupingVersion"] = acc.Issue.GroupingVersion
	body["title"] = acc.Issue.Title
	body["status"] = acc.Issue.Status
	body["resolvedAt"] = acc.Issue.ResolvedAt
	body["createdAt"] = acc.Issue.CreatedAt
	body["canUpdate"] = canUpdate
	httpx.WriteJSON(w, http.StatusOK, body)
}

func (s *Server) handleUpdateErrorIssue(w http.ResponseWriter, r *http.Request) {
	websiteID := chi.URLParam(r, "websiteId")
	issueID := chi.URLParam(r, "issueId")
	for _, v := range []string{websiteID, issueID} {
		if !ingest.IsZodUUID(v) {
			httpx.BadRequest(w, nil)
			return
		}
	}
	// errorUpdateSchema: `{status: enum}` required. Validation precedes auth.
	raw, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	var body map[string]any
	if len(strings.TrimSpace(string(raw))) > 0 {
		_ = json.Unmarshal(raw, &body)
	}
	t := newErrorTree()
	status := ""
	if v, isStr := body["status"].(string); isStr {
		switch v {
		case "unresolved", "resolved", "ignored":
			status = v
		}
	}
	if status == "" {
		t.child("status").Add(`Invalid option: expected one of "unresolved"|"resolved"|"ignored"`)
	}
	if !t.Empty() {
		writeTree(w, t)
		return
	}

	acc, ok := s.errorAccess(w, r, true, nil)
	if !ok {
		return
	}
	var resolvedAt *time.Time
	if status == "resolved" {
		now := time.Now()
		resolvedAt = &now
	}
	if err := s.Store.UpdateErrorIssueStatus(r.Context(), acc.Website.ID, acc.Issue.ID, status, resolvedAt); err != nil {
		httpx.ServerError(w, "")
		return
	}
	httpx.OK(w)
}

func (s *Server) handleErrorEvents(w http.ResponseWriter, r *http.Request) {
	f, ok := errorFilterFromQuery(w, r)
	if !ok {
		return
	}
	acc, ok := s.errorAccess(w, r, false, f)
	if !ok {
		return
	}
	data, count, err := s.Store.GetErrorEvents(r.Context(), acc.Website.ID, acc.Issue.ID, f,
		s.statusIssueIDs(r, f, acc.Website.ID))
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"data": data, "count": count, "page": f.Page, "pageSize": f.PageSize,
	})
}

func (s *Server) handleErrorEvent(w http.ResponseWriter, r *http.Request) {
	// No query schema on this route: only the resetAt bound applies.
	acc, ok := s.errorAccess(w, r, false, nil)
	if !ok {
		return
	}
	eventID := chi.URLParam(r, "eventId")
	event, err := s.Store.GetErrorEvent(r.Context(), acc.Website.ID, acc.Issue.ID, eventID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if event == nil {
		httpx.NotFound(w, nil)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, event)
}
