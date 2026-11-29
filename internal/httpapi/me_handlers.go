package httpapi

import (
	"log"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/umami-go/umami/internal/auth"
	"github.com/umami-go/umami/internal/httpx"
	"github.com/umami-go/umami/internal/models"
	"github.com/umami-go/umami/internal/queries"
)

// handleMeTeams ports GET /api/me/teams.
func (s *Server) handleMeTeams(w http.ResponseWriter, r *http.Request) {
	rc, ok := s.withAuth(w, r, false)
	if !ok {
		return
	}
	opt := listOptionsFrom(rc.Query)
	if verr := rc.Query.ErrOrNil(); verr != nil {
		httpx.WriteValidation(w, verr)
		return
	}
	teams, err := s.Store.GetUserTeams(r.Context(), rc.Auth.User.ID, opt)
	if err != nil {
		log.Printf("me teams: %v", err)
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, teams)
}

// handleMeWebsites ports GET /api/me/websites.
func (s *Server) handleMeWebsites(w http.ResponseWriter, r *http.Request) {
	rc, ok := s.withAuth(w, r, false)
	if !ok {
		return
	}
	opt := listOptionsFrom(rc.Query)
	includeTeams := rc.Query.Has("includeTeams")
	if verr := rc.Query.ErrOrNil(); verr != nil {
		httpx.WriteValidation(w, verr)
		return
	}
	var page models.Page[models.WebsiteWithShare]
	var err error
	if includeTeams {
		page, err = s.Store.GetAllUserWebsitesIncludingTeamAccess(r.Context(), rc.Auth.User.ID, opt)
	} else {
		page, err = s.Store.GetUserWebsites(r.Context(), rc.Auth.User.ID, opt)
	}
	if err != nil {
		log.Printf("me websites: %v", err)
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, page)
}

// handleChangePassword ports POST /api/me/password.
func (s *Server) handleChangePassword(w http.ResponseWriter, r *http.Request) {
	rc, ok := s.withBody(w, r, false)
	if !ok {
		return
	}
	p := rc.Body
	current := p.String("currentPassword")
	newPassword := p.String("newPassword")
	if newPassword != "" && len(newPassword) < 8 {
		p.Err().Add("newPassword", "Too small: expected string to have >=8 characters")
	}
	if verr := p.ErrOrNil(); verr != nil {
		httpx.WriteValidation(w, verr)
		return
	}

	user, err := s.Store.GetUser(r.Context(), rc.Auth.User.ID, true)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if user == nil {
		httpx.NotFound(w, nil)
		return
	}
	if !auth.CheckPassword(current, user.Password) {
		httpx.BadRequest(w, httpx.ErrorBody{"message": "Current password is incorrect"})
		return
	}
	hash, err := auth.HashPassword(newPassword)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	updated, err := s.Store.UpdateUserPassword(r.Context(), user.ID, hash)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	token, err := s.Auth.CreateSessionToken(user.ID, user.Role, hash)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, map[string]any{
		"id":        updated.ID,
		"username":  updated.Username,
		"role":      updated.Role,
		"createdAt": updated.CreatedAt,
		"token":     token,
	})
}

func (s *Server) handleListAPIKeys(w http.ResponseWriter, r *http.Request) {
	rc, ok := s.withAuth(w, r, false)
	if !ok {
		return
	}
	if !s.Cfg.IsAPIKeyEnabled() {
		httpx.NotFound(w, nil)
		return
	}
	keys, err := s.Store.ListAPIKeys(r.Context(), rc.Auth.User.ID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, keys)
}

func (s *Server) handleCreateAPIKey(w http.ResponseWriter, r *http.Request) {
	rc, ok := s.withBody(w, r, false)
	if !ok {
		return
	}
	name, okName := rc.Body.TrimmedString("name", 1, 255)
	if verr := rc.Body.ErrOrNil(); verr != nil || !okName {
		if verr == nil {
			verr = rc.Body.ErrOrNil()
		}
		httpx.WriteValidation(w, verr)
		return
	}
	if !s.Cfg.IsAPIKeyEnabled() {
		httpx.NotFound(w, nil)
		return
	}
	key := auth.GenerateAPIKey()
	created, err := s.Store.CreateAPIKey(r.Context(), queries.CreateAPIKeyInput{
		ID:        newUUID(),
		UserID:    rc.Auth.User.ID,
		Name:      name,
		KeyHash:   auth.HashAPIKey(key),
		KeyPrefix: auth.APIKeyPrefixOf(key),
	})
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, map[string]any{
		"id":        created.ID,
		"name":      created.Name,
		"keyPrefix": created.KeyPrefix,
		"createdAt": created.CreatedAt,
		"key":       key,
	})
}

func (s *Server) handleDeleteAPIKey(w http.ResponseWriter, r *http.Request) {
	rc, ok := s.withAuth(w, r, false)
	if !ok {
		return
	}
	if !s.Cfg.IsAPIKeyEnabled() {
		httpx.NotFound(w, nil)
		return
	}
	keyID := chi.URLParam(r, "keyId")
	count, err := s.Store.DeleteAPIKey(r.Context(), keyID, rc.Auth.User.ID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if count == 0 {
		httpx.NotFound(w, nil)
		return
	}
	httpx.OK(w)
}
