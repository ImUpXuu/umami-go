package ingest

import (
	"fmt"
	"math"
	"regexp"
	"strings"
	"unicode/utf8"
)

// This file ports src/app/api/send/request-schema.ts plus the shared pieces of
// src/lib/schema.ts and src/lib/errors/schema.ts. The point is message-level
// parity: every string below is copied from zod's own output, verified against
// the running reference server (see the stage-2 report for the probe matrix).

const (
	maxDataDepth  = 32
	maxDataNumber = 1e15
	maxRevenue    = 1e14
)

// formulaTriggerRe is `^[=+\-@\t\r]` — CSV formula injection guard.
var formulaTriggerRe = regexp.MustCompile(`^[=+\-@\t\r]`)

// safeStringMessage is the refine message for `name`/`tag`.
const safeStringMessage = "Value must not start with =, +, -, @, tab, or carriage return"

// CollectionType discriminator values, in zod's union order.
var collectionTypes = []string{"error", "event", "identify", "performance"}

// Collection is one validated `{type, payload}` request.
type Collection struct {
	Type    string
	Payload Payload

	// Error is set for `type: "error"` requests (src/lib/errors/schema.ts).
	Error *ErrorPayload
}

// ErrorPayload is the validated error-collection payload.
type ErrorPayload struct {
	Website     string            `json:"website"`
	EventID     string            `json:"eventId"`
	Timestamp   int64             `json:"timestamp"` // milliseconds
	Name        string            `json:"name"`
	Message     string            `json:"message"`
	Stack       string            `json:"stack"`
	Handled     bool              `json:"handled"`
	URL         string            `json:"url"`
	Release     string            `json:"release"`
	Environment string            `json:"environment"`
	Tags        map[string]string `json:"tags"`
	Fingerprint []string          `json:"fingerprint"`
	ID          string            `json:"id"`
	Salt        string            `json:"salt"`
	Language    string            `json:"language"`
	Screen      string            `json:"screen"`
}

// ValidateCollection validates the raw JSON body of POST /api/send.
// It returns (nil, tree) on failure, where tree is never empty.
func ValidateCollection(raw any) (*Collection, *ErrTree) {
	root := NewErrTree()
	obj, isObj := raw.(map[string]any)
	if !isObj {
		root.Add(expectedType("object", raw))
		return nil, root.Prune()
	}

	// z.discriminatedUnion('type', [...]) reports a single error on `type`.
	typeRaw, present := objectGet(obj, "type")
	typeStr, isStr := typeRaw.(string)
	if !present || !isStr || !contains(collectionTypes, typeStr) {
		root.Child("type").Add(
			"Invalid discriminator value. Expected 'error' | 'event' | 'identify' | 'performance'")
		return nil, root.Prune()
	}

	payloadRaw, hasPayload := objectGet(obj, "payload")
	payload, payloadIsObj := payloadRaw.(map[string]any)
	if !hasPayload {
		// An absent key is "undefined"; a present null is its own message.
		root.Child("payload").Add("Invalid input: expected object, received undefined")
		return nil, root.Prune()
	}
	if !payloadIsObj {
		root.Child("payload").Add(expectedType("object", payloadRaw))
		return nil, root.Prune()
	}

	if typeStr == "error" {
		ep, ok := validateErrorPayload(root.Child("payload"), payload)
		if !ok || !root.Empty() {
			return nil, root.Prune()
		}
		return &Collection{Type: typeStr, Error: ep}, nil
	}

	p, ok := validateEventPayload(root.Child("payload"), payload)
	if !ok || !root.Empty() {
		return nil, root.Prune()
	}

	c := &Collection{Type: typeStr, Payload: p}

	// superRefine: exactly one of website/link/pixel.
	sources := 0
	for _, v := range []string{p.Website, p.Link, p.Pixel} {
		if v != "" {
			sources++
		}
	}
	if sources != 1 {
		root.Child("payload").Child("website").Add(
			"Exactly one of website, link, or pixel must be provided")
		return nil, root.Prune()
	}

	// superRefine: revenue range for events only.
	if typeStr == "event" && revenueOutOfRange(p.Data) {
		root.Child("payload").Child("data").Child("revenue").Add("Revenue is out of range.")
		return nil, root.Prune()
	}
	return c, nil
}

// validateEventPayload ports payloadSchema (src/app/api/send/request-schema.ts).
func validateEventPayload(t *ErrTree, raw map[string]any) (Payload, bool) {
	var p Payload
	ok := true

	// uuid().optional(): a present value must be a string passing z.uuid().
	for _, f := range []struct {
		key string
		dst *string
	}{{"website", &p.Website}, {"link", &p.Link}, {"pixel", &p.Pixel}} {
		v, present := objectGet(raw, f.key)
		if !present {
			continue
		}
		s, isStr := v.(string)
		if !isStr {
			t.Child(f.key).Add(expectedType("string", v))
			ok = false
			continue
		}
		if !IsZodUUID(s) {
			t.Child(f.key).Add("Invalid UUID")
			ok = false
			continue
		}
		*f.dst = s
	}

	// data: anyObjectParam (z.record(z.string(), z.any())) + the depth/number refine.
	if v, present := objectGet(raw, "data"); present {
		m, isObj := v.(map[string]any)
		if !isObj {
			t.Child("data").Add("Invalid input: expected record, received " + jsTypeName(v))
			ok = false
		} else if msg := dataError(m, 1, false); msg != "" {
			t.Child("data").Add(msg)
			ok = false
		} else {
			p.Data = m
		}
	}

	// hostname: z.string().refine(valid URL when prefixed with https://)
	if v, present := objectGet(raw, "hostname"); present {
		s, isStr := v.(string)
		if !isStr {
			t.Child("hostname").Add(expectedType("string", v))
			ok = false
		} else if s != "" && !IsHostname(s) {
			t.Child("hostname").Add("Invalid hostname.")
			ok = false
		} else {
			p.Hostname = s
		}
	}

	// Plain optional strings.
	for _, f := range []struct {
		key string
		dst *string
	}{
		{"language", &p.Language}, {"screen", &p.Screen}, {"title", &p.Title},
		{"ip", &p.IP}, {"userAgent", &p.UserAgent}, {"id", &p.ID},
		{"browser", &p.Browser}, {"os", &p.OS}, {"device", &p.Device},
	} {
		if s, present := stringField(t, f.key, raw, false); present {
			*f.dst = s
		} else if v, exists := objectGet(raw, f.key); exists && v != nil {
			ok = false
		}
	}

	// url / referrer: urlOrPathParam.
	for _, f := range []struct {
		key string
		dst *string
	}{{"referrer", &p.Referrer}, {"url", &p.URL}} {
		if v, present := objectGet(raw, f.key); present {
			s, isStr := v.(string)
			if !isStr {
				t.Child(f.key).Add(expectedType("string", v))
				ok = false
			} else if !IsURLOrPath(s) {
				t.Child(f.key).Add("Invalid URL.")
				ok = false
			} else {
				*f.dst = s
			}
		}
	}

	// name / tag: safeStringParam.
	for _, f := range []struct {
		key string
		dst *string
	}{{"name", &p.Name}, {"tag", &p.Tag}} {
		if v, present := objectGet(raw, f.key); present {
			s, isStr := v.(string)
			if !isStr {
				t.Child(f.key).Add(expectedType("string", v))
				ok = false
			} else if formulaTriggerRe.MatchString(s) {
				t.Child(f.key).Add(safeStringMessage)
				ok = false
			} else {
				*f.dst = s
			}
		}
	}

	// timestamp: unixTimestampParam = z.coerce.number().int().min(0).max(2147483647)
	if v, present := objectGet(raw, "timestamp"); present {
		n, isNum := jsNumber(v)
		if !isNum {
			t.Child("timestamp").Add("Invalid input: expected number, received NaN")
			ok = false
		} else if n != math.Trunc(n) {
			t.Child("timestamp").Add("Invalid input: expected int, received number")
			ok = false
		} else if n < 0 {
			t.Child("timestamp").Add("Too small: expected number to be >=0")
			ok = false
		} else if n > 2147483647 {
			t.Child("timestamp").Add("Too big: expected number to be <=2147483647")
			ok = false
		} else {
			ts := int64(n)
			p.Timestamp = &ts
		}
	}

	// salt: z.string().max(100)
	if v, present := objectGet(raw, "salt"); present {
		s, isStr := v.(string)
		if !isStr {
			t.Child("salt").Add(expectedType("string", v))
			ok = false
		} else if utf8.RuneCountInString(s) > 100 {
			t.Child("salt").Add(tooBigString(100))
			ok = false
		} else {
			p.Salt = s
		}
	}

	// Web Vitals: z.number().nonnegative().max(N)
	for _, f := range []struct {
		key string
		max float64
		dst **float64
	}{
		{"lcp", 60000, &p.LCP}, {"inp", 60000, &p.INP}, {"cls", 100, &p.CLS},
		{"fcp", 60000, &p.FCP}, {"ttfb", 60000, &p.TTFB},
	} {
		v, present := objectGet(raw, f.key)
		if !present {
			continue
		}
		n, isNum := v.(float64)
		if !isNum {
			t.Child(f.key).Add(expectedType("number", v))
			ok = false
			continue
		}
		if n < 0 {
			t.Child(f.key).Add("Too small: expected number to be >=0")
			ok = false
			continue
		}
		if n > f.max {
			t.Child(f.key).Add(fmt.Sprintf("Too big: expected number to be <=%s", formatZodNumber(f.max)))
			ok = false
			continue
		}
		v2 := n
		*f.dst = &v2
	}

	return p, ok
}

// dataError ports getDataError(): depth cap and the Decimal(19,4) number guard.
func dataError(value any, depth int, inArray bool) string {
	switch v := value.(type) {
	case float64:
		if !inArray && math.Abs(v) >= maxDataNumber {
			return "Number is out of range."
		}
		return ""
	case map[string]any:
		if depth > maxDataDepth {
			return fmt.Sprintf("Data must not be nested more than %d levels.", maxDataDepth)
		}
		for _, child := range v {
			if msg := dataError(child, depth+1, inArray); msg != "" {
				return msg
			}
		}
		return ""
	case []any:
		if depth > maxDataDepth {
			return fmt.Sprintf("Data must not be nested more than %d levels.", maxDataDepth)
		}
		for _, child := range v {
			if msg := dataError(child, depth+1, true); msg != "" {
				return msg
			}
		}
		return ""
	}
	// strings, bools, null: no further nesting, no range checks.
	return ""
}

// revenueOutOfRange ports isRevenueOutOfRange(): only the exact pairing of a
// numeric/string revenue with a non-blank currency string triggers it.
func revenueOutOfRange(data map[string]any) bool {
	revenueRaw, hasRevenue := data["revenue"]
	if !hasRevenue {
		return false
	}
	currencyRaw, hasCurrency := data["currency"]
	if !hasCurrency {
		return false
	}
	currency, isStr := currencyRaw.(string)
	if !isStr || strings.TrimSpace(currency) == "" {
		return false
	}
	switch v := revenueRaw.(type) {
	case float64:
		return !math.IsInf(v, 0) && !math.IsNaN(v) && v >= maxRevenue
	case string:
		f, isNum := jsNumber(v)
		return isNum && !math.IsInf(f, 0) && !math.IsNaN(f) && f >= maxRevenue
	}
	return false
}

// validateErrorPayload ports errorPayloadSchema (src/lib/errors/schema.ts),
// including the defaults applied by zod (stack ”, release ”, environment
// 'production', handled false, tags {}).
func validateErrorPayload(t *ErrTree, raw map[string]any) (*ErrorPayload, bool) {
	ep := &ErrorPayload{
		Stack:       "",
		Release:     "",
		Environment: "production",
		Tags:        map[string]string{},
	}
	ok := true

	// version: z.literal(1)
	// z.literal(1) reports the same message whether the key is missing, null or
	// a different value.
	if v, present := objectGet(raw, "version"); !present {
		t.Child("version").Add("Invalid input: expected 1")
		ok = false
	} else if n, isNum := v.(float64); !isNum || n != 1 {
		t.Child("version").Add("Invalid input: expected 1")
		ok = false
	}

	for _, f := range []struct {
		key string
		dst *string
	}{
		{"website", &ep.Website}, {"eventId", &ep.EventID},
		{"name", &ep.Name}, {"message", &ep.Message}, {"url", &ep.URL},
	} {
		if v, present := objectGet(raw, f.key); !present {
			t.Child(f.key).Add(expectedUndefined("string"))
			ok = false
		} else if s, isStr := v.(string); !isStr {
			t.Child(f.key).Add(expectedType("string", v))
			ok = false
		} else {
			*f.dst = s
		}
	}
	if ep.Website != "" && !IsZodUUID(ep.Website) {
		t.Child("website").Add("Invalid UUID")
		ok = false
	}
	if ep.EventID != "" && !IsZodUUID(ep.EventID) {
		t.Child("eventId").Add("Invalid UUID")
		ok = false
	}

	// timestamp: z.number().int().positive()
	if v, present := objectGet(raw, "timestamp"); !present {
		t.Child("timestamp").Add(expectedUndefined("number"))
		ok = false
	} else if n, isNum := v.(float64); !isNum {
		t.Child("timestamp").Add(expectedType("number", v))
		ok = false
	} else if n != math.Trunc(n) {
		t.Child("timestamp").Add("Invalid input: expected int, received number")
		ok = false
	} else if n <= 0 {
		t.Child("timestamp").Add("Too small: expected number to be >0")
		ok = false
	} else {
		ep.Timestamp = int64(n)
	}

	// length-constrained strings with defaults
	type bounded struct {
		key      string
		max      int
		def      string
		min      int
		dst      *string
		required bool
	}
	for _, f := range []bounded{
		{"name", 200, "", 1, &ep.Name, true},
		{"message", 2000, "", 0, &ep.Message, true},
		{"stack", 16000, "", 0, &ep.Stack, false},
		{"url", 2000, "", 0, &ep.URL, true},
		{"release", 100, "", 0, &ep.Release, false},
		{"environment", 50, "production", 0, &ep.Environment, false},
	} {
		v, present := objectGet(raw, f.key)
		if !present {
			if f.required {
				continue // already reported above
			}
			*f.dst = f.def
			continue
		}
		s, isStr := v.(string)
		if !isStr {
			// already reported above for required fields
			if !f.required {
				t.Child(f.key).Add(expectedType("string", v))
				ok = false
			}
			continue
		}
		if f.min > 0 && utf8.RuneCountInString(s) < f.min {
			t.Child(f.key).Add(tooSmallString(f.min))
			ok = false
			continue
		}
		if utf8.RuneCountInString(s) > f.max {
			t.Child(f.key).Add(tooBigString(f.max))
			ok = false
			continue
		}
		*f.dst = s
	}

	// handled: z.boolean().default(false)
	if v, present := objectGet(raw, "handled"); present {
		b, isBool := v.(bool)
		if !isBool {
			t.Child("handled").Add(expectedType("boolean", v))
			ok = false
		} else {
			ep.Handled = b
		}
	}

	// tags: z.record(z.string().max(50), z.string().max(200)) with <=20 keys.
	if v, present := objectGet(raw, "tags"); present {
		m, isObj := v.(map[string]any)
		if !isObj {
			t.Child("tags").Add("Invalid input: expected record, received " + jsTypeName(v))
			ok = false
		} else {
			node := t.Child("tags")
			for k, val := range m {
				if utf8.RuneCountInString(k) > 50 {
					node.Child(k).Add(tooBigString(50))
					ok = false
					continue
				}
				s, isStr := val.(string)
				if !isStr {
					node.Child(k).Add(expectedType("string", val))
					ok = false
					continue
				}
				if utf8.RuneCountInString(s) > 200 {
					node.Child(k).Add(tooBigString(200))
					ok = false
					continue
				}
				ep.Tags[k] = s
			}
			if len(m) > 20 {
				t.Child("tags").Add("Invalid input")
				ok = false
			}
		}
	}

	// fingerprint: z.array(z.string().min(1).max(200)).min(1).max(5).optional()
	if v, present := objectGet(raw, "fingerprint"); present {
		arr, isArr := v.([]any)
		if !isArr {
			t.Child("fingerprint").Add(expectedType("array", v))
			ok = false
		} else if len(arr) < 1 {
			t.Child("fingerprint").Add("Too small: expected array to have >=1 items")
			ok = false
		} else if len(arr) > 5 {
			t.Child("fingerprint").Add("Too big: expected array to have <=5 items")
			ok = false
		} else {
			node := t.Child("fingerprint")
			out := make([]string, 0, len(arr))
			for i, item := range arr {
				s, isStr := item.(string)
				if !isStr {
					node.Child(fmt.Sprint(i)).Add(expectedType("string", item))
					ok = false
					continue
				}
				if utf8.RuneCountInString(s) < 1 {
					node.Child(fmt.Sprint(i)).Add(tooSmallString(1))
					ok = false
					continue
				}
				if utf8.RuneCountInString(s) > 200 {
					node.Child(fmt.Sprint(i)).Add(tooBigString(200))
					ok = false
					continue
				}
				out = append(out, s)
			}
			ep.Fingerprint = out
		}
	}

	// optional strings with max lengths
	for _, f := range []struct {
		key string
		max int
		dst *string
	}{
		{"id", 50, &ep.ID}, {"salt", 100, &ep.Salt},
		{"language", 35, &ep.Language}, {"screen", 11, &ep.Screen},
	} {
		v, present := objectGet(raw, f.key)
		if !present {
			continue
		}
		s, isStr := v.(string)
		if !isStr {
			t.Child(f.key).Add(expectedType("string", v))
			ok = false
			continue
		}
		if utf8.RuneCountInString(s) > f.max {
			t.Child(f.key).Add(tooBigString(f.max))
			ok = false
			continue
		}
		*f.dst = s
	}

	return ep, ok
}

// validateBatch ports `z.array(anyObjectParam).max(500)`.
func ValidateBatch(raw any) (*ErrTree, []map[string]any) {
	root := NewErrTree()
	arr, isArr := raw.([]any)
	if !isArr {
		root.Add(expectedType("array", raw))
		return root.Prune(), nil
	}
	if len(arr) > 500 {
		root.Add("Too big: expected array to have <=500 items")
		return root.Prune(), nil
	}
	out := make([]map[string]any, 0, len(arr))
	for i, item := range arr {
		m, isObj := item.(map[string]any)
		if !isObj {
			root.Child("items").Child(fmt.Sprint(i)).Add(
				"Invalid input: expected record, received " + jsTypeName(item))
			continue
		}
		out = append(out, m)
	}
	if !root.Empty() {
		return root.Prune(), nil
	}
	return nil, out
}

func contains(list []string, v string) bool {
	for _, s := range list {
		if s == v {
			return true
		}
	}
	return false
}
