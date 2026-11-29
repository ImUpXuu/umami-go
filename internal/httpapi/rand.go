package httpapi

import "github.com/umami-go/umami/internal/auth"

func randomString(n int) string { return auth.RandomChars(n) }
