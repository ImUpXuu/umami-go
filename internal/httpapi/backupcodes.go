package httpapi

import (
	"crypto/rand"
	"encoding/hex"
	"strings"

	"golang.org/x/crypto/bcrypt"
)

// generateBackupCodes mirrors src/lib/two-factor/backup-codes.ts: ten codes of
// the form XXXXXXXX-XXXXXXXX (uppercase hex), bcrypt cost 10.
func generateBackupCodes() ([]string, []string, error) {
	plain := make([]string, 10)
	hashed := make([]string, 10)
	for i := range plain {
		a := make([]byte, 8)
		b := make([]byte, 8)
		if _, err := rand.Read(a); err != nil {
			return nil, nil, err
		}
		if _, err := rand.Read(b); err != nil {
			return nil, nil, err
		}
		code := strings.ToUpper(hex.EncodeToString(a)) + "-" + strings.ToUpper(hex.EncodeToString(b))
		h, err := bcrypt.GenerateFromPassword([]byte(code), 10)
		if err != nil {
			return nil, nil, err
		}
		plain[i] = code
		hashed[i] = string(h)
	}
	return plain, hashed, nil
}

// verifyBackupCode mirrors verifyBackupCode(): compare the uppercased input
// against each unused hash in order; -1 means no match.
func verifyBackupCode(input string, hashes []string) int {
	upper := strings.ToUpper(input)
	for i, h := range hashes {
		if bcrypt.CompareHashAndPassword([]byte(h), []byte(upper)) == nil {
			return i
		}
	}
	return -1
}
