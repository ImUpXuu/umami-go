package ingest

import (
	"net/http"
	"testing"
)

func headerOf(pairs ...string) http.Header {
	h := http.Header{}
	for i := 0; i+1 < len(pairs); i += 2 {
		h.Set(pairs[i], pairs[i+1])
	}
	return h
}

// TestIPHeaderPriority pins IP_ADDRESS_HEADERS order (src/lib/ip.ts:3-17): the
// first present header wins, and x-forwarded-for contributes its leftmost hop.
func TestIPHeaderPriority(t *testing.T) {
	cases := []struct {
		name   string
		header http.Header
		want   string
	}{
		{"true-client-ip wins", headerOf(
			"true-client-ip", "203.0.113.1", "cf-connecting-ip", "203.0.113.2",
			"x-real-ip", "203.0.113.3"), "203.0.113.1"},
		{"cf over x-real-ip", headerOf(
			"cf-connecting-ip", "203.0.113.2", "x-real-ip", "203.0.113.3"), "203.0.113.2"},
		{"fastly over netlify", headerOf(
			"fastly-client-ip", "203.0.113.4", "x-nf-client-connection-ip", "203.0.113.5"),
			"203.0.113.4"},
		{"x-real-ip before xff", headerOf(
			"x-real-ip", "203.0.113.6", "x-forwarded-for", "203.0.113.7, 10.0.0.1"),
			"203.0.113.6"},
		{"xff leftmost", headerOf("x-forwarded-for", "203.0.113.8, 10.0.0.1, 10.0.0.2"),
			"203.0.113.8"},
		{"forwarded for=", headerOf("forwarded",
			`for=203.0.113.9;proto=https, for="[2001:db8::1]:4711"`), "203.0.113.9"},
		{"x-client-ip", headerOf("x-client-ip", "203.0.113.10"), "203.0.113.10"},
		{"ipv4-mapped v6 collapses", headerOf("x-real-ip", "::ffff:203.0.113.11"),
			"203.0.113.11"},
		{"port stripped", headerOf("x-real-ip", "203.0.113.12:1234"), "203.0.113.12"},
		{"brackets stripped", headerOf("x-real-ip", "[2001:db8::2]:443"), "2001:db8::2"},
		{"socket peer fallback", http.Header{}, "::1"},
		{"nothing", http.Header{}, ""},
	}
	for _, c := range cases {
		cfg := IPConfig{}
		if c.name == "socket peer fallback" {
			cfg.RemoteAddr = "[::1]:5000"
		}
		if got := GetIPAddress(c.header, cfg); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

// TestTrustedProxies pins the TRUSTED_PROXIES walk (src/lib/ip.ts:120-140): with
// a trusted range configured, hops right of it are skipped.
func TestTrustedProxies(t *testing.T) {
	h := headerOf("x-forwarded-for", "198.51.100.1, 10.0.0.5, 10.0.0.6")
	if got := GetIPAddress(h, IPConfig{}); got != "198.51.100.1" {
		t.Errorf("no proxies: got %q", got)
	}
	if got := GetIPAddress(h, IPConfig{TrustedProxies: "private"}); got != "198.51.100.1" {
		t.Errorf("all-private chain: got %q", got)
	}
	// A spoofed leftmost hop: only the trusted right-hand hops are skipped.
	h2 := headerOf("x-forwarded-for", "203.0.113.99, 198.51.100.7")
	if got := GetIPAddress(h2, IPConfig{TrustedProxies: "10.0.0.0/8"}); got != "198.51.100.7" {
		t.Errorf("trusted 10/8: got %q", got)
	}
}

// TestCLIENTIPHeader: CLIENT_IP_HEADER takes precedence over the built-in list.
func TestCLIENTIPHeader(t *testing.T) {
	h := headerOf("x-my-ip", "198.51.100.20", "x-real-ip", "203.0.113.30")
	if got := GetIPAddress(h, IPConfig{ClientIPHeader: "X-My-IP"}); got != "198.51.100.20" {
		t.Errorf("client ip header: got %q", got)
	}
}

// TestHasBlockedIP pins IGNORE_IP semantics (exact match and CIDR).
func TestHasBlockedIP(t *testing.T) {
	cases := []struct {
		ip, list string
		want     bool
	}{
		{"1.2.3.4", "1.2.3.4,5.6.7.8", true},
		{"1.2.3.5", "1.2.3.4,5.6.7.8", false},
		{"10.1.2.3", "10.0.0.0/8", true},
		{"11.1.2.3", "10.0.0.0/8", false},
		{"", "10.0.0.0/8", false},
		{"1.2.3.4", "", false},
	}
	for _, c := range cases {
		if got := HasBlockedIP(c.ip, c.list); got != c.want {
			t.Errorf("HasBlockedIP(%q, %q) = %v, want %v", c.ip, c.list, got, c.want)
		}
	}
}

// TestDetectLocation pins the no-geo-database behaviour: local IPs are silent,
// provider headers are honoured, and a public IP with no database fails (which
// the handler turns into the reference's 500).
func TestDetectLocation(t *testing.T) {
	cfg := DetectConfig{}
	if loc, ok := DetectLocation("10.0.0.1", headerOf(), cfg); !ok || loc.Country != "" {
		t.Errorf("private ip: %+v ok=%v", loc, ok)
	}
	if loc, ok := DetectLocation("127.0.0.1", headerOf(), cfg); !ok || loc.Country != "" {
		t.Errorf("loopback: %+v ok=%v", loc, ok)
	}
	if _, ok := DetectLocation("8.8.8.8", headerOf(), cfg); ok {
		t.Error("public ip without a database should fail")
	}
	h := headerOf("cf-ipcountry", "DE", "cf-region-code", "BE", "cf-ipcity", "Berlin")
	loc, ok := DetectLocation("8.8.8.8", h, cfg)
	if !ok || loc.Country != "DE" || loc.Region != "DE-BE" || loc.City != "Berlin" {
		t.Errorf("provider headers: %+v ok=%v", loc, ok)
	}
	// SKIP_LOCATION_HEADERS disables the header path.
	if _, ok := DetectLocation("8.8.8.8", h, DetectConfig{SkipLocationHeaders: true}); ok {
		t.Error("skip-header mode should not locate without a database")
	}
}

// TestScrubErrorText pins src/tracker/error-utils.ts redaction.
func TestScrubErrorText(t *testing.T) {
	cases := []struct{ in, want string }{
		{"see https://x.test/a?b=1 for details", "see https://x.test/a for details"},
		{"at fn (https://x.test/app.js:10:5)", "at fn (https://x.test/app.js:10:5)"},
		{"mail a@b.co now", "mail [email] now"},
		{"token=abc123 end", "token=[redacted] end"},
		{"eyJhbGciOi.eyJzdWIi.sig", "[token]"},
		{"nothing to do", "nothing to do"},
	}
	for _, c := range cases {
		if got := scrubErrorText(c.in, 2000); got != c.want {
			t.Errorf("scrubErrorText(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// TestErrorPagePath pins errorPagePath(): query and fragment dropped.
func TestErrorPagePath(t *testing.T) {
	cases := map[string]string{
		"https://x.test/checkout?step=2": "/checkout",
		"/cart":                          "/cart",
		"":                               "/",
		"not a url":                      "/",
	}
	for in, want := range cases {
		if got := errorPagePath(in); got != want {
			t.Errorf("errorPagePath(%q) = %q, want %q", in, got, want)
		}
	}
}
