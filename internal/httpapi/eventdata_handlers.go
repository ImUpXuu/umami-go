package httpapi

import (
	"log"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/umami-go/umami/internal/httpx"
	"github.com/umami-go/umami/internal/queries"
)

// Event-data endpoints, ported from
//   src/app/api/websites/[websiteId]/event-data/**  and  event-data-pivot/**
//
// They all run withPeriodDateRange (required) and the filterParams set; three of
// them also accept a plain string (event / eventName / propertyName). The
// property filters come from the legacy `pf_<name>` prefix, which this family of
// routes parses with parsePropertyFilters into getPropertyFilterQuery's
// `and website_event.event_id in (...)`, while the newer `epfN` filters still flow
// through getQueryFilters as usual.

// eventDataOpts is the base schema shared by the event-data routes.
var eventDataOpts = analyticsQueryOpts{Mode: modePeriod, Required: true}

// handleEventData ports GET /event-data: raw rows grouped per event.
func (s *Server) handleEventData(w http.ResponseWriter, r *http.Request) {
	opts := eventDataOpts
	opts.NeedPaging = true
	f, p, ok := s.analyticsEndpoint(w, r, opts,
		s.sectionRowsAccess("events"))
	if !ok {
		return
	}
	websiteID := chi.URLParam(r, "websiteId")
	opt := listOptionsFor(p)
	opt.Page = 1
	if p.Page > 0 {
		opt.Page = p.Page
	}
	page, err := s.Store.EventData(ctxOf(r), websiteID, f, opt)
	if err != nil {
		log.Printf("event-data: %v", err)
		httpx.ServerError(w, "")
		return
	}
	// The route regroups the flat rows: one entry per eventId with the property
	// rows nested under eventProperties.
	type eventEntry struct {
		WebsiteID       string              `json:"websiteId"`
		EventID         string              `json:"eventId"`
		EventName       *string             `json:"eventName"`
		EventProperties []map[string]any    `json:"eventProperties"`
	}
	order := []string{}
	byID := map[string]*eventEntry{}
	for _, row := range page["data"].([]queries.EventDataRecord) {
		entry, exists := byID[row.EventID]
		if !exists {
			entry = &eventEntry{WebsiteID: row.WebsiteID, EventID: row.EventID,
				EventName: row.EventName, EventProperties: []map[string]any{}}
			byID[row.EventID] = entry
			order = append(order, row.EventID)
		}
		entry.EventProperties = append(entry.EventProperties, map[string]any{
			"dataKey": row.DataKey, "stringValue": row.StringValue,
			"numberValue": row.NumberValue, "dateValue": row.DateValue,
			"dataType": row.DataType, "createdAt": row.CreatedAt,
		})
	}
	data := make([]*eventEntry, 0, len(order))
	for _, id := range order {
		data = append(data, byID[id])
	}
	httpx.WriteJSON(w, 200, map[string]any{
		"data": data, "count": page["count"], "page": page["page"], "pageSize": page["pageSize"],
	})
}

// sectionRowsAccess builds an analyticsAccess from canViewWebsiteSectionRows.
func (s *Server) sectionRowsAccess(sections ...string) analyticsAccess {
	return func(rc *requestContext, websiteID string) (bool, error) {
		return s.checker().CanViewWebsiteSectionRows(rc.Ctx, rc.Auth, websiteID, sections...)
	}
}

// pfFilters returns the `pf_` property filters of the request.
func pfFilters(r *http.Request) []queries.PropertyFilter {
	return parsePropertyFilters(r.URL.Query())
}

// handleEventDataByID ports GET /event-data/{eventId}: no schema, no filters.
func (s *Server) handleEventDataByID(w http.ResponseWriter, r *http.Request) {
	rc, ok := s.withAuth(w, r, false)
	if !ok {
		return
	}
	websiteID := chi.URLParam(r, "websiteId")
	eventID := chi.URLParam(r, "eventId")
	allowed, err := s.checker().CanViewWebsiteSectionRows(r.Context(), rc.Auth, websiteID, "events")
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if !allowed {
		httpx.Unauthorized(w, nil)
		return
	}
	rows, err := s.Store.EventDataByID(r.Context(), websiteID, eventID)
	if err != nil {
		log.Printf("event-data by id: %v", err)
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, rows)
}

// handleEventDataEvents ports GET /event-data/events.
func (s *Server) handleEventDataEvents(w http.ResponseWriter, r *http.Request) {
	opts := eventDataOpts
	opts.ExtraOptional = "event"
	f, p, ok := s.analyticsEndpoint(w, r, opts, s.sectionAccess("events"))
	if !ok {
		return
	}
	websiteID := chi.URLParam(r, "websiteId")
	rows, err := s.Store.EventDataEvents(ctxOf(r), websiteID, f, p.Extra)
	if err != nil {
		log.Printf("event-data events: %v", err)
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, rows)
}

// handleEventDataFields ports GET /event-data/fields.
func (s *Server) handleEventDataFields(w http.ResponseWriter, r *http.Request) {
	opts := eventDataOpts
	opts.ExtraOptional = "eventName"
	f, p, ok := s.analyticsEndpoint(w, r, opts, s.sectionAccess("events"))
	if !ok {
		return
	}
	websiteID := chi.URLParam(r, "websiteId")
	rows, err := s.Store.EventDataFields(ctxOf(r), websiteID, f, p.Extra)
	if err != nil {
		log.Printf("event-data fields: %v", err)
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, rows)
}

// handleEventDataProperties ports GET /event-data/properties.
func (s *Server) handleEventDataProperties(w http.ResponseWriter, r *http.Request) {
	f, _, ok := s.analyticsEndpoint(w, r, eventDataOpts, s.sectionAccess("events"))
	if !ok {
		return
	}
	websiteID := chi.URLParam(r, "websiteId")
	rows, err := s.Store.EventDataProperties(ctxOf(r), websiteID, f)
	if err != nil {
		log.Printf("event-data properties: %v", err)
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, rows)
}

// handleEventDataStats ports GET /event-data/stats.
func (s *Server) handleEventDataStats(w http.ResponseWriter, r *http.Request) {
	f, _, ok := s.analyticsEndpoint(w, r, eventDataOpts, s.sectionAccess("events"))
	if !ok {
		return
	}
	websiteID := chi.URLParam(r, "websiteId")
	stats, err := s.Store.EventDataStats(ctxOf(r), websiteID, f)
	if err != nil {
		log.Printf("event-data stats: %v", err)
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, stats)
}

// handleEventDataValues ports GET /event-data/values.
func (s *Server) handleEventDataValues(w http.ResponseWriter, r *http.Request) {
	opts := eventDataOpts
	opts.ExtraOptional = "eventName"
	opts.NeedPropertyName = true
	opts.NeedDataType = true
	f, p, ok := s.analyticsEndpoint(w, r, opts, s.sectionAccess("events"))
	if !ok {
		return
	}
	websiteID := chi.URLParam(r, "websiteId")
	rows, err := s.Store.EventDataValues(ctxOf(r), websiteID, f, p.Extra, p.PropertyName, p.DataType)
	if err != nil {
		log.Printf("event-data values: %v", err)
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, rows)
}
