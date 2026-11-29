package ingest

import (
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

// truncate is src/lib/format.ts truncateString: `value.substring(0, maxLength)`.
// JS substring indexes UTF-16 code units, so an astral rune can be cut in half;
// Go strings are bytes and the database column is VARCHAR(n) counted in
// characters, so truncation here counts runes (see the stage-2 report: the
// difference only shows up for surrogate-splitting inputs, which the reference
// stores as U+FFFD anyway).
func truncate(s string, n int) string {
	if n <= 0 || s == "" {
		return s
	}
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

// datetimeRe is DATETIME_REGEX (src/lib/constants.ts:275-276).
var datetimeRe = regexp.MustCompile(
	`^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(\.[0-9]{3})?(Z|\+[0-9]{2}:[0-9]{2})?$`)

// parseJSTime mirrors Date.parse for the ISO shapes DATETIME_REGEX admits:
// "YYYY-MM-DDTHH:mm:ss(.sss)?(Z|+HH:MM)?". A missing offset is local time in JS;
// the reference runs with TZ=UTC in our deployment, and Umami stores everything
// in UTC, so an offset-less value is read as UTC.
func parseJSTime(s string) (time.Time, bool) {
	for _, layout := range []string{
		"2006-01-02T15:04:05.000Z07:00",
		"2006-01-02T15:04:05Z07:00",
		"2006-01-02T15:04:05.000",
		"2006-01-02T15:04:05",
	} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC(), true
		}
	}
	return time.Time{}, false
}

// stripQueryAndHash is `url.split(/[?#]/)[0]`.
func stripQueryAndHash(s string) string {
	if i := strings.IndexAny(s, "?#"); i >= 0 {
		return s[:i]
	}
	return s
}
