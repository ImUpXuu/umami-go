package httpapi

import (
	"context"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/umami-go/umami/internal/auth"
	"github.com/umami-go/umami/internal/httpx"
)

// handleWebsiteDateRange ports GET /api/websites/{id}/daterange.
func (s *Server) handleWebsiteDateRange(w http.ResponseWriter, r *http.Request) {
	rc, ok := s.withAuth(w, r, false)
	if !ok {
		return
	}
	websiteID := chi.URLParam(r, "websiteId")
	allowed, err := s.canViewSharedWebsite(r.Context(), rc.Auth, websiteID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if !allowed {
		httpx.Unauthorized(w, nil)
		return
	}
	dr, err := s.Store.WebsiteDateRange(r.Context(), websiteID)
	if err != nil {
		log.Printf("daterange: %v", err)
		httpx.ServerError(w, "")
		return
	}
	if dr == nil {
		httpx.WriteJSON(w, 200, map[string]any{"startDate": nil, "endDate": nil})
		return
	}
	httpx.WriteJSON(w, 200, dr)
}

// handleWebsiteActive ports GET /api/websites/{id}/active.
func (s *Server) handleWebsiteActive(w http.ResponseWriter, r *http.Request) {
	rc, ok := s.withAuth(w, r, false)
	if !ok {
		return
	}
	websiteID := chi.URLParam(r, "websiteId")
	allowed, err := s.checker().CanViewWebsiteSection(r.Context(), rc.Auth, websiteID, "overview", "realtime")
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if !allowed {
		httpx.Unauthorized(w, nil)
		return
	}
	v, err := s.Store.ActiveVisitors(r.Context(), websiteID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, v)
}

// handleWebsiteReset ports POST /api/websites/{id}/reset.
func (s *Server) handleWebsiteReset(w http.ResponseWriter, r *http.Request) {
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
	if _, err := s.Store.ResetWebsite(r.Context(), websiteID); err != nil {
		log.Printf("reset website: %v", err)
		httpx.ServerError(w, "")
		return
	}
	httpx.OK(w)
}

// handleWebsiteTransfer ports POST /api/websites/{id}/transfer.
func (s *Server) handleWebsiteTransfer(w http.ResponseWriter, r *http.Request) {
	rc, ok := s.withBody(w, r, false)
	if !ok {
		return
	}
	websiteID := chi.URLParam(r, "websiteId")
	userID, hasUser := rc.Body.OptionalString("userId")
	teamID, hasTeam := rc.Body.OptionalString("teamId")
	if hasUser && !isUUID(userID) {
		rc.Body.Err().Add("userId", "Invalid UUID")
	}
	if hasTeam && !isUUID(teamID) {
		rc.Body.Err().Add("teamId", "Invalid UUID")
	}
	if verr := rc.Body.ErrOrNil(); verr != nil {
		httpx.WriteValidation(w, verr)
		return
	}

	if hasUser && userID != "" {
		allowed, err := s.checker().CanTransferWebsiteToUser(r.Context(), rc.Auth, websiteID, userID)
		if err != nil {
			httpx.ServerError(w, "")
			return
		}
		if !allowed {
			httpx.Unauthorized(w, nil)
			return
		}
		website, err := s.Store.TransferWebsite(r.Context(), websiteID, &userID, nil)
		if err != nil {
			httpx.ServerError(w, "")
			return
		}
		httpx.WriteJSON(w, 200, website)
		return
	}
	if hasTeam && teamID != "" {
		allowed, err := s.checker().CanTransferWebsiteToTeam(r.Context(), rc.Auth, websiteID, teamID)
		if err != nil {
			httpx.ServerError(w, "")
			return
		}
		if !allowed {
			httpx.Unauthorized(w, nil)
			return
		}
		website, err := s.Store.TransferWebsite(r.Context(), websiteID, nil, &teamID)
		if err != nil {
			httpx.ServerError(w, "")
			return
		}
		httpx.WriteJSON(w, 200, website)
		return
	}
	httpx.BadRequest(w, nil)
}

// handleWebsiteCharts ports GET /api/websites/charts.
func (s *Server) handleWebsiteCharts(w http.ResponseWriter, r *http.Request) {
	rc, ok := s.withAuth(w, r, false)
	if !ok {
		return
	}
	p := rc.Query
	idsRaw := p.String("ids")
	var ids []string
	for _, id := range strings.Split(idsRaw, ",") {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if !isUUID(id) {
			p.Err().Add("ids", "Invalid UUID")
			continue
		}
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		p.Err().Add("ids", "Too small: expected array to have >=1 items")
	}
	if len(ids) > 20 {
		p.Err().Add("ids", "Too big: expected array to have <=20 items")
	}
	timezone, hasTZ := p.OptionalString("timezone")
	startAt, hasStart := p.Int("startAt")
	endAt, hasEnd := p.Int("endAt")
	_, hasPeriod := p.OptionalString("period")
	if (hasStart && !hasEnd) || (!hasStart && hasEnd) {
		p.Err().Add("startAt", "startAt and endAt must be provided together")
	}
	if hasPeriod && (hasStart || hasEnd) {
		p.Err().Add("period", "period cannot be combined with an explicit date range")
	}
	if verr := p.ErrOrNil(); verr != nil {
		httpx.WriteValidation(w, verr)
		return
	}
	if !hasTZ || timezone == "" {
		timezone = "UTC"
	}

	var startDate, endDate time.Time
	if hasStart && hasEnd {
		startDate = time.UnixMilli(startAt)
		endDate = time.UnixMilli(endAt)
	} else {
		// Default window: parseDateRange('7day') = startOfDay(now) - 7 days .. endOfDay(now),
		// i.e. eight calendar days and therefore 16 twelve-hour buckets.
		now := time.Now().In(locOrUTC(timezone))
		endDate = time.Date(now.Year(), now.Month(), now.Day(), 23, 59, 59, 999e6, now.Location())
		startDate = time.Date(now.Year(), now.Month(), now.Day()-7, 0, 0, 0, 0, now.Location())
	}

	allowed, err := s.checker().CanViewBatchWebsites(r.Context(), rc.Auth, ids)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	charts, err := s.Store.WebsiteListCharts(r.Context(), allowed, startDate, endDate, timezone)
	if err != nil {
		log.Printf("website charts: %v", err)
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, map[string]any{"data": charts})
}

func locOrUTC(name string) *time.Location {
	if name == "" || name == "UTC" {
		return time.UTC
	}
	if l, err := time.LoadLocation(name); err == nil {
		return l
	}
	return time.UTC
}

// handleLinkCharts ports GET /api/links/charts: the same 12h sparkline, but only
// link events (event_type 3) and without a `period` fallback.
func (s *Server) handleLinkCharts(w http.ResponseWriter, r *http.Request) {
	s.entityCharts(w, r, 3, func(ctx context.Context, a *auth.Auth, id string) (bool, error) {
		return s.checker().CanViewLink(ctx, a, id)
	})
}

// handlePixelCharts ports GET /api/pixels/charts (event_type 4).
func (s *Server) handlePixelCharts(w http.ResponseWriter, r *http.Request) {
	s.entityCharts(w, r, 4, func(ctx context.Context, a *auth.Auth, id string) (bool, error) {
		return s.checker().CanViewPixel(ctx, a, id)
	})
}

func (s *Server) entityCharts(w http.ResponseWriter, r *http.Request, eventType int,
	canView func(context.Context, *auth.Auth, string) (bool, error)) {
	rc, ok := s.withAuth(w, r, false)
	if !ok {
		return
	}
	p := rc.Query
	idsRaw := p.String("ids")
	var ids []string
	for _, id := range strings.Split(idsRaw, ",") {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if !isUUID(id) {
			p.Err().Add("ids", "Invalid UUID")
			continue
		}
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		p.Err().Add("ids", "Too small: expected array to have >=1 items")
	}
	timezone, hasTZ := p.OptionalString("timezone")
	startAt, hasStart := p.Int("startAt")
	endAt, hasEnd := p.Int("endAt")
	if (hasStart && !hasEnd) || (!hasStart && hasEnd) {
		p.Err().Add("startAt", "startAt and endAt must be provided together")
	}
	if verr := p.ErrOrNil(); verr != nil {
		httpx.WriteValidation(w, verr)
		return
	}
	if !hasTZ || timezone == "" {
		timezone = "UTC"
	}
	var startDate, endDate time.Time
	if hasStart && hasEnd {
		startDate = time.UnixMilli(startAt)
		endDate = time.UnixMilli(endAt)
	} else {
		now := time.Now().In(locOrUTC(timezone))
		endDate = time.Date(now.Year(), now.Month(), now.Day(), 23, 59, 59, 999e6, now.Location())
		startDate = time.Date(now.Year(), now.Month(), now.Day()-7, 0, 0, 0, 0, now.Location())
	}
	allowed := []string{}
	for _, id := range ids {
		okView, err := canView(r.Context(), rc.Auth, id)
		if err != nil {
			httpx.ServerError(w, "")
			return
		}
		if okView {
			allowed = append(allowed, id)
		}
	}
	charts, err := s.Store.WebsiteListCharts(r.Context(), allowed, startDate, endDate, timezone, eventType)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, map[string]any{"data": charts})
}
