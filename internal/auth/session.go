package auth

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/golang-jwt/jwt/v5"

	"github.com/umami-go/umami/internal/models"
	"github.com/umami-go/umami/internal/queries"
)

// Token type markers from src/lib/constants.ts.
const (
	TokenTypeShare       = "share"
	TokenTypeCache       = "cache"
	TokenTypePartialAuth = "partial-auth"
)

// ShareToken is the decoded x-umami-share-token payload.
type ShareToken struct {
	ShareID    string         `json:"shareId"`
	ShareType  int            `json:"shareType"`
	WebsiteID  string         `json:"websiteId"`
	PixelID    string         `json:"pixelId"`
	LinkID     string         `json:"linkId"`
	BoardID    string         `json:"boardId"`
	WebsiteIDs []string       `json:"websiteIds"`
	PixelIDs   []string       `json:"pixelIds"`
	LinkIDs    []string       `json:"linkIds"`
	Parameters map[string]any `json:"parameters"`
	Type       string         `json:"type"`
}

// Auth mirrors the Auth object src/lib/auth.ts returns and /api/me echoes.
type Auth struct {
	Token                  string       `json:"token,omitempty"`
	AuthKey                string       `json:"authKey,omitempty"`
	ShareToken             *ShareToken  `json:"shareToken,omitempty"`
	User                   *models.User `json:"user,omitempty"`
	APIKey                 *APIKeyRef   `json:"apiKey,omitempty"`
	AuthType               string       `json:"authType"`
	TwoFactorSetupPending  bool         `json:"twoFactorSetupPending"`
	PasswordChangeRequired bool         `json:"passwordChangeRequired"`
}

type APIKeyRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Session carries the pieces of a login/2FA session used to mint tokens.
type Session struct {
	UserID string `json:"userId"`
	Role   string `json:"role"`
	Pwd    string `json:"pwd"`
}

// Manager resolves bearer tokens. It owns no state beyond the token secret and
// the query store, mirroring checkAuth().
type Manager struct {
	Secret  *TokenSecret
	Store   *queries.Store
	Cloud   bool
	APIKeys bool
	APIURL  string
}

// GetBearerToken splits `Authorization` on spaces and returns element 1, exactly
// like src/lib/auth.ts:30-34 (the scheme is not checked).
func GetBearerToken(header string) string {
	parts := strings.Split(header, " ")
	if len(parts) < 2 {
		return ""
	}
	return parts[1]
}

// CheckAuth is the port of checkAuth(): API key -> secure session token -> share
// token, then user resolution and the 2FA-pending gate.
func (m *Manager) CheckAuth(ctx context.Context, r authRequest) (*Auth, error) {
	token := GetBearerToken(r.Header("authorization"))

	// 1. API keys (self-hosted only).
	if m.APIKeys && IsAPIKey(token) {
		return m.checkAPIKeyAuth(ctx, r, token)
	}

	// 2. Secure session token.
	claims, ok := m.Secret.ParseSecureToken(token)
	if ok && claimString(claims, "type") == TokenTypePartialAuth {
		// A partial token only proves the password step of a 2FA login.
		ok = false
	}

	// 3. Share token (parsed even when a session is present).
	shareToken := m.parseShareToken(ctx, r.Header("x-umami-share-token"))

	var user *models.User
	var twoFactorSetup bool
	if ok {
		if uid := claimString(claims, "userId"); uid != "" {
			u, err := m.Store.GetUser(ctx, uid, true)
			if err != nil {
				return nil, err
			}
			user = u
			twoFactorSetup = claimBool(claims, "twoFactorSetup")
			// Reject tokens issued before the current password.
			if user != nil {
				if pwd := claimString(claims, "pwd"); pwd != "" && HashHex(user.Password) != pwd {
					user = nil
				}
			}
		}
		// authKey (Redis) sessions are not implemented in v1; without REDIS_URL the
		// reference always issues stateless tokens.
	}

	twoFactorSetupPending := false
	if user != nil && twoFactorSetup {
		enabled, err := m.Store.TwoFactorEnabled(ctx, user.ID)
		if err != nil {
			return nil, err
		}
		twoFactorSetupPending = !enabled
	}

	if user == nil && shareToken == nil {
		return nil, nil
	}
	if user == nil && shareToken != nil && r.Header("x-umami-share-context") == "" {
		return nil, nil
	}

	var passwordChangeRequired bool
	if user != nil {
		passwordChangeRequired = HasDefaultPassword(m.Cloud, user.ID, user.Password)
	}

	if user != nil {
		user.Password = ""
	}

	return &Auth{
		Token:                  token,
		ShareToken:             shareToken,
		User:                   user,
		AuthType:               authType(user),
		TwoFactorSetupPending:  twoFactorSetupPending,
		PasswordChangeRequired: passwordChangeRequired,
	}, nil
}

func authType(user *models.User) string {
	if user != nil {
		return "session"
	}
	return "share"
}

func (m *Manager) checkAPIKeyAuth(ctx context.Context, r authRequest, token string) (*Auth, error) {
	if IsAPIKeyBlockedPath(r.Path(), m.APIURL) {
		return nil, nil
	}
	apiKey, err := m.Store.GetAPIKeyByHash(ctx, HashAPIKey(token))
	if err != nil {
		return nil, err
	}
	if apiKey == nil {
		return nil, nil
	}
	user, err := m.Store.GetUser(ctx, apiKey.UserID, false)
	if err != nil {
		return nil, err
	}
	if user == nil {
		return nil, nil
	}
	// lastUsedAt is refreshed at most once per 5 minutes, fire-and-forget.
	if apiKey.LastUsedAt == nil || nowMillis()-apiKey.LastUsedAtMillis() > APIKeyLastUsedInterval {
		_ = m.Store.TouchAPIKeyLastUsed(ctx, apiKey.ID)
	}
	return &Auth{
		Token:    token,
		User:     user,
		APIKey:   &APIKeyRef{ID: apiKey.ID, Name: apiKey.Name},
		AuthType: "api-key",
	}, nil
}

// parseShareToken re-reads the share row on every request (revocation, live
// parameters), exactly like src/lib/auth.ts:201-233.
func (m *Manager) parseShareToken(ctx context.Context, raw string) *ShareToken {
	claims, ok := m.Secret.ParseJWT(raw)
	if !ok || claimString(claims, "type") != TokenTypeShare {
		return nil
	}
	shareID := claimString(claims, "shareId")
	if shareID == "" {
		return nil
	}
	share, err := m.Store.GetShare(ctx, shareID)
	if err != nil || share == nil {
		return nil
	}
	entityID := claimString(claims, "boardId")
	if entityID == "" {
		entityID = claimString(claims, "websiteId")
	}
	if share.ShareType != claimInt(claims, "shareType") || share.EntityID != entityID {
		return nil
	}
	st := &ShareToken{
		ShareID:   shareID,
		ShareType: share.ShareType,
		WebsiteID: claimString(claims, "websiteId"),
		PixelID:   claimString(claims, "pixelId"),
		LinkID:    claimString(claims, "linkId"),
		BoardID:   claimString(claims, "boardId"),
		Type:      TokenTypeShare,
	}
	st.WebsiteIDs = claimStringSlice(claims, "websiteIds")
	st.PixelIDs = claimStringSlice(claims, "pixelIds")
	st.LinkIDs = claimStringSlice(claims, "linkIds")
	// Use the live parameters rather than the ones captured at mint time.
	_ = json.Unmarshal(share.Parameters, &st.Parameters)
	return st
}

// CreateSessionToken mirrors createSessionToken(): stateless secure token bound to
// the password hash.
func (m *Manager) CreateSessionToken(userID, role, password string) (string, error) {
	return m.Secret.CreateSecureToken(jwt.MapClaims{
		"userId": userID,
		"role":   role,
		"pwd":    HashHex(password),
	})
}

// authRequest is the subset of *http.Request the auth manager needs, so the
// package stays testable without net/http.
type authRequest interface {
	Header(name string) string
	Path() string
}

func claimString(claims jwt.MapClaims, key string) string {
	v, ok := claims[key]
	if !ok {
		return ""
	}
	s, _ := v.(string)
	return s
}

func claimBool(claims jwt.MapClaims, key string) bool {
	v, ok := claims[key]
	if !ok {
		return false
	}
	b, _ := v.(bool)
	return b
}

func claimInt(claims jwt.MapClaims, key string) int {
	v, ok := claims[key]
	if !ok {
		return 0
	}
	switch t := v.(type) {
	case float64:
		return int(t)
	case int:
		return t
	}
	return 0
}

func claimStringSlice(claims jwt.MapClaims, key string) []string {
	v, ok := claims[key]
	if !ok {
		return nil
	}
	list, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(list))
	for _, e := range list {
		if s, ok := e.(string); ok {
			out = append(out, s)
		}
	}
	return out
}
