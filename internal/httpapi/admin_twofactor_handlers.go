package httpapi

import (
	"log"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/umami-go/umami/internal/httpx"
)

// Admin-side 2FA enforcement, ported from
//   src/app/api/admin/2fa/global/route.ts
//   src/app/api/admin/users/[userId]/2fa/route.ts
//   src/app/api/admin/teams/[teamId]/2fa/route.ts
//
// All three are CLOUD_MODE-gated (404 when cloud), admin-only (401 otherwise),
// validate `required` as a boolean before authenticating, and answer 503 when
// enforcement is requested without a usable TWO_FACTOR_ENCRYPTION_KEY.

// requiredBody validates `{required: boolean}`.
func requiredBody(w http.ResponseWriter, r *http.Request) (bool, bool) {
	body := httpx.ReadJSONBody(r)
	if body == nil {
		body = map[string]any{}
	}
	t := newErrorTree()
	raw, present := body["required"]
	required := false
	if !present || raw == nil {
		t.child("required").Add("Invalid input: expected boolean, received undefined")
	} else if value, ok := raw.(bool); ok {
		required = value
	} else {
		t.child("required").Add("Invalid input: expected boolean, received " + jsTypeNameOf(raw))
	}
	if !t.Empty() {
		writeTree(w, t)
		return false, false
	}
	return required, true
}

// adminTwoFactorGate handles the cloud 404 and the admin 401 shared by the three
// routes.
func (s *Server) adminTwoFactorGate(w http.ResponseWriter, r *http.Request) (*requestContext, bool) {
	if s.Cfg.CloudMode {
		httpx.NotFound(w, nil)
		return nil, false
	}
	rc, ok := s.withAuth(w, r, false)
	if !ok {
		return nil, false
	}
	if rc.Auth.User == nil || rc.Auth.User.Role != "admin" || rc.Auth.APIKey != nil {
		httpx.Unauthorized(w, nil)
		return nil, false
	}
	return rc, true
}

// handleAdminGlobalTwoFactor ports POST /api/admin/2fa/global.
func (s *Server) handleAdminGlobalTwoFactor(w http.ResponseWriter, r *http.Request) {
	required, ok := requiredBody(w, r)
	if !ok {
		return
	}
	if _, ok := s.adminTwoFactorGate(w, r); !ok {
		return
	}
	if required && !s.Cfg.IsTwoFactorConfigured() {
		httpx.ServiceUnavailable(w, httpx.ErrorBody{"message": twoFactorConfigError()})
		return
	}
	if err := s.Store.SetAppSetting(r.Context(), "twoFactorRequiredGlobal", boolString(required)); err != nil {
		log.Printf("global 2fa: %v", err)
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, map[string]any{"ok": true, "required": required})
}

func boolString(v bool) string {
	if v {
		return "true"
	}
	return "false"
}

// handleAdminUserTwoFactor ports GET/POST/DELETE /api/admin/users/{userId}/2fa.
func (s *Server) handleAdminUserTwoFactor(w http.ResponseWriter, r *http.Request) {
	userID := chi.URLParam(r, "userId")
	if r.Method == http.MethodGet {
		if _, ok := s.adminTwoFactorGate(w, r); !ok {
			return
		}
		enabled, err := s.Store.TwoFactorEnabled(r.Context(), userID)
		if err != nil {
			httpx.ServerError(w, "")
			return
		}
		httpx.WriteJSON(w, 200, map[string]any{"isEnabled": enabled})
		return
	}
	if r.Method == http.MethodDelete {
		if _, ok := s.adminTwoFactorGate(w, r); !ok {
			return
		}
		reset, err := s.Store.ResetUserTwoFactor(r.Context(), userID)
		if err != nil {
			log.Printf("reset 2fa: %v", err)
			httpx.ServerError(w, "")
			return
		}
		httpx.WriteJSON(w, 200, map[string]any{"ok": true, "userId": userID, "reset": reset})
		return
	}
	required, ok := requiredBody(w, r)
	if !ok {
		return
	}
	if _, ok := s.adminTwoFactorGate(w, r); !ok {
		return
	}
	if required && !s.Cfg.IsTwoFactorConfigured() {
		httpx.ServiceUnavailable(w, httpx.ErrorBody{"message": twoFactorConfigError()})
		return
	}
	if err := s.Store.SetUserTwoFactorRequired(r.Context(), userID, required); err != nil {
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, map[string]any{"ok": true, "userId": userID, "twoFactorRequired": required})
}

// handleAdminTeamTwoFactor ports POST /api/admin/teams/{teamId}/2fa.
func (s *Server) handleAdminTeamTwoFactor(w http.ResponseWriter, r *http.Request) {
	required, ok := requiredBody(w, r)
	if !ok {
		return
	}
	if _, ok := s.adminTwoFactorGate(w, r); !ok {
		return
	}
	if required && !s.Cfg.IsTwoFactorConfigured() {
		httpx.ServiceUnavailable(w, httpx.ErrorBody{"message": twoFactorConfigError()})
		return
	}
	teamID := chi.URLParam(r, "teamId")
	if err := s.Store.SetTeamTwoFactorRequired(r.Context(), teamID, required); err != nil {
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, map[string]any{"ok": true, "teamId": teamID, "twoFactorRequired": required})
}
