package httpapi

import (
	"context"

	"github.com/golang-jwt/jwt/v5"

	"github.com/umami-go/umami/internal/auth"
	"github.com/umami-go/umami/internal/models"
)

// CreatePartialToken mirrors the partial-auth token issued by login when 2FA is
// enabled: {userId, type:'partial-auth'} with expiresIn 5m, secure-wrapped.
func (s *Server) CreatePartialToken(userID string) (string, error) {
	return s.Auth.Secret.CreateSecureTokenWithTTL(jwt.MapClaims{
		"userId": userID,
		"type":   auth.TokenTypePartialAuth,
	}, 5*60)
}

// CreateSessionTokenFor builds the login session token: {userId, role, pwd} plus
// twoFactorSetup when enrollment is pending.
func (s *Server) CreateSessionTokenFor(user *models.User, twoFactorSetup bool) (string, error) {
	claims := jwt.MapClaims{
		"userId": user.ID,
		"role":   user.Role,
		"pwd":    auth.HashHex(user.Password),
	}
	if twoFactorSetup {
		claims["twoFactorSetup"] = true
	}
	return s.Auth.Secret.CreateSecureToken(claims)
}

var _ = context.Background
