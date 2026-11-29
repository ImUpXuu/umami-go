package ingest

import (
	"strings"
	"unicode/utf8"
)

// Percent-decoding primitives matching the JS builtins the reference uses:
//
//	decodeURI(s)              safeDecodeURI(urlPath)           (src/lib/url.ts)
//	decodeURIComponent(s)     safeDecodeURIComponent(title)
//	new URLSearchParams(q)    UTM / click-id lookups           (WHATWG form decoding)
//
// They differ in three ways that matter: decodeURI leaves the reserved set
// encoded, decodeURIComponent throws on a malformed sequence (the reference then
// keeps the raw string), and URLSearchParams never throws — it keeps invalid
// escapes and replaces truncated UTF-8 with U+FFFD, and turns '+' into a space.

// reservedByDecodeURI is the reserved set decodeURI does not touch.
const reservedByDecodeURI = ";/?:@&=+$,#"

// decodeURI decodes a URI without touching reserved characters. It returns
// ok=false where JS throws URIError (malformed escape or invalid UTF-8), and the
// caller keeps the original string.
func decodeURI(s string) (string, bool) {
	return decodePercent(s, true, true)
}

// percentDecodeStrict is decodeURIComponent: every escape is decoded, returns
// ok=false on malformed input.
func percentDecodeStrict(s string) (string, bool) {
	return decodePercent(s, false, true)
}

// percentDecode is URLSearchParams form decoding: '+' is a space, invalid escapes
// stay literal, and undecodable bytes become U+FFFD.
func percentDecode(s string) string {
	s = strings.ReplaceAll(s, "+", " ")
	var out strings.Builder
	out.Grow(len(s))
	for i := 0; i < len(s); {
		if s[i] != '%' || i+2 >= len(s) || !isHex(s[i+1]) || !isHex(s[i+2]) {
			out.WriteByte(s[i])
			i++
			continue
		}
		// Collect a run of escapes and decode it as UTF-8, replacing bad bytes.
		var raw []byte
		j := i
		for j+2 < len(s) && s[j] == '%' && isHex(s[j+1]) && isHex(s[j+2]) {
			raw = append(raw, hexByte(s[j+1], s[j+2]))
			j += 3
		}
		for len(raw) > 0 {
			r, size := utf8.DecodeRune(raw)
			if r == utf8.RuneError && size <= 1 {
				out.WriteRune('�')
				raw = raw[1:]
				continue
			}
			out.WriteRune(r)
			raw = raw[size:]
		}
		i = j
	}
	return out.String()
}

func decodePercent(s string, keepReserved, strict bool) (string, bool) {
	var out strings.Builder
	out.Grow(len(s))
	for i := 0; i < len(s); {
		if s[i] != '%' {
			out.WriteByte(s[i])
			i++
			continue
		}
		// Decode a whole run of escapes as UTF-8, like decodeURI does, so that a
		// multi-byte sequence split across escapes decodes to one rune.
		var raw []byte
		j := i
		for j+2 < len(s) && s[j] == '%' && isHex(s[j+1]) && isHex(s[j+2]) {
			raw = append(raw, hexByte(s[j+1], s[j+2]))
			j += 3
		}
		if len(raw) == 0 {
			return s, false // a lone '%' is a malformed escape
		}
		for len(raw) > 0 {
			r, size := utf8.DecodeRune(raw)
			if r == utf8.RuneError && size <= 1 {
				if strict {
					return s, false
				}
				out.WriteByte(raw[0])
				raw = raw[1:]
				continue
			}
			if keepReserved && r < 0x80 && strings.ContainsRune(reservedByDecodeURI, r) {
				// JS re-encodes reserved characters unchanged.
				out.WriteString(percentEncodeRune(r))
			} else {
				out.WriteRune(r)
			}
			raw = raw[size:]
		}
		i = j
	}
	return out.String(), true
}

func percentEncodeRune(r rune) string {
	const hexDigits = "0123456789ABCDEF"
	return string([]byte{'%', hexDigits[r>>4&0xF], hexDigits[r&0xF]})
}

func isHex(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}

func hexByte(a, b byte) byte {
	return hexVal(a)<<4 | hexVal(b)
}

func hexVal(c byte) byte {
	switch {
	case c >= '0' && c <= '9':
		return c - '0'
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10
	default:
		return c - 'A' + 10
	}
}

// DecodeURIComponentSafe mirrors the `try { decodeURIComponent(v) } catch { v }`
// pattern the reference uses for property names.
func DecodeURIComponentSafe(s string) (string, bool) {
	if !strings.Contains(s, "%") {
		return s, true
	}
	return percentDecodeStrict(s)
}
