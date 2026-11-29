package httpapi

import (
	"math"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/umami-go/umami/internal/httpx"
	"github.com/umami-go/umami/internal/ingest"
	"github.com/umami-go/umami/internal/queries"
)

func isZodUUIDString(s string) bool { return ingest.IsZodUUID(s) }

// jsDateRe matches the calendar shapes JavaScript's Date parser accepts in the
// analytics query string: single- or double-digit month/day ("2026-2-3"), a
// "T" or space separator, optional seconds/fraction, and a Z or ±HH[:]MM
// offset. Out-of-range components are normalised the way Date does (2026-02-30
// rolls to 2026-03-02), so parsing is done by hand rather than by time.Parse.
var jsDateRe = regexp.MustCompile(
	`^(\d{4})[-/](\d{1,2})[-/](\d{1,2})` +
		`(?:[Tt ](\d{1,2}):(\d{2})(?::(\d{2})(?:\.(\d{1,3})\d*)?)?` +
		`([Zz]|[+-]\d{2}:?\d{2})?)?$`)

// isJSDateString reports whether `new Date(value)` yields a valid Date for the
// shapes above (empty, bare years and free-form English dates are rejected: the
// reference never receives them from the frontend and zod only needs the
// parse/not-parse distinction for a 500 either way).
func isJSDateString(s string) bool {
	_, ok := parseJSDate(strings.TrimSpace(s))
	return ok
}

// parseJSDate implements the accepted shapes with JS's month/day rollover.
func parseJSDate(s string) (time.Time, bool) {
	m := jsDateRe.FindStringSubmatch(s)
	if m == nil {
		return time.Time{}, false
	}
	atoi := func(v string) int {
		n := 0
		for i := 0; i < len(v); i++ {
			n = n*10 + int(v[i]-'0')
		}
		return n
	}
	year, month, day := atoi(m[1]), atoi(m[2]), atoi(m[3])
	if month < 1 || month > 12 || day < 1 || day > 31 {
		return time.Time{}, false
	}
	hour, minute, second, millis := 0, 0, 0, 0
	if m[4] != "" {
		hour, minute = atoi(m[4]), atoi(m[5])
		if m[6] != "" {
			second = atoi(m[6])
		}
		if m[7] != "" {
			millis = atoi(m[7])
			for len(m[7]) < 3 {
				millis *= 10
				m[7] += "0"
			}
		}
		if hour > 24 || minute > 59 || second > 59 {
			return time.Time{}, false
		}
	}
	// Date treats the string as local time when there is no offset; the
	// containers run with TZ=UTC, and the reference's own values are UTC.
	loc := time.UTC
	var offset *time.Location
	if m[8] != "" && m[8] != "Z" && m[8] != "z" {
		sign := 1
		if m[8][0] == '-' {
			sign = -1
		}
		body := strings.ReplaceAll(m[8][1:], ":", "")
		oh, om := atoi(body[:2]), atoi(body[2:])
		if oh > 23 || om > 59 {
			return time.Time{}, false
		}
		offset = time.FixedZone("", sign*(oh*3600+om*60))
	}
	ts := time.Date(year, time.Month(month), day, hour, minute, second, millis*int(time.Millisecond), loc)
	if offset != nil {
		ts = ts.Add(-time.Duration(offsetOffset(offset)) * time.Second)
	}
	return ts, true
}

// offsetOffset returns the offset seconds of a fixed zone.
func offsetOffset(loc *time.Location) int {
	_, off := time.Date(2000, 1, 1, 0, 0, 0, 0, loc).Zone()
	return off
}

// jsNumber mirrors JavaScript's Number(string) for the shapes a query string can
// carry: decimal, exponent, hex/octal/binary literals, leading/trailing spaces,
// and the Infinity spellings. NaN is reported separately so callers can print
// zod's "received NaN"/"received Infinity" messages.
func jsNumber(raw string) (float64, string) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, ""
	}
	lower := strings.ToLower(s)
	switch lower {
	case "infinity", "+infinity":
		return 0, "Infinity"
	case "-infinity":
		return 0, "-Infinity"
	}
	for _, prefix := range []struct {
		token string
		base  int
	}{{"0x", 16}, {"0o", 8}, {"0b", 2}} {
		if strings.HasPrefix(lower, prefix.token) {
			n, err := strconv.ParseInt(s[2:], prefix.base, 64)
			if err != nil {
				return 0, "NaN"
			}
			return float64(n), ""
		}
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, "NaN"
	}
	if math.IsInf(f, 1) {
		return 0, "Infinity"
	}
	if math.IsInf(f, -1) {
		return 0, "-Infinity"
	}
	if math.IsNaN(f) {
		return 0, "NaN"
	}
	return f, ""
}

// decodeURIComponentSafe mirrors decodeURIComponent with a fallback to the
// untouched value on a malformed percent sequence.
func decodeURIComponentSafe(v string) string {
	if !strings.Contains(v, "%") {
		return v
	}
	out, ok := ingest.DecodeURIComponentSafe(v)
	if !ok {
		return v
	}
	return out
}

// validateAnalytics runs the endpoint's schema. The reference validates before
// authenticating, so handlers call this first: a malformed query yields 400 even
// without a token.
func (s *Server) validateAnalytics(w http.ResponseWriter, r *http.Request, opts analyticsQueryOpts) (*analyticsParams, bool) {
	p, t := validateAnalyticsQuery(r.URL.Query(), opts)
	if !t.Empty() {
		writeTree(w, t)
		return nil, false
	}
	return p, true
}

// analyticsAccess is the permission step between authentication and the filter
// resolution; every analytics route has exactly one.
type analyticsAccess func(rc *requestContext, websiteID string) (bool, error)

// analyticsEndpoint runs the shared prelude in the reference's order:
// schema (400) → authentication (401) → permission (401) → getQueryFilters.
func (s *Server) analyticsEndpoint(w http.ResponseWriter, r *http.Request, opts analyticsQueryOpts, access analyticsAccess) (queries.Filters, *analyticsParams, bool) {
	p, ok := s.validateAnalytics(w, r, opts)
	if !ok {
		return queries.Filters{}, nil, false
	}
	rc, ok := s.withAuth(w, r, false)
	if !ok {
		return queries.Filters{}, nil, false
	}
	websiteID := chi.URLParam(r, "websiteId")
	allowed, err := access(rc, websiteID)
	if err != nil {
		httpx.ServerError(w, "")
		return queries.Filters{}, nil, false
	}
	if !allowed {
		httpx.Unauthorized(w, nil)
		return queries.Filters{}, nil, false
	}
	f, ok := s.resolveFilters(w, r, websiteID, p)
	if !ok {
		return queries.Filters{}, nil, false
	}
	return f, p, true
}

// requirePathUUID reproduces the reference's uncaught-exception path: the
// annotation/segment/session routes never validate their path ids, so a
// malformed uuid reaches the SQL `::uuid` cast and Next answers a bare 500 with
// no body. Checking here keeps that observable behaviour without a crash.
func requirePathUUID(w http.ResponseWriter, ids ...string) bool {
	for _, id := range ids {
		if id != "" && !isZodUUIDString(id) {
			writeEmptyServerError(w)
			return false
		}
	}
	return true
}

// sectionAccess builds an analyticsAccess from canViewWebsiteSection.
func (s *Server) sectionAccess(sections ...string) analyticsAccess {
	return func(rc *requestContext, websiteID string) (bool, error) {
		return s.checker().CanViewWebsiteSection(rc.Ctx, rc.Auth, websiteID, sections...)
	}
}

// resolveFilters ports the getQueryFilters() call that follows the permission
// check in every analytics route.
func (s *Server) resolveFilters(w http.ResponseWriter, r *http.Request, websiteID string, p *analyticsParams) (queries.Filters, bool) {
	f, err := s.buildFilters(r.Context(), p, r.URL.Query(), websiteID)
	if err != nil {
		// The reference lets the Prisma error escape as a bare, empty 500.
		writeEmptyServerError(w)
		return queries.Filters{}, false
	}
	return f, true
}

// listOptionsFor builds the paging/sorting options from a validated schema.
func listOptionsFor(p *analyticsParams) queries.ListOptions {
	opt := queries.ListOptions{Page: 1, PageSize: 20, Search: p.Search}
	if p.Page > 0 {
		opt.Page = p.Page
	}
	if p.PageSize > 0 {
		opt.PageSize = p.PageSize
	}
	return opt
}

// parsePropertyFilters mirrors params.parsePropertyFilters for the `pf_` prefix:
// the value is `[dataType.]operator.value` and unparseable entries are dropped.
func parsePropertyFilters(q url.Values) []queries.PropertyFilter {
	out := []queries.PropertyFilter{}
	for key, vals := range q {
		if !strings.HasPrefix(key, "pf_") || len(vals) == 0 {
			continue
		}
		name := stripTrailingDigits(key[len("pf_"):])
		parts := strings.SplitN(vals[len(vals)-1], ".", 3)
		var dataType int
		var operator, value string
		switch len(parts) {
		case 3:
			n, err := strconv.Atoi(parts[0])
			if err != nil || n < 1 || n > 5 {
				continue
			}
			dataType, operator, value = n, parts[1], parts[2]
		case 2:
			dataType, operator, value = 1, parts[0], parts[1]
		default:
			continue
		}
		if !operatorCodes[operator] {
			continue
		}
		out = append(out, queries.PropertyFilter{DataType: dataType, Operator: operator,
			Name: name, Value: value})
	}
	return out
}
