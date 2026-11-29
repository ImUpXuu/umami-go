package ingest

import (
	"testing"
	"time"

	"github.com/umami-go/umami/internal/auth"
)

// baseSalt must reproduce date-fns getSalt exactly. startOfMonth runs in the
// process zone and toUTCString() then renders that instant, so the expected
// text depends on TZ: UTC yields "Sun, 01 Nov 2026 00:00:00 GMT", Asia/Shanghai
// (UTC+8) yields "Sat, 31 Oct 2026 16:00:00 GMT".
func TestBaseSaltMonthlyMatchesReference(t *testing.T) {
	created := time.Date(2026, 11, 28, 1, 23, 55, 0, time.UTC)
	_, offset := created.In(time.Local).Zone()
	if offset == 0 {
		if got := baseSalt("", created); got != "86748d432a74e8d8b0c6c3c430303f0a25bd976d3f76a47cbbde45ce4ace324c894561d949e261be44c5b5e1f94c14d5c9af8c14ea21b85dc75381299ea28a4d" {
			t.Fatalf("unexpected monthly salt: %s", got)
		}
	}
	// The rendered text always trails the same instant shifted by the zone.
	want := utcString(time.Date(2026, 11, 1, 0, 0, 0, 0, time.Local))
	if got := baseSalt("", created); got != hashHexOf(want) {
		t.Fatalf("unexpected monthly salt: %s (from %q)", got, want)
	}
	if got := utcString(time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)); got != "Sun, 01 Nov 2026 00:00:00 GMT" {
		t.Fatalf("unexpected UTC string: %s", got)
	}
}

func TestResolveSessionIsDeterministic(t *testing.T) {
	SetSessionSecretHash("8674a1f9c40f97e0b6faa38fdcb4e0d2f0e2b1b0f3ae4fbfe3d2be0f1c4e4e2f")
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	a, av, _, _ := resolveSession("site", "10.0.0.1", "UA", "salt", "", now, nil, false, now)
	b, bv, _, _ := resolveSession("site", "10.0.0.1", "UA", "salt", "", now, nil, false, now)
	if a != b || av != bv {
		t.Fatalf("session resolution is not deterministic: %s/%s vs %s/%s", a, av, b, bv)
	}
	if a == "" || av == "" {
		t.Fatal("empty ids")
	}
	// A different distinct id must produce a different session (identity drift).
	c, _, _, _ := resolveSession("site", "10.0.0.1", "UA", "salt", "user-1", now, nil, false, now)
	if c == a {
		t.Fatal("distinct id did not change the session id")
	}
}

func TestTruncate(t *testing.T) {
	if got := truncate("abcdef", 3); got != "abc" {
		t.Fatalf("truncate: %s", got)
	}
	if got := truncate("日本語テスト", 3); got != "日本語" {
		t.Fatalf("rune truncate: %s", got)
	}
}

func hashHexOf(s string) string { return auth.HashHex(s) }
