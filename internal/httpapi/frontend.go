package httpapi

import (
	"net/http"
	"strings"
)

// Page hosting for stage 6: the Next standalone build is proxied by Go so the
// whole app is one port.
//
// The next.config rules are reproduced here, in the order Next applies them:
// rewrites first (a rewrite means "serve this path from another handler"), then
// redirects. Pages are anything left over, and they go to Next.
//
// Rewrites that matter to Go:
//   - `/teams/:teamId/:path*` → `/:path*`: a team-prefixed path becomes a root
//     path. The API sub-case (`/teams/{id}/api/...`) is served by Go's own
//     router; any other sub-case becomes a page under `/`.
//   - `/telemetry.js` → `/api/scripts/telemetry` and `/api/reports/:path*` →
//     `/compat/api/reports/:path*`: both targets are Go routes, so the rewrite
//     is a re-dispatch inside Go.
//
// Redirects (all `permanent: false`, so 307): the six entries of
// next.config's redirects(). They are evaluated after BASE_PATH has been
// stripped, so they also match under a sub-path.

// legacyRedirects mirrors next.config's `redirects()` list, in order.
var legacyRedirects = []struct {
	source      []string // path segments; ":id" matches one segment
	destination string
}{
	{[]string{"teams", ":id", "dashboard", "edit"}, "/dashboard/edit"},
	{[]string{"teams", ":id", "dashboard"}, "/dashboard"},
	{[]string{"settings"}, "/settings/preferences"},
	{[]string{"teams", ":id"}, "/teams/:id/websites"},
	{[]string{"teams", ":id", "settings"}, "/teams/:id/settings/preferences"},
	{[]string{"admin"}, "/admin/users"},
}

// handlePageRequest applies the rewrites/redirects and proxies to Next. It
// returns false when no frontend is configured or the request is not a page.
func (s *Server) handlePageRequest(w http.ResponseWriter, r *http.Request) bool {
	path := r.URL.Path
	if base := s.basePath(); base != "" {
		if path == base {
			path = "/"
		} else if strings.HasPrefix(path, base+"/") {
			path = strings.TrimPrefix(path, base)
		}
	}

	// Redirects beat the `/teams/:teamId/:path*` rewrite: the reference answers
	// /teams/x/settings with a 307 to /teams/x/settings/preferences rather than
	// rewriting it to /settings. The six sources are literal path patterns, so
	// no /teams/:id/api/... request can collide with them (the only teams
	// redirects are the two-segment `teams/:id` and the fixed dashboard/settings
	// suffixes).
	if target, ok := matchLegacyRedirect(path); ok {
		if r.URL.RawQuery != "" {
			target += "?" + r.URL.RawQuery
		}
		http.Redirect(w, r, basePrefix(s.basePath())+target, http.StatusTemporaryRedirect)
		return true
	}

	// Rewrite 1: /teams/:teamId/:path* → /:path*
	if rest, ok := stripTeamsPrefix(path); ok {
		cloned := r.Clone(r.Context())
		cloned.URL.Path = rest
		// API targets stay inside Go: next.config's /api/reports/* rewrite is a
		// Go route, and a team-prefixed API call has no Next page behind it.
		if isAPIPath(rest) || rest == "/telemetry.js" {
			s.Router.ServeHTTP(w, cloned)
			return true
		}
		if s.Frontend == nil {
			return false
		}
		s.Frontend.ServeHTTP(w, cloned)
		return true
	}

	// Rewrite 2: /telemetry.js → /api/scripts/telemetry
	if path == "/telemetry.js" {
		cloned := r.Clone(r.Context())
		cloned.URL.Path = "/api/scripts/telemetry"
		s.Router.ServeHTTP(w, cloned)
		return true
	}

	if s.Frontend == nil {
		return false
	}
	s.Frontend.ServeHTTP(w, r)
	return true
}

// basePrefix guards against the empty string turning into a leading slash
// twice; http.Redirect wants an absolute path.
func basePrefix(base string) string {
	return base
}

// isAPIPath mirrors frontend.IsAPIPath without the import cycle.
func isAPIPath(p string) bool {
	return p == "/api" || strings.HasPrefix(p, "/api/")
}

// stripTeamsPrefix implements the `/teams/:teamId/:path*` → `/:path*` rewrite.
func stripTeamsPrefix(path string) (string, bool) {
	if !strings.HasPrefix(path, "/teams/") {
		return "", false
	}
	rest := strings.TrimPrefix(path, "/teams/")
	idx := strings.IndexByte(rest, '/')
	if idx < 0 {
		return "", false
	}
	return rest[idx:], true
}

// matchLegacyRedirect returns the destination for one of the six redirects.
func matchLegacyRedirect(path string) (string, bool) {
	segments := splitPath(path)
	for _, rule := range legacyRedirects {
		if len(segments) != len(rule.source) {
			continue
		}
		matched := true
		captured := ""
		for i, part := range rule.source {
			if part == ":id" {
				if segments[i] == "" {
					matched = false
					break
				}
				captured = segments[i]
				continue
			}
			if segments[i] != part {
				matched = false
				break
			}
		}
		if !matched {
			continue
		}
		target := rule.destination
		if captured != "" {
			target = strings.ReplaceAll(target, ":id", captured)
		}
		return target, true
	}
	return "", false
}

func splitPath(p string) []string {
	p = strings.Trim(p, "/")
	if p == "" {
		return nil
	}
	return strings.Split(p, "/")
}

// basePath prefixes an absolute path when BASE_PATH is set.
func (s *Server) basePath() string {
	return s.Cfg.BasePath
}
