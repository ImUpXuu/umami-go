package ingest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/umami-go/umami/internal/auth"
	"github.com/umami-go/umami/internal/queries"
)

// Collector is the write path of /api/send (and of the p/q pixel and link
// endpoints, which synthesise a send request).
type Collector struct {
	Store  *queries.Store
	Secret *auth.TokenSecret

	// Batcher, when set, groups the write set with other in-flight requests into
	// one commit (amortising the WAL fsync). Nil means one transaction per
	// request, which is the reference's per-statement behaviour.
	Batcher *queries.WriteBatcher

	// Switches read by src/lib/collection-session.ts, detect.ts and ip.ts.
	SaltRotation        string
	EnableClientSalt    bool
	DisableBotCheck     bool
	CloudMode           bool
	SkipLocationHeaders bool
	TrustedProxies      string
	ClientIPHeader      string
	IgnoreIP            string
	RemoveTrailingSlash bool

	// GeoDBPath is GEOLITE_DB_PATH; when empty a public IP cannot be located and
	// the reference 500s (see DetectLocation).
	GeoDBPath string
	GeoLookup func(ip string) (Location, bool)

	// Now is overridable in tests.
	Now func() time.Time

	// WebsiteLookup overrides the website existence check (tests, and the server
	// installs a TTL-cached version).
	WebsiteLookup func(ctx context.Context, id string) bool
}

func (c *Collector) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

// Request is one raw `{type, payload}` body plus the cache header.
type Request struct {
	Type string
	// Payload is raw JSON for callers that only have the bytes (/api/batch).
	Payload json.RawMessage
	// PayloadValue, when set, is the already-decoded payload; /api/send passes
	// the value validation produced, so no marshal+unmarshal happens per request.
	PayloadValue *Payload
	CacheHeader  string
}

// Result is the 200 body for event/identify/performance requests.
type Result struct {
	Cache     string `json:"cache"`
	SessionID string `json:"sessionId"`
	VisitID   string `json:"visitId"`
}

// ErrWebsiteNotFound is the 400 "Website not found." case.
var ErrWebsiteNotFound = errors.New("website not found")

// ErrBot is the 200 `{beep:"boop"}` branch.
var ErrBot = errors.New("bot")

// ErrForbidden is hasBlockedIp(): 403 `{message:"Forbidden",...}`.
var ErrForbidden = errors.New("forbidden")

// ErrGeoUnavailable reproduces the reference's unhandled throw when a public IP
// needs a geo lookup and no MaxMind database is installed.
var ErrGeoUnavailable = errors.New("geo database unavailable")

// ClientInfo is getClientInfo()'s return value.
type ClientInfo struct {
	UserAgent string
	IP        string
	Browser   string
	OS        string
	Device    string
	Location  Location
}

// Collect processes one validated `event` / `identify` / `performance` request.
func (c *Collector) Collect(ctx context.Context, r *http.Request, req Request) (*Result, error) {
	var p Payload
	if req.PayloadValue != nil {
		p = *req.PayloadValue
	} else if err := json.Unmarshal(req.Payload, &p); err != nil {
		return nil, fmt.Errorf("payload: %w", err)
	}
	return c.collect(ctx, r, req, p)
}

func (c *Collector) collect(ctx context.Context, r *http.Request, req Request, p Payload) (*Result, error) {
	sourceID := firstNonEmpty(p.Website, p.Pixel, p.Link)

	// Cache token: only honoured for website sources, and only when it was minted
	// for the same website.
	var cache *CacheToken
	if p.Website != "" && req.CacheHeader != "" {
		if claims, ok := c.Secret.ParseJWT(req.CacheHeader); ok {
			if t, _ := claims["type"].(string); t == "cache" {
				ct := &CacheToken{}
				if raw, err := json.Marshal(claims); err == nil {
					_ = json.Unmarshal(raw, ct)
				}
				if ct.WebsiteID == p.Website {
					cache = ct
				}
			}
		}
	}
	if p.Website != "" && (cache == nil || cache.WebsiteID == "") {
		// The only thing this lookup decides is "does the website exist and is it
		// not deleted"; a short negative/positive cache removes one round trip
		// from every first request of a visit without changing the outcome.
		if !c.websiteExists(ctx, p.Website) {
			return nil, ErrWebsiteNotFound
		}
	}

	sessionLinkID := ""
	if cache != nil {
		sessionLinkID = cache.SessionLinkID
	}

	info, err := c.clientInfo(r, p)
	if err != nil {
		return nil, err
	}
	if !c.DisableBotCheck && IsBot(info.UserAgent) {
		return nil, ErrBot
	}
	if HasBlockedIP(info.IP, c.IgnoreIP) {
		return nil, ErrForbidden
	}

	now := c.now()
	createdAt := now
	historical := p.Timestamp != nil
	if historical {
		createdAt = time.Unix(*p.Timestamp, 0).UTC()
	}
	distinctID := truncate(p.ID, LenDistinctID)

	sess := c.resolveIdentifiedSession(ctx, resolveArgs{
		sourceID: sourceID, websiteID: p.Website, ip: info.IP, userAgent: info.UserAgent,
		distinctID: distinctID, salt: p.Salt, createdAt: createdAt, cache: cache,
		historical: historical, now: now,
	})

	// The whole write set runs in ONE transaction. Each statement used to commit
	// on its own, which means one WAL fsync per row: measured 3.7 s per 200
	// single-row inserts (~18 ms each), while 512 rows in 4 statements take
	// 0.2 s. Wrapping keeps the exact same statements (same ON CONFLICT, same
	// row shapes) and the same ordering, so visibility semantics are unchanged —
	// a caller that reads right after the 200 sees the row, exactly as before.
	var linkID string
	writeFn := func(tx pgx.Tx) error {
		if cache == nil || cache.SessionID == "" || sess.drift {
			if err := queries.CreateSessionOn(ctx, tx, queries.SessionRow{
				ID: sess.sessionID, WebsiteID: sourceID,
				Browser:    nilIfEmpty(truncate(info.Browser, LenBrowser)),
				OS:         nilIfEmpty(truncate(info.OS, LenOS)),
				Device:     nilIfEmpty(truncate(info.Device, LenDevice)),
				Screen:     nilIfEmpty(truncate(p.Screen, LenScreen)),
				Language:   nilIfEmpty(truncate(p.Language, LenLanguage)),
				Country:    nilIfEmpty(truncate(info.Location.Country, LenCountry)),
				Region:     nilIfEmpty(truncate(info.Location.Region, LenRegion)),
				City:       nilIfEmpty(truncate(info.Location.City, LenCity)),
				DistinctID: nilIfEmpty(distinctID),
				CreatedAt:  createdAt,
			}); err != nil {
				return fmt.Errorf("createSession(id=%q website=%q): %w",
					sess.sessionID, sourceID, err)
			}
		}

		switch req.Type {
		case "event":
			return c.saveEventRowOn(ctx, tx, sourceID, sess.sessionID, sess.visitID, createdAt, p)
		case "identify":
			if p.Website != "" && distinctID != "" {
				candidate := auth.HashHex(sess.sessionID, distinctID)
				if sessionLinkID != candidate {
					terr := queries.SaveSessionLinkOn(ctx, tx, p.Website, sess.sessionID, distinctID, createdAt)
					uerr := queries.UpdateSessionDistinctIDOn(ctx, tx, p.Website, sess.sessionID, distinctID)
					if terr == nil && uerr == nil {
						linkID = candidate
					}
				}
			}
			if len(p.Data) > 0 {
				return c.saveSessionDataOn(ctx, tx, p.Data, sourceID, sess.sessionID, distinctID, createdAt)
			}
			return nil
		case "performance":
			return c.savePerformanceRowOn(ctx, tx, sourceID, sess.sessionID, sess.visitID, createdAt, p)
		default:
			return fmt.Errorf("unsupported type %q", req.Type)
		}
	}
	var err2 error
	if c.Batcher != nil {
		err2 = c.Batcher.Do(ctx, writeFn)
	} else {
		err2 = c.Store.Tx(ctx, writeFn)
	}
	if err2 != nil {
		return nil, err2
	}
	if linkID != "" {
		sessionLinkID = linkID
	}

	claims := map[string]any{
		"websiteId": p.Website,
		"sessionId": sess.sessionID,
		"visitId":   sess.visitID,
		"iat":       sess.iat,
		"type":      "cache",
	}
	if sessionLinkID != "" {
		claims["sessionLinkId"] = sessionLinkID
	}
	token, err := c.Secret.SignJWT(claims)
	if err != nil {
		return nil, err
	}
	return &Result{Cache: token, SessionID: sess.sessionID, VisitID: sess.visitID}, nil
}

// websiteExists answers the existence+not-deleted check for a website id,
// memoising the verdict for a short TTL. A deleted website therefore keeps
// accepting events for at most websiteCacheTTL, which is the same staleness the
// reference has for its own in-process caches (a restart or a cache miss reads
// the row again). Errors are never cached.
func (c *Collector) websiteExists(ctx context.Context, websiteID string) bool {
	if c.WebsiteLookup != nil {
		return c.WebsiteLookup(ctx, websiteID)
	}
	website, err := c.Store.GetWebsite(ctx, websiteID)
	if err != nil {
		return false
	}
	return website != nil && website.DeletedAt == nil
}

// clientInfo ports getClientInfo(request, payload) from src/lib/detect.ts.
func (c *Collector) clientInfo(r *http.Request, p Payload) (ClientInfo, error) {
	userAgent := p.UserAgent
	if userAgent == "" {
		userAgent = r.Header.Get("user-agent")
	}
	ip := p.IP
	if ip == "" {
		ip = GetIPAddress(headerGetter(r.Header), IPConfig{
			CloudMode: c.CloudMode, TrustedProxies: c.TrustedProxies,
			ClientIPHeader: c.ClientIPHeader, RemoteAddr: r.RemoteAddr,
		})
	}
	loc, ok := DetectLocation(ip, r.Header, DetectConfig{
		CloudMode:           c.CloudMode,
		SkipLocationHeaders: c.SkipLocationHeaders,
		GeoDBPath:           c.GeoDBPath,
		GeoLookup:           c.GeoLookup,
	})
	if !ok {
		return ClientInfo{}, ErrGeoUnavailable
	}
	browser := p.Browser
	if browser == "" {
		browser = BrowserName(userAgent)
	}
	osName := p.OS
	if osName == "" {
		osName = DetectOS(userAgent)
	}
	device := p.Device
	if device == "" {
		device = GetDevice(userAgent, p.Screen)
	}
	return ClientInfo{
		UserAgent: userAgent, IP: ip, Browser: browser, OS: osName, Device: device, Location: loc,
	}, nil
}

// resolveArgs groups the resolveCollectionSession inputs.
type resolveArgs struct {
	sourceID   string
	websiteID  string
	ip         string
	userAgent  string
	distinctID string
	salt       string
	createdAt  time.Time
	cache      *CacheToken
	historical bool
	now        time.Time
}

type resolvedSession struct {
	sessionID string
	visitID   string
	iat       int64
	drift     bool
}

// resolveIdentifiedSession ports src/lib/collection-session.ts
// resolveIdentifiedSession(): an identified visitor keeps their anonymous session
// when the IP/UA fingerprint is unchanged and no other identity claimed it.
func (c *Collector) resolveIdentifiedSession(ctx context.Context, a resolveArgs) resolvedSession {
	sess := c.resolveSession(a)
	if a.websiteID == "" || a.distinctID == "" || a.cache == nil || a.cache.SessionID == "" || !sess.drift {
		return sess
	}
	fingerprint := c.resolveSession(resolveArgs{
		sourceID: a.sourceID, websiteID: a.websiteID, ip: a.ip, userAgent: a.userAgent,
		salt: a.salt, createdAt: a.createdAt, cache: a.cache, historical: a.historical, now: a.now,
	})
	if fingerprint.sessionID != a.cache.SessionID {
		return sess
	}
	if a.cache.SessionLinkID == auth.HashHex(a.cache.SessionID, a.distinctID) {
		return fingerprint
	}
	if ok, err := c.Store.ClaimAnonymousSession(ctx, a.websiteID, a.cache.SessionID,
		truncate(a.distinctID, LenDistinctID), a.createdAt); err == nil && ok {
		return fingerprint
	}
	return sess
}

// resolveSession ports resolveCollectionSession().
func (c *Collector) resolveSession(a resolveArgs) resolvedSession {
	nowSec := a.now.Unix()
	base := baseSalt(c.SaltRotation, a.createdAt)
	sessionSalt := base
	if c.EnableClientSalt && a.salt != "" {
		sessionSalt = auth.HashHex(base, a.salt)
	}
	visitSalt := auth.HashHex(utcString(hourStart(a.createdAt)))
	sessionID := deterministicUUID(a.sourceID, a.ip, a.userAgent, sessionSalt, a.distinctID)

	var visitID string
	var iat int64
	drift := false
	if a.cache != nil && a.cache.SessionID != "" {
		drift = a.cache.SessionID != sessionID
		visitID = a.cache.VisitID
		iat = a.cache.Iat
	}
	if visitID == "" {
		visitID = deterministicUUID(sessionID, visitSalt)
	}
	if iat == 0 {
		iat = nowSec
	}
	if drift || (!a.historical && nowSec-iat > maxVisitIdleSeconds) {
		visitID = deterministicUUID(sessionID, visitSalt)
		iat = nowSec
	}
	return resolvedSession{sessionID: sessionID, visitID: visitID, iat: iat, drift: drift}
}

// saveEventRow ports the event branch of /api/send plus saveEvent(),
// saveEventData() and saveRevenue().
func (c *Collector) saveEventRowOn(ctx context.Context, db queries.Execer, websiteID, sessionID, visitID string, createdAt time.Time, p Payload) error {
	base := "https://localhost"
	if p.Hostname != "" {
		base = "https://" + p.Hostname
	}
	// `new URL(url, base)` with an absent `url` stringifies `undefined`, so the
	// path becomes "/undefined" and the reference blanks it. Reproduce that by
	// resolving the literal "undefined" instead of the empty string.
	current, _ := parseURL(urlOrDefault(p.URL), base)

	urlPath := current.Path
	if urlPath == "/undefined" {
		urlPath = ""
	}
	urlPath += hashFragment(current.Fragment)
	urlQuery := current.Query
	urlDomain := strings.TrimPrefix(current.Host, "www.")

	params := parseQueryParams(current.Query)

	if c.RemoveTrailingSlash {
		urlPath = removeTrailingSlash(urlPath)
	}

	var referrerPath, referrerQuery, referrerDomain string
	if p.Referrer != "" {
		eventDomain := urlDomain
		if p.Hostname != "" {
			if h, ok := parseURL("https://"+p.Hostname, ""); ok {
				eventDomain = strings.TrimPrefix(h.Host, "www.")
			} else {
				eventDomain = strings.TrimPrefix(p.Hostname, "www.")
			}
		}
		refBase := base
		if eventDomain != "" {
			refBase = "https://" + eventDomain
		}
		if ref, ok := parseURL(p.Referrer, refBase); ok {
			referrerPath = ref.Path
			referrerQuery = ref.Query
			if rd := strings.TrimPrefix(ref.Host, "www."); rd != eventDomain {
				referrerDomain = rd
			}
		}
	}

	eventType := TypePageView
	switch {
	case p.Link != "":
		eventType = TypeLinkEvent
	case p.Pixel != "":
		eventType = TypePixelEvent
	case p.Name != "":
		eventType = TypeCustomEvent
	}

	hostname := p.Hostname
	if hostname == "" {
		hostname = urlDomain
	}

	eventID := auth.RandomUUID()
	row := queries.EventRow{
		ID:        eventID,
		WebsiteID: websiteID,
		SessionID: sessionID,
		VisitID:   visitID,
		CreatedAt: createdAt,

		URLPath:  truncate(safeDecodeURI(urlPath), LenURL),
		URLQuery: urlQueryPtr(urlQuery),

		UTMSource:   nilIfEmpty(truncate(params["utm_source"], LenFieldValue)),
		UTMMedium:   nilIfEmpty(truncate(params["utm_medium"], LenFieldValue)),
		UTMCampaign: nilIfEmpty(truncate(params["utm_campaign"], LenFieldValue)),
		UTMContent:  nilIfEmpty(truncate(params["utm_content"], LenFieldValue)),
		UTMTerm:     nilIfEmpty(truncate(params["utm_term"], LenFieldValue)),

		ReferrerPath:   nilIfEmpty(truncate(safeDecodeURI(referrerPath), LenURL)),
		ReferrerQuery:  nilIfEmpty(referrerQuery),
		ReferrerDomain: nilIfEmpty(referrerDomain),
		PageTitle:      nilIfEmpty(truncate(safeDecodeURIComponent(p.Title), LenPageTitle)),

		Gclid:   nilIfEmpty(truncate(params["gclid"], LenFieldValue)),
		Fbclid:  nilIfEmpty(truncate(params["fbclid"], LenFieldValue)),
		Msclkid: nilIfEmpty(truncate(params["msclkid"], LenFieldValue)),
		Ttclid:  nilIfEmpty(truncate(params["ttclid"], LenFieldValue)),
		Lifatid: nilIfEmpty(truncate(params["li_fat_id"], LenFieldValue)),
		Twclid:  nilIfEmpty(truncate(params["twclid"], LenFieldValue)),

		EventType: eventType,
		EventName: nilIfEmpty(truncate(p.Name, LenEventName)),
		Tag:       nilIfEmpty(truncate(p.Tag, LenTag)),
		Hostname:  nilIfEmpty(truncate(hostname, LenHostname)),
	}
	// The reference truncates urlQuery/referrer* to 500 characters through
	// saveEvent's row construction; both are computed from the URL, which is
	// already bounded, but keep the same truncation for foreign payloads.
	if row.URLQuery != nil {
		v := truncate(*row.URLQuery, LenURL)
		row.URLQuery = &v
	}
	if err := queries.CreateEventOn(ctx, db, row); err != nil {
		return err
	}

	if len(p.Data) > 0 {
		if err := queries.CreateEventDataOn(ctx, db, flattenData(p.Data, websiteID, eventID, createdAt)); err != nil {
			return err
		}
		if rev, ok := revenueFromData(p.Data); ok {
			if err := queries.CreateRevenueOn(ctx, db, queries.RevenueRow{
				ID:        auth.RandomUUID(),
				WebsiteID: websiteID,
				SessionID: sessionID,
				EventID:   eventID,
				EventName: truncate(p.Name, LenEventName),
				Currency:  rev.currency,
				Revenue:   rev.revenue,
				CreatedAt: createdAt,
			}); err != nil {
				return err
			}
		}
	}
	return nil
}

// savePerformanceRow ports the performance branch.
func (c *Collector) savePerformanceRowOn(ctx context.Context, db queries.Execer, websiteID, sessionID, visitID string, createdAt time.Time, p Payload) error {
	base := "https://localhost"
	if p.Hostname != "" {
		base = "https://" + p.Hostname
	}
	current, _ := parseURL(urlOrDefault(p.URL), base)
	path := current.Path
	if path == "/undefined" {
		path = ""
	}
	return queries.CreateEventOn(ctx, db, queries.EventRow{
		ID:        auth.RandomUUID(),
		WebsiteID: websiteID,
		SessionID: sessionID,
		VisitID:   visitID,
		CreatedAt: createdAt,
		URLPath:   path,
		PageTitle: nilIfEmpty(truncate(safeDecodeURIComponent(p.Title), LenPageTitle)),
		EventType: TypePerformance,
		LCP:       p.LCP,
		INP:       p.INP,
		CLS:       p.CLS,
		FCP:       p.FCP,
		TTFB:      p.TTFB,
	})
}

// saveSessionData ports saveSessionData(): one upsert per flattened key.
func (c *Collector) saveSessionDataOn(ctx context.Context, db queries.Execer, data map[string]any, websiteID, sessionID, distinctID string, createdAt time.Time) error {
	for _, r := range flattenData(data, websiteID, "", createdAt) {
		if err := queries.UpsertSessionDataOn(ctx, db, r, sessionID, nilIfEmpty(truncate(distinctID, LenDistinctID))); err != nil {
			return err
		}
	}
	return nil
}

// revenueInput is the validated (currency, revenue) pair from event data.
type revenueInput struct {
	currency string
	revenue  float64
}

// revenueFromData mirrors the guard in saveEvent().
func revenueFromData(data map[string]any) (revenueInput, bool) {
	revenueRaw, ok := data["revenue"]
	if !ok {
		return revenueInput{}, false
	}
	currencyRaw, ok := data["currency"]
	if !ok {
		return revenueInput{}, false
	}
	currency, isStr := currencyRaw.(string)
	if !isStr {
		return revenueInput{}, false
	}
	currency = strings.TrimSpace(currency)
	if currency == "" {
		return revenueInput{}, false
	}
	var revenue float64
	switch v := revenueRaw.(type) {
	case float64:
		revenue = v
	case string:
		f, ok := jsNumber(v)
		if !ok {
			return revenueInput{}, false
		}
		revenue = f
	default:
		return revenueInput{}, false
	}
	if math.IsInf(revenue, 0) || math.IsNaN(revenue) || revenue <= 0 {
		return revenueInput{}, false
	}
	return revenueInput{currency: truncate(currency, LenCurrency), revenue: revenue}, true
}

// urlOrDefault mirrors JS: an absent payload url is the string "undefined" when
// passed to the URL constructor.
func urlOrDefault(u string) string {
	if u == "" {
		return "undefined"
	}
	return u
}

// hashFragment renders a fragment the way `#${fragment}` does.
func hashFragment(fragment string) string {
	if fragment == "" {
		return ""
	}
	return "#" + fragment
}

// removeTrailingSlash ports `urlPath.replace(/(?!^)\/(?=(#.*)?$)/, ”)`.
func removeTrailingSlash(urlPath string) string {
	fragment := ""
	if i := strings.Index(urlPath, "#"); i >= 0 {
		fragment = urlPath[i:]
		urlPath = urlPath[:i]
	}
	if strings.HasSuffix(urlPath, "/") && len(urlPath) > 1 {
		urlPath = urlPath[:len(urlPath)-1]
	}
	return urlPath + fragment
}

// parseQueryParams mirrors URLSearchParams#get for each key.
func parseQueryParams(query string) map[string]string {
	out := map[string]string{}
	for _, pair := range strings.Split(query, "&") {
		if pair == "" {
			continue
		}
		k, v, _ := strings.Cut(pair, "=")
		key := percentDecode(k)
		if _, seen := out[key]; seen {
			continue
		}
		out[key] = percentDecode(v)
	}
	return out
}

// safeDecodeURI mirrors src/lib/url.ts safeDecodeURI.
func safeDecodeURI(s string) string {
	if s == "" {
		return s
	}
	if d, ok := decodeURI(s); ok {
		return d
	}
	return s
}

// safeDecodeURIComponent mirrors safeDecodeURIComponent.
func safeDecodeURIComponent(s string) string {
	if s == "" {
		return s
	}
	if d, ok := percentDecodeStrict(s); ok {
		return d
	}
	return s
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

func nilIfEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

var _ = math.Abs

// BotBlocked reports whether the request's user agent trips the isbot gate. The
// /api/record route applies the same check as /api/send.
func (c *Collector) BotBlocked(r *http.Request) bool {
	if c.DisableBotCheck {
		return false
	}
	ua := r.Header.Get("user-agent")
	return IsBot(ua)
}

// IPBlocked reports whether the client IP is in IGNORE_IP.
func (c *Collector) IPBlocked(r *http.Request) bool {
	ip := GetIPAddress(headerGetter(r.Header), IPConfig{
		CloudMode: c.CloudMode, TrustedProxies: c.TrustedProxies,
		ClientIPHeader: c.ClientIPHeader, RemoteAddr: r.RemoteAddr,
	})
	return HasBlockedIP(ip, c.IgnoreIP)
}

// urlQueryPtr keeps the empty string (saveEvent writes `urlQuery: ”`), unlike
// the nullable referrer fields.
func urlQueryPtr(v string) *string { return &v }
