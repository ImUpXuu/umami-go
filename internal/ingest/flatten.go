package ingest

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/umami-go/umami/internal/auth"
	"github.com/umami-go/umami/internal/queries"
)

// flattenData ports src/lib/data.ts flattenJSON + getStoredStringValue, which is
// how event/session data becomes one row per leaf key:
//
//   - plain objects recurse (arrays do not), joined with '.';
//   - values are classified as string/number/boolean/date/array;
//   - numbers are formatted with toFixed(4), booleans become "true"/"false",
//     dates become the ISO string, and arrays are JSON.stringify'd (dropped when
//     the serialised form exceeds 500 characters);
//   - every value is truncated to 500 characters.
//
// Go maps have no insertion order, so rows are emitted sorted by key. The
// reference streams them in JS object order; the table has no ordering
// guarantee either, and the differential harness compares rows as a set.
func flattenData(data map[string]any, websiteID, eventID string, createdAt time.Time) []queries.EventDataRow {
	type entry struct {
		key      string
		value    any
		dataType int
	}
	var flat []entry
	var walk func(prefix string, v any)
	walk = func(prefix string, v any) {
		m, ok := v.(map[string]any)
		if !ok {
			flat = append(flat, classifyLeaf(prefix, v))
			return
		}
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sortStrings(keys)
		for _, k := range keys {
			full := k
			if prefix != "" {
				full = prefix + "." + k
			}
			walk(full, m[k])
		}
	}

	keys := make([]string, 0, len(data))
	for k := range data {
		keys = append(keys, k)
	}
	sortStrings(keys)
	for _, k := range keys {
		walk(k, data[k])
	}

	rows := make([]queries.EventDataRow, 0, len(flat))
	for _, f := range flat {
		row := queries.EventDataRow{
			ID:             auth.RandomUUID(),
			WebsiteID:      websiteID,
			WebsiteEventID: eventID,
			DataKey:        truncate(f.key, LenDataKey),
			DataType:       f.dataType,
			CreatedAt:      createdAt,
		}
		switch f.dataType {
		case DataTypeNumber:
			n, _ := f.value.(float64)
			v := n
			row.NumberValue = &v
			s := jsToFixed(n, 4)
			row.StringValue = &s
		case DataTypeDate:
			s := f.value.(string)
			v := truncate(s, LenStringValue)
			row.StringValue = &v
			if t, ok := parseJSTime(s); ok {
				row.DateValue = &t
			}
		case DataTypeBoolean:
			s := "false"
			if b, _ := f.value.(bool); b {
				s = "true"
			}
			row.StringValue = &s
		case DataTypeArray:
			s := f.value.(string) // already JSON.stringify'd by classifyLeaf
			if len(s) > LenStringValue {
				row.StringValue = nil
			} else {
				v := s
				row.StringValue = &v
			}
		default:
			s := f.value.(string)
			v := truncate(s, LenStringValue)
			row.StringValue = &v
		}
		rows = append(rows, row)
	}
	return rows
}

// classifyLeaf is createKeyValue(): decide the data type and the processed value.
func classifyLeaf(key string, value any) struct {
	key      string
	value    any
	dataType int
} {
	out := struct {
		key      string
		value    any
		dataType int
	}{key: key}
	switch v := value.(type) {
	case nil:
		// typeof null === 'object', JSON.stringify(null) === 'null'; the reference
		// stores it as an array-typed row.
		out.dataType = DataTypeArray
		out.value = "null"
	case bool:
		out.dataType = DataTypeBoolean
		out.value = v
	case float64:
		out.dataType = DataTypeNumber
		out.value = v
	case []any:
		out.dataType = DataTypeArray
		b, _ := json.Marshal(v)
		out.value = string(b)
	case string:
		if isValidDateValue(v) {
			out.dataType = DataTypeDate
			out.value = v
		} else {
			out.dataType = DataTypeString
			out.value = v
		}
	default:
		// Objects that reach here are date-like objects in JS; JSON.parse in Go
		// never produces them, so fall back to a string row.
		out.dataType = DataTypeString
		out.value = fmt.Sprint(v)
	}
	return out
}

// isValidDateValue mirrors src/lib/data.ts: DATETIME_REGEX plus a parseable date.
func isValidDateValue(s string) bool {
	if !datetimeRe.MatchString(s) {
		return false
	}
	_, ok := parseJSTime(s)
	return ok
}

// jsToFixed mirrors Number#toFixed(digits), including its rounding (round half
// away from zero on the exact decimal expansion) and its large-number output.
func jsToFixed(n float64, digits int) string {
	if math.IsNaN(n) {
		return "NaN"
	}
	if math.IsInf(n, 1) {
		return "Infinity"
	}
	if math.IsInf(n, -1) {
		return "-Infinity"
	}
	if math.Abs(n) >= 1e21 {
		// toFixed falls back to toString for >= 1e21.
		return strconv.FormatFloat(n, 'g', -1, 64)
	}
	return strconv.FormatFloat(n, 'f', digits, 64)
}

func sortStrings(s []string) {
	// tiny insertion sort: the slices are short and this keeps the file free of
	// an extra import in a hot-ish path
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}

var _ = strings.TrimSpace
