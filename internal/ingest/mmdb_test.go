package ingest

import (
	"os"
	"testing"
)

// The test uses the home-resident GeoLite2 copy when it exists; CI without the
// file simply skips rather than failing (the no-database path is covered by the
// DetectLocation tests).
func TestMMDBLookupMatchesMaxMindRecord(t *testing.T) {
	path := os.Getenv("GEOLITE_DB_PATH")
	if path == "" {
		path = os.Getenv("HOME") + "/workspace/tools/geo/GeoLite2-City.mmdb"
	}
	if _, err := os.Stat(path); err != nil {
		t.Skipf("no GeoLite2 database at %s", path)
	}
	r := NewMMDBReader(path)
	defer r.Close()

	// 8.8.8.8 is a US anycast address: country only, no city/region.
	loc, found, err := r.Lookup("8.8.8.8")
	if err != nil || !found {
		t.Fatalf("lookup 8.8.8.8: found=%v err=%v", found, err)
	}
	if loc.Country != "US" {
		t.Fatalf("expected US, got %q", loc.Country)
	}
	// 81.2.69.142 is MaxMind's own documentation example (GB / Chester).
	loc, found, err = r.Lookup("81.2.69.142")
	if err != nil || !found || loc.Country != "GB" || loc.City != "Chester" {
		t.Fatalf("lookup 81.2.69.142: %+v found=%v err=%v", loc, found, err)
	}
	if loc.Region != "GB-ENG" {
		t.Fatalf("expected GB-ENG region, got %q", loc.Region)
	}

	// A private address is never looked up (DetectLocation short-circuits), and
	// an unknown address yields no record rather than an error.
	if _, found, _ := r.Lookup("10.0.0.1"); found {
		t.Fatal("private address unexpectedly resolved")
	}
}
