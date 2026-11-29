package ingest

import (
	"time"

	"github.com/google/uuid"

	"github.com/umami-go/umami/internal/auth"
)

// sha512hex(APP_SECRET), installed once at startup; the UUIDv5 derivation mixes it
// in exactly like src/lib/crypto.ts `uuid(...args)` does.
var sessionSecretHash = ""

// SetSessionSecretHash installs the derived secret.
func SetSessionSecretHash(h string) { sessionSecretHash = h }

// deterministicUUID mirrors uuid(args...): uuidv5(DNS, sha512hex(concat(args)+secret)).
func deterministicUUID(args ...string) string {
	joined := ""
	for _, a := range args {
		joined += a
	}
	name := auth.HashHex(joined + sessionSecretHash)
	return uuid.NewSHA1(uuid.NameSpaceDNS, []byte(name)).String()
}

// baseSalt mirrors getSalt(SALT_ROTATION, createdAt): monthly by default, or
// day/week/month rotation, or a fixed salt for any other string.
//
// date-fns startOfMonth/startOfDay operate in the *process* time zone, not UTC,
// and the result is then rendered with toUTCString(). Under TZ=Asia/Shanghai the
// monthly salt of 2026-11-28 is hash("Sat, 31 Oct 2026 16:00:00 GMT"), not
// hash("Sun, 01 Nov 2026 00:00:00 GMT"). Using UTC here split every session id
// from the reference whenever the machine was not on UTC.
func baseSalt(rotation string, createdAt time.Time) string {
	local := createdAt.In(time.Local)
	v := trimSpace(rotation)
	if v == "" {
		y, m, _ := local.Date()
		return auth.HashHex(utcString(time.Date(y, m, 1, 0, 0, 0, 0, time.Local)))
	}
	switch lowerASCII(v) {
	case "day", "daily":
		y, m, d := local.Date()
		return auth.HashHex(utcString(time.Date(y, m, d, 0, 0, 0, 0, time.Local)))
	case "week", "weekly":
		y, m, d := local.Date()
		day := time.Date(y, m, d, 0, 0, 0, 0, time.Local)
		day = day.AddDate(0, 0, -int(day.Weekday())) // date-fns startOfWeek = Sunday
		return auth.HashHex(utcString(day))
	case "month", "monthly":
		y, m, _ := local.Date()
		return auth.HashHex(utcString(time.Date(y, m, 1, 0, 0, 0, 0, time.Local)))
	}
	return auth.HashHex(v)
}

// utcString formats a UTC time like Date#toUTCString().
func utcString(t time.Time) string {
	return t.UTC().Format("Mon, 02 Jan 2006 15:04:05") + " GMT"
}

// hourStart is date-fns startOfHour: truncate in the time's own zone, then
// render through utcString (so the visit salt follows the process zone too).
func hourStart(t time.Time) time.Time {
	l := t.In(time.Local)
	y, m, d := l.Date()
	return time.Date(y, m, d, l.Hour(), 0, 0, 0, time.Local)
}

// resolveSession mirrors resolveCollectionSession(): session id from the client
// fingerprint, visit id per clock hour, rotated when the identity drifts or the
// cached visit is older than 30 minutes.
func resolveSession(sourceID, ip, userAgent, sessionSalt, distinctID string, createdAt time.Time, cache *CacheToken, historical bool, now time.Time) (sessionID, visitID string, iat int64, drift bool) {
	visitSalt := auth.HashHex(utcString(hourStart(createdAt)))
	sessionID = deterministicUUID(sourceID, ip, userAgent, sessionSalt, distinctID)

	if cache != nil && cache.SessionID != "" {
		drift = cache.SessionID != sessionID
		visitID = cache.VisitID
		iat = cache.Iat
	}
	if visitID == "" {
		visitID = deterministicUUID(sessionID, visitSalt)
	}
	if iat == 0 {
		iat = now.Unix()
	}
	if drift || (!historical && now.Unix()-iat > 1800) {
		visitID = deterministicUUID(sessionID, visitSalt)
		iat = now.Unix()
	}
	return sessionID, visitID, iat, drift
}

func trimSpace(s string) string {
	start, end := 0, len(s)
	for start < end && (s[start] == ' ' || s[start] == '\t' || s[start] == '\n' || s[start] == '\r') {
		start++
	}
	for end > start && (s[end-1] == ' ' || s[end-1] == '\t' || s[end-1] == '\n' || s[end-1] == '\r') {
		end--
	}
	return s[start:end]
}

func lowerASCII(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 32
		}
	}
	return string(b)
}
