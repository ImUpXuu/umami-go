// Package httpx holds the wire-format helpers that must match the reference
// implementation byte for byte: JSON encoding rules, the error envelope and
// timestamp formatting.
package httpx

import (
	"bytes"
	"encoding/json"
	"net/http"
	"time"
)

// ISO formats a timestamp exactly like JavaScript's Date#toISOString():
// UTC, millisecond precision, literal Z. Times without sub-millisecond
// components still print ".000".
func ISO(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05.000Z")
}

// ISOOrNil formats a nullable timestamp.
func ISOOrNil(t *time.Time) any {
	if t == nil {
		return nil
	}
	return ISO(*t)
}

// WriteJSON writes v as JSON with HTML escaping disabled, which is what
// Response.json() does in the reference (`<`, `>`, `&` stay literal).
func WriteJSON(w http.ResponseWriter, status int, v any) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":{"message":"Server error","code":"server-error","status":500}}`))
		return
	}
	body := bytes.TrimRight(buf.Bytes(), "\n")
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

// ErrorBody is the `{error:{...}}` envelope. Extra fields (e.g. zod's
// `errors`/`properties`, or `lockedUntil`) are merged into the same object,
// and the defaults come first so an override replaces them.
type ErrorBody map[string]any

func envelope(w http.ResponseWriter, status int, defMessage, defCode string, extra ErrorBody) {
	body := ErrorBody{
		"message": defMessage,
		"code":    defCode,
		"status":  status,
	}
	for k, v := range extra {
		body[k] = v
	}
	WriteJSON(w, status, map[string]any{"error": body})
}

func BadRequest(w http.ResponseWriter, extra ErrorBody) {
	envelope(w, http.StatusBadRequest, "Bad request", "bad-request", extra)
}

func Unauthorized(w http.ResponseWriter, extra ErrorBody) {
	envelope(w, http.StatusUnauthorized, "Unauthorized", "unauthorized", extra)
}

func Forbidden(w http.ResponseWriter, extra ErrorBody) {
	envelope(w, http.StatusForbidden, "Forbidden", "forbidden", extra)
}

func NotFound(w http.ResponseWriter, extra ErrorBody) {
	envelope(w, http.StatusNotFound, "Not found", "not-found", extra)
}

func PayloadTooLarge(w http.ResponseWriter, extra ErrorBody) {
	envelope(w, http.StatusRequestEntityTooLarge, "Payload too large", "payload-too-large", extra)
}

func ServiceUnavailable(w http.ResponseWriter, extra ErrorBody) {
	envelope(w, http.StatusServiceUnavailable, "Service unavailable", "service-unavailable", extra)
}

// ServerError mirrors src/lib/response.ts: the message is echoed only when a
// string is passed, otherwise it is the literal "Server error".
func ServerError(w http.ResponseWriter, message string) {
	if message == "" {
		message = "Server error"
	}
	WriteJSON(w, http.StatusInternalServerError, map[string]any{
		"error": ErrorBody{"message": message, "code": "server-error", "status": 500},
	})
}

func OK(w http.ResponseWriter) {
	WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}
