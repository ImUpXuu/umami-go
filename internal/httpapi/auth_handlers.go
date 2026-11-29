package httpapi

import (
	"log"
	"net/http"
	"strings"

	"github.com/umami-go/umami/internal/auth"
	"github.com/umami-go/umami/internal/httpx"
)

// handleLogin ports src/app/api/auth/login/route.ts.
func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	rc := withBodyNoAuth(r)
	p := rc.Body
	username := p.String("username")
	password := p.String("password")
	if core := p.ErrOrNil(); core != nil {
		httpx.WriteValidation(w, core)
		return
	}

	user, err := s.Store.GetUserByUsername(r.Context(), strings.TrimSpace(username), true, false)
	if err != nil {
		log.Printf("login: %v", err)
		httpx.ServerError(w, "")
		return
	}
	if user == nil || !auth.CheckPassword(password, user.Password) {
		httpx.Unauthorized(w, httpx.ErrorBody{"code": "incorrect-username-password"})
		return
	}

	passwordChangeRequired := auth.HasDefaultPassword(s.Cfg.CloudMode, user.ID, user.Password)

	// 2FA: if enabled, hand back a 5 minute partial token.
	enabled, err := s.Store.TwoFactorEnabled(r.Context(), user.ID)
	if err != nil {
		log.Printf("login 2fa: %v", err)
		httpx.ServerError(w, "")
		return
	}
	if enabled {
		if !s.Cfg.IsTwoFactorConfigured() {
			httpx.ServiceUnavailable(w, httpx.ErrorBody{
				"code":    "two-factor-error-not-configured",
				"message": "TWO_FACTOR_ENCRYPTION_KEY is missing or invalid",
			})
			return
		}
		partial, err := s.CreatePartialToken(user.ID)
		if err != nil {
			httpx.ServerError(w, "")
			return
		}
		httpx.WriteJSON(w, 200, map[string]any{"requiresTwoFactor": true, "partialToken": partial})
		return
	}

	// 2FA required but not enrolled: the session is restricted until setup completes.
	twoFactorSetup := false
	if s.Cfg.IsTwoFactorConfigured() {
		reason, err := s.Store.TwoFactorRequiredReason(r.Context(), user.ID)
		if err != nil {
			log.Printf("login 2fa policy: %v", err)
			httpx.ServerError(w, "")
			return
		}
		twoFactorSetup = reason != ""
	}

	token, err := s.CreateSessionTokenFor(user, twoFactorSetup)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}

	teams, err := s.Store.AllUserTeams(r.Context(), user.ID)
	if err != nil {
		log.Printf("login teams: %v", err)
		httpx.ServerError(w, "")
		return
	}

	httpx.WriteJSON(w, 200, map[string]any{
		"token": token,
		"user": map[string]any{
			"id":                     user.ID,
			"username":               user.Username,
			"role":                   user.Role,
			"createdAt":              user.CreatedAt,
			"isAdmin":                user.Role == "admin",
			"passwordChangeRequired": passwordChangeRequired,
			"teams":                  teams,
		},
	})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.withAuth(w, r, true); !ok {
		return
	}
	// Redis-backed sessions are not implemented in v1, so a stateless token is
	// simply acknowledged (the reference does the same without REDIS_URL).
	httpx.OK(w)
}

func (s *Server) handleVerify(w http.ResponseWriter, r *http.Request) {
	rc, ok := s.withAuth(w, r, true)
	if !ok {
		return
	}
	teams, err := s.Store.AllUserTeams(r.Context(), rc.Auth.User.ID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, map[string]any{
		"id":                     rc.Auth.User.ID,
		"username":               rc.Auth.User.Username,
		"role":                   rc.Auth.User.Role,
		"createdAt":              rc.Auth.User.CreatedAt,
		"twoFactorRequired":      rc.Auth.User.TwoFactorRequired,
		"isAdmin":                rc.Auth.User.Role == "admin",
		"passwordChangeRequired": rc.Auth.PasswordChangeRequired,
		"teams":                  teams,
	})
}

func (s *Server) handleSSO(w http.ResponseWriter, r *http.Request) {
	// /api/auth/sso hands out a Redis-backed 24h session; without Redis the
	// reference answers 500 "Redis is disabled".
	httpx.ServerError(w, "Redis is disabled")
}

func (s *Server) handleSubscription(w http.ResponseWriter, r *http.Request) {
	rc, ok := s.withAuth(w, r, false)
	if !ok {
		return
	}
	_ = rc
	// Self-hosted: no billing, unlimited websites.
	httpx.WriteJSON(w, 200, map[string]any{
		"isPro":             false,
		"isBusiness":        false,
		"isNoBilling":       true,
		"hasSubscription":   false,
		"unlimitedWebsites": true,
	})
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	rc, ok := s.withAuth(w, r, false)
	if !ok {
		return
	}
	a := rc.Auth
	body := map[string]any{
		"token":                  a.Token,
		"shareToken":             a.ShareToken,
		"authType":               a.AuthType,
		"twoFactorSetupPending":  a.TwoFactorSetupPending,
		"passwordChangeRequired": a.PasswordChangeRequired,
	}
	if a.User != nil {
		body["user"] = map[string]any{
			"id":                a.User.ID,
			"username":          a.User.Username,
			"role":              a.User.Role,
			"createdAt":         a.User.CreatedAt,
			"twoFactorRequired": a.User.TwoFactorRequired,
			"isAdmin":           a.User.Role == "admin",
		}
	}
	if a.APIKey != nil {
		body["apiKey"] = map[string]any{"id": a.APIKey.ID, "name": a.APIKey.Name}
	}
	httpx.WriteJSON(w, 200, body)
}

func (s *Server) handleTelemetry(w http.ResponseWriter, r *http.Request) {
	if s.Cfg.DisableTelemetry || s.Cfg.PrivateMode {
		w.Header().Set("Content-Type", "text/javascript")
		_, _ = w.Write([]byte("/* telemetry disabled */"))
		return
	}
	w.Header().Set("Content-Type", "text/javascript")
	_, _ = w.Write([]byte("/* telemetry disabled */"))
}
