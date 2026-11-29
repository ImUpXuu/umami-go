package httpapi

import (
	"encoding/json"
	"log"
	"net/http"

	"github.com/umami-go/umami/internal/httpx"
	"github.com/umami-go/umami/internal/models"
)

// handleGetDashboard ports GET /api/dashboard: the caller's dashboard board (id =
// user id) or null.
func (s *Server) handleGetDashboard(w http.ResponseWriter, r *http.Request) {
	rc, ok := s.withAuth(w, r, false)
	if !ok {
		return
	}
	board, err := s.Store.GetBoard(r.Context(), rc.Auth.User.ID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if board != nil && board.UserID != nil && *board.UserID != rc.Auth.User.ID {
		httpx.Unauthorized(w, nil)
		return
	}
	httpx.WriteJSON(w, 200, board)
}

// handleUpdateDashboard ports POST /api/dashboard.
func (s *Server) handleUpdateDashboard(w http.ResponseWriter, r *http.Request) {
	rc, ok := s.withBody(w, r, false)
	if !ok {
		return
	}
	p := rc.Body
	var name, description *string
	if v, present := p.OptionalString("name"); present {
		if len(v) > 200 {
			p.Err().Add("name", "Too big: expected string to have <=200 characters")
		} else {
			name = &v
		}
	}
	if v, present := p.OptionalString("description"); present {
		if len(v) > 500 {
			p.Err().Add("description", "Too big: expected string to have <=500 characters")
		} else {
			description = &v
		}
	}
	params, hasParams := p.Object("parameters")
	if verr := p.ErrOrNil(); verr != nil {
		httpx.WriteValidation(w, verr)
		return
	}
	userID := rc.Auth.User.ID

	existing, err := s.Store.GetBoard(r.Context(), userID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if existing != nil && existing.UserID != nil && *existing.UserID != userID {
		httpx.Unauthorized(w, nil)
		return
	}
	if existing != nil {
		var raw []byte
		if hasParams {
			raw, _ = json.Marshal(params)
		}
		updated, err := s.Store.UpdateBoard(r.Context(), userID, name, description, raw)
		if err != nil {
			httpx.ServerError(w, "")
			return
		}
		httpx.WriteJSON(w, 200, updated)
		return
	}
	var raw json.RawMessage
	if hasParams {
		b, _ := json.Marshal(params)
		raw = b
	} else {
		raw = json.RawMessage(`{}`)
	}
	var nameVal, descVal string
	if name != nil {
		nameVal = *name
	}
	if description != nil {
		descVal = *description
	}
	created, err := s.Store.CreateBoard(r.Context(), models.Board{
		ID: userID, Type: "dashboard", Name: nameVal, Description: descVal,
		Parameters: raw, UserID: &userID,
	})
	if err != nil {
		log.Printf("create dashboard: %v", err)
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, created)
}
