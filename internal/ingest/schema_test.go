package ingest

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// validationCase is one captured reference response: request body plus the exact
// treeified error the reference server answered with.
type validationCase struct {
	Name   string          `json:"name"`
	Body   json.RawMessage `json:"body"`
	Status int             `json:"status"`
	Error  json.RawMessage `json:"error"`
}

// TestValidationCorpus replays the probe matrix recorded from the reference
// server (scripts/gen-validation-corpus.mjs) so schema drift is caught without
// booting both stacks.
func TestValidationCorpus(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "validation_corpus.json"))
	if err != nil {
		t.Skipf("no corpus: %v", err)
	}
	var cases []validationCase
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatalf("parse corpus: %v", err)
	}
	for _, c := range cases {
		var body any
		if err := json.Unmarshal(c.Body, &body); err != nil {
			t.Fatalf("%s: body: %v", c.Name, err)
		}
		_, tree := ValidateCollection(body)
		if c.Status == 200 {
			if tree != nil {
				t.Errorf("%s: unexpected validation error: %+v", c.Name, tree)
			}
			continue
		}
		if tree == nil {
			t.Errorf("%s: expected a validation error, got none", c.Name)
			continue
		}
		// Compare only the treeified part of the envelope; message/code/status are
		// asserted by the HTTP layer's own tests.
		var want map[string]any
		if err := json.Unmarshal(c.Error, &want); err != nil {
			t.Fatalf("%s: error payload: %v", c.Name, err)
		}
		wantTree := map[string]any{"errors": want["errors"]}
		if props, ok := want["properties"]; ok {
			wantTree["properties"] = props
		}
		gotJSON, _ := json.Marshal(tree.Prune())
		var have map[string]any
		_ = json.Unmarshal(gotJSON, &have)
		if !jsonEqual(wantTree, have) {
			t.Errorf("%s: mismatch\n  want %s\n  have %s", c.Name,
				mustJSON(wantTree), gotJSON)
		}
	}
}

func mustJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}

func jsonEqual(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}
