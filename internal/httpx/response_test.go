package httpx

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// The reference does not HTML-escape JSON, so <a>& must survive verbatim.
func TestWriteJSONDoesNotEscapeHTML(t *testing.T) {
	rec := httptest.NewRecorder()
	WriteJSON(rec, 200, map[string]any{"title": "<a>&\"q\""})
	if !strings.Contains(rec.Body.String(), "<a>&") {
		t.Fatalf("HTML escaped: %s", rec.Body.String())
	}
}

func TestISOFormat(t *testing.T) {
	ts := time.Date(2026, 11, 28, 1, 23, 55, 597123000, time.UTC)
	if got := ISO(ts); got != "2026-11-28T01:23:55.597Z" {
		t.Fatalf("unexpected ISO: %s", got)
	}
}

func TestErrorEnvelope(t *testing.T) {
	rec := httptest.NewRecorder()
	BadRequest(rec, ErrorBody{"message": "Website not found."})
	want := `{"error":{"code":"bad-request","message":"Website not found.","status":400}}`
	if strings.TrimSpace(rec.Body.String()) != want {
		t.Fatalf("unexpected envelope: %s", rec.Body.String())
	}
}

func TestValidationCollector(t *testing.T) {
	p := ParamsFromJSON(map[string]any{"name": ""})
	if p.ErrOrNil() != nil {
		t.Fatal("clean params reported an error")
	}
	p.TrimmedString("name", 1, 100)
	if p.ErrOrNil() == nil {
		t.Fatal("empty name accepted")
	}
}
