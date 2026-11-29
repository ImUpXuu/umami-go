package ingest

import (
	"encoding/json"
	"os"
	"testing"
)

type uaEntry struct {
	Label            string            `json:"label"`
	UserAgent        string            `json:"userAgent"`
	Isbot            bool              `json:"isbot"`
	Browser          *string           `json:"browser"`
	OS               *string           `json:"os"`
	Device           string            `json:"device"`
	DeviceWithScreen map[string]string `json:"deviceWithScreen"`
}

// TestUACorpus pins isbot, browserName, detectOS and getDevice against values
// produced by the real packages (scripts/gen-ua-corpus.mjs).
func TestUACorpus(t *testing.T) {
	raw, err := os.ReadFile("testdata/ua_corpus.json")
	if err != nil {
		t.Fatalf("read corpus: %v", err)
	}
	var corpus struct {
		Entries []uaEntry `json:"entries"`
	}
	if err := json.Unmarshal(raw, &corpus); err != nil {
		t.Fatalf("parse corpus: %v", err)
	}
	if len(corpus.Entries) == 0 {
		t.Fatal("empty corpus")
	}
	for _, e := range corpus.Entries {
		if got := IsBot(e.UserAgent); got != e.Isbot {
			t.Errorf("%s: IsBot = %v, want %v", e.Label, got, e.Isbot)
		}
		wantBrowser := ""
		if e.Browser != nil {
			wantBrowser = *e.Browser
		}
		if got := BrowserName(e.UserAgent); got != wantBrowser {
			t.Errorf("%s: BrowserName = %q, want %q", e.Label, got, wantBrowser)
		}
		wantOS := ""
		if e.OS != nil {
			wantOS = *e.OS
		}
		if got := DetectOS(e.UserAgent); got != wantOS {
			t.Errorf("%s: DetectOS = %q, want %q", e.Label, got, wantOS)
		}
		for screen, wantDevice := range e.DeviceWithScreen {
			if got := GetDevice(e.UserAgent, screen); got != wantDevice {
				t.Errorf("%s: GetDevice(%q) = %q, want %q", e.Label, screen, got, wantDevice)
			}
		}
	}
}
