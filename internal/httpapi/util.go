package httpapi

import (
	"net/http"
	"net/url"
	"regexp"
)

// domainPattern is DOMAIN_REGEX from src/lib/constants.ts:272-273. It contains a
// lookahead, which Go's RE2 engine does not support, so it is translated into an
// equivalent check: a hostname is valid when it is "localhost[:port]" or every
// dot-separated label matches the reference label grammar and the last label is
// 2..63 characters long.
var labelPattern = regexp.MustCompile(`^(xn--)?[a-z0-9-_]+(-[a-z0-9-_]+)*$`)

var (
	localhostPattern = regexp.MustCompile(`^localhost(:[1-9]\d{0,4})?$`)
	tldPattern       = regexp.MustCompile(`^(xn--)?[a-z0-9-_]{2,63}$`)
)

// validDomainName reports whether the value matches DOMAIN_REGEX.
func validDomainName(domain string) bool {
	if localhostPattern.MatchString(domain) {
		return true
	}
	labels := splitLabels(domain)
	if len(labels) < 2 {
		return false
	}
	for i, label := range labels {
		if len(label) < 1 || len(label) > 63 {
			return false
		}
		if i == len(labels)-1 {
			if !tldPattern.MatchString(label) {
				return false
			}
			continue
		}
		if !labelPattern.MatchString(label) {
			return false
		}
	}
	return true
}

func splitLabels(s string) []string {
	var out []string
	start := 0
	for i := 0; i < len(s); i++ {
		if s[i] == '.' {
			out = append(out, s[start:i])
			start = i + 1
		}
	}
	out = append(out, s[start:])
	return out
}

// isValidURL mirrors src/lib/url.ts isValidUrl(): a value `new URL()` accepts,
// i.e. an absolute URL with a scheme.
func isValidURL(raw string) bool {
	if raw == "" {
		return false
	}
	u, err := urlParse(raw)
	return err == nil && u != nil
}

func urlParse(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" {
		return nil, errMissingScheme
	}
	return u, nil
}

var errMissingScheme = &url.Error{Op: "parse", URL: "", Err: errScheme}

// writeEmptyServerError reproduces the reference's uncaught-exception 500: Next
// answers with an empty body, not the JSON envelope.
func writeEmptyServerError(w http.ResponseWriter) {
	w.WriteHeader(http.StatusInternalServerError)
}
