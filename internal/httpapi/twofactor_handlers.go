package httpapi

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strings"

	"github.com/golang-jwt/jwt/v5"
	"github.com/pquerna/otp/totp"

	"github.com/umami-go/umami/internal/auth"
	"github.com/umami-go/umami/internal/httpx"
)

// encryptSecret mirrors src/lib/two-factor/crypto.ts: AES-256-GCM with the raw
// 32-byte TWO_FACTOR_ENCRYPTION_KEY and a 12-byte IV, stored as hex ct:iv:tag.
func (s *Server) encryptSecret(plaintext string) (string, error) {
	key, err := hex.DecodeString(s.Cfg.TwoFactorKey)
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	iv := make([]byte, 12)
	if _, err := rand.Read(iv); err != nil {
		return "", err
	}
	sealed := gcm.Seal(nil, iv, []byte(plaintext), nil)
	ct, tag := sealed[:len(sealed)-16], sealed[len(sealed)-16:]
	return hex.EncodeToString(ct) + ":" + hex.EncodeToString(iv) + ":" + hex.EncodeToString(tag), nil
}

func (s *Server) decryptSecret(stored string) (string, error) {
	parts := strings.Split(stored, ":")
	if len(parts) != 3 {
		return "", errors.New("malformed secret")
	}
	key, err := hex.DecodeString(s.Cfg.TwoFactorKey)
	if err != nil {
		return "", err
	}
	ct, err := hex.DecodeString(parts[0])
	if err != nil {
		return "", err
	}
	iv, err := hex.DecodeString(parts[1])
	if err != nil {
		return "", err
	}
	tag, err := hex.DecodeString(parts[2])
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	plain, err := gcm.Open(nil, iv, append(ct, tag...), nil)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

func twoFactorConfigError() httpx.ErrorBody {
	return httpx.ErrorBody{
		"code":    "two-factor-error-not-configured",
		"message": "TWO_FACTOR_ENCRYPTION_KEY is missing or invalid",
	}
}

func (s *Server) handleTwoFactorStatus(w http.ResponseWriter, r *http.Request) {
	rc, ok := s.withAuth(w, r, true)
	if !ok {
		return
	}
	if s.Cfg.CloudMode {
		httpx.WriteJSON(w, 200, map[string]any{
			"isEnabled": false, "isRequired": false, "requiredReason": nil,
			"isConfigured": false, "globalRequired": false,
		})
		return
	}
	rec, err := s.Store.GetTwoFactor(r.Context(), rc.Auth.User.ID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	enabled := rec != nil && rec.IsEnabled
	reason, err := s.Store.TwoFactorRequiredReason(r.Context(), rc.Auth.User.ID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	globalRequired := reason == "global"
	if !s.Cfg.IsTwoFactorConfigured() {
		httpx.WriteJSON(w, 200, map[string]any{
			"isEnabled": enabled, "isRequired": false, "requiredReason": nil,
			"isConfigured": false, "globalRequired": globalRequired,
		})
		return
	}
	var reasonVal any
	if reason != "" {
		reasonVal = reason
	}
	httpx.WriteJSON(w, 200, map[string]any{
		"isEnabled": enabled, "isRequired": reason != "", "requiredReason": reasonVal,
		"isConfigured": true, "globalRequired": globalRequired,
	})
}

func (s *Server) handleTwoFactorInitiate(w http.ResponseWriter, r *http.Request) {
	if s.Cfg.CloudMode {
		httpx.NotFound(w, nil)
		return
	}
	rc, ok := s.withAuth(w, r, true)
	if !ok {
		return
	}
	if !s.Cfg.IsTwoFactorConfigured() {
		httpx.ServiceUnavailable(w, twoFactorConfigError())
		return
	}
	user, err := s.Store.GetUser(r.Context(), rc.Auth.User.ID, false)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if user == nil {
		httpx.BadRequest(w, httpx.ErrorBody{"message": "User not found"})
		return
	}
	rec, err := s.Store.GetTwoFactor(r.Context(), user.ID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if rec != nil && rec.IsEnabled {
		httpx.BadRequest(w, httpx.ErrorBody{"code": "two-factor-error-already-enabled", "message": "2FA is already enabled"})
		return
	}
	key, err := totp.Generate(totp.GenerateOpts{Issuer: "Umami", AccountName: user.Username})
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	secret := key.Secret()
	encrypted, err := s.encryptSecret(secret)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if err := s.Store.UpsertPendingSecret(r.Context(), user.ID, encrypted, newUUID()); err != nil {
		httpx.ServerError(w, "")
		return
	}
	qr, err := qrDataURL(key.URL())
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, map[string]any{"qrCodeDataUrl": qr, "manualKey": secret})
}

func (s *Server) handleTwoFactorConfirm(w http.ResponseWriter, r *http.Request) {
	if s.Cfg.CloudMode {
		httpx.NotFound(w, nil)
		return
	}
	rc, ok := s.withBody(w, r, true)
	if !ok {
		return
	}
	token, okToken := rc.Body.OptionalString("token")
	if !okToken || len(token) != 6 {
		rc.Body.Err().Add("token", "Invalid input: expected string, received undefined")
	}
	if verr := rc.Body.ErrOrNil(); verr != nil || !okToken {
		if verr == nil {
			verr = rc.Body.ErrOrNil()
		}
		httpx.WriteValidation(w, verr)
		return
	}
	if !s.Cfg.IsTwoFactorConfigured() {
		httpx.ServiceUnavailable(w, twoFactorConfigError())
		return
	}
	userID := rc.Auth.User.ID
	rec, err := s.Store.GetTwoFactor(r.Context(), userID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if rec == nil || rec.IsEnabled {
		httpx.BadRequest(w, httpx.ErrorBody{"code": "two-factor-error-no-pending-setup", "message": "No pending 2FA setup found"})
		return
	}
	allowed, lockedUntil, err := s.Store.ReserveAttempt(r.Context(), userID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if !allowed {
		writeTooManyAttempts(w, lockedUntil)
		return
	}
	secret, err := s.decryptSecret(rec.Secret)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if !totp.Validate(token, secret) {
		extra := httpx.ErrorBody{"code": "two-factor-error-invalid-code", "message": "Invalid verification code"}
		if lockedUntil != nil {
			extra["lockedUntil"] = lockedUntil
		}
		httpx.BadRequest(w, extra)
		return
	}
	claimed, err := s.Store.ClaimOTP(r.Context(), userID, token)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if !claimed {
		httpx.BadRequest(w, httpx.ErrorBody{"code": "two-factor-error-code-used", "message": "Code already used"})
		return
	}
	plaintext, hashed, err := generateBackupCodes()
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if err := s.Store.EnableTwoFactor(r.Context(), userID, hashed); err != nil {
		httpx.ServerError(w, "")
		return
	}
	if err := s.Store.ResetRateLimit(r.Context(), userID); err != nil {
		httpx.ServerError(w, "")
		return
	}
	httpx.WriteJSON(w, 200, map[string]any{"backupCodes": plaintext})
}

func (s *Server) handleTwoFactorCancel(w http.ResponseWriter, r *http.Request) {
	if s.Cfg.CloudMode {
		httpx.NotFound(w, nil)
		return
	}
	rc, ok := s.withAuth(w, r, true)
	if !ok {
		return
	}
	if err := s.Store.DeletePendingTwoFactor(r.Context(), rc.Auth.User.ID); err != nil {
		httpx.ServerError(w, "")
		return
	}
	httpx.OK(w)
}

func (s *Server) handleTwoFactorDisable(w http.ResponseWriter, r *http.Request) {
	if s.Cfg.CloudMode {
		httpx.NotFound(w, nil)
		return
	}
	rc, ok := s.withBody(w, r, false)
	if !ok {
		return
	}
	password := rc.Body.String("password")
	token, okToken := rc.Body.OptionalString("token")
	if !okToken || len(token) != 6 {
		rc.Body.Err().Add("token", "Invalid input: expected string, received undefined")
	}
	if verr := rc.Body.ErrOrNil(); verr != nil || !okToken || password == "" {
		if verr == nil {
			verr = rc.Body.ErrOrNil()
		}
		httpx.WriteValidation(w, verr)
		return
	}
	if !s.Cfg.IsTwoFactorConfigured() {
		httpx.ServiceUnavailable(w, twoFactorConfigError())
		return
	}
	reason, err := s.Store.TwoFactorRequiredReason(r.Context(), rc.Auth.User.ID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if reason != "" {
		httpx.Forbidden(w, httpx.ErrorBody{"code": "two-factor-error-disable-not-allowed", "message": "2FA is required and cannot be disabled"})
		return
	}
	user, err := s.Store.GetUser(r.Context(), rc.Auth.User.ID, true)
	if err != nil || user == nil || !auth.CheckPassword(password, user.Password) {
		httpx.BadRequest(w, httpx.ErrorBody{"code": "two-factor-error-incorrect-password", "message": "Incorrect password"})
		return
	}
	rec, err := s.Store.GetTwoFactor(r.Context(), user.ID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if rec == nil || !rec.IsEnabled {
		httpx.BadRequest(w, httpx.ErrorBody{"code": "two-factor-error-not-enabled", "message": "2FA is not enabled"})
		return
	}
	allowed, lockedUntil, err := s.Store.ReserveAttempt(r.Context(), user.ID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if !allowed {
		writeTooManyAttempts(w, lockedUntil)
		return
	}
	secret, err := s.decryptSecret(rec.Secret)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if !totp.Validate(token, secret) {
		extra := httpx.ErrorBody{"code": "two-factor-error-invalid-code", "message": "Invalid verification code"}
		if lockedUntil != nil {
			extra["lockedUntil"] = lockedUntil
		}
		httpx.BadRequest(w, extra)
		return
	}
	if claimed, err := s.Store.ClaimOTP(r.Context(), user.ID, token); err != nil {
		httpx.ServerError(w, "")
	} else if !claimed {
		httpx.BadRequest(w, httpx.ErrorBody{"code": "two-factor-error-code-used", "message": "Code already used"})
		return
	}
	if err := s.Store.DeleteTwoFactor(r.Context(), user.ID); err != nil {
		httpx.ServerError(w, "")
		return
	}
	if err := s.Store.ResetRateLimit(r.Context(), user.ID); err != nil {
		httpx.ServerError(w, "")
		return
	}
	httpx.OK(w)
}

// handleTwoFactorVerify ports POST /api/2fa/verify (skipAuth: the bearer token is
// the partial-auth token).
func (s *Server) handleTwoFactorVerify(w http.ResponseWriter, r *http.Request) {
	if s.Cfg.CloudMode {
		httpx.NotFound(w, nil)
		return
	}
	rawToken := auth.GetBearerToken(r.Header.Get("authorization"))
	if rawToken == "" {
		httpx.Unauthorized(w, httpx.ErrorBody{"code": "two-factor-error-missing-token"})
		return
	}
	claims, ok := s.Auth.Secret.ParseSecureToken(rawToken)
	if !ok || claimStr(claims, "type") != auth.TokenTypePartialAuth || claimStr(claims, "userId") == "" {
		httpx.Unauthorized(w, httpx.ErrorBody{"code": "two-factor-error-invalid-partial-token"})
		return
	}
	if !s.Cfg.IsTwoFactorConfigured() {
		httpx.ServiceUnavailable(w, twoFactorConfigError())
		return
	}

	body := httpx.ParamsFromJSON(httpx.ReadJSONBody(r))
	hasToken := body.Present("token")
	hasBackup := body.Present("backupCode")
	switch {
	case hasToken && hasBackup:
		body.Err().Add("token", "Invalid input")
	case !hasToken && !hasBackup:
		body.Err().Add("token", "Invalid input: expected string, received undefined")
	}
	if hasToken {
		if v, _ := body.OptionalString("token"); len(v) != 6 {
			body.Err().Add("token", "Too small: expected string to have >=6 characters")
		}
	}
	if verr := body.ErrOrNil(); verr != nil {
		httpx.WriteValidation(w, verr)
		return
	}

	userID := claimStr(claims, "userId")
	user, err := s.Store.GetUser(r.Context(), userID, true)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if user == nil {
		httpx.Unauthorized(w, nil)
		return
	}
	rec, err := s.Store.GetTwoFactor(r.Context(), userID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if rec == nil || !rec.IsEnabled {
		httpx.BadRequest(w, httpx.ErrorBody{"code": "two-factor-error-not-enabled", "message": "2FA not enabled for this user"})
		return
	}
	allowed, lockedUntil, err := s.Store.ReserveAttempt(r.Context(), userID)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	if !allowed {
		writeTooManyAttempts(w, lockedUntil)
		return
	}

	if hasBackup {
		code, _ := body.OptionalString("backupCode")
		codes, err := s.Store.UnusedBackupCodes(r.Context(), userID)
		if err != nil {
			httpx.ServerError(w, "")
			return
		}
		hashes := make([]string, len(codes))
		for i, c := range codes {
			hashes[i] = c.CodeHash
		}
		idx := verifyBackupCode(code, hashes)
		if idx < 0 {
			extra := httpx.ErrorBody{"code": "two-factor-error-invalid-backup-code", "message": "Invalid backup code"}
			if lockedUntil != nil {
				extra["lockedUntil"] = lockedUntil
			}
			httpx.BadRequest(w, extra)
			return
		}
		consumed, err := s.Store.ConsumeBackupCode(r.Context(), codes[idx].ID, userID)
		if err != nil {
			httpx.ServerError(w, "")
			return
		}
		if !consumed {
			httpx.BadRequest(w, httpx.ErrorBody{"code": "two-factor-error-invalid-backup-code", "message": "Invalid backup code"})
			return
		}
		if err := s.Store.ResetRateLimit(r.Context(), userID); err != nil {
			httpx.ServerError(w, "")
			return
		}
	} else {
		token, _ := body.OptionalString("token")
		secret, err := s.decryptSecret(rec.Secret)
		if err != nil {
			httpx.ServerError(w, "")
			return
		}
		if !totp.Validate(token, secret) {
			extra := httpx.ErrorBody{"code": "two-factor-error-invalid-code", "message": "Invalid verification code"}
			if lockedUntil != nil {
				extra["lockedUntil"] = lockedUntil
			}
			httpx.BadRequest(w, extra)
			return
		}
		if claimed, err := s.Store.ClaimOTP(r.Context(), userID, token); err != nil {
			httpx.ServerError(w, "")
			return
		} else if !claimed {
			httpx.BadRequest(w, httpx.ErrorBody{"code": "two-factor-error-code-used", "message": "Code already used"})
			return
		}
		if err := s.Store.ResetRateLimit(r.Context(), userID); err != nil {
			httpx.ServerError(w, "")
			return
		}
	}

	token, err := s.CreateSessionTokenFor(user, false)
	if err != nil {
		httpx.ServerError(w, "")
		return
	}
	teams, err := s.Store.AllUserTeams(r.Context(), user.ID)
	if err != nil {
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
			"passwordChangeRequired": auth.HasDefaultPassword(s.Cfg.CloudMode, user.ID, user.Password),
			"teams":                  teams,
		},
	})
}

func writeTooManyAttempts(w http.ResponseWriter, lockedUntil any) {
	body := map[string]any{
		"error": httpx.ErrorBody{
			"code":    "two-factor-error-too-many-attempts",
			"message": "Too many failed attempts",
		},
	}
	if lockedUntil != nil {
		body["error"].(httpx.ErrorBody)["lockedUntil"] = lockedUntil
	}
	httpx.WriteJSON(w, 429, body)
}

func claimStr(claims jwt.MapClaims, key string) string {
	v, ok := claims[key]
	if !ok {
		return ""
	}
	s, _ := v.(string)
	return s
}

var _ = log.Printf
var _ = json.Marshal
