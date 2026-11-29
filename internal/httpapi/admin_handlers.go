package httpapi

import (
	"net/http"

	"github.com/umami-go/umami/internal/httpx"
)

// handleAdminUsers ports GET /api/admin/users.
func (s *Server) handleAdminUsers(w http.ResponseWriter, r *http.Request) {
	s.adminList(w, r, func(opt queriesListOptions) (any, error) {
		return s.Store.GetAnyUsers(r.Context(), opt)
	})
}

// handleAdminTeams ports GET /api/admin/teams.
func (s *Server) handleAdminTeams(w http.ResponseWriter, r *http.Request) {
	s.adminList(w, r, func(opt queriesListOptions) (any, error) {
		return s.Store.GetAnyTeam(r.Context(), opt)
	})
}

// handleAdminWebsites ports GET /api/admin/websites.
func (s *Server) handleAdminWebsites(w http.ResponseWriter, r *http.Request) {
	s.adminList(w, r, func(opt queriesListOptions) (any, error) {
		return s.Store.GetAnyWebsites(r.Context(), opt)
	})
}

func (s *Server) adminList(w http.ResponseWriter, r *http.Request, fn func(opt queriesListOptions) (any, error)) {
	rc, ok := s.withAuth(w, r, false)
	if !ok {
		return
	}
	if rc.Auth.User.Role != "admin" {
		httpx.Unauthorized(w, nil)
		return
	}
	opt := listOptionsFrom(rc.Query)
	if verr := rc.Query.ErrOrNil(); verr != nil {
		httpx.WriteValidation(w, verr)
		return
	}
	page, err := fn(opt)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, page)
}
