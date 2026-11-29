package ingest

import (
	"strconv"
	"strings"
)

// WHATWG URL parsing, as far as umami's ingestion path depends on it.
//
// The reference builds URLs with the WHATWG `URL` constructor and reads
// pathname / search / hash / hostname / searchParams from the result:
//
//	new URL(url, base)          in saveEvent and the performance branch
//	new URL(`https://${hostname}`) in the hostname refine and the referrer base
//
// Go's net/url implements RFC 3986, which accepts inputs the WHATWG parser
// rejects (`http://[bad`) and normalises differently (percent-encoding, case,
// trailing dots). These helpers implement the subset of the WHATWG algorithm
// the reference's observable behaviour needs. They are deliberately permissive:
// inputs that pass in the reference must pass here, and vice versa, for the
// shapes the tracker and third-party integrations actually send.

// IsURLOrPath mirrors urlOrPathParam: `new URL(value, 'https://localhost')`.
func IsURLOrPath(s string) bool {
	_, ok := parseURL(s, "https://localhost")
	return ok
}

// IsValidAbsoluteURL mirrors src/lib/url.ts isValidUrl(): `new URL(value)` with
// no base, i.e. the value must carry a scheme.
func IsValidAbsoluteURL(s string) bool {
	_, ok := parseURL(s, "")
	return ok
}

// IsHostname mirrors the hostname refine: `new URL('https://' + value)`.
func IsHostname(s string) bool {
	if s == "" {
		return true
	}
	_, ok := parseURL("https://"+s, "")
	return ok
}

// urlParts is the observable subset of a parsed WHATWG URL.
type urlParts struct {
	Scheme   string // lower-cased, without ':'
	Host     string // hostname, lower-cased, no port
	Port     string
	Path     string // pathname, percent-encoded as the parser leaves it
	Query    string // search without the leading '?'
	Fragment string // hash without the leading '#'
}

// parseURL parses `input` against `base` (empty base = absolute only).
func parseURL(input, base string) (urlParts, bool) {
	var out urlParts

	// Leading/trailing C0 controls and spaces are stripped; tabs and newlines are
	// removed everywhere (WHATWG "basic URL parser" preprocessing).
	input = strings.TrimFunc(input, func(r rune) bool { return r <= 0x20 })
	input = strings.NewReplacer("\t", "", "\n", "", "\r", "").Replace(input)

	rest := input
	scemeSplit := schemeEnd(rest)
	if scemeSplit > 0 {
		out.Scheme = strings.ToLower(rest[:scemeSplit])
		rest = rest[scemeSplit+1:]
		// Special schemes get slash normalisation.
		if isSpecialScheme(out.Scheme) {
			if out.Scheme == "file" {
				rest = trimSlashes(rest)
				out.Path = rest
				return out, true
			}
			if !strings.HasPrefix(rest, "//") {
				if strings.HasPrefix(rest, "/") {
					// e.g. "https:/x" is accepted by WHATWG as https://x/.
					rest = "/" + rest
				} else if rest == "" {
					return out, false
				} else {
					rest = "//" + rest
				}
			}
			rest = rest[2:]
		}
	} else {
		if base == "" {
			return out, false
		}
		// Relative reference resolved against the base.
		baseParts, ok := parseURL(base, "")
		if !ok {
			return out, false
		}
		out.Scheme = baseParts.Scheme
		if rest == "" {
			out.Host, out.Port = baseParts.Host, baseParts.Port
			out.Path, out.Query, out.Fragment = baseParts.Path, baseParts.Query, baseParts.Fragment
			return out, true
		}
		if strings.HasPrefix(rest, "//") {
			rest = rest[2:]
		} else if strings.HasPrefix(rest, "/") {
			out.Host, out.Port = baseParts.Host, baseParts.Port
			pathAndRest := rest
			path, query, fragment, ok := splitPathQueryFragment(pathAndRest)
			if !ok {
				return out, false
			}
			out.Path, out.Query, out.Fragment = normalizePath(path), query, fragment
			return out, true
		} else if strings.HasPrefix(rest, "?") || strings.HasPrefix(rest, "#") {
			out.Host, out.Port = baseParts.Host, baseParts.Port
			path := baseParts.Path
			if strings.HasPrefix(rest, "?") {
				query, fragment := splitQueryFragment(rest[1:])
				out.Path, out.Query, out.Fragment = path, query, fragment
			} else {
				out.Path, out.Query, out.Fragment = path, baseParts.Query, rest[1:]
			}
			return out, true
		} else {
			out.Host, out.Port = baseParts.Host, baseParts.Port
			dir := baseParts.Path
			if i := strings.LastIndex(dir, "/"); i >= 0 {
				dir = dir[:i+1]
			} else {
				dir = "/"
			}
			path, query, fragment, ok := splitPathQueryFragment(rest)
			if !ok {
				return out, false
			}
			out.Path, out.Query, out.Fragment = normalizePath(dir+path), query, fragment
			return out, true
		}
	}

	// Authority.
	authority := rest
	if i := strings.IndexAny(rest, "/?#"); i >= 0 {
		authority = rest[:i]
		rest = rest[i:]
	} else {
		rest = ""
	}

	if out.Scheme == "" && !strings.HasPrefix(input, "//") {
		// Opaque path (mailto:, data:, javascript:, …): WHATWG accepts these with
		// no host. urlOrPathParam only needs "parses", so accept any non-empty path.
		out.Path = authority
		if strings.Contains(rest, "#") {
			i := strings.Index(rest, "#")
			out.Fragment = rest[i+1:]
			rest = rest[:i]
		}
		if i := strings.Index(rest, "?"); i >= 0 {
			out.Query = rest[i+1:]
		}
		if out.Path == "" && out.Query == "" && out.Fragment == "" {
			return out, false
		}
		return out, true
	}

	// userinfo
	if at := strings.LastIndex(authority, "@"); at >= 0 {
		authority = authority[at+1:]
	}

	// Port. IPv6 hosts keep the colons inside brackets.
	hostPart := authority
	if strings.HasPrefix(authority, "[") {
		end := strings.Index(authority, "]")
		if end < 0 {
			return out, false
		}
		hostPart = authority[:end+1]
		remainder := authority[end+1:]
		if remainder != "" {
			if !strings.HasPrefix(remainder, ":") {
				return out, false
			}
			if err := validatePort(remainder[1:]); err != nil {
				return out, false
			}
			out.Port = remainder[1:]
		}
	} else if strings.Count(authority, ":") > 1 {
		// A bare IPv6 literal without brackets is not a valid WHATWG host
		// (e.g. "http://::1/"), so reject the whole URL.
		return out, false
	} else if i := strings.LastIndex(authority, ":"); i >= 0 {
		hostPart = authority[:i]
		if err := validatePort(authority[i+1:]); err != nil {
			return out, false
		}
		out.Port = authority[i+1:]
	}
	// An unbracketed host with more than one colon is a bare IPv6 literal, which
	// the WHATWG parser rejects (only "[...]" is a valid IPv6 host).
	if !strings.HasPrefix(hostPart, "[") && strings.Count(hostPart, ":") > 1 {
		return out, false
	}
	out.Host = normalizeHost(hostPart)
	if out.Host == "" {
		return out, false
	}
	if isSpecialScheme(out.Scheme) {
		if !validSpecialHost(out.Host) {
			return out, false
		}
	}

	// Path, query, fragment.
	path, query, fragment, ok := splitPathQueryFragment(rest)
	if !ok {
		return out, false
	}
	out.Path = normalizePath(path)
	out.Query = query
	out.Fragment = fragment
	if out.Path == "" && isSpecialScheme(out.Scheme) {
		out.Path = "/"
	}
	return out, true
}

func schemeEnd(s string) int {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == ':' {
			if i == 0 {
				return -1
			}
			return i
		}
		if !isAlpha(c) && !(i > 0 && (isDigit(c) || c == '+' || c == '-' || c == '.')) {
			return -1
		}
	}
	return -1
}

func isAlpha(c byte) bool { return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') }
func isDigit(c byte) bool { return c >= '0' && c <= '9' }

func isSpecialScheme(s string) bool {
	switch s {
	case "http", "https", "ws", "wss", "ftp", "file":
		return true
	}
	return false
}

func trimSlashes(s string) string {
	for strings.HasPrefix(s, "/") {
		s = s[1:]
	}
	return s
}

func validatePort(p string) error {
	if p == "" {
		return nil // "https://x:/" is valid
	}
	for i := 0; i < len(p); i++ {
		if !isDigit(p[i]) {
			return errInvalidPort
		}
	}
	n, err := strconv.Atoi(p)
	if err != nil || n > 65535 {
		return errInvalidPort
	}
	return nil
}

var errInvalidPort = &urlError{"invalid port"}

type urlError struct{ msg string }

func (e *urlError) Error() string { return e.msg }

func normalizeHost(h string) string {
	h = strings.ToLower(h)
	// WHATWG host parsing percent-decodes and IDNA-processes ASCII hosts; the
	// ingestion path only ever compares domains, so keep non-ASCII as-is and drop
	// a trailing dot ("example.com." === "example.com").
	h = strings.TrimSuffix(h, ".")
	return h
}

// validSpecialHost rejects the characters the WHATWG parser treats as forbidden
// host code points (space, "/", "\", "#", "?", "@", "[", "]" outside brackets).
func validSpecialHost(h string) bool {
	if h == "" {
		return false
	}
	if strings.HasPrefix(h, "[") {
		return strings.HasSuffix(h, "]") && len(h) > 2
	}
	for i := 0; i < len(h); i++ {
		switch h[i] {
		case ' ', '/', '\\', '#', '?', '@', '[', ']', '<', '>', '"', '`', '{', '}', '|', '^', '\x00':
			return false
		}
	}
	return true
}

// splitPathQueryFragment splits "path?query#fragment"; the WHATWG parser never
// rejects here (invalid percent sequences are left untouched), but a raw space is
// only legal inside a path when the input came from a relative reference.
func splitPathQueryFragment(s string) (path, query, fragment string, ok bool) {
	if i := strings.Index(s, "#"); i >= 0 {
		fragment = s[i+1:]
		s = s[:i]
	}
	if i := strings.Index(s, "?"); i >= 0 {
		query = s[i+1:]
		s = s[:i]
	}
	return s, query, fragment, true
}

func splitQueryFragment(s string) (query, fragment string) {
	if i := strings.Index(s, "#"); i >= 0 {
		return s[:i], s[i+1:]
	}
	return s, ""
}

// normalizePath applies the WHATWG path serialisation: backslashes become
// slashes for special schemes, "." and ".." segments are resolved, and an empty
// path becomes "/".
func normalizePath(p string) string {
	if p == "" {
		return p
	}
	p = strings.ReplaceAll(p, "\\", "/")
	absolute := strings.HasPrefix(p, "/")
	segments := strings.Split(p, "/")
	out := make([]string, 0, len(segments))
	for _, seg := range segments {
		switch seg {
		case ".":
			// drop
		case "..":
			if len(out) > 0 && !(len(out) == 1 && out[0] == "") {
				out = out[:len(out)-1]
			}
		default:
			out = append(out, seg)
		}
	}
	res := strings.Join(out, "/")
	if absolute && !strings.HasPrefix(res, "/") {
		res = "/" + res
	}
	if res == "" && absolute {
		res = "/"
	}
	return res
}
