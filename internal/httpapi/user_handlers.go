package httpapi

import (
	"log"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/umami-go/umami/internal/auth"
	"github.com/umami-go/umami/internal/httpx"
	"github.com/umami-go/umami/internal/models"
	"github.com/umami-go/umami/internal/permissions"
	"github.com/umami-go/umami/internal/queries"
)

// handleCreateUser ports POST /api/users. Admin only; usernames are lowercased
// and duplicates (including soft-deleted) are a 400 "User already exists".
func (s *Server) handleCreateUser(w http.ResponseWriter, r *http.Request) {
	rc, ok := s.withBody(w, r, false)
	if !ok {
		return
	}
	p := rc.Body
	id, hasID := p.OptionalString("id")
	if hasID && !isUUID(id) {
		p.Err().Add("id", "Invalid UUID")
	}
	username, okUser := p.TrimmedString("username", 0, 255)
	password := p.String("password")
	if password != "" && (len(password) < 8 || len(password) > 255) {
		p.Err().Add("password", "Too small: expected string to have >=8 characters")
	}
	role, okRole := p.Enum("role", "admin", "user", "view-only")
	if verr := p.ErrOrNil(); verr != nil || !okUser || !okRole {
		if verr == nil {
			verr = p.ErrOrNil()
		}
		httpx.WriteValidation(w, verr)
		return
	}
	if !permissions.CanCreateUser(rc.Auth) {
		httpx.Unauthorized(w, nil)
		return
	}
	// The reference lowercases after deciding the stored value (username.toLowerCase()).
	lowerName := lowerASCII(username)
	existing, err := s.Store.GetUserByUsername(r.Context(), lowerName, false, true)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if existing != nil {
		httpx.BadRequest(w, httpx.ErrorBody{"message": "User already exists"})
		return
	}
	hash, err := auth.HashPassword(password)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	newID := newUUID()
	if hasID && id != "" {
		newID = id
	}
	created, err := s.Store.CreateUser(r.Context(), newID, lowerName, hash, role)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, map[string]any{"id": created.ID, "username": created.Username, "role": created.Role})
}

func (s *Server) handleGetUser(w http.ResponseWriter, r *http.Request) {
	rc, ok := s.withAuth(w, r, false)
	if !ok {
		return
	}
	userID := chi.URLParam(r, "userId")
	if !permissions.CanViewUser(rc.Auth, userID) {
		httpx.Unauthorized(w, nil)
		return
	}
	user, err := s.Store.GetUser(r.Context(), userID, false)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, user)
}

func (s *Server) handleUpdateUser(w http.ResponseWriter, r *http.Request) {
	rc, ok := s.withBody(w, r, false)
	if !ok {
		return
	}
	userID := chi.URLParam(r, "userId")
	p := rc.Body
	var username, passwordHash, role *string
	if v, present := p.OptionalString("username"); present {
		if len(v) > 255 {
			p.Err().Add("username", "Too big: expected string to have <=255 characters")
		} else {
			lowered := lowerASCII(v)
			username = &lowered
		}
	}
	if v, present := p.OptionalString("password"); present {
		if len(v) < 8 || len(v) > 255 {
			p.Err().Add("password", "Too small: expected string to have >=8 characters")
		} else {
			h, err := auth.HashPassword(v)
			if err != nil {
				httpx.ServerError(w, "")
				return
			}
			passwordHash = &h
		}
	}
	if v, present := p.OptionalString("role"); present {
		switch v {
		case "admin", "user", "view-only":
			role = &v
		default:
			p.Err().Add("role", `Invalid option: expected one of "admin"|"user"|"view-only"`)
		}
	}
	if verr := p.ErrOrNil(); verr != nil {
		httpx.WriteValidation(w, verr)
		return
	}
	if !permissions.CanUpdateUser(rc.Auth, userID) {
		httpx.Unauthorized(w, nil)
		return
	}
	user, err := s.Store.GetUser(r.Context(), userID, false)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if user == nil {
		httpx.NotFound(w, nil)
		return
	}
	// Only admins may change these fields; a self-update is a no-op for them.
	if rc.Auth.User.Role != "admin" {
		username, passwordHash, role = nil, nil, nil
	}
	if username != nil && user.Username != *username {
		existing, err := s.Store.GetUserByUsername(r.Context(), *username, false, false)
		if err != nil {
			httpx.ServerError(w, "")
			return
		}
		if existing != nil && existing.ID != userID {
			httpx.BadRequest(w, httpx.ErrorBody{"message": "User already exists"})
			return
		}
	}
	updated, err := s.Store.UpdateUser(r.Context(), userID, username, passwordHash, role)
	if err != nil {
		if err == queries.ErrNotUnique {
			httpx.BadRequest(w, httpx.ErrorBody{"message": "User already exists"})
			return
		}
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, map[string]any{
		"id": updated.ID, "username": updated.Username, "role": updated.Role, "createdAt": updated.CreatedAt,
	})
}

func (s *Server) handleDeleteUser(w http.ResponseWriter, r *http.Request) {
	rc, ok := s.withAuth(w, r, false)
	if !ok {
		return
	}
	userID := chi.URLParam(r, "userId")
	if !permissions.CanDeleteUser(rc.Auth) {
		httpx.Unauthorized(w, nil)
		return
	}
	if userID == rc.Auth.User.ID {
		httpx.BadRequest(w, httpx.ErrorBody{"message": "You cannot delete yourself."})
		return
	}
	if err := s.Store.DeleteUser(r.Context(), userID); err != nil {
		log.Printf("delete user: %v", err)
		httpx.ServerError(w, "")
		return
	}
	httpx.OK(w)
}

func (s *Server) handleUserTeams(w http.ResponseWriter, r *http.Request) {
	rc, ok := s.withAuth(w, r, false)
	if !ok {
		return
	}
	userID := chi.URLParam(r, "userId")
	if rc.Auth.User.ID != userID && rc.Auth.User.Role != "admin" {
		httpx.Unauthorized(w, nil)
		return
	}
	opt := listOptionsFrom(rc.Query)
	if verr := rc.Query.ErrOrNil(); verr != nil {
		httpx.WriteValidation(w, verr)
		return
	}
	teams, err := s.Store.GetUserTeams(r.Context(), userID, opt)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, teams)
}

func (s *Server) handleUserWebsites(w http.ResponseWriter, r *http.Request) {
	rc, ok := s.withAuth(w, r, false)
	if !ok {
		return
	}
	userID := chi.URLParam(r, "userId")
	if rc.Auth.User.Role != "admin" && rc.Auth.User.ID != userID {
		httpx.Unauthorized(w, nil)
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
		page, err = s.Store.GetAllUserWebsitesIncludingTeamAccess(r.Context(), userID, opt)
	} else {
		page, err = s.Store.GetUserWebsites(r.Context(), userID, opt)
	}
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, page)
}

func lowerASCII(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 32
		}
	}
	return string(b)
}
