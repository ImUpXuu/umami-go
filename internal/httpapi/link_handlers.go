package httpapi

import (
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/umami-go/umami/internal/httpx"
	"github.com/umami-go/umami/internal/models"
	"github.com/umami-go/umami/internal/queries"
)

// handleListLinks ports GET /api/links.
func (s *Server) handleListLinks(w http.ResponseWriter, r *http.Request) {
	rc, ok := s.withAuth(w, r, false)
	if !ok {
		return
	}
	opt := listOptionsFrom(rc.Query)
	if verr := rc.Query.ErrOrNil(); verr != nil {
		httpx.WriteValidation(w, verr)
		return
	}
	page, err := s.Store.GetUserLinks(r.Context(), rc.Auth.User.ID, opt)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, page)
}

// handleCreateLink ports POST /api/links.
func (s *Server) handleCreateLink(w http.ResponseWriter, r *http.Request) {
	rc, ok := s.withBody(w, r, false)
	if !ok {
		return
	}
	p := rc.Body
	name, okName := p.TrimmedString("name", 0, 100)
	urlVal, okURL := p.TrimmedString("url", 0, 500)
	if okURL && !isValidURL(urlVal) {
		p.Err().Add("url", "Invalid URL.")
		okURL = false
	}
	slug, okSlug := p.TrimmedString("slug", 8, 100)
	teamID, hasTeam := p.OptionalString("teamId")
	if hasTeam && teamID != "" && !isUUID(teamID) {
		p.Err().Add("teamId", "Invalid UUID")
	}
	id, hasID := p.OptionalString("id")
	if hasID && id != "" && !isUUID(id) {
		p.Err().Add("id", "Invalid UUID")
	}
	if verr := p.ErrOrNil(); verr != nil || !okName || !okURL || !okSlug {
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
	link, err := s.Store.CreateLink(r.Context(), models.Link{
		ID: newID, Name: name, URL: urlVal, Slug: slug, UserID: userPtr, TeamID: teamPtr,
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
	httpx.WriteJSON(w, 200, link)
}

func (s *Server) handleGetLink(w http.ResponseWriter, r *http.Request) {
	rc, ok := s.withAuth(w, r, false)
	if !ok {
		return
	}
	linkID := chi.URLParam(r, "linkId")
	allowed, err := s.checker().CanViewLink(r.Context(), rc.Auth, linkID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if !allowed {
		httpx.Unauthorized(w, nil)
		return
	}
	link, err := s.Store.GetLink(r.Context(), linkID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, link)
}

func (s *Server) handleUpdateLink(w http.ResponseWriter, r *http.Request) {
	rc, ok := s.withBody(w, r, false)
	if !ok {
		return
	}
	p := rc.Body
	var name, urlVal, slug *string
	if v, present := p.OptionalString("name"); present {
		if len(v) > 100 {
			p.Err().Add("name", "Too big: expected string to have <=100 characters")
		} else {
			name = &v
		}
	}
	if v, present := p.OptionalString("url"); present {
		trimmed := strings.TrimSpace(v)
		if len(trimmed) > 500 || !isValidURL(trimmed) {
			p.Err().Add("url", "Invalid URL.")
		} else {
			urlVal = &trimmed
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
	linkID := chi.URLParam(r, "linkId")
	allowed, err := s.checker().CanUpdateLink(r.Context(), rc.Auth, linkID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if !allowed {
		httpx.Unauthorized(w, nil)
		return
	}
	link, err := s.Store.UpdateLink(r.Context(), linkID, name, urlVal, slug)
	if err != nil {
		if err == queries.ErrNotUnique {
			httpx.BadRequest(w, httpx.ErrorBody{"message": "That slug is already taken."})
			return
		}
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, link)
}

func (s *Server) handleDeleteLink(w http.ResponseWriter, r *http.Request) {
	rc, ok := s.withAuth(w, r, false)
	if !ok {
		return
	}
	linkID := chi.URLParam(r, "linkId")
	allowed, err := s.checker().CanDeleteLink(r.Context(), rc.Auth, linkID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if !allowed {
		httpx.Unauthorized(w, nil)
		return
	}
	if err := s.Store.DeleteLink(r.Context(), linkID); err != nil {
		httpx.ServerError(w, "")
		return
	}
	httpx.OK(w)
}
