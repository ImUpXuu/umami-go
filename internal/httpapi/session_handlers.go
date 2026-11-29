package httpapi

import (
	"log"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/umami-go/umami/internal/httpx"
	"github.com/umami-go/umami/internal/queries"
)

// Session endpoints, ported from
//   src/app/api/websites/[websiteId]/sessions/[sessionId]/{route,activity/route,properties/route}.ts
//   src/app/api/websites/[websiteId]/sessions/{stats,weekly}/route.ts
//
// The route schemas differ per endpoint: the detail/properties routes validate
// nothing, activity uses withPeriodDateRange + distinctId, stats uses
// withPeriodDateRange + filterParams (no timezone), weekly uses
// withPeriodDateRange with a *required* timezone.

// handleWebsiteSessionStats ports GET /api/websites/{id}/sessions/stats.
func (s *Server) handleWebsiteSessionStats(w http.ResponseWriter, r *http.Request) {
	f, _, ok := s.analyticsEndpoint(w, r,
		analyticsQueryOpts{Mode: modePeriod, Required: true}, s.sectionAccess("sessions"))
	if !ok {
		return
	}
	websiteID := chi.URLParam(r, "websiteId")
	stats, err := s.Store.SessionStats(ctxOf(r), websiteID, f)
	if err != nil {
		log.Printf("session stats: %v", err)
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, stats)
}

// handleWebsiteSessionWeekly ports GET /api/websites/{id}/sessions/weekly: a
// 7×24 grid (Sunday = 0) of distinct sessions in the requested timezone.
func (s *Server) handleWebsiteSessionWeekly(w http.ResponseWriter, r *http.Request) {
	f, _, ok := s.analyticsEndpoint(w, r,
		analyticsQueryOpts{Mode: modePeriod, Required: true, RequireTimezone: true},
		s.sectionAccess("overview", "sessions"))
	if !ok {
		return
	}
	websiteID := chi.URLParam(r, "websiteId")
	grid, err := s.Store.WeeklyTraffic(ctxOf(r), websiteID, f)
	if err != nil {
		log.Printf("sessions weekly: %v", err)
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, grid)
}

// handleWebsiteEventStats ports GET /api/websites/{id}/events/stats: the payload
// is nested under `data`, with a comparison block.
func (s *Server) handleWebsiteEventStats(w http.ResponseWriter, r *http.Request) {
	f, _, ok := s.analyticsEndpoint(w, r, analyticsDateRange, s.sectionAccess("events"))
	if !ok {
		return
	}
	websiteID := chi.URLParam(r, "websiteId")
	stats, err := s.Store.EventStats(ctxOf(r), websiteID, f)
	if err != nil {
		log.Printf("event stats: %v", err)
		httpx.ServerError(w, "")
		return
	}
	now := time.Now()
	_, cmpStart, cmpEnd, _ := queries.CompareDate(orDefault(f.Compare, "prev"),
		f.StartDate.(time.Time), f.EndDate.(time.Time), &now)
	cf := f
	cf.StartDate = cmpStart
	cf.EndDate = cmpEnd
	cmp, err := s.Store.EventStats(ctxOf(r), websiteID, cf)
	if err != nil {
		log.Printf("event stats comparison: %v", err)
		httpx.ServerError(w, "")
		return
	}
	stats["comparison"] = cmp
	httpx.WriteJSON(w, 200, map[string]any{"data": stats})
}

// handleWebsiteEventSeries ports GET /api/websites/{id}/events/series: per-event
// time series ({x: event name, t: bucket, y: count}).
func (s *Server) handleWebsiteEventSeries(w http.ResponseWriter, r *http.Request) {
	opts := analyticsQueryOpts{Mode: modePeriod, Required: true, RequireTimezone: true}
	opts.NeedLimit = true
	f, p, ok := s.analyticsEndpoint(w, r, opts, s.sectionAccess("events"))
	if !ok {
		return
	}
	websiteID := chi.URLParam(r, "websiteId")
	limit := 0
	if p.Limit != nil {
		limit = int(*p.Limit)
	}
	series, err := s.Store.EventSeries(ctxOf(r), websiteID, f, limit)
	if err != nil {
		log.Printf("events series: %v", err)
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, series)
}

// handleWebsiteSessionDetail ports GET /api/websites/{id}/sessions/{sessionId}.
func (s *Server) handleWebsiteSessionDetail(w http.ResponseWriter, r *http.Request) {
	if !requirePathUUID(w, chi.URLParam(r, "sessionId")) {
		return
	}
	rc, ok := s.withAuth(w, r, false)
	if !ok {
		return
	}
	websiteID := chi.URLParam(r, "websiteId")
	sessionID := chi.URLParam(r, "sessionId")
	// canDelete is evaluated before the section check in the reference.
	canDeleteWebsite, _ := s.canDeleteWebsite(ctxOf(r), rc.Auth, websiteID)
	allowed, err := s.checker().CanViewWebsiteSection(ctxOf(r), rc.Auth, websiteID, "sessions")
	if err != nil || !allowed {
		httpx.Unauthorized(w, nil)
		return
	}
	detail, err := s.Store.SessionDetail(ctxOf(r), websiteID, sessionID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if detail == nil {
		httpx.NotFound(w, nil)
		return
	}

	linkedDistinctIDs, err := s.Store.LinkedDistinctIDs(ctxOf(r), websiteID, sessionID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	distinctIDs := linkedDistinctIDs
	if len(distinctIDs) == 0 {
		if raw, ok := detail["distinctId"].(*string); ok && raw != nil && *raw != "" {
			distinctIDs = []string{*raw}
		} else {
			distinctIDs = []string{}
		}
	}
	sessionIDs := []string{sessionID}
	if len(distinctIDs) == 1 {
		// A collided legacy session cannot be attributed to one identity: the
		// reference drops distinctId entirely in that case.
		detail["distinctId"] = distinctIDs[0]
		links, err := s.Store.LinkedSessionIDs(ctxOf(r), websiteID, distinctIDs[0])
		if err != nil {
			httpx.ServerError(w, "")
			return
		}
		seen := map[string]bool{sessionID: true}
		for _, link := range links {
			if !seen[link.SessionID] {
				seen[link.SessionID] = true
				sessionIDs = append(sessionIDs, link.SessionID)
			}
		}
	} else {
		delete(detail, "distinctId")
	}
	detail["canDelete"] = canDeleteWebsite
	detail["distinctIds"] = distinctIDs
	detail["stitchedSessionCount"] = len(sessionIDs)
	httpx.WriteJSON(w, 200, detail)
}

// handleDeleteSession ports DELETE /api/websites/{id}/sessions/{sessionId}.
func (s *Server) handleDeleteSession(w http.ResponseWriter, r *http.Request) {
	if !requirePathUUID(w, chi.URLParam(r, "sessionId")) {
		return
	}
	rc, ok := s.withAuth(w, r, false)
	if !ok {
		return
	}
	websiteID := chi.URLParam(r, "websiteId")
	sessionID := chi.URLParam(r, "sessionId")
	allowed, err := s.canDeleteWebsite(ctxOf(r), rc.Auth, websiteID)
	if err != nil || !allowed {
		httpx.Unauthorized(w, nil)
		return
	}
	exists, err := s.Store.SessionExists(ctxOf(r), websiteID, sessionID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if !exists {
		httpx.NotFound(w, nil)
		return
	}
	if err := s.Store.DeleteSession(ctxOf(r), websiteID, sessionID); err != nil {
		httpx.ServerError(w, "")
		return
	}
	httpx.OK(w)
}

// handleSessionActivity ports GET /api/websites/{id}/sessions/{sessionId}/activity.
func (s *Server) handleSessionActivity(w http.ResponseWriter, r *http.Request) {
	if !requirePathUUID(w, chi.URLParam(r, "sessionId")) {
		return
	}
	rc, ok := s.withAuth(w, r, false)
	if !ok {
		return
	}
	websiteID := chi.URLParam(r, "websiteId")
	sessionID := chi.URLParam(r, "sessionId")
	allowed, err := s.checker().CanViewWebsiteSection(ctxOf(r), rc.Auth, websiteID, "sessions")
	if err != nil || !allowed {
		httpx.Unauthorized(w, nil)
		return
	}
	opts := analyticsQueryOpts{Mode: modePeriod, Required: true, NeedDistinctID: true}
	p, t := validateAnalyticsQuery(r.URL.Query(), opts)
	if !t.Empty() {
		writeTree(w, t)
		return
	}

	sessionIDs := []string{sessionID}
	startAt, endAt, okRange := activityRange(p)
	if !okRange {
		httpx.ServerError(w, "")
		return
	}
	var distinctIDs []string
	if p.DistinctID != "" {
		distinctIDs = []string{p.DistinctID}
	} else {
		distinctIDs, err = s.Store.LinkedDistinctIDs(ctxOf(r), websiteID, sessionID)
		if err != nil {
			httpx.ServerError(w, "")
			return
		}
	}
	if len(distinctIDs) == 1 {
		links, err := s.Store.LinkedSessionIDs(ctxOf(r), websiteID, distinctIDs[0])
		if err != nil {
			httpx.ServerError(w, "")
			return
		}
		startMs, endMs := startAt.UnixMilli(), endAt.UnixMilli()
		var linkedDates []int64
		seen := map[string]bool{sessionID: true}
		for _, link := range links {
			linkedDates = append(linkedDates, link.CreatedAt.UnixMilli())
			if !seen[link.SessionID] {
				seen[link.SessionID] = true
				sessionIDs = append(sessionIDs, link.SessionID)
			}
		}
		if len(sessionIDs) > 1 && len(linkedDates) > 0 {
			minDate := time.UnixMilli(minInt64(linkedDates)).UTC()
			maxDate := time.UnixMilli(maxInt64(linkedDates)).UTC()
			startMs = minInt64([]int64{startMs, queries.StartOfMonth(minDate).UnixMilli()})
			endMs = maxInt64([]int64{endMs, queries.EndOfMonth(maxDate).UnixMilli()})
		}
		startAt, endAt = time.UnixMilli(startMs).UTC(), time.UnixMilli(endMs).UTC()
	}

	rows, err := s.Store.SessionActivity(ctxOf(r), websiteID, sessionIDs, startAt, endAt)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, rows)
}

// activityRange resolves the request window (period or startAt/endAt).
func activityRange(p *analyticsParams) (time.Time, time.Time, bool) {
	if p.Period != "" {
		tz := p.Timezone
		if tz == "" {
			tz = "UTC"
		}
		return queries.PeriodRange(p.Period, tz, time.Now())
	}
	if p.startAt == nil || p.endAt == nil {
		return time.Time{}, time.Time{}, false
	}
	return time.UnixMilli(int64(*p.startAt)).UTC(), time.UnixMilli(int64(*p.endAt)).UTC(), true
}

func minInt64(v []int64) int64 {
	m := v[0]
	for _, n := range v[1:] {
		if n < m {
			m = n
		}
	}
	return m
}

func maxInt64(v []int64) int64 {
	m := v[0]
	for _, n := range v[1:] {
		if n > m {
			m = n
		}
	}
	return m
}

// handleSessionProperties ports GET /api/websites/{id}/sessions/{sessionId}/properties.
func (s *Server) handleSessionProperties(w http.ResponseWriter, r *http.Request) {
	if !requirePathUUID(w, chi.URLParam(r, "sessionId")) {
		return
	}
	rc, ok := s.withAuth(w, r, false)
	if !ok {
		return
	}
	websiteID := chi.URLParam(r, "websiteId")
	sessionID := chi.URLParam(r, "sessionId")
	allowed, err := s.checker().CanViewWebsiteSection(ctxOf(r), rc.Auth, websiteID, "sessions")
	if err != nil || !allowed {
		httpx.Unauthorized(w, nil)
		return
	}
	rows, err := s.Store.SessionProperties(ctxOf(r), websiteID, sessionID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, rows)
}

// handleRealtime ports GET /api/realtime/{websiteId}.
func (s *Server) handleRealtime(w http.ResponseWriter, r *http.Request) {
	rc, ok := s.withAuth(w, r, false)
	if !ok {
		return
	}
	websiteID := chi.URLParam(r, "websiteId")
	canViewRows, err := s.checker().CanViewWebsiteSectionRows(ctxOf(r), rc.Auth, websiteID, "realtime")
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if !canViewRows {
		allowed, err := s.checker().CanViewWebsiteSection(ctxOf(r), rc.Auth, websiteID, "realtime")
		if err != nil || !allowed {
			httpx.Unauthorized(w, nil)
			return
		}
	}
	opts := analyticsQueryOpts{Mode: modeRealtime}
	p, t := validateAnalyticsQuery(r.URL.Query(), opts)
	if !t.Empty() {
		writeTree(w, t)
		return
	}
	// The route overrides the window with the last REALTIME_RANGE minutes.
	q := r.URL.Query()
	now := time.Now()
	start := now.Truncate(time.Minute).Add(-30 * time.Minute)
	p.startAt = ptrFloat(float64(start.UnixMilli()))
	p.endAt = ptrFloat(float64(now.UnixMilli()))
	f, err := s.buildFilters(ctxOf(r), p, q, websiteID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if f.Unit == "" {
		f.Unit = "day"
	}
	data, err := s.Store.RealtimeData(ctxOf(r), websiteID, f)
	if err != nil {
		log.Printf("realtime: %v", err)
		httpx.ServerError(w, "")
		return
	}
	if !canViewRows {
		data["events"] = []any{}
	}
	httpx.WriteJSON(w, 200, data)
}

func ptrFloat(v float64) *float64 { return &v }

// handleReplayList ports GET /api/websites/{id}/replays: getSessionReplays plus
// the getReplayDistinctIds enrichment the reference applies to every row.
func (s *Server) handleReplayList(w http.ResponseWriter, r *http.Request) {
	opts := analyticsDateRange
	opts.NeedSearch = true
	opts.NeedPaging = true
	opts.NeedReplayParams = true
	access := func(rc *requestContext, websiteID string) (bool, error) {
		return s.checker().CanViewAuthenticatedWebsite(rc.Ctx, rc.Auth, websiteID)
	}
	f, p, ok := s.analyticsEndpoint(w, r, opts, access)
	if !ok {
		return
	}
	opt := queries.ReplayListOptions{
		ListOptions: listOptionsFor(p),
		MinDuration: p.MinDuration,
	}
	f.Page, f.PageSize, f.MaxResults = p.Page, p.PageSize, p.MaxResults
	websiteID := chi.URLParam(r, "websiteId")
	page, err := s.Store.WebsiteReplays(ctxOf(r), websiteID, f, opt)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	rows := replayRows(page)
	visitIDs := make([]string, 0, len(rows))
	for _, row := range rows {
		visitIDs = append(visitIDs, row["id"].(string))
	}
	distinctIDs, err := s.Store.ReplayDistinctIDs(ctxOf(r), websiteID, visitIDs)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	for _, row := range rows {
		row["distinctIds"] = distinctIDs[row["id"].(string)]
	}
	httpx.WriteJSON(w, 200, page)
}

// replayRows exposes the mutable row maps of a pageResult so handlers can add
// the enriched `distinctIds` key.
func replayRows(page map[string]any) []map[string]any {
	rows, _ := page["data"].([]map[string]any)
	if rows == nil {
		return []map[string]any{}
	}
	return rows
}
