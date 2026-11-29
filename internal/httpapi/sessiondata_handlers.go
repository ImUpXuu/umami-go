package httpapi

import (
	"log"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/umami-go/umami/internal/httpx"
)

// Session-data endpoints, ported from
//   src/app/api/websites/[websiteId]/session-data/**  and  session-data-pivot/**
//
// They mirror the event-data family but read `session_data`; the tuple filter is
// `pf_`-prefixed (parsePropertyFilters) and property rows are counted per
// distinct session.

// sessionDataOpts is the base schema: required range + filterParams.
var sessionDataOpts = analyticsQueryOpts{Mode: modePeriod, Required: true}

// handleSessionDataValues ports GET /session-data/values.
func (s *Server) handleSessionDataValues(w http.ResponseWriter, r *http.Request) {
	opts := sessionDataOpts
	opts.ExtraOptional = "propertyName"
	opts.NeedDataType = true
	f, p, ok := s.analyticsEndpoint(w, r, opts, s.sectionAccess("sessions"))
	if !ok {
		return
	}
	rows, err := s.Store.SessionDataValues(ctxOf(r), chi.URLParam(r, "websiteId"), f, p.Extra, p.DataType)
	if err != nil {
		log.Printf("session-data values: %v", err)
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, rows)
}

// handleSessionDataProperties ports GET /session-data/properties.
func (s *Server) handleSessionDataProperties(w http.ResponseWriter, r *http.Request) {
	opts := sessionDataOpts
	opts.ExtraOptional = "propertyName"
	f, p, ok := s.analyticsEndpoint(w, r, opts, s.sectionAccess("sessions"))
	if !ok {
		return
	}
	rows, err := s.Store.SessionDataProperties(ctxOf(r), chi.URLParam(r, "websiteId"), f,
		pfFilters(r), p.Extra)
	if err != nil {
		log.Printf("session-data properties: %v", err)
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, rows)
}

// handleSessionDataStats ports GET /session-data/stats.
func (s *Server) handleSessionDataStats(w http.ResponseWriter, r *http.Request) {
	opts := sessionDataOpts
	opts.NeedPropertyName = true
	f, p, ok := s.analyticsEndpoint(w, r, opts, s.sectionAccess("sessions"))
	if !ok {
		return
	}
	rows, err := s.Store.SessionDataActivityStats(ctxOf(r), chi.URLParam(r, "websiteId"), f,
		p.PropertyName, pfFilters(r))
	if err != nil {
		log.Printf("session-data stats: %v", err)
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, rows)
}

// sessionDataSeriesOpts is the schema shared by the four series routes.
func sessionDataSeriesOpts(numeric bool) analyticsQueryOpts {
	opts := sessionDataOpts
	opts.NeedPropertyName = true
	opts.NeedMetric = numeric
	return opts
}

// handleSessionDataArraySeries ports GET /session-data/array-series.
func (s *Server) handleSessionDataArraySeries(w http.ResponseWriter, r *http.Request) {
	f, p, ok := s.analyticsEndpoint(w, r, sessionDataSeriesOpts(false), s.sectionAccess("sessions"))
	if !ok {
		return
	}
	data, err := s.Store.SessionDataArraySeries(ctxOf(r), chi.URLParam(r, "websiteId"),
		p.PropertyName, f, pfFilters(r))
	writeSeriesResult(w, "session-data array-series", err, data)
}

// handleSessionDataDateSeries ports GET /session-data/date-series.
func (s *Server) handleSessionDataDateSeries(w http.ResponseWriter, r *http.Request) {
	f, p, ok := s.analyticsEndpoint(w, r, sessionDataSeriesOpts(false), s.sectionAccess("sessions"))
	if !ok {
		return
	}
	data, err := s.Store.SessionDataDateSeries(ctxOf(r), chi.URLParam(r, "websiteId"),
		p.PropertyName, f, pfFilters(r))
	writeSeriesResult(w, "session-data date-series", err, data)
}

// handleSessionDataNumericSeries ports GET /session-data/numeric-series.
func (s *Server) handleSessionDataNumericSeries(w http.ResponseWriter, r *http.Request) {
	f, p, ok := s.analyticsEndpoint(w, r, sessionDataSeriesOpts(true), s.sectionAccess("sessions"))
	if !ok {
		return
	}
	data, err := s.Store.SessionDataNumericSeries(ctxOf(r), chi.URLParam(r, "websiteId"),
		p.PropertyName, p.Metric, f, pfFilters(r))
	writeSeriesResult(w, "session-data numeric-series", err, data)
}

// handleSessionDataNumericStats ports GET /session-data/numeric-stats.
func (s *Server) handleSessionDataNumericStats(w http.ResponseWriter, r *http.Request) {
	f, p, ok := s.analyticsEndpoint(w, r, sessionDataSeriesOpts(false), s.sectionAccess("sessions"))
	if !ok {
		return
	}
	data, err := s.Store.SessionDataNumericStats(ctxOf(r), chi.URLParam(r, "websiteId"),
		p.PropertyName, f, pfFilters(r))
	writeSeriesResult(w, "session-data numeric-stats", err, data)
}

// handleSessionDataPropertySeries ports GET /session-data/property-series.
func (s *Server) handleSessionDataPropertySeries(w http.ResponseWriter, r *http.Request) {
	f, p, ok := s.analyticsEndpoint(w, r, sessionDataSeriesOpts(false), s.sectionAccess("sessions"))
	if !ok {
		return
	}
	data, err := s.Store.SessionDataPropertySeries(ctxOf(r), chi.URLParam(r, "websiteId"),
		p.PropertyName, f, pfFilters(r))
	writeSeriesResult(w, "session-data property-series", err, data)
}
