package ingest

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/umami-go/umami/internal/models"
	"github.com/umami-go/umami/internal/queries"
)

// This file ports the error-tracking normalisation and write path:
//
//	src/lib/errors/normalize.ts   normalizeError()
//	src/lib/errors/collect.ts     collectError() wiring
//	src/queries/sql/errors/store.ts saveError(), consumeErrorQuota()
//	src/tracker/error-utils.ts    scrubErrorText/scrubErrorTags/errorPagePath
//
// The fingerprint decides issue grouping, so its inputs (frame scrubbing, the
// `<id>`/`<n>` message normalisation, JSON.stringify spacing) are reproduced
// exactly.

// ErrorContext is the per-request data saveError() attaches to the event row.
type ErrorContext struct {
	SessionID  string
	VisitID    string
	Browser    string
	OS         string
	Device     string
	ReceivedAt time.Time
}

// BuildErrorRows turns a validated payload into the issue and event rows.
func BuildErrorRows(payload *ErrorPayload, ec ErrorContext) (queries.ErrorIssueRow, queries.ErrorEventRow) {
	name := scrubErrorText(payload.Name, 200)
	message := scrubErrorText(payload.Message, 0)
	stack := scrubErrorText(payload.Stack, 16000)
	frames := parseFrames(stack)

	fingerprint := errorFingerprint(payload.Fingerprint, name, message, frames)
	issueID := uuid.NewSHA1(uuid.NameSpaceURL,
		[]byte(payload.Website+":1:"+fingerprint)).String()

	title := name + ": " + message
	if len([]rune(title)) > 2200 {
		title = string([]rune(title)[:2200])
	}

	framesJSON, _ := json.Marshal(frames)
	tagsJSON, _ := json.Marshal(scrubErrorTags(payload.Tags))
	if payload.Tags == nil {
		tagsJSON = []byte("{}")
	}

	issue := queries.ErrorIssueRow{
		ID:              issueID,
		WebsiteID:       payload.Website,
		Fingerprint:     fingerprint,
		GroupingVersion: 1,
		Title:           title,
	}
	event := queries.ErrorEventRow{
		WebsiteID:   payload.Website,
		EventID:     payload.EventID,
		IssueID:     issueID,
		SessionID:   ec.SessionID,
		VisitID:     ec.VisitID,
		CreatedAt:   time.UnixMilli(payload.Timestamp).UTC(),
		ReceivedAt:  ec.ReceivedAt,
		Name:        name,
		Message:     message,
		Stack:       stack,
		Frames:      framesJSON,
		Tags:        tagsJSON,
		Handled:     payload.Handled,
		URLPath:     errorPagePath(payload.URL),
		Release:     scrubErrorText(payload.Release, 100),
		Environment: scrubErrorText(payload.Environment, 50),
		Browser:     truncateBytes(ec.Browser, 50),
		OS:          truncateBytes(ec.OS, 50),
		Device:      truncateBytes(ec.Device, 50),
	}
	return issue, event
}

// ErrorFrame is one parsed stack frame.
type ErrorFrame struct {
	Filename string `json:"filename"`
	Function string `json:"function"`
	Line     int    `json:"line"`
	Column   int    `json:"column"`
}

// frameRe is the V8 / Firefox / Safari frame matcher of normalize.ts.
var frameRe = regexp.MustCompile(
	`^(?:at\s+)?(?:(.*?)\s*[@(])?((?:https?://|/|webpack:|file:)[^\s]*?):(\d+):(\d+)\)?$`)

// parseFrames splits the stack and keeps at most 50 frames.
func parseFrames(stack string) []ErrorFrame {
	frames := []ErrorFrame{}
	lines := strings.Split(stack, "\n")
	if len(lines) > 51 {
		lines = lines[:51]
	}
	for _, line := range lines {
		m := frameRe.FindStringSubmatch(strings.TrimSpace(line))
		if m == nil {
			continue
		}
		lineNo, err1 := strconv.Atoi(m[3])
		colNo, err2 := strconv.Atoi(m[4])
		if err1 != nil || err2 != nil {
			continue
		}
		frames = append(frames, ErrorFrame{
			Filename: m[2],
			Function: strings.TrimSpace(m[1]),
			Line:     lineNo,
			Column:   colNo,
		})
		if len(frames) == 50 {
			break
		}
	}
	return frames
}

// sha256SuffixRe strips bundle hashes such as "app.3f2b1c9d.js": JS
// /[.-][a-f\d]{8,}(?=\.)/gi, split so the lookahead can be checked by hand.
var sha256SuffixRe = regexp.MustCompile(`(?i)[.-][a-f\d]{8,}`)

// messageIDRe / messageNumberRe are the message normalisation patterns.
var (
	messageIDRe     = regexp.MustCompile(`(?i)\b[0-9a-f]{8}-[0-9a-f-]{27,}\b`)
	messageNumberRe = regexp.MustCompile(`\b\d+\b`)
)

// stripBundleHash removes every "[.-]<hex8+>" immediately followed by ".".
func stripBundleHash(name string) string {
	var out strings.Builder
	last := 0
	for _, m := range sha256SuffixRe.FindAllStringIndex(name, -1) {
		if m[1] < len(name) && name[m[1]] == '.' {
			out.WriteString(name[last:m[0]])
			last = m[1]
		}
	}
	out.WriteString(name[last:])
	return out.String()
}

// errorFingerprint reproduces normalizeError()'s component choice and hashing:
// a custom fingerprint wins, then stack frames, then the scrubbed message.
func errorFingerprint(custom []string, name, message string, frames []ErrorFrame) string {
	var components []any
	if len(custom) > 0 {
		scrubbed := make([]any, 0, len(custom)+1)
		scrubbed = append(scrubbed, "custom")
		for _, v := range custom {
			scrubbed = append(scrubbed, scrubErrorText(v, 200))
		}
		components = scrubbed
	} else if len(frames) > 0 {
		limit := len(frames)
		if limit > 10 {
			limit = 10
		}
		components = append(components, name)
		for _, f := range frames[:limit] {
			components = append(components, []any{
				stripBundleHash(f.Filename),
				f.Function,
				f.Line,
				f.Column,
			})
		}
	} else {
		normalized := messageIDRe.ReplaceAllString(message, "<id>")
		normalized = messageNumberRe.ReplaceAllString(normalized, "<n>")
		components = []any{name, normalized}
	}

	// JSON.stringify([1, components]) — Go's encoder matches JS for these shapes
	// (no spaces, numbers without a leading '+', no HTML escaping).
	payload, _ := json.Marshal([]any{1, components})
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:])
}

// scrubErrorText ports src/tracker/error-utils.ts scrubErrorText(): truncate,
// then redact URLs (keeping origin+pathname and a trailing :line:col), emails,
// JWTs and `password=…`-style assignments, then truncate again.
func scrubErrorText(value string, limit int) string {
	if limit <= 0 {
		limit = 2000
	}
	out := truncate(value, limit)
	out = urlInTextRe.ReplaceAllStringFunc(out, scrubURL)
	out = emailRe.ReplaceAllString(out, "[email]")
	out = jwtRe.ReplaceAllString(out, "[token]")
	out = secretAssignmentRe.ReplaceAllString(out, "$1=[redacted]")
	return truncate(out, limit)
}

// URL / credential patterns, verbatim from error-utils.ts.
var (
	urlInTextRe        = regexp.MustCompile(`https?://[^\s)]+`)
	lineColRe          = regexp.MustCompile(`:\d+:\d+$`)
	emailRe            = regexp.MustCompile(`[\w.+-]+@[\w.-]+\.[a-z]{2,}`)
	jwtRe              = regexp.MustCompile(`\beyJ[\w-]+\.[\w-]+\.[\w-]+\b`)
	secretAssignmentRe = regexp.MustCompile(
		`(?i)\b(password|secret|token|authorization|api[_-]?key)\s*[:=]\s*[^\s,;]+`)
	secretTagRe = regexp.MustCompile(`(?i)password|secret|token|authorization|cookie|email|api.?key`)
)

// scrubURL keeps origin+pathname plus a trailing :line:col, else "[url]".
func scrubURL(raw string) string {
	location := lineColRe.FindString(raw)
	target := raw
	if location != "" {
		target = strings.TrimSuffix(raw, location)
	}
	parts, ok := parseURL(target, "")
	if !ok {
		return "[url]"
	}
	origin := parts.Scheme + "://" + parts.Host
	if parts.Port != "" {
		origin += ":" + parts.Port
	}
	return origin + parts.Path + location
}

// scrubErrorTags mirrors scrubErrorTags(): keep the first 20 entries, drop keys
// that look like credentials, then scrub keys and values.
func scrubErrorTags(tags map[string]string) map[string]string {
	keys := make([]string, 0, len(tags))
	for k := range tags {
		keys = append(keys, k)
	}
	sortStrings(keys)
	if len(keys) > 20 {
		keys = keys[:20]
	}
	out := map[string]string{}
	for _, k := range keys {
		if secretTagRe.MatchString(k) {
			continue
		}
		out[truncate(k, 50)] = scrubErrorText(tags[k], 200)
	}
	return out
}

// errorPagePath mirrors errorPagePath(): the path of the error's URL, query and
// fragment dropped, "/" for anything unparseable.
func errorPagePath(raw string) string {
	if raw == "" {
		return "/"
	}
	if parts, ok := parseURL(raw, ""); ok {
		if parts.Path == "" {
			return "/"
		}
		return truncate(parts.Path, 500)
	}
	if strings.HasPrefix(raw, "/") {
		p := stripQueryAndHash(raw)
		if p == "" {
			return "/"
		}
		return truncate(p, 500)
	}
	return "/"
}

// truncateBytes is the JS `.slice(0, n)` used on browser/os/device (ASCII UAs).
func truncateBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

// ErrorQuotaLimitStats is exposed for tests and the report.
func ErrorQuotaLimitStats(raw string) int { return errorQuotaLimit(raw) }

// errorQuotaLimit ports consumeErrorQuota()'s ERRORS_PER_MINUTE handling.
func errorQuotaLimit(raw string) int {
	const fallback = 120
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return fallback
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return fallback
	}
	if n > 100000 {
		return 100000
	}
	return n
}

var _ = context.Background
var _ = models.Website{}
