package ingest

import "testing"

// TestURLParsing pins the WHATWG acceptance rules that urlOrPathParam (and the
// event path) depend on. The expectations were captured from Node's URL
// constructor.
func TestURLParsing(t *testing.T) {
	valid := []string{
		"/a", "a/b?c#d", "//x", "%zz", "ht tp://x", " http://x",
		"javascript:alert(1)", "mailto:x@y", "file:///tmp/x", "http://ü.test/",
		"http://[::1]:80/x", "https://ok.test/p?q=1#f", "http://a..b/",
	}
	invalid := []string{
		"http://[bad", "https://", "http://", "http://a b.com/",
		"http://a:99999/", "http://a:abc/", "http://x y/", "http://::1/",
	}
	for _, s := range valid {
		if !IsURLOrPath(s) {
			t.Errorf("IsURLOrPath(%q) = false, want true", s)
		}
	}
	for _, s := range invalid {
		if IsURLOrPath(s) {
			t.Errorf("IsURLOrPath(%q) = true, want false", s)
		}
	}
}

func TestParseURLComponents(t *testing.T) {
	cases := []struct {
		in    string
		base  string
		check func(urlParts) bool
	}{
		{"/a?utm_source=n#frag", "https://localhost", func(u urlParts) bool {
			return u.Path == "/a" && u.Query == "utm_source=n" && u.Fragment == "frag" && u.Host == "localhost"
		}},
		{"http://x.test/p?q=1", "", func(u urlParts) bool {
			return u.Scheme == "http" && u.Host == "x.test" && u.Path == "/p" && u.Query == "q=1"
		}},
		{"HTTPS://X.Test./A", "", func(u urlParts) bool {
			// scheme and host lower-cased, trailing dot dropped, path preserved
			return u.Scheme == "https" && u.Host == "x.test" && u.Path == "/A"
		}},
		{"https://x.test:8443/a", "", func(u urlParts) bool {
			return u.Host == "x.test" && u.Port == "8443"
		}},
		{"a/b", "https://localhost/dir/page", func(u urlParts) bool {
			return u.Path == "/dir/a/b"
		}},
		{"../c", "https://localhost/dir/page", func(u urlParts) bool {
			return u.Path == "/c"
		}},
	}
	for _, c := range cases {
		u, ok := parseURL(c.in, c.base)
		if !ok {
			t.Errorf("parseURL(%q, %q) failed", c.in, c.base)
			continue
		}
		if !c.check(u) {
			t.Errorf("parseURL(%q, %q) = %+v", c.in, c.base, u)
		}
	}
}

func TestRemoveTrailingSlash(t *testing.T) {
	cases := map[string]string{
		"/a/":    "/a",
		"/a/#f":  "/a#f",
		"/":      "/",
		"/a/b/":  "/a/b",
		"/a/b//": "/a/b/",
	}
	for in, want := range cases {
		if got := removeTrailingSlash(in); got != want {
			t.Errorf("removeTrailingSlash(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestDecodeSemantics(t *testing.T) {
	// decodeURI leaves reserved characters encoded and keeps malformed input.
	if got, ok := decodeURI("a%20b%2Fc"); !ok || got != "a b%2Fc" {
		t.Errorf("decodeURI = %q ok=%v", got, ok)
	}
	if _, ok := decodeURI("%zz"); ok {
		t.Error("decodeURI should fail on a malformed escape")
	}
	// decodeURIComponent decodes reserved characters too.
	if got, ok := percentDecodeStrict("a%20b%2Fc"); !ok || got != "a b/c" {
		t.Errorf("decodeURIComponent = %q ok=%v", got, ok)
	}
	// URLSearchParams form decoding: '+' is a space, bad escapes stay literal.
	if got := percentDecode("a+b%zz"); got != "a b%zz" {
		t.Errorf("form decode = %q", got)
	}
}

// TestIsbotLookarounds pins the six isbot patterns that need lookaround and
// therefore live outside the RE2 alternation. The expectations below were
// produced by isbot 5.2.2 itself; note that a UA can be a bot through some
// *other* pattern, so several "near miss" strings are still bots.
func TestIsbotLookarounds(t *testing.T) {
	// negative lookarounds that do not fire -> the plain (RE2) patterns decide
	notBots := []string{"", "java;", "Mozilla/5.0 Chrome/120 Channel/1.0"}
	for _, ua := range notBots {
		if IsBot(ua) {
			t.Errorf("IsBot(%q) = true, want false", ua)
		}
	}
	bots := []string{
		"curl/8.4.0", "Googlebot/2.1", "python-requests/2.31.0", "hello bots_",
		"xscan", "xhttp", "java", "cuscanner",
		// still bots, but via other patterns in the list:
		"newssapphire is fine but news not", "libhttp-client", "camscan", "cu bot",
	}
	for _, ua := range bots {
		if !IsBot(ua) {
			t.Errorf("IsBot(%q) = false, want true", ua)
		}
	}
}
