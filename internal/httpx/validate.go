package httpx

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

// ValidationError collects field errors in a shape close enough to zod's
// treeifyError for the upstream assertions (they only check `error.status` and
// occasionally `error.code`), while keeping field-level messages readable.
type ValidationError struct {
	// Errors is the top-level array (zod always emits an empty one for object schemas).
	Errors []string
	// Properties maps a field to its own {errors:[...]} object.
	Properties map[string]FieldError
}

type FieldError struct {
	Errors     []string              `json:"errors"`
	Properties map[string]FieldError `json:"properties,omitempty"`
}

// Add records a field-level validation error.
func (e *ValidationError) Add(field, message string) {
	if e.Properties == nil {
		e.Properties = map[string]FieldError{}
	}
	fe := e.Properties[field]
	fe.Errors = append(fe.Errors, message)
	e.Properties[field] = fe
}

// SetFieldError installs a pre-built field node (used when a nested schema has
// already produced its own tree).
func (e *ValidationError) SetFieldError(field string, fe FieldError) {
	if e.Properties == nil {
		e.Properties = map[string]FieldError{}
	}
	e.Properties[field] = fe
}

// Params is the parsed query string or JSON body, with typed accessors that
// record validation errors on a shared ValidationError.
type Params struct {
	values map[string]any
	errs   *ValidationError
}

func NewParams(values map[string]any) *Params {
	if values == nil {
		values = map[string]any{}
	}
	return &Params{values: values, errs: &ValidationError{Errors: []string{}}}
}

func ParamsFromQuery(q url.Values) *Params {
	values := make(map[string]any, len(q))
	for k, v := range q {
		if len(v) > 0 {
			values[k] = v[len(v)-1] // URLSearchParams collapses duplicates to the last value
		}
	}
	return NewParams(values)
}

func ParamsFromJSON(body map[string]any) *Params { return NewParams(body) }

// SetFieldError installs a pre-built field node (used when a nested schema has
// already produced its own tree).
func (p *Params) SetFieldError(field string, fe FieldError) {
	p.errs.SetFieldError(field, fe)
}

// Err always returns the (mutable) error collector.
func (p *Params) Err() *ValidationError { return p.errs }

// ErrOrNil returns the collector only when a problem was recorded, which is what
// handlers check before writing a 400.
func (p *Params) ErrOrNil() *ValidationError {
	if len(p.errs.Properties) > 0 || len(p.errs.Errors) > 0 {
		return p.errs
	}
	return nil
}

func (p *Params) Has(key string) bool {
	v, ok := p.values[key]
	return ok && v != nil
}

// String returns a required string; missing values produce zod's message.
func (p *Params) String(key string) string {
	v, ok := p.values[key]
	if !ok || v == nil {
		p.errs.Add(key, "Invalid input: expected string, received undefined")
		return ""
	}
	switch t := v.(type) {
	case string:
		return t
	default:
		p.errs.Add(key, "Invalid input: expected string, received "+typeName(v))
		return ""
	}
}

func (p *Params) OptionalString(key string) (string, bool) {
	v, ok := p.values[key]
	if !ok || v == nil {
		return "", false
	}
	s, ok := v.(string)
	if !ok {
		p.errs.Add(key, "Invalid input: expected string, received "+typeName(v))
		return "", false
	}
	return s, true
}

// TrimmedString mirrors z.string().trim().
func (p *Params) TrimmedString(key string, minLen, maxLen int) (string, bool) {
	s, ok := p.OptionalString(key)
	if !ok {
		if !p.Has(key) {
			p.errs.Add(key, "Invalid input: expected string, received undefined")
		}
		return "", false
	}
	s = strings.TrimSpace(s)
	if minLen > 0 && len(s) < minLen {
		p.errs.Add(key, fmt.Sprintf("Too small: expected string to have >=%d characters", minLen))
		return "", false
	}
	if maxLen > 0 && len(s) > maxLen {
		p.errs.Add(key, fmt.Sprintf("Too big: expected string to have <=%d characters", maxLen))
		return "", false
	}
	return s, true
}

// Int coerces like z.coerce.number().int().
func (p *Params) Int(key string) (int64, bool) {
	v, ok := p.values[key]
	if !ok || v == nil {
		return 0, false
	}
	switch t := v.(type) {
	case float64:
		if t != float64(int64(t)) {
			p.errs.Add(key, "Invalid input: expected int, received number")
			return 0, false
		}
		return int64(t), true
	case int:
		return int64(t), true
	case int64:
		return t, true
	case string:
		n, err := strconv.ParseInt(t, 10, 64)
		if err != nil {
			f, ferr := strconv.ParseFloat(t, 64)
			if ferr != nil || f != float64(int64(f)) {
				p.errs.Add(key, "Invalid input: expected number, received nan")
				return 0, false
			}
			return int64(f), true
		}
		return n, true
	default:
		p.errs.Add(key, "Invalid input: expected number, received "+typeName(v))
		return 0, false
	}
}

func (p *Params) OptionalPositiveInt(key string, def int) int {
	n, ok := p.Int(key)
	if !ok {
		if p.Has(key) {
			return def
		}
		return def
	}
	if n <= 0 {
		p.errs.Add(key, "Too small: expected number to be >0")
		return def
	}
	return int(n)
}

// Bool mirrors z.enum(['true','false']) -> boolean used by sortingParams.
func (p *Params) OptionalSortBool(key string) (bool, bool) {
	s, ok := p.OptionalString(key)
	if !ok {
		return false, false
	}
	switch s {
	case "true":
		return true, true
	case "false":
		return false, true
	default:
		p.errs.Add(key, `Invalid option: expected one of "true"|"false"`)
		return false, false
	}
}

func (p *Params) Enum(key string, allowed ...string) (string, bool) {
	s, ok := p.OptionalString(key)
	if !ok {
		if p.Has(key) {
			return "", false
		}
		return "", false
	}
	for _, a := range allowed {
		if s == a {
			return s, true
		}
	}
	quoted := make([]string, len(allowed))
	for i, a := range allowed {
		quoted[i] = `"` + a + `"`
	}
	p.errs.Add(key, "Invalid option: expected one of "+strings.Join(quoted, "|"))
	return "", false
}

func (p *Params) Raw(key string) (any, bool) {
	v, ok := p.values[key]
	return v, ok
}

func (p *Params) StringSlice(key string) ([]string, bool) {
	v, ok := p.values[key]
	if !ok || v == nil {
		return nil, false
	}
	switch t := v.(type) {
	case []any:
		out := make([]string, 0, len(t))
		for _, e := range t {
			s, ok := e.(string)
			if !ok {
				p.errs.Add(key, "Invalid input: expected string")
				return nil, false
			}
			out = append(out, s)
		}
		return out, true
	case []string:
		return t, true
	}
	p.errs.Add(key, "Invalid input: expected array, received "+typeName(v))
	return nil, false
}

func (p *Params) Object(key string) (map[string]any, bool) {
	v, ok := p.values[key]
	if !ok || v == nil {
		return nil, false
	}
	m, ok := v.(map[string]any)
	if !ok {
		p.errs.Add(key, "Invalid input: expected object, received "+typeName(v))
		return nil, false
	}
	return m, true
}

func typeName(v any) string {
	switch v.(type) {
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
	}
	return "unknown"
}

// Present reports whether the key exists at all (even with an explicit null).
func (p *Params) Present(key string) bool {
	_, ok := p.values[key]
	return ok
}

// IsNull reports an explicit JSON null, which differs from "absent" for update
// endpoints (`shareId: null` clears the share, omitting it keeps it).
func (p *Params) IsNull(key string) bool {
	v, ok := p.values[key]
	return ok && v == nil
}

// All exposes the raw values map (iteration order is irrelevant for filter sets).
func (p *Params) All() map[string]any { return p.values }

// OptionalBool reads a JSON boolean field.
func (p *Params) OptionalBool(key string) (bool, bool) {
	v, ok := p.values[key]
	if !ok || v == nil {
		return false, false
	}
	b, ok := v.(bool)
	if !ok {
		p.errs.Add(key, "Invalid input: expected boolean, received "+typeName(v))
		return false, false
	}
	return b, true
}
