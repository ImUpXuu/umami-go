package ingest

import (
	"regexp"
	"strconv"
	"strings"
)

// This file ports the three user-agent dependencies of src/lib/detect.ts:
//
//	browserName(ua) and detectOS(ua)   -> from the `detect-browser` package
//	UAParser(ua).device.type           -> from `ua-parser-js`
//	getDevice(ua, screen)              -> src/lib/detect.ts
//
// Only the fields umami reads are reproduced: the browser name, the OS name and
// the device *type*. The rule tables are copied verbatim and in order (order is
// what decides), rewritten only where JS uses lookaround, which RE2 cannot
// express: those rules keep the plain pattern and add an explicit guard — given
// the match offsets — that tests the same condition. internal/ingest/ua_test.go
// pins the result against testdata/ua_corpus.json generated from the real
// packages.

// loc is a match location: start/end offsets of the whole match in the UA.
type loc struct{ start, end int }

// rule is one table entry: a pattern and an optional guard.
type rule struct {
	name  string
	re    *regexp.Regexp
	guard func(ua string, m loc) bool
}

func mustRule(name, pattern string, guard ...func(string, loc) bool) rule {
	r := rule{name: name, re: regexp.MustCompile(pattern)}
	if len(guard) > 0 {
		r.guard = guard[0]
	}
	return r
}

// match reports whether the rule fires and where.
func (r rule) match(ua string) (loc, bool) {
	if r.guard == nil {
		m := r.re.FindStringIndex(ua)
		if m == nil {
			return loc{}, false
		}
		return loc{m[0], m[1]}, true
	}
	for _, m := range r.re.FindAllStringIndex(ua, -1) {
		if r.guard(ua, loc{m[0], m[1]}) {
			return loc{m[0], m[1]}, true
		}
	}
	return loc{}, false
}

// hasFoldPrefix is a case-insensitive strings.HasPrefix.
func hasFoldPrefix(s, prefix string) bool {
	if len(s) < len(prefix) {
		return false
	}
	return strings.EqualFold(s[:len(prefix)], prefix)
}

// noOPRFromStart is the guard for `(?!Chrom.*OPR)`: the lookahead is anchored at
// the match start and scans forward, so any "OPR" later in the UA disqualifies
// the rule.
func noOPRFromStart(ua string, m loc) bool {
	return !strings.Contains(strings.ToLower(ua[m.start:]), "opr")
}

// browserRules is detect-browser's userAgentRules, in order; the first match wins.
var browserRules = []rule{
	mustRule("aol", `AOLShield/([0-9\._]+)`),
	mustRule("edge", `Edge/([0-9\._]+)`),
	mustRule("edge-ios", `EdgiOS/([0-9\._]+)`),
	mustRule("yandexbrowser", `YaBrowser/([0-9\._]+)`),
	mustRule("kakaotalk", `KAKAOTALK\s([0-9\.]+)`),
	mustRule("samsung", `SamsungBrowser/([0-9\.]+)`),
	mustRule("silk", `\bSilk/([0-9._-]+)\b`),
	mustRule("miui", `MiuiBrowser/([0-9\.]+)$`),
	mustRule("beaker", `BeakerBrowser/([0-9\.]+)`),
	mustRule("edge-chromium", `EdgA?/([0-9\.]+)`),
	// (?!Chrom.*OPR)wv\).*Chrom... : a Chrome WebView that is not Opera.
	mustRule("chromium-webview", `wv\).*Chrom(?:e|ium)/([0-9\.]+)(:?\s|$)`, noOPRFromStart),
	// (?!Chrom.*OPR)Chrom... : plain Chrome, but not Opera's Chromium string.
	mustRule("chrome", `Chrom(?:e|ium)/([0-9\.]+)(:?\s|$)`, noOPRFromStart),
	mustRule("phantomjs", `PhantomJS/([0-9\.]+)(:?\s|$)`),
	mustRule("crios", `CriOS/([0-9\.]+)(:?\s|$)`),
	mustRule("firefox", `Firefox/([0-9\.]+)(?:\s|$)`),
	mustRule("fxios", `FxiOS/([0-9\.]+)`),
	mustRule("opera-mini", `Opera Mini.*Version/([0-9\.]+)`),
	mustRule("opera", `Opera/([0-9\.]+)(?:\s|$)`),
	mustRule("opera", `OPR/([0-9\.]+)(:?\s|$)`),
	mustRule("pie", `^Microsoft Pocket Internet Explorer/(\d+\.\d+)$`),
	mustRule("pie", `^Mozilla/\d\.\d+\s\(compatible;\s(?:MSP?IE|MSInternet Explorer) (\d+\.\d+);.*Windows CE.*\)$`),
	mustRule("netfront", `^Mozilla/\d\.\d+.*NetFront/(\d.\d)`),
	mustRule("ie", `Trident/7\.0.*rv\:([0-9\.]+).*\).*Gecko$`),
	mustRule("ie", `MSIE\s([0-9\.]+);.*Trident/[4-7].0`),
	mustRule("ie", `MSIE\s(7\.0)`),
	mustRule("bb10", `BB10;\sTouch.*Version/([0-9\.]+)`),
	mustRule("android", `Android\s([0-9\.]+)`),
	mustRule("ios", `Version/([0-9\._]+).*Mobile.*Safari.*`),
	mustRule("safari", `Version/([0-9\._]+).*Safari`),
	mustRule("facebook", `FB[AS]V/([0-9\.]+)`),
	mustRule("instagram", `Instagram\s([0-9\.]+)`),
	mustRule("ios-webview", `AppleWebKit/([0-9\.]+).*Mobile`),
	mustRule("ios-webview", `AppleWebKit/([0-9\.]+).*Gecko\)$`),
	mustRule("curl", `^curl/([0-9\.]+)$`),
	mustRule("searchbot", `alexa|bot|crawl(er|ing)|facebookexternalhit|feedburner|google web preview|nagios|postrank|pingdom|slurp|spider|yahoo!|yandex`),
}

// osRules is detect-browser's operatingSystemRules, in order.
var osRules = []rule{
	mustRule("iOS", `iP(hone|od|ad)`),
	mustRule("Android OS", `Android`),
	mustRule("BlackBerry OS", `BlackBerry|BB10`),
	mustRule("Windows Mobile", `IEMobile`),
	mustRule("Amazon OS", `Kindle`),
	mustRule("Windows 3.11", `Win16`),
	mustRule("Windows 95", `(Windows 95)|(Win95)|(Windows_95)`),
	mustRule("Windows 98", `(Windows 98)|(Win98)`),
	mustRule("Windows 2000", `(Windows NT 5.0)|(Windows 2000)`),
	mustRule("Windows XP", `(Windows NT 5.1)|(Windows XP)`),
	mustRule("Windows Server 2003", `(Windows NT 5.2)`),
	mustRule("Windows Vista", `(Windows NT 6.0)`),
	mustRule("Windows 7", `(Windows NT 6.1)`),
	mustRule("Windows 8", `(Windows NT 6.2)`),
	mustRule("Windows 8.1", `(Windows NT 6.3)`),
	mustRule("Windows 10", `(Windows NT 10.0)`),
	mustRule("Windows ME", `Windows ME`),
	mustRule("Windows CE", `Windows CE|WinCE|Microsoft Pocket Internet Explorer`),
	mustRule("Open BSD", `OpenBSD`),
	mustRule("Sun OS", `SunOS`),
	mustRule("Chrome OS", `CrOS`),
	mustRule("Linux", `(Linux)|(X11)`),
	mustRule("Mac OS", `(Mac_PowerPC)|(Macintosh)`),
	mustRule("QNX", `QNX`),
	mustRule("BeOS", `BeOS`),
	mustRule("OS/2", `OS\/2`),
}

// BrowserName mirrors detect-browser's browserName(): the rule name of the first
// match, or "" (JS null).
// uaCache memoises the three UA parses. Real traffic sends a handful of
// distinct user agents, and each parse is a long chain of regexes: the CPU
// profile showed DeviceType + BrowserName + DetectOS at ~50% of the send path.
// The result is a pure function of the UA string, so caching cannot change
// behaviour. Bounded so hostile clients cannot grow it without limit.
var uaCache = newUAParseCache(4096)

func BrowserName(ua string) string {
	if ua == "" {
		return ""
	}
	return uaCache.get(ua).browser
}

// DetectOS mirrors detect-browser's detectOS(): the first matching OS name or "".
func DetectOS(ua string) string {
	return uaCache.get(ua).os
}

func browserNameUncached(ua string) string {
	for _, r := range browserRules {
		if _, ok := r.match(ua); ok {
			return r.name
		}
	}
	return ""
}

func detectOSUncached(ua string) string {
	for _, r := range osRules {
		if _, ok := r.match(ua); ok {
			return r.name
		}
	}
	return ""
}

// deviceRules are ua-parser-js's device classifiers, order preserved. The first
// rule that fires decides the type; rules whose kind is "" rely on the Android
// fragment mapper below (trailing "mobile" vs a digit).
var deviceRules = []rule{
	// Samsung tablets: SM-T*, SM-P*, SM-X*, GT-P*, GT-N*, SCH-I*0, SHW-M380S, Nexus 10.
	{name: "tablet", re: regexp.MustCompile(`(?i)\b(sch-i[89]0\d|shw-m380s|sm-[ptx]\w{2,4}|gt-[pn]\d{2,4}|sgh-t8[56]9|nexus 10)`)},
	// Samsung phones: \\b((?:s[cgp]h|gt|sm)-(?![lr])\\w+|sc[g-]?[\\d]+a?|galaxy nexus)
	mustRule("mobile", `(?i)\b((?:s[cgp]h|gt|sm-)\w+|sc[g-]?[\d]+a?|galaxy nexus)`,
		func(ua string, m loc) bool {
			text := strings.ToLower(ua[m.start:m.end])
			return !(strings.HasPrefix(text, "sm-") && len(text) > 3 && (text[3] == 'l' || text[3] == 'r'))
		}),
	// samsung[- ]((?!sm-[lr]|browser)[-\\w]+)
	mustRule("mobile", `(?i)samsung[- ]([-\w]+)`,
		func(ua string, m loc) bool {
			text := strings.ToLower(ua[m.start:m.end])
			return !strings.HasPrefix(text, "sm-l") && !strings.HasPrefix(text, "sm-r") &&
				!strings.HasPrefix(text, "browser")
		}),
	mustRule("mobile", `(?i)sec-(sgh\w+)`),
	// Apple
	mustRule("mobile", `(?i)(?:/|\()(ip(?:hone|od)[\w, ]*)[/\);]`),
	mustRule("tablet", `(?i)\b(?:ios|apple\w+)/.+[\(/](ipad)`),
	mustRule("tablet", `(?i)\b(ipad)[\d,]*[;\] ].+(mac |i(pad)?)os`),
	// Kindle Fire / Amazon
	mustRule("mobile", `(?i)((?:sd|kf)[0349hijorstuw]+)( bui|\)).+silk/`),
	// BlackBerry
	mustRule("tablet", `(?i)(playbook);[-\w\),; ]+(rim)`),
	mustRule("mobile", `(?i)\b((?:bb[a-f]|st[hv])100-\d)`),
	mustRule("mobile", `(?i)(?:blackberry|\(bb10;) (\w+)`),
	// Asus
	mustRule("tablet", `(?i)(?:\b|asus_)(transfo[prime ]{4,10} \w+|eeepc|slider \w+|nexus 7|padfone|p00[cj])`),
	mustRule("mobile", `(?i) (z[bes]6[027][012][km][ls]|zenfone \d\w?)\b`),
	// HTC Nexus 9
	mustRule("tablet", `(?i)(nexus 9)`),
	// (htc)[-;_ ]{1,2}([\w ]+(?=\)| bui)|\w+) : the lookahead only decides how
	// much text the model group captures, and umami never reads the model.
	mustRule("mobile", `(?i)(htc)[-;_ ]{1,2}([\w ]+|\w+)`),
	// ZTE / Alcatel / GeeksPhone / Nexian / Panasonic / Sony
	mustRule("mobile", `(?i)(zte)[- ]([\w ]+?)(?: bui|/|\))`),
	mustRule("mobile", `(?i)(alcatel|geeksphone|nexian|panasonic|sony)[-_ ]?([-\w]*)`,
		func(ua string, m loc) bool {
			text := strings.ToLower(ua[m.start:m.end])
			if strings.HasPrefix(text, "panasonic") {
				rest := ua[m.start+len("panasonic"):]
				return !(strings.HasPrefix(rest, ";") || strings.HasPrefix(rest, "."))
			}
			if strings.HasPrefix(text, "sony") {
				return !hasFoldPrefix(ua[m.start+len("sony"):], "-bra")
			}
			return true
		}),
	// TCL
	mustRule("tablet", `(?i)tcl (xess p17aa)`),
	// Acer tablets
	mustRule("tablet", `(?i)droid.+; ([ab][1-7]-?[0178a]\d\d?)`),
	// Meizu
	mustRule("mobile", `(?i)droid.+; (m[1-5] note) bui`),
	mustRule("mobile", `(?i)\bmz-([-\w]{2,})`),
	// Ulefone / Energizer / Cat / Smartfren / Nothing / Blackview / HMD
	mustRule("mobile", `(?i); ((?:power )?armor(?:[\w ]{0,8}))(?: bui|\))`),
	mustRule("mobile", `(?i); (energy ?\w+)(?: bui|\))`),
	mustRule("mobile", `(?i); energizer ([\w ]+)(?: bui|\))`),
	mustRule("mobile", `(?i); cat (b35);`),
	mustRule("mobile", `(?i); (b15q?|s22 flip|s48c|s62 pro)(?: bui|\))`),
	mustRule("mobile", `(?i)((?:new )?andromax[\w- ]+)(?: bui|\))`),
	mustRule("mobile", `(?i)droid.+; (a(in)?(0(15|59|6[35])|142)p?)`),
	// Archos
	mustRule("tablet", `(?i); (x67 5g|tikeasy \w+|ac[1789]\d\w+)( b|\))`),
	mustRule("tablet", `(?i)archos ?(5|gamepad2?|([\w ]*[t1789]|hello) ?\d+[\w ]*)( b|\))`),
	mustRule("mobile", `(?i)archos ([\w ]+)( b|\))`),
	mustRule("mobile", `(?i); (ac[3-6]\d\w{2,8})( b|\))`),
	mustRule("mobile", `(?i)blackview ([-\w ]+)( b|\))`),
	mustRule("mobile", `(?i); (bv\d{4}[-\w ]*)( b|\))`),
	mustRule("mobile", `(?i); (n159v)`),
	// MIXED vendor families
	mustRule("tablet", `(?i)(imo) (tab \w+)`),
	mustRule("tablet", `(?i)(infinix|tecno) (x1101b?|p904|dp(7c|8d|10a)( pro)?|p70[1-3]a?|p904|t1101)`),
	// (blackberry|benq|palm(?=-)|sonyericsson|acer|asus(?! zenw)|dell|jolla|meizu|motorola|polytron|tecno|micromax|advan)[-_ ]?([-\\w]*)
	mustRule("mobile", `(?i)(blackberry|benq|palm|sonyericsson|acer|asus|dell|jolla|meizu|motorola|polytron|tecno|micromax|advan)[-_ ]?([-\w]*)`,
		func(ua string, m loc) bool {
			text := strings.ToLower(ua[m.start:m.end])
			if strings.HasPrefix(text, "palm") {
				return hasFoldPrefix(ua[m.start+len("palm"):], "-")
			}
			if strings.HasPrefix(text, "asus") {
				return !hasFoldPrefix(ua[m.start+len("asus"):], " zenw")
			}
			return true
		}),
	mustRule("mobile", `(?i); (blu|coolpad|cubot|hmd|imo|infinix|lava|oneplus|tcl|wiko)[_ ]([-\w\+ ]+?)(?: bui|\)|; r)`),
	mustRule("mobile", `(?i)(hp) ([\w ]+\w)`),
	mustRule("mobile", `(?i)(microsoft); (lumia[\w ]+)`),
	mustRule("mobile", `(?i)(oppo) ?([\w ]+) bui`),
	mustRule("mobile", `(?i)(hisense) ([ehv][\w ]+)\)`),
	mustRule("mobile", `(?i)droid[^;]+; (philips)[_ ]([sv-x][\d]{3,4}[xz]?)`),
	mustRule("tablet", `(?i)(kobo)\s(ereader|touch)`),
	// (hp).+(touchpad(?!.+tablet)|tablet)
	mustRule("tablet", `(?i)(hp).+(touchpad|tablet)`,
		func(ua string, m loc) bool {
			text := strings.ToLower(ua[m.start:m.end])
			if strings.HasSuffix(text, "touchpad") {
				return !strings.Contains(text, "tablet")
			}
			return true
		}),
	mustRule("tablet", `(?i)(kindle)/([\w\.]+)`),
	mustRule("tablet", `(?i)(surface duo)`),
	mustRule("mobile", `(?i)droid [\d\.]+; (fp\du?)(?: b|\))`),
	// ((?:tegranote|shield t(?!.+d tv))[\\w- ]*?)(?: b|\\))
	mustRule("tablet", `(?i)((?:tegranote|shield t)[\w- ]*?)(?: b|\))`,
		func(ua string, m loc) bool {
			text := strings.ToLower(ua[m.start:m.end])
			if strings.HasPrefix(text, "shield t") {
				return !strings.Contains(text, "d tv")
			}
			return true
		}),
	mustRule("mobile", `(?i)(sprint) (\w+)`),
	mustRule("mobile", `(?i)(kin\.[onetw]{3})`),
	mustRule("tablet", `(?i)droid.+; ([c6]+|et5[16]|mc[239][23]x?|vc8[03]x?)\)`),
	mustRule("mobile", `(?i)droid.+; (ec30|ps20|tc[2-8]\d[kx])\)`),

	// SMARTTVS
	mustRule("smarttv", `(?i)(philips)[\w ]+tv`),
	mustRule("smarttv", `(?i)smart-tv.+(samsung)`),
	mustRule("smarttv", `(?i)hbbtv.+maple;(\d+)`),
	mustRule("smarttv", `(?i)(vizio)(?: |.+model/)(\w+-\w+)`),
	mustRule("smarttv", `(?i)tcast.+(lg)e?. ([-\w]+)`),
	mustRule("smarttv", `(?i)(nux; netcast.+smarttv|lg (netcast\.tv-201\d|android tv))`),
	mustRule("smarttv", `(?i)(apple) ?tv`),
	mustRule("smarttv", `(?i)crkey.*devicetype/chromecast`),
	mustRule("smarttv", `(?i)crkey.*devicetype/([^/]*)`),
	mustRule("smarttv", `(?i)fuchsia.*crkey`),
	mustRule("smarttv", `(?i)crkey`),
	mustRule("smarttv", `(?i)(portaltv)`),
	mustRule("smarttv", `(?i)droid.+aft(\w+)( bui|\))`),
	mustRule("smarttv", `(?i)(shield \w+ tv)`),
	mustRule("smarttv", `(?i)\(dtv[\);].+(aquos)`),
	mustRule("smarttv", `(?i)(aquos-tv[\w ]+)\)`),
	mustRule("smarttv", `(?i)(bravia[\w ]+)( bui|\))`),
	mustRule("smarttv", `(?i)(mi(tv|box)-?\w+) bui`),
	mustRule("smarttv", `(?i)Hbbtv.*(technisat) (.*);`),
	mustRule("smarttv", `(?i)\b(roku)[\dx]*[\)/]((?:dvp-)?[\d\.]*)`),
	mustRule("smarttv", `(?i)hbbtv/\d+\.\d+\.\d+ +\([\w\+ ]*; *([\w\d][^;]*);([^;]*)`),

	// CONSOLES
	mustRule("console", `(?i)(playstation \w+)`),
	// \\b(xbox(?: one)?(?!; xbox))[\\\\); ]
	mustRule("console", `(?i)\b(xbox(?: one)?)[\); ]`,
		func(ua string, m loc) bool { return !hasFoldPrefix(ua[m.end:], "; xbox") }),
	mustRule("console", `(?i)(ouya)`),
	mustRule("console", `(?i)(nintendo) (\w+)`),
	mustRule("console", `(?i)(retroid) (pocket ([^\)]+))`),
	mustRule("console", `(?i)(valve).+(steam deck)`),
	mustRule("console", `(?i)droid.+; ((shield|rgcube|gr0006))( bui|\))`),

	// WEARABLES
	mustRule("wearable", `(?i)\b(sm-[lr]\d\d[0156][fnuw]?s?|gear live)\b`),
	mustRule("wearable", `(?i)((pebble))app`),
	mustRule("wearable", `(?i)(asus|google|lg|oppo|xiaomi) ((pixel |zen)?watch[\w ]*)( bui|\))`),
	mustRule("wearable", `(?i)(ow(?:19|20)?we?[1-3]{1,3})`),
	mustRule("wearable", `(?i)(watch)(?: ?os[,\/]|\d,\d\/)[\d\.]+`),
	mustRule("wearable", `(?i)(opwwe\d{3})`),
	mustRule("wearable", `(?i)(moto 360)`),
	mustRule("wearable", `(?i)(smartwatch 3)`),

	// EMBEDDED
	mustRule("embedded", `(?i)tesla`),
	mustRule("embedded", `(?i)windows iot`),
}

// androidFragmentRe is ua-parser's Android fragment mapper
// `droid .+?; ([^;]+?)(?: bui|; wv\)|\) applew|; hmsc).+?(mobile|vr|\d) safari`.
var androidFragmentRe = regexp.MustCompile(`(?i)droid .+?; ([^;]+?)(?: bui|; wv\)|\) applew|; hmsc).+?(mobile|vr|\d) safari`)

// genericAndroidRe is ua-parser's "Generic Android Device" rule: sets the model,
// never the type.
var genericAndroidRe = regexp.MustCompile(`(?i)droid .+?; ([\w\. -]+)( bui|\))`)

// phoneKeywordRe is `(phone|mobile(?:[;\/]| [ \w\/\.]*safari)|pda(?=.+windows ce))`.
var (
	phoneKeywordRe = regexp.MustCompile(`(?i)(phone|mobile(?:[;/]| [ \w/\.]*safari))`)
	pdaRe          = regexp.MustCompile(`(?i)pda`)
	windowsCERe    = regexp.MustCompile(`(?i)windows ce`)
)

// tabletKeywordRe is `(tablet|tab)[;\/]|focus\/\d(?!.+mobile)`.
var (
	tabletKeywordRe = regexp.MustCompile(`(?i)(tablet|tab)[;/]`)
	focusRe         = regexp.MustCompile(`(?i)focus/\d`)
)

// DeviceType mirrors UAParser(ua).device.type.
func DeviceType(ua string) string {
	return uaCache.get(ua).device
}

func deviceTypeUncached(ua string) string {
	// ua-parser truncates the UA to 500 characters before parsing.
	if len(ua) > 500 {
		ua = ua[:500]
	}
	for _, r := range deviceRules {
		if _, ok := r.match(ua); ok {
			return r.name
		}
	}
	// Android fragment mapper (ua-parser runs it as part of the same table): the
	// trailing token of the "...; <model>; wv) ... <token> safari" shape decides.
	if m := androidFragmentRe.FindStringSubmatch(ua); m != nil {
		tail := strings.ToLower(m[2])
		if tail == "mobile" || tail == "vr" {
			return "mobile"
		}
		return "tablet"
	}
	if phoneKeywordRe.MatchString(ua) {
		return "mobile"
	}
	if m := pdaRe.FindStringIndex(ua); m != nil && windowsCERe.MatchString(ua[m[1]:]) {
		return "mobile"
	}
	if tabletKeywordRe.MatchString(ua) {
		return "tablet"
	}
	if m := focusRe.FindStringIndex(ua); m != nil && !strings.Contains(strings.ToLower(ua[m[1]:]), "mobile") {
		return "tablet"
	}
	_ = genericAndroidRe // model-only rule: no type, as in ua-parser
	return ""
}

// GetDevice ports getDevice(): UAParser(...).device.type || 'desktop', with the
// laptop downgrade for "desktop" widths <= 1920.
func GetDevice(ua, screen string) string {
	kind := DeviceType(ua)
	if kind == "" {
		kind = "desktop"
	}
	if kind == "desktop" && screen != "" {
		width := strings.SplitN(screen, "x", 2)[0]
		if n, err := strconv.ParseFloat(width, 64); err == nil && n <= 1920 {
			return "laptop"
		}
	}
	return kind
}
