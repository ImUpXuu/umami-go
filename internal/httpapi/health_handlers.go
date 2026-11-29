package httpapi

import (
	"context"
	"net/http"
	"time"

	"github.com/umami-go/umami/internal/httpx"
)

// handleReady reports service readiness: the database must answer within the
// probe budget. A failure is a 503 with the error text so an operator can see
// why the container was not routed traffic.
func (s *Server) handleReady(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if err := s.DB.Pool.Ping(ctx); err != nil {
		httpx.WriteJSON(w, http.StatusServiceUnavailable,
			map[string]any{"ok": false, "database": err.Error()})
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "database": "up"})
}
