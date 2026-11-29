package queries

import (
	"regexp"
	"strings"
	"time"
)

var uuidRe = regexp.MustCompile(`^([0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[1-8][0-9a-fA-F]{3}-[89abAB][0-9a-fA-F]{3}-[0-9a-fA-F]{12}|00000000-0000-0000-0000-000000000000|ffffffff-ffff-ffff-ffff-ffffffffffff)$`)

func isUUID(s string) bool { return uuidRe.MatchString(s) }

// escapeLike mirrors src/lib/search.ts escapeLikeValue: % _ \ are escaped so a
// search term is matched literally.
func escapeLike(v string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(v)
}

func newUUIDString() string { return newUUIDImpl() }

// Itoa formats an int64 (small helper so handlers avoid importing strconv twice).
func Itoa(n int64) string { return strconvFormatInt(n) }

func gzipReader(data []byte) (ioReadCloser, error) { return newGzipReader(data) }

func timeNowMilli() int64 { return timeNowInner().UnixMilli() }

var timeNowInner = func() time.Time { return time.Now() }
