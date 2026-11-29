// Package auth implements the token formats the reference uses. Every primitive
// here is verified against the TypeScript implementation:
//
//	src/lib/crypto.ts   hash/secret/uuid/encrypt/decrypt/createAuthKey
//	src/lib/jwt.ts      HS256 JWT + the AES-GCM "secure token" wrapper
//	src/lib/password.ts bcrypt cost 10, and the seeded admin's default hash
//	src/lib/api-key.ts  `umami_` + 32 base62 chars, sha512 stored
package auth

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
)

const (
	// Layout from src/lib/crypto.ts: salt(64) | iv(16) | gcmTag(16) | ciphertext.
	saltLen = 64
	ivLen   = 16
	tagLen  = 16
)

func HashHex(parts ...string) string {
	h := sha512.New()
	for _, p := range parts {
		_, _ = h.Write([]byte(p))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// TokenSecret is `secret()` = sha512(APP_SECRET) hex, used both as the JWT HS256
// key and as the PBKDF2 password for the secure-token wrapper.
type TokenSecret struct {
	appSecret string
	derived   string
}

func NewTokenSecret(appSecret string) *TokenSecret {
	return &TokenSecret{appSecret: appSecret, derived: HashHex(appSecret)}
}

func (s *TokenSecret) Derived() string { return s.derived }

// SignJWT is a plain HS256 JWT, exactly like `jwt.sign(payload, secret)` with no
// options: jsonwebtoken adds `iat` and no `exp`.
func (s *TokenSecret) SignJWT(claims jwt.MapClaims) (string, error) {
	if _, ok := claims["iat"]; !ok {
		claims["iat"] = nowUnix()
	}
	tok := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	return tok.SignedString([]byte(s.derived))
}

// ParseJWT verifies a plain JWT; any error returns nil, mirroring parseToken().
func (s *TokenSecret) ParseJWT(token string) (jwt.MapClaims, bool) {
	if token == "" {
		return nil, false
	}
	parsed, err := jwt.Parse(token, func(t *jwt.Token) (any, error) {
		if _, ok := t.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, errors.New("unexpected signing method")
		}
		return []byte(s.derived), nil
	}, jwt.WithValidMethods([]string{"HS256"}))
	if err != nil || !parsed.Valid {
		return nil, false
	}
	claims, ok := parsed.Claims.(jwt.MapClaims)
	if !ok {
		return nil, false
	}
	return claims, true
}

// CreateSecureToken wraps `SignJWT(claims)` in AES-256-GCM with a fresh salt and
// IV, base64 encoded — the format createSecureToken() produces for sessions.
func (s *TokenSecret) CreateSecureToken(claims jwt.MapClaims) (string, error) {
	jwtStr, err := s.SignJWT(claims)
	if err != nil {
		return "", err
	}
	return s.Encrypt(jwtStr)
}

// ParseSecureToken decrypts and verifies a secure token; failure returns nil.
func (s *TokenSecret) ParseSecureToken(token string) (jwt.MapClaims, bool) {
	plain, err := s.Decrypt(token)
	if err != nil {
		return nil, false
	}
	return s.ParseJWT(plain)
}

// Encrypt is the raw AES-256-GCM box: PBKDF2-SHA512(secret, salt, 10000) -> key.
func (s *TokenSecret) Encrypt(value string) (string, error) {
	salt := make([]byte, saltLen)
	iv := make([]byte, ivLen)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	if _, err := rand.Read(iv); err != nil {
		return "", err
	}
	key, err := pbkdf2.Key(sha512.New, s.derived, salt, 10000, 32)
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	// The reference uses a 16 byte IV, so GCM must be built with that nonce size
	// (Go's default is 12).
	gcm, err := cipher.NewGCMWithNonceSize(block, ivLen)
	if err != nil {
		return "", err
	}
	sealed := gcm.Seal(nil, iv, []byte(value), nil)
	ct := sealed[:len(sealed)-tagLen]
	tag := sealed[len(sealed)-tagLen:]

	out := make([]byte, 0, saltLen+ivLen+tagLen+len(ct))
	out = append(out, salt...)
	out = append(out, iv...)
	out = append(out, tag...)
	out = append(out, ct...)
	return base64.StdEncoding.EncodeToString(out), nil
}

func (s *TokenSecret) Decrypt(value string) (string, error) {
	raw, err := base64.StdEncoding.DecodeString(value)
	if err != nil {
		return "", err
	}
	if len(raw) < saltLen+ivLen+tagLen {
		return "", errors.New("token too short")
	}
	salt := raw[:saltLen]
	iv := raw[saltLen : saltLen+ivLen]
	tag := raw[saltLen+ivLen : saltLen+ivLen+tagLen]
	ct := raw[saltLen+ivLen+tagLen:]

	key, err := pbkdf2.Key(sha512.New, s.derived, salt, 10000, 32)
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCMWithNonceSize(block, ivLen)
	if err != nil {
		return "", err
	}
	sealed := append(append([]byte{}, ct...), tag...)
	plain, err := gcm.Open(nil, iv, sealed, nil)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

// DeterministicUUID mirrors `uuid(...args)`:
// uuidv5(DNS, hashHex(concat(args) + hashHex(APP_SECRET))).
func (s *TokenSecret) DeterministicUUID(args ...string) string {
	joined := ""
	for _, a := range args {
		joined += a
	}
	name := HashHex(joined + s.derived)
	return uuid.NewSHA1(uuid.NameSpaceDNS, []byte(name)).String()
}

// RandomUUID mirrors `uuid()` with no args (v4 unless USE_UUIDV7, which we leave
// to the caller — the reference only switches when that env var is set).
func RandomUUID() string { return uuid.NewString() }

// CreateAuthKey mirrors createAuthKey(): 16 random bytes hex.
func CreateAuthKey() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(fmt.Sprintf("rand: %v", err))
	}
	return hex.EncodeToString(b)
}

// RandomChars mirrors getRandomChars(n, base62) from src/lib/generate.ts. The
// reference uses `%range` on a random uint32, which is slightly biased; we do the
// same so slugs look identical in shape.
func RandomChars(n int) string {
	const alphabet = "0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ"
	out := make([]byte, n)
	buf := make([]byte, 4)
	for i := 0; i < n; i++ {
		if _, err := rand.Read(buf); err != nil {
			panic(fmt.Sprintf("rand: %v", err))
		}
		v := uint32(buf[0])<<24 | uint32(buf[1])<<16 | uint32(buf[2])<<8 | uint32(buf[3])
		out[i] = alphabet[v%62]
	}
	return string(out)
}

// CreateSecureTokenWithTTL is CreateSecureToken with an `exp` claim, used for the
// 5 minute partial-auth token (`expiresIn: '5m'`).
func (s *TokenSecret) CreateSecureTokenWithTTL(claims jwt.MapClaims, seconds int64) (string, error) {
	jwtStr, err := s.SignJWTWithTTL(claims, seconds)
	if err != nil {
		return "", err
	}
	return s.Encrypt(jwtStr)
}

func (s *TokenSecret) SignJWTWithTTL(claims jwt.MapClaims, seconds int64) (string, error) {
	if _, ok := claims["iat"]; !ok {
		claims["iat"] = nowUnix()
	}
	claims["exp"] = nowUnix() + seconds
	tok := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	return tok.SignedString([]byte(s.derived))
}
