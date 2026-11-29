package httpapi

import (
	"log"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/umami-go/umami/internal/httpx"
)

// handleSessionDataPivot ports GET /session-data-pivot.
func (s *Server) handleSessionDataPivot(w http.ResponseWriter, r *http.Request) {
	opts := sessionDataOpts
	opts.NeedPropertyName = true
	opts.NeedPaging = true
	f, p, ok := s.analyticsEndpoint(w, r, opts, s.sectionAccess("sessions"))
	if !ok {
		return
	}
	page, err := s.Store.SessionDataPivot(ctxOf(r), chi.URLParam(r, "websiteId"),
		p.PropertyName, f, pfFilters(r))
	if err != nil {
		log.Printf("session-data pivot: %v", err)
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, page)
}
