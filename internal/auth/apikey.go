package auth

import "strings"

const (
	APIKeyPrefix           = "umami_"
	APIKeyLength           = 32
	APIDisplayLength       = len(APIKeyPrefix) + 8
	APIKeyLastUsedInterval = 5 * 60 * 1000 // ms, src/lib/api-key.ts
)

// APIKeyBlockedPaths is copied verbatim from src/lib/api-key.ts. Prefix match.
var APIKeyBlockedPaths = []string{
	"/api/me/password",
	"/api/me/api-keys",
	"/api/2fa",
	"/api/auth",
	"/api/users",
	"/api/admin",
}

func GenerateAPIKey() string { return APIKeyPrefix + RandomChars(APIKeyLength) }

func HashAPIKey(key string) string { return HashHex(key) }

func APIKeyPrefixOf(key string) string {
	if len(key) < APIDisplayLength {
		return key
	}
	return key[:APIDisplayLength]
}

func IsAPIKey(token string) bool { return strings.HasPrefix(token, APIKeyPrefix) }

// IsAPIKeyBlockedPath mirrors isApiKeyBlockedPath(): undo the /teams/:teamId
// rewrite and a relative API_URL prefix first, then prefix-match the list.
func IsAPIKeyBlockedPath(pathname, apiURL string) bool {
	path := stripTeamRewrite(pathname)
	if apiURL != "" && !strings.HasPrefix(apiURL, "http://") && !strings.HasPrefix(apiURL, "https://") {
		prefix := "/" + strings.Trim(apiURL, "/")
		lower := strings.ToLower(prefix)
		if lower != "/" && lower != "/api" && strings.HasPrefix(strings.ToLower(path), lower+"/") {
			path = "/api" + path[len(prefix):]
		}
	}
	for _, blocked := range APIKeyBlockedPaths {
		if path == blocked || strings.HasPrefix(path, blocked+"/") {
			return true
		}
	}
	return false
}

// stripTeamRewrite removes a leading /teams/<id> segment (case-insensitive), the
// rewrite next.config.ts applies to /teams/:teamId/:path*.
func stripTeamRewrite(path string) string {
	const marker = "/teams/"
	if len(path) < len(marker) || !strings.EqualFold(path[:len(marker)], marker) {
		return path
	}
	rest := path[len(marker):]
	i := strings.IndexByte(rest, '/')
	if i < 0 {
		return "/"
	}
	return rest[i:]
}
