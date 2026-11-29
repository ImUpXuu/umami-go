package queries

import (
	_ "embed"
	"strconv"
	"strings"
	"time"
)

// Timezone handling. The reference validates a timezone with
// `new Intl.DateTimeFormat(undefined, { timeZone })` and then stores the
// *normalized* name (TIMEZONE_LEGACY) — the raw name is what later reaches
// PostgreSQL's `at time zone '...'`. Two consequences matter:
//
//   - acceptance is ICU's, which is broader than Go's tzdata lookup
//     (case-insensitive names, fixed "EST"/"CST"/"PST", SystemV/*, and bare
//     offset strings such as "+08:00");
//   - the SQL side keeps PostgreSQL's own interpretation, e.g. PG's "CST" is a
//     fixed UTC-6, not US Central. Reproducing that means passing the string
//     through untouched, which is what dateBucketSQL does.
//
// tzNames is ICU's accepted-name set (generated from Intl.supportedValuesOf plus
// the legacy fixed names Node also accepts), lower-cased for case-insensitive
// matching.

//go:embed tz_names.txt
var tzNamesData string

var tzNames = func() map[string]bool {
	m := map[string]bool{}
	for _, n := range strings.Fields(tzNamesData) {
		m[strings.ToLower(n)] = true
	}
	return m
}()

// TimezoneLegacy mirrors TIMEZONE_LEGACY in src/lib/constants.ts.
var TimezoneLegacy = map[string]string{
	"America/Buenos_Aires": "America/Argentina/Buenos_Aires",
	"America/Catamarca":    "America/Argentina/Catamarca",
	"America/Cordoba":      "America/Argentina/Cordoba",
	"America/Jujuy":        "America/Argentina/Jujuy",
	"America/Mendoza":      "America/Argentina/Mendoza",
	"America/Rosario":      "America/Argentina/Cordoba",
	"Asia/Batavia":         "Asia/Jakarta",
	"Asia/Calcutta":        "Asia/Kolkata",
	"Asia/Chongqing":       "Asia/Shanghai",
	"Asia/Harbin":          "Asia/Shanghai",
	"Asia/Katmandu":        "Asia/Kathmandu",
	"Asia/Macao":           "Asia/Macau",
	"Asia/Rangoon":         "Asia/Yangon",
	"Asia/Saigon":          "Asia/Ho_Chi_Minh",
	"Europe/Kiev":          "Europe/Kyiv",
	"Europe/Zaporozhye":    "Europe/Kyiv",
	"Etc/UTC":              "UTC",
	"US/Arizona":           "America/Phoenix",
	"US/Central":           "America/Chicago",
	"US/Eastern":           "America/New_York",
	"US/Mountain":          "America/Denver",
	"US/Pacific":           "America/Los_Angeles",
	"US/Samoa":             "Pacific/Pago_Pago",
}

// NormalizeTimezone mirrors normalizeTimezone().
func NormalizeTimezone(tz string) string {
	if v, ok := TimezoneLegacy[tz]; ok {
		return v
	}
	return tz
}

// IsValidTimezone mirrors isValidTimezone(): Intl accepts the name (after
// legacy normalization) or a UTC-offset string.
func IsValidTimezone(tz string) bool {
	if tz == "" {
		return false
	}
	name := NormalizeTimezone(tz)
	if tzNames[strings.ToLower(name)] {
		return true
	}
	_, ok := parseOffsetZone(tz)
	return ok
}

// parseOffsetZone accepts the offset forms ICU accepts: "+08:00", "-05:00",
// "+0800", "+08", "-00:00".
func parseOffsetZone(tz string) (time.Duration, bool) {
	if len(tz) < 3 || (tz[0] != '+' && tz[0] != '-') {
		return 0, false
	}
	body := tz[1:]
	var hh, mm int
	var err error
	switch {
	case strings.Contains(body, ":"):
		parts := strings.Split(body, ":")
		if len(parts) != 2 {
			return 0, false
		}
		if hh, err = strconv.Atoi(parts[0]); err != nil {
			return 0, false
		}
		if mm, err = strconv.Atoi(parts[1]); err != nil {
			return 0, false
		}
	case len(body) == 4:
		if hh, err = strconv.Atoi(body[:2]); err != nil {
			return 0, false
		}
		if mm, err = strconv.Atoi(body[2:]); err != nil {
			return 0, false
		}
	default:
		if hh, err = strconv.Atoi(body); err != nil {
			return 0, false
		}
	}
	if hh < 0 || hh > 14 || mm < 0 || mm > 59 {
		return 0, false
	}
	d := time.Duration(hh)*time.Hour + time.Duration(mm)*time.Minute
	if tz[0] == '-' {
		d = -d
	}
	return d, true
}

// fixedZones are the ICU names Go's tzdata cannot load. PostgreSQL's meaning is
// kept (CST/EST/MST/PST are the fixed US abbreviations there, SystemV/* is the
// classic fixed set), because the SQL is what decides the bucket labels.
var fixedZones = map[string]int{
	"CST": -6, "EST": -5, "MST": -7, "PST": -8, "HST": -10,
	"SystemV/EST5": -5, "SystemV/CST6": -6, "SystemV/MST7": -7, "SystemV/PST8": -8,
}

// LoadTimezone resolves a timezone into a *time.Location. It only fails for
// names IsValidTimezone would have rejected, so callers validate first and
// fall back to UTC.
func LoadTimezone(tz string) *time.Location {
	if tz == "" {
		return time.UTC
	}
	if loc, err := time.LoadLocation(NormalizeTimezone(tz)); err == nil {
		return loc
	}
	if loc, err := time.LoadLocation(strings.ToLower(tz)); err == nil {
		return loc
	}
	if off, ok := fixedZones[tz]; ok {
		return time.FixedZone(tz, off*3600)
	}
	if d, ok := parseOffsetZone(tz); ok {
		return time.FixedZone(tz, int(d.Seconds()))
	}
	return time.UTC
}

// IsUTCTimezone mirrors isUtcTimezone(): a case-insensitive "utc" check.
func IsUTCTimezone(tz string) bool {
	return strings.ToLower(tz) == "utc"
}
