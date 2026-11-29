package httpapi

import (
	"fmt"
	"math"

	"github.com/umami-go/umami/internal/httpx"
	"github.com/umami-go/umami/internal/ingest"
)

// validateReplayConfig ports replayConfigInputSchema
// (src/app/api/websites/request-schema.ts:5-15):
//
//	replayEnabled      boolean?
//	heatmapEnabled     boolean?
//	sampleRate         number min 0 max 1?
//	heatmapSampleRate  number min 0 max 1?
//	maskLevel          'strict' | 'moderate'?
//	maxDuration        number int positive?
//	blockSelector      string?
//
// Unknown keys are stripped by zod. Returns (validated config, tree) where tree
// is nil when the object is valid.
func validateReplayConfig(raw map[string]any) (map[string]any, *ingest.ErrTree) {
	node := ingest.NewErrTree()
	out := map[string]any{}

	boolean := func(key string) bool {
		v, present := raw[key]
		if !present {
			return true
		}
		b, ok := v.(bool)
		if !ok {
			node.Child(key).Add(fmt.Sprintf("Invalid input: expected boolean, received %s", jsonType(v)))
			return false
		}
		out[key] = b
		return true
	}

	rate := func(key string) bool {
		v, present := raw[key]
		if !present {
			return true
		}
		n, ok := v.(float64)
		if !ok {
			node.Child(key).Add(fmt.Sprintf("Invalid input: expected number, received %s", jsonType(v)))
			return false
		}
		if n < 0 {
			node.Child(key).Add("Too small: expected number to be >=0")
			return false
		}
		if n > 1 {
			node.Child(key).Add("Too big: expected number to be <=1")
			return false
		}
		out[key] = n
		return true
	}

	ok := boolean("replayEnabled")
	ok = boolean("heatmapEnabled") && ok
	ok = rate("sampleRate") && ok
	ok = rate("heatmapSampleRate") && ok

	if v, present := raw["maskLevel"]; present {
		s, isStr := v.(string)
		switch {
		case !isStr:
			node.Child("maskLevel").Add(
				fmt.Sprintf("Invalid input: expected string, received %s", jsonType(v)))
			ok = false
		case s != "strict" && s != "moderate":
			node.Child("maskLevel").Add(`Invalid option: expected one of "strict"|"moderate"`)
			ok = false
		default:
			out["maskLevel"] = s
		}
	}

	if v, present := raw["maxDuration"]; present {
		n, isNum := v.(float64)
		switch {
		case !isNum:
			node.Child("maxDuration").Add(
				fmt.Sprintf("Invalid input: expected number, received %s", jsonType(v)))
			ok = false
		case n != math.Trunc(n):
			node.Child("maxDuration").Add("Invalid input: expected int, received number")
			ok = false
		case n <= 0:
			node.Child("maxDuration").Add("Too small: expected number to be >0")
			ok = false
		default:
			out["maxDuration"] = n
		}
	}

	if v, present := raw["blockSelector"]; present {
		if s, isStr := v.(string); !isStr {
			node.Child("blockSelector").Add(
				fmt.Sprintf("Invalid input: expected string, received %s", jsonType(v)))
			ok = false
		} else {
			out["blockSelector"] = s
		}
	}

	if !ok || !node.Empty() {
		return nil, node.Prune()
	}
	return out, nil
}

// convertTree maps an ingest.ErrTree subtree onto httpx.FieldError, which is the
// shape WriteValidation serialises.
func convertTree(in map[string]*ingest.ErrTree) map[string]httpx.FieldError {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]httpx.FieldError, len(in))
	for k, v := range in {
		out[k] = httpx.FieldError{Errors: v.Errors, Properties: convertTree(v.Properties)}
	}
	return out
}

// jsonType mirrors the names zod prints in "received X".
func jsonType(v any) string {
	switch v.(type) {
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
	}
	return "unknown"
}
