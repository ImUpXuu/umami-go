package httpapi

import (
	"log"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/umami-go/umami/internal/httpx"
)

// event-data-pivot endpoints, ported from
//   src/app/api/websites/[websiteId]/event-data-pivot/**
//
// Every route takes the required date range plus filterParams; the pivot itself
// also pages, the series routes take eventName/propertyName (and metric for the
// numeric series). All of them parse the legacy `pf_` property filters.

// handleEventDataPivot ports GET /event-data-pivot.
func (s *Server) handleEventDataPivot(w http.ResponseWriter, r *http.Request) {
	opts := analyticsQueryOpts{Mode: modePeriod, Required: true}
	opts.ExtraString = "eventName"
	opts.NeedPaging = true
	f, p, ok := s.analyticsEndpoint(w, r, opts, s.sectionRowsAccess("events"))
	if !ok {
		return
	}
	websiteID := chi.URLParam(r, "websiteId")
	page, err := s.Store.EventDataPivot(ctxOf(r), websiteID, p.Extra, f, pfFilters(r))
	if err != nil {
		log.Printf("event-data pivot: %v", err)
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, page)
}

// eventDataSeriesOpts is the shared schema of the five series routes.
func eventDataSeriesOpts(numeric bool) analyticsQueryOpts {
	opts := analyticsQueryOpts{Mode: modePeriod, Required: true}
	opts.ExtraString = "eventName"
	opts.NeedPropertyName = true
	opts.NeedMetric = numeric
	return opts
}

// handleEventDataArraySeries ports GET /event-data-pivot/array-series.
func (s *Server) handleEventDataArraySeries(w http.ResponseWriter, r *http.Request) {
	f, p, ok := s.analyticsEndpoint(w, r, eventDataSeriesOpts(false), s.sectionAccess("events"))
	if !ok {
		return
	}
	data, err := s.Store.EventDataArraySeries(ctxOf(r), chi.URLParam(r, "websiteId"),
		p.Extra, p.PropertyName, f, pfFilters(r))
	writeSeriesResult(w, "event-data array-series", err, data)
}

// handleEventDataDateSeries ports GET /event-data-pivot/date-series.
func (s *Server) handleEventDataDateSeries(w http.ResponseWriter, r *http.Request) {
	f, p, ok := s.analyticsEndpoint(w, r, eventDataSeriesOpts(false), s.sectionAccess("events"))
	if !ok {
		return
	}
	data, err := s.Store.EventDataDateSeries(ctxOf(r), chi.URLParam(r, "websiteId"),
		p.Extra, p.PropertyName, f, pfFilters(r))
	writeSeriesResult(w, "event-data date-series", err, data)
}

// handleEventDataNumericSeries ports GET /event-data-pivot/numeric-series.
func (s *Server) handleEventDataNumericSeries(w http.ResponseWriter, r *http.Request) {
	f, p, ok := s.analyticsEndpoint(w, r, eventDataSeriesOpts(true), s.sectionAccess("events"))
	if !ok {
		return
	}
	data, err := s.Store.EventDataNumericSeries(ctxOf(r), chi.URLParam(r, "websiteId"),
		p.Extra, p.PropertyName, p.Metric, f, pfFilters(r))
	writeSeriesResult(w, "event-data numeric-series", err, data)
}

// handleEventDataNumericStats ports GET /event-data-pivot/numeric-stats.
func (s *Server) handleEventDataNumericStats(w http.ResponseWriter, r *http.Request) {
	f, p, ok := s.analyticsEndpoint(w, r, eventDataSeriesOpts(false), s.sectionAccess("events"))
	if !ok {
		return
	}
	data, err := s.Store.EventDataNumericStats(ctxOf(r), chi.URLParam(r, "websiteId"),
		p.Extra, p.PropertyName, f, pfFilters(r))
	writeSeriesResult(w, "event-data numeric-stats", err, data)
}

// handleEventDataPropertySeries ports GET /event-data-pivot/property-series.
func (s *Server) handleEventDataPropertySeries(w http.ResponseWriter, r *http.Request) {
	f, p, ok := s.analyticsEndpoint(w, r, eventDataSeriesOpts(false), s.sectionAccess("events"))
	if !ok {
		return
	}
	data, err := s.Store.EventDataPropertySeries(ctxOf(r), chi.URLParam(r, "websiteId"),
		p.Extra, p.PropertyName, f, pfFilters(r))
	writeSeriesResult(w, "event-data property-series", err, data)
}

// writeSeriesResult is the shared tail of the series handlers.
func writeSeriesResult(w http.ResponseWriter, label string, err error, body any) {
	if err != nil {
		log.Printf("%s: %v", label, err)
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, body)
}
