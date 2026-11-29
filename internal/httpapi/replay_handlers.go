package httpapi

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/umami-go/umami/internal/httpx"
	"github.com/umami-go/umami/internal/queries"
)

// handleSavedReplays ports GET /api/websites/{id}/replays/saved (the saved tab).
//
// The reference validates `{...pagingParams, ...searchParams}` before
// authenticating, pages over the Prisma model (createdAt desc) and enriches
// every row with getReplayDistinctIds keyed by visitId.
func (s *Server) handleSavedReplays(w http.ResponseWriter, r *http.Request) {
	p, t := validateAnalyticsQuery(r.URL.Query(), analyticsQueryOpts{NeedPaging: true, NeedSearch: true})
	if !t.Empty() {
		writeTree(w, t)
		return
	}
	rc, ok := s.withAuth(w, r, false)
	if !ok {
		return
	}
	websiteID := chi.URLParam(r, "websiteId")
	allowed, err := s.checker().CanViewAuthenticatedWebsite(ctxOf(r), rc.Auth, websiteID)
	if err != nil || !allowed {
		httpx.Unauthorized(w, nil)
		return
	}
	page, err := s.Store.SavedReplays(ctxOf(r), websiteID, listOptionsFor(p))
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	rows := replayRows(page)
	visitIDs := make([]string, 0, len(rows))
	for _, row := range rows {
		visitIDs = append(visitIDs, row["visitId"].(string))
	}
	distinctIDs, err := s.Store.ReplayDistinctIDs(ctxOf(r), websiteID, visitIDs)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	for _, row := range rows {
		row["distinctIds"] = distinctIDs[row["visitId"].(string)]
	}
	httpx.WriteJSON(w, 200, page)
}

// handleSavedReplayStatus ports GET …/replays/saved/{replayId}.
func (s *Server) handleSavedReplayStatus(w http.ResponseWriter, r *http.Request) {
	rc, ok := s.withAuth(w, r, false)
	if !ok {
		return
	}
	websiteID := chi.URLParam(r, "websiteId")
	allowed, err := s.checker().CanViewAuthenticatedWebsite(ctxOf(r), rc.Auth, websiteID)
	if err != nil || !allowed {
		httpx.Unauthorized(w, nil)
		return
	}
	isSaved, err := s.Store.IsReplaySaved(ctxOf(r), websiteID, chi.URLParam(r, "replayId"))
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, map[string]any{"isSaved": isSaved})
}

// handleSaveReplay ports POST …/replays/saved/{replayId}: `{isSaved, name?}`.
func (s *Server) handleSaveReplay(w http.ResponseWriter, r *http.Request) {
	rc, ok := s.withBody(w, r, false)
	if !ok {
		return
	}
	websiteID := chi.URLParam(r, "websiteId")
	visitID := chi.URLParam(r, "replayId")
	isSaved, hasFlag := rc.Body.OptionalBool("isSaved")
	if !hasFlag {
		rc.Body.Err().Add("isSaved", "Invalid input: expected boolean, received undefined")
	}
	name, _ := rc.Body.OptionalString("name")
	if len(name) > 100 {
		rc.Body.Err().Add("name", "Too big: expected string to have <=100 characters")
	}
	if verr := rc.Body.ErrOrNil(); verr != nil {
		httpx.WriteValidation(w, verr)
		return
	}
	allowed, err := s.canUpdateWebsite(ctxOf(r), rc.Auth, websiteID)
	if err != nil || !allowed {
		httpx.Unauthorized(w, nil)
		return
	}
	if isSaved {
		if err := s.Store.SaveReplay(ctxOf(r), websiteID, visitID, name); err != nil {
			httpx.ServerError(w, "")
			return
		}
	} else if err := s.Store.UnsaveReplay(ctxOf(r), websiteID, visitID); err != nil {
		httpx.ServerError(w, "")
		return
	}
	httpx.OK(w)
}

// handleSessionReplays ports GET …/sessions/{sessionId}/replays: withDateRange
// over paging/search, then getSessionReplays bound to the session. Unlike the
// website-wide list it is not enriched with distinctIds.
func (s *Server) handleSessionReplays(w http.ResponseWriter, r *http.Request) {
	opts := analyticsDateRange
	opts.NeedSearch = true
	opts.NeedPaging = true
	access := func(rc *requestContext, websiteID string) (bool, error) {
		return s.checker().CanViewAuthenticatedWebsite(rc.Ctx, rc.Auth, websiteID)
	}
	f, p, ok := s.analyticsEndpoint(w, r, opts, access)
	if !ok {
		return
	}
	f.Page, f.PageSize, f.MaxResults = p.Page, p.PageSize, p.MaxResults
	page, err := s.Store.SessionReplays(ctxOf(r), chi.URLParam(r, "websiteId"),
		chi.URLParam(r, "sessionId"), f,
		queries.ReplayListOptions{ListOptions: listOptionsFor(p)})
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, page)
}
