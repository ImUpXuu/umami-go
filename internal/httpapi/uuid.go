package httpapi

import "github.com/google/uuid"

func uuidNew() string { return uuid.NewString() }

func isUUID(s string) bool {
	_, err := uuid.Parse(s)
	return err == nil && len(s) == 36
}
