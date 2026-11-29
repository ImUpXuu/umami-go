package httpapi

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/umami-go/umami/internal/httpx"
	"github.com/umami-go/umami/internal/models"
	"github.com/umami-go/umami/internal/queries"
)

func (s *Server) handleListPixels(w http.ResponseWriter, r *http.Request) {
	rc, ok := s.withAuth(w, r, false)
	if !ok {
		return
	}
	opt := listOptionsFrom(rc.Query)
	if verr := rc.Query.ErrOrNil(); verr != nil {
		httpx.WriteValidation(w, verr)
		return
	}
	page, err := s.Store.GetUserPixels(r.Context(), rc.Auth.User.ID, opt)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, page)
}

func (s *Server) handleCreatePixel(w http.ResponseWriter, r *http.Request) {
	rc, ok := s.withBody(w, r, false)
	if !ok {
		return
	}
	p := rc.Body
	name, okName := p.TrimmedString("name", 0, 100)
	slug, okSlug := p.TrimmedString("slug", 8, 100)
	teamID, hasTeam := p.OptionalString("teamId")
	if hasTeam && teamID != "" && !isUUID(teamID) {
		p.Err().Add("teamId", "Invalid UUID")
	}
	id, hasID := p.OptionalString("id")
	if hasID && id != "" && !isUUID(id) {
		p.Err().Add("id", "Invalid UUID")
	}
	if verr := p.ErrOrNil(); verr != nil || !okName || !okSlug {
		if verr == nil {
			verr = p.ErrOrNil()
		}
		httpx.WriteValidation(w, verr)
		return
	}
	canCreate, err := s.canCreateWebsite(r.Context(), rc.Auth, teamID, hasTeam && teamID != "")
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if !canCreate {
		httpx.Unauthorized(w, nil)
		return
	}
	newID := newUUID()
	if hasID && id != "" {
		inUse, err := s.isEntityIDInUse(r.Context(), id)
		if err != nil {
			httpx.ServerError(w, "")
			return
		}
		if inUse {
			httpx.BadRequest(w, httpx.ErrorBody{"message": "ID already in use."})
			return
		}
		newID = id
	}
	var teamPtr, userPtr *string
	if hasTeam && teamID != "" {
		teamPtr = &teamID
	} else {
		u := rc.Auth.User.ID
		userPtr = &u
	}
	pixel, err := s.Store.CreatePixel(r.Context(), models.Pixel{
		ID: newID, Name: name, Slug: slug, UserID: userPtr, TeamID: teamPtr,
	})
	if err != nil {
		if err == queries.ErrNotUnique {
			// The reference's create handlers do not catch the unique violation: the
			// unhandled Prisma error surfaces as 500 with an empty body. Only the
			// update path maps it to 400 "That slug is already taken.".
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, pixel)
}

func (s *Server) handleGetPixel(w http.ResponseWriter, r *http.Request) {
	rc, ok := s.withAuth(w, r, false)
	if !ok {
		return
	}
	pixelID := chi.URLParam(r, "pixelId")
	allowed, err := s.checker().CanViewPixel(r.Context(), rc.Auth, pixelID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if !allowed {
		httpx.Unauthorized(w, nil)
		return
	}
	pixel, err := s.Store.GetPixel(r.Context(), pixelID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, pixel)
}

func (s *Server) handleUpdatePixel(w http.ResponseWriter, r *http.Request) {
	rc, ok := s.withBody(w, r, false)
	if !ok {
		return
	}
	p := rc.Body
	var name, slug *string
	if v, present := p.OptionalString("name"); present {
		if len(v) > 100 {
			p.Err().Add("name", "Too big: expected string to have <=100 characters")
		} else {
			name = &v
		}
	}
	if v, present := p.OptionalString("slug"); present {
		if len(v) < 8 || len(v) > 100 {
			p.Err().Add("slug", "Too small: expected string to have >=8 characters")
		} else {
			slug = &v
		}
	}
	if verr := p.ErrOrNil(); verr != nil {
		httpx.WriteValidation(w, verr)
		return
	}
	pixelID := chi.URLParam(r, "pixelId")
	allowed, err := s.checker().CanUpdatePixel(r.Context(), rc.Auth, pixelID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if !allowed {
		httpx.Unauthorized(w, nil)
		return
	}
	pixel, err := s.Store.UpdatePixel(r.Context(), pixelID, name, slug)
	if err != nil {
		if err == queries.ErrNotUnique {
			httpx.BadRequest(w, httpx.ErrorBody{"message": "That slug is already taken."})
			return
		}
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, pixel)
}

func (s *Server) handleDeletePixel(w http.ResponseWriter, r *http.Request) {
	rc, ok := s.withAuth(w, r, false)
	if !ok {
		return
	}
	pixelID := chi.URLParam(r, "pixelId")
	allowed, err := s.checker().CanDeletePixel(r.Context(), rc.Auth, pixelID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if !allowed {
		httpx.Unauthorized(w, nil)
		return
	}
	if err := s.Store.DeletePixel(r.Context(), pixelID); err != nil {
		httpx.ServerError(w, "")
		return
	}
	httpx.OK(w)
}
