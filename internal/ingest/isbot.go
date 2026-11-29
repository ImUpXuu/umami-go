package ingest

import (
	"regexp"
	"strings"
)

// isbot ports the `isbot` package (5.2.2), which src/app/api/send/route.ts uses to
// drop bot traffic:
//
//	const pattern = new RegExp(patterns.join('|'), 'i')
//	isBot(ua) = ua is a non-empty string && pattern.test(ua)
//
// Six of the 207 patterns use lookahead/lookbehind, which RE2 cannot compile, so
// the combined regex is built from the remaining 201 and those six are evaluated
// by hand. The result is exactly the reference behaviour (verified against
// isbot itself through internal/ingest/testdata/ua_corpus.json).

// lookaround patterns, verbatim from patterns.json, in list order.
const (
	pNews   = "(?:^|[^g])news(?!sapphire)"
	pGoogle = "(?<! channel/|google/)google(?!(?:wv|app|/google| pixel))"
	pBots   = "(?<! cu)bots?(?:\\b|_)"
	pScan   = "(?<!cam)scan"
	pHTTP   = "(?<!lib)http"
	pJava   = "java(?!;)"
)

var (
	re2SafePattern *regexp.Regexp // patterns.join('|') minus the six above
	naivePattern   = regexp.MustCompile(`(?i)bot|crawl|http|lighthouse|scan|search|spider`)
)

func init() {
	safe := make([]string, 0, len(isbotPatterns))
	for _, p := range isbotPatterns {
		switch p {
		case pNews, pGoogle, pBots, pScan, pHTTP, pJava:
			continue
		}
		safe = append(safe, p)
	}
	// isbot falls back to the naive pattern when its combined regex fails to
	// compile; the RE2 build of the 201 safe patterns always compiles, but keep
	// the fallback so a future pattern list cannot panic at startup.
	re, err := regexp.Compile("(?i)" + strings.Join(safe, "|"))
	if err != nil {
		re = nil
	}
	re2SafePattern = re
}

// botCache memoises IsBot. The combined 201-alternative regex is expensive on a
// ~110-character UA and the same handful of UAs repeat for millions of events;
// the profile showed IsBot at ~34% of the send path. Pure function of the UA, so
// caching cannot change behaviour.
var botCache = newUAParseCache(4096)

// IsBot mirrors isBot(). The empty string is not a bot.
func IsBot(ua string) bool {
	if ua == "" {
		return false
	}
	return botCache.getBool(ua)
}

func isBotUncached(ua string) bool {
	if re2SafePattern == nil {
		return naivePattern.MatchString(ua)
	}
	if re2SafePattern.MatchString(ua) {
		return true
	}
	return matchLookarounds(strings.ToLower(ua))
}

// matchLookarounds evaluates the six lookaround patterns on a lower-cased UA.
// JS regexes run case-insensitively, so lower-casing preserves the semantics of
// every literal in them.
func matchLookarounds(s string) bool {
	// (?:^|[^g])news(?!sapphire)
	for i := 0; ; {
		j := strings.Index(s[i:], "news")
		if j < 0 {
			break
		}
		pos := i + j
		precededByG := pos > 0 && s[pos-1] == 'g'
		followedBySapphire := strings.HasPrefix(s[pos+4:], "sapphire")
		if !precededByG && !followedBySapphire {
			return true
		}
		i = pos + 4
	}

	// (?<! channel/|google/)google(?!(?:wv|app|/google| pixel))
	for i := 0; ; {
		j := strings.Index(s[i:], "google")
		if j < 0 {
			break
		}
		pos := i + j
		prefix := s[:pos]
		badPrefix := strings.HasSuffix(prefix, " channel/") || strings.HasSuffix(prefix, "google/")
		rest := s[pos+6:]
		badSuffix := strings.HasPrefix(rest, "wv") || strings.HasPrefix(rest, "app") ||
			strings.HasPrefix(rest, "/google") || strings.HasPrefix(rest, " pixel")
		if !badPrefix && !badSuffix {
			return true
		}
		i = pos + 6
	}

	// (?<! cu)bots?(?:\b|_)
	for i := 0; ; {
		j := strings.Index(s[i:], "bot")
		if j < 0 {
			break
		}
		pos := i + j
		if !strings.HasSuffix(s[:pos], " cu") {
			// "bot" optionally followed by "s", then a word boundary or "_".
			end := pos + 3
			if end < len(s) && s[end] == 's' {
				end++
			}
			if end == len(s) || s[end] == '_' || !isWordByte(s[end]) {
				return true
			}
			// \b can also fire between "bot" and a following word char when the
			// preceding char is a non-word char — it never can here, "t" is a
			// word char, so a following word char means no boundary.
		}
		i = pos + 3
	}

	// (?<!cam)scan
	for i := 0; ; {
		j := strings.Index(s[i:], "scan")
		if j < 0 {
			break
		}
		pos := i + j
		if !strings.HasSuffix(s[:pos], "cam") {
			return true
		}
		i = pos + 4
	}

	// (?<!lib)http
	for i := 0; ; {
		j := strings.Index(s[i:], "http")
		if j < 0 {
			break
		}
		pos := i + j
		if !strings.HasSuffix(s[:pos], "lib") {
			return true
		}
		i = pos + 4
	}

	// java(?!;)
	for i := 0; ; {
		j := strings.Index(s[i:], "java")
		if j < 0 {
			break
		}
		pos := i + j
		if !strings.HasPrefix(s[pos+4:], ";") {
			return true
		}
		i = pos + 4
	}

	return false
}

func isWordByte(c byte) bool {
	return c == '_' || (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}
