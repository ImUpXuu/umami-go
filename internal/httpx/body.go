package httpx

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
)

// ReadJSONBody mirrors src/lib/request.ts getJsonBody(): a body that is absent or
// not valid JSON becomes nil, and the schema then reports the missing fields.
func ReadJSONBody(r *http.Request) map[string]any {
	if r.Body == nil {
		return nil
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 8<<20))
	if err != nil || len(strings.TrimSpace(string(raw))) == 0 {
		return nil
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil
	}
	if m, ok := v.(map[string]any); ok {
		return m
	}
	// A top-level array/string is not an object; the reference's zod object
	// schema rejects it, so pass it through as an empty object and let the
	// required-field errors surface.
	return map[string]any{"__nonObject": v}
}

// WriteValidation reports a zod-style treeified validation error.
func WriteValidation(w http.ResponseWriter, v *ValidationError) {
	if v == nil {
		// Defensive: a caller that reached this point without recording an issue
		// still owes the client a well-formed 400 instead of a panic.
		v = &ValidationError{Errors: []string{}}
	}
	extra := ErrorBody{"errors": v.Errors}
	if len(v.Properties) > 0 {
		extra["properties"] = v.Properties
	}
	BadRequest(w, extra)
}
