package auth

import (
	"golang.org/x/crypto/bcrypt"
)

const (
	// src/lib/password.ts SALT_ROUNDS = 10
	bcryptRounds = 10

	// Seed user + hash from prisma/migrations/01_init/migration.sql:199.
	SystemUserID   = "41e2b680-648e-4b09-bcd7-3e2b10c06264"
	SystemPassword = "$2b$10$BUli0c.muyCW1ErNJc3jL.vFRFtFJWrT8/GcR4A.sUdCznaXiqFXa"
)

// HashPassword mirrors hashPassword(password, 10).
func HashPassword(password string) (string, error) {
	b, err := bcrypt.GenerateFromPassword([]byte(password), bcryptRounds)
	return string(b), err
}

// CheckPassword mirrors checkPassword(): bcrypt.compareSync.
func CheckPassword(password, hash string) bool {
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil
}

// HasDefaultPassword mirrors hasDefaultPassword(): only the seeded admin, and
// never in cloud mode.
func HasDefaultPassword(cloudMode bool, userID, passwordHash string) bool {
	if cloudMode {
		return false
	}
	return userID == SystemUserID && passwordHash == SystemPassword
}
