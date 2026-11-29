package httpapi

import (
	"log"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/umami-go/umami/internal/httpx"
	"github.com/umami-go/umami/internal/models"
)

// handleListTeams ports GET /api/teams.
func (s *Server) handleListTeams(w http.ResponseWriter, r *http.Request) {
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
		log.Printf("list teams: %v", err)
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, teams)
}

// handleCreateTeam ports POST /api/teams: responds [team, teamUser].
func (s *Server) handleCreateTeam(w http.ResponseWriter, r *http.Request) {
	rc, ok := s.withBody(w, r, false)
	if !ok {
		return
	}
	p := rc.Body
	name, okName := p.TrimmedString("name", 0, 50)
	ownerID, hasOwner := p.OptionalString("ownerId")
	if hasOwner && !isUUID(ownerID) {
		p.Err().Add("ownerId", "Invalid UUID")
	}
	if verr := p.ErrOrNil(); verr != nil || !okName {
		if verr == nil {
			verr = p.ErrOrNil()
		}
		httpx.WriteValidation(w, verr)
		return
	}
	if !s.checker().CanCreateTeam(rc.Auth) {
		httpx.Unauthorized(w, nil)
		return
	}

	teamOwnerID := rc.Auth.User.ID
	if hasOwner && ownerID != "" && rc.Auth.User.Role == "admin" {
		teamOwnerID = ownerID
	}

	teamID := newUUID()
	accessCode := "team_" + randomChars(16)
	team, err := s.Store.CreateTeam(r.Context(), teamID, name, accessCode, teamOwnerID)
	if err != nil {
		log.Printf("create team: %v", err)
		httpx.ServerError(w, "")
		return
	}
	teamUser, err := s.Store.GetTeamUser(r.Context(), teamID, teamOwnerID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, []any{team, teamUser})
}

// handleGetTeam ports GET /api/teams/{teamId}.
func (s *Server) handleGetTeam(w http.ResponseWriter, r *http.Request) {
	rc, ok := s.withAuth(w, r, false)
	if !ok {
		return
	}
	teamID := chi.URLParam(r, "teamId")
	allowed, err := s.checker().CanViewTeam(r.Context(), rc.Auth, teamID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if !allowed {
		httpx.Unauthorized(w, nil)
		return
	}
	team, err := s.Store.GetTeam(r.Context(), teamID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if team == nil {
		httpx.NotFound(w, httpx.ErrorBody{"message": "Team not found."})
		return
	}
	members, err := s.Store.GetTeamMembers(r.Context(), teamID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	out := map[string]any{
		"id": team.ID, "name": team.Name, "accessCode": team.AccessCode, "logoUrl": team.LogoURL,
		"twoFactorRequired": team.TwoFactorRequired, "createdAt": team.CreatedAt,
		"updatedAt": team.UpdatedAt, "deletedAt": team.DeletedAt, "members": members,
	}
	canUpdate, err := s.checker().CanUpdateTeam(r.Context(), rc.Auth, teamID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if !canUpdate {
		delete(out, "accessCode")
	}
	httpx.WriteJSON(w, 200, out)
}

// handleUpdateTeam ports POST /api/teams/{teamId}.
func (s *Server) handleUpdateTeam(w http.ResponseWriter, r *http.Request) {
	rc, ok := s.withBody(w, r, false)
	if !ok {
		return
	}
	teamID := chi.URLParam(r, "teamId")
	var name, accessCode *string
	if v, present := rc.Body.OptionalString("name"); present {
		if len(v) > 50 {
			rc.Body.Err().Add("name", "Too big: expected string to have <=50 characters")
		} else {
			name = &v
		}
	}
	if v, present := rc.Body.OptionalString("accessCode"); present {
		if len(v) > 50 {
			rc.Body.Err().Add("accessCode", "Too big: expected string to have <=50 characters")
		} else {
			accessCode = &v
		}
	}
	if verr := rc.Body.ErrOrNil(); verr != nil {
		httpx.WriteValidation(w, verr)
		return
	}

	allowed, err := s.checker().CanUpdateTeam(r.Context(), rc.Auth, teamID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if !allowed {
		httpx.Unauthorized(w, httpx.ErrorBody{"message": "You must be the owner/manager of this team."})
		return
	}
	team, err := s.Store.UpdateTeam(r.Context(), teamID, name, accessCode)
	if err != nil {
		log.Printf("update team: %v", err)
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, team)
}

// handleDeleteTeam ports DELETE /api/teams/{teamId}.
func (s *Server) handleDeleteTeam(w http.ResponseWriter, r *http.Request) {
	rc, ok := s.withAuth(w, r, false)
	if !ok {
		return
	}
	teamID := chi.URLParam(r, "teamId")
	allowed, err := s.checker().CanDeleteTeam(r.Context(), rc.Auth, teamID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if !allowed {
		httpx.Unauthorized(w, httpx.ErrorBody{"message": "You must be the owner/manager of this team."})
		return
	}
	if err := s.Store.DeleteTeam(r.Context(), teamID); err != nil {
		log.Printf("delete team: %v", err)
		httpx.ServerError(w, "")
		return
	}
	httpx.OK(w)
}

// handleJoinTeam ports POST /api/teams/join.
func (s *Server) handleJoinTeam(w http.ResponseWriter, r *http.Request) {
	rc, ok := s.withBody(w, r, false)
	if !ok {
		return
	}
	accessCode, okCode := rc.Body.TrimmedString("accessCode", 0, 50)
	if verr := rc.Body.ErrOrNil(); verr != nil || !okCode {
		if verr == nil {
			verr = rc.Body.ErrOrNil()
		}
		httpx.WriteValidation(w, verr)
		return
	}
	team, err := s.Store.FindTeamByAccessCode(r.Context(), accessCode)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if team == nil {
		httpx.NotFound(w, httpx.ErrorBody{"message": "Team not found.", "code": "team-not-found"})
		return
	}
	existing, err := s.Store.GetTeamUser(r.Context(), team.ID, rc.Auth.User.ID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if existing != nil {
		httpx.BadRequest(w, httpx.ErrorBody{"message": "User is already a team member."})
		return
	}
	tu, err := s.Store.CreateTeamUser(r.Context(), rc.Auth.User.ID, team.ID, "team-member")
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, tu)
}

func (s *Server) handleListTeamUsers(w http.ResponseWriter, r *http.Request) {
	rc, ok := s.withAuth(w, r, false)
	if !ok {
		return
	}
	teamID := chi.URLParam(r, "teamId")
	allowed, err := s.checker().CanViewTeam(r.Context(), rc.Auth, teamID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if !allowed {
		httpx.Unauthorized(w, httpx.ErrorBody{"message": "You must be a member of this team."})
		return
	}
	opt := listOptionsFrom(rc.Query)
	if verr := rc.Query.ErrOrNil(); verr != nil {
		httpx.WriteValidation(w, verr)
		return
	}
	page, err := s.Store.GetTeamUsers(r.Context(), teamID, opt)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, page)
}

func (s *Server) handleAddTeamUser(w http.ResponseWriter, r *http.Request) {
	rc, ok := s.withBody(w, r, false)
	if !ok {
		return
	}
	teamID := chi.URLParam(r, "teamId")
	userID := rc.Body.String("userId")
	role, okRole := rc.Body.Enum("role", "team-member", "team-view-only", "team-manager")
	if userID != "" && !isUUID(userID) {
		rc.Body.Err().Add("userId", "Invalid UUID")
	}
	if verr := rc.Body.ErrOrNil(); verr != nil || !okRole {
		if verr == nil {
			verr = rc.Body.ErrOrNil()
		}
		httpx.WriteValidation(w, verr)
		return
	}
	allowed, err := s.checker().CanUpdateTeam(r.Context(), rc.Auth, teamID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if !allowed {
		httpx.Unauthorized(w, httpx.ErrorBody{"message": "You must be the owner/manager of this team."})
		return
	}
	existing, err := s.Store.GetTeamUser(r.Context(), teamID, userID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if existing != nil {
		httpx.BadRequest(w, httpx.ErrorBody{"message": "User is already a member of the Team."})
		return
	}
	tu, err := s.Store.CreateTeamUser(r.Context(), userID, teamID, role)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, tu)
}

func (s *Server) handleGetTeamUser(w http.ResponseWriter, r *http.Request) {
	rc, ok := s.withAuth(w, r, false)
	if !ok {
		return
	}
	teamID := chi.URLParam(r, "teamId")
	userID := chi.URLParam(r, "userId")
	allowed, err := s.checker().CanUpdateTeam(r.Context(), rc.Auth, teamID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if !allowed {
		httpx.Unauthorized(w, httpx.ErrorBody{"message": "You must be the owner/manager of this team."})
		return
	}
	tu, err := s.Store.GetTeamUser(r.Context(), teamID, userID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, tu)
}

func (s *Server) handleUpdateTeamUser(w http.ResponseWriter, r *http.Request) {
	rc, ok := s.withBody(w, r, false)
	if !ok {
		return
	}
	teamID := chi.URLParam(r, "teamId")
	userID := chi.URLParam(r, "userId")
	role, okRole := rc.Body.Enum("role", "team-member", "team-view-only", "team-manager")
	if verr := rc.Body.ErrOrNil(); verr != nil || !okRole {
		if verr == nil {
			verr = rc.Body.ErrOrNil()
		}
		httpx.WriteValidation(w, verr)
		return
	}
	allowed, err := s.checker().CanUpdateTeam(r.Context(), rc.Auth, teamID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if !allowed {
		httpx.Unauthorized(w, httpx.ErrorBody{"message": "You must be the owner/manager of this team."})
		return
	}
	tu, err := s.Store.GetTeamUser(r.Context(), teamID, userID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if tu == nil {
		httpx.BadRequest(w, httpx.ErrorBody{"message": "The User does not exists on this team."})
		return
	}
	if rc.Auth.User.Role != "admin" {
		actor, err := s.Store.GetTeamUser(r.Context(), teamID, rc.Auth.User.ID)
		if err != nil {
			httpx.ServerError(w, "")
			return
		}
		if teamRank(actor) <= teamRank(tu) {
			httpx.Unauthorized(w, httpx.ErrorBody{"message": "You do not have permission to modify this user."})
			return
		}
	}
	updated, err := s.Store.UpdateTeamUser(r.Context(), tu.ID, role)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, updated)
}

func (s *Server) handleDeleteTeamUser(w http.ResponseWriter, r *http.Request) {
	rc, ok := s.withAuth(w, r, false)
	if !ok {
		return
	}
	teamID := chi.URLParam(r, "teamId")
	userID := chi.URLParam(r, "userId")
	allowed, err := s.checker().CanDeleteTeamUser(r.Context(), rc.Auth, teamID, userID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if !allowed {
		httpx.Unauthorized(w, httpx.ErrorBody{"message": "You must be the owner/manager of this team."})
		return
	}
	tu, err := s.Store.GetTeamUser(r.Context(), teamID, userID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if tu == nil {
		httpx.BadRequest(w, httpx.ErrorBody{"message": "The User does not exists on this team."})
		return
	}
	isAdmin := rc.Auth.User.Role == "admin"
	if !isAdmin && tu.Role == "team-owner" {
		httpx.Unauthorized(w, httpx.ErrorBody{"message": "You do not have permission to remove this user."})
		return
	}
	if !isAdmin && userID != rc.Auth.User.ID {
		actor, err := s.Store.GetTeamUser(r.Context(), teamID, rc.Auth.User.ID)
		if err != nil {
			httpx.ServerError(w, "")
			return
		}
		if teamRank(actor) <= teamRank(tu) {
			httpx.Unauthorized(w, httpx.ErrorBody{"message": "You do not have permission to remove this user."})
			return
		}
	}
	if err := s.Store.DeleteTeamUser(r.Context(), teamID, userID); err != nil {
		httpx.ServerError(w, "")
		return
	}
	httpx.OK(w)
}

// handleTeamWebsites ports GET /api/teams/{teamId}/websites.
func (s *Server) handleTeamWebsites(w http.ResponseWriter, r *http.Request) {
	s.teamResourceList(w, r, "websites")
}

func (s *Server) handleTeamLinks(w http.ResponseWriter, r *http.Request) {
	s.teamResourceList(w, r, "links")
}

func (s *Server) handleTeamPixels(w http.ResponseWriter, r *http.Request) {
	s.teamResourceList(w, r, "pixels")
}

func (s *Server) handleTeamBoards(w http.ResponseWriter, r *http.Request) {
	s.teamResourceList(w, r, "boards")
}

func (s *Server) teamResourceList(w http.ResponseWriter, r *http.Request, kind string) {
	rc, ok := s.withAuth(w, r, false)
	if !ok {
		return
	}
	teamID := chi.URLParam(r, "teamId")
	allowed, err := s.checker().CanViewTeam(r.Context(), rc.Auth, teamID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if !allowed {
		httpx.Unauthorized(w, httpx.ErrorBody{"message": "You must be a member of this team."})
		return
	}
	opt := listOptionsFrom(rc.Query)
	if verr := rc.Query.ErrOrNil(); verr != nil {
		httpx.WriteValidation(w, verr)
		return
	}
	switch kind {
	case "websites":
		page, err := s.Store.GetTeamWebsites(r.Context(), teamID, opt)
		if err != nil {
			httpx.ServerError(w, "")
			return
		}
		httpx.WriteJSON(w, 200, page)
	case "links":
		page, err := s.Store.GetTeamLinks(r.Context(), teamID, opt)
		if err != nil {
			httpx.ServerError(w, "")
			return
		}
		httpx.WriteJSON(w, 200, page)
	case "pixels":
		page, err := s.Store.GetTeamPixels(r.Context(), teamID, opt)
		if err != nil {
			httpx.ServerError(w, "")
			return
		}
		httpx.WriteJSON(w, 200, page)
	case "boards":
		page, err := s.Store.GetTeamBoards(r.Context(), teamID, opt)
		if err != nil {
			httpx.ServerError(w, "")
			return
		}
		httpx.WriteJSON(w, 200, page)
	}
}

func teamRank(tu *models.TeamUser) int {
	if tu == nil {
		return -1
	}
	if r, ok := teamRanks[tu.Role]; ok {
		return r
	}
	return -1
}

var teamRanks = map[string]int{
	"team-view-only": 0,
	"team-member":    1,
	"team-manager":   2,
	"team-owner":     3,
}

func randomChars(n int) string { return randomString(n) }
