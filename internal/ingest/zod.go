package ingest

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strings"
)

// ErrTree is zod's treeified error (`z.treeifyError`): a node always has an
// `errors` array and, for objects, a `properties` map. The reference answers 400
// with this tree nested under `error`, so the shape (including empty `errors`
// arrays on intermediate nodes) is part of the wire contract.
type ErrTree struct {
	Errors     []string            `json:"errors"`
	Properties map[string]*ErrTree `json:"properties,omitempty"`
	// Items holds per-element errors for array schemas; zod nests them as
	// `properties.<field>.items: [ {errors: [...], properties?: {...}} ]`.
	Items []*ErrTree `json:"items,omitempty"`
}

func NewErrTree() *ErrTree { return &ErrTree{Errors: []string{}} }

// Add appends a message at the current node.
func (t *ErrTree) Add(msg string) { t.Errors = append(t.Errors, msg) }

// Child returns (creating if needed) the property node for key.
func (t *ErrTree) Child(key string) *ErrTree {
	if t.Properties == nil {
		t.Properties = map[string]*ErrTree{}
	}
	c := t.Properties[key]
	if c == nil {
		c = NewErrTree()
		t.Properties[key] = c
	}
	return c
}

// Empty reports whether the node and all descendants carry no messages.
func (t *ErrTree) Empty() bool {
	if len(t.Errors) > 0 {
		return false
	}
	for _, item := range t.Items {
		if !item.Empty() {
			return false
		}
	}
	for _, c := range t.Properties {
		if !c.Empty() {
			return false
		}
	}
	return true
}

// Prune drops property nodes that carry no messages, which is what zod does
// implicitly: it only treeifies fields that failed.
func (t *ErrTree) Prune() *ErrTree {
	if len(t.Items) > 0 {
		kept := make([]*ErrTree, 0, len(t.Items))
		for _, item := range t.Items {
			kept = append(kept, item.Prune())
		}
		t.Items = kept
	}
	if len(t.Properties) == 0 {
		return t
	}
	out := map[string]*ErrTree{}
	for k, c := range t.Properties {
		if !c.Empty() {
			out[k] = c.Prune()
		}
	}
	if len(out) == 0 {
		t.Properties = nil
		return t
	}
	t.Properties = out
	return t
}

// MarshalJSON keeps `errors` first and omits `properties` when empty, matching
// zod's key order.
func (t *ErrTree) MarshalJSON() ([]byte, error) {
	switch {
	case len(t.Properties) > 0 && len(t.Items) > 0:
		return json.Marshal(struct {
			Errors     []string            `json:"errors"`
			Properties map[string]*ErrTree `json:"properties"`
			Items      []*ErrTree          `json:"items"`
		}{errorsOf(t), t.Properties, t.Items})
	case len(t.Properties) > 0:
		return json.Marshal(struct {
			Errors     []string            `json:"errors"`
			Properties map[string]*ErrTree `json:"properties"`
		}{errorsOf(t), t.Properties})
	case len(t.Items) > 0:
		return json.Marshal(struct {
			Errors []string   `json:"errors"`
			Items  []*ErrTree `json:"items"`
		}{errorsOf(t), t.Items})
	}
	return json.Marshal(struct {
		Errors []string `json:"errors"`
	}{errorsOf(t)})
}

func errorsOf(t *ErrTree) []string {
	if t.Errors == nil {
		return []string{}
	}
	return t.Errors
}

// ---- zod value helpers -----------------------------------------------------

// jsTypeName renders a Go value with the name zod prints in "received X".
func jsTypeName(v any) string {
	switch t := v.(type) {
	case nil:
		return "null"
	case string:
		return "string"
	case float64, int, int64:
		return "number"
	case bool:
		return "boolean"
	case []any:
		return "array"
	case map[string]any:
		return "object"
	default:
		return fmt.Sprintf("%T", t)
	}
}

// isAbsent reports a key that is not present at all (zod "undefined").
func objectGet(m map[string]any, key string) (any, bool) {
	v, ok := m[key]
	return v, ok
}

// zigzag: zod messages ------------------------------------------------------

// expectedType renders "Invalid input: expected <want>, received <type>". A
// present `null` reports "received null"; callers that mean a missing key use
// expectedUndefined.
func expectedType(want string, got any) string {
	return fmt.Sprintf("Invalid input: expected %s, received %s", want, jsTypeName(got))
}

func expectedUndefined(want string) string {
	return fmt.Sprintf("Invalid input: expected %s, received undefined", want)
}

// zodUUIDRe is zod 4's z.uuid(): any version 1-8, RFC 4122 variant, or the nil
// UUID (version/variant nibbles are not special-cased for it).
var zodUUIDRe = regexp.MustCompile(
	`^([0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[1-8][0-9a-fA-F]{3}-[89abAB][0-9a-fA-F]{3}-[0-9a-fA-F]{12}|00000000-0000-0000-0000-000000000000)$`)

// IsZodUUID reports whether s passes z.uuid().
func IsZodUUID(s string) bool { return zodUUIDRe.MatchString(s) }

// jsNumber coerces like z.coerce.number() (`Number(value)` in JS).
func jsNumber(v any) (float64, bool) {
	switch t := v.(type) {
	case float64:
		return t, true
	case int:
		return float64(t), true
	case int64:
		return float64(t), true
	case bool:
		if t {
			return 1, true
		}
		return 0, true
	case nil:
		return 0, true // Number(null) === 0
	case string:
		s := strings.TrimSpace(t)
		if s == "" {
			return 0, true // Number('') === 0
		}
		var f float64
		if err := json.Unmarshal([]byte(s), &f); err == nil {
			return f, true
		}
		// Number() also accepts hex/Infinity forms; zod's error prints NaN for the rest.
		if strings.EqualFold(s, "Infinity") || strings.EqualFold(s, "+Infinity") {
			return math.Inf(1), true
		}
		if strings.EqualFold(s, "-Infinity") {
			return math.Inf(-1), true
		}
		return math.NaN(), false
	case []any:
		if len(t) == 0 {
			return 0, true
		}
		if len(t) == 1 {
			return jsNumber(t[0])
		}
		return math.NaN(), false
	case map[string]any:
		return math.NaN(), false
	}
	return math.NaN(), false
}

// formatZodNumber prints a number the way zod echoes it inside messages (only
// NaN ever shows up in the messages we reproduce).
func formatZodNumber(f float64) string {
	if math.IsNaN(f) {
		return "NaN"
	}
	if f == math.Trunc(f) && math.Abs(f) < 1e21 {
		return fmt.Sprintf("%d", int64(f))
	}
	return fmt.Sprintf("%v", f)
}

// stringField validates z.string() (not coerced, not trimmed).
func stringField(parent *ErrTree, key string, raw map[string]any, required bool) (string, bool) {
	v, present := objectGet(raw, key)
	if !present {
		if required {
			parent.Child(key).Add(expectedUndefined("string"))
			return "", false
		}
		return "", false
	}
	s, ok := v.(string)
	if !ok {
		parent.Child(key).Add(expectedType("string", v))
		return "", false
	}
	return s, true
}

func tooSmallString(n int) string {
	return fmt.Sprintf("Too small: expected string to have >=%d characters", n)
}

func tooBigString(n int) string {
	return fmt.Sprintf("Too big: expected string to have <=%d characters", n)
}
