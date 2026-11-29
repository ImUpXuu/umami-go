package ingest

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/umami-go/umami/internal/auth"
	"github.com/umami-go/umami/internal/models"
	"github.com/umami-go/umami/internal/queries"
)

// This file ports src/lib/errors/collect.ts. The reference flow, in order:
//
//  1. 48000-byte body cap (413 payload-too-large {maxBytes});
//  2. website lookup, deletedAt-aware (400 Website not found.);
//  3. timestamp window: > now+5min or <= resetAt (400 Error timestamp is out of range.);
//  4. cache token shape (400 Invalid session token.);
//  5. getClientInfo(request, {}) — never caller-supplied IP/UA;
//  6. bot gate (200 {ok:false,reason:"bot"}), IGNORE_IP (403);
//  7. per-website per-minute quota (429 rate-limited + Retry-After: 60);
//  8. resolveIdentifiedSession + createSession + saveError;
//  9. 200 {ok, eventId, issueId, cache}.
//
// Every response carries the record-route CORS headers plus
// Access-Control-Expose-Headers: Retry-After.

// maxErrorBytes is MAX_BYTES in collect.ts.
const maxErrorBytes = 48000

// ErrorCollector processes `type:"error"` payloads.
type ErrorCollector struct {
	Store  *queries.Store
	Secret *auth.TokenSecret
	Events *Collector

	// ErrorsPerMinute is ERRORS_PER_MINUTE (default 120, capped at 100000).
	ErrorsPerMinute string
}

// ErrorResult is the 200 body.
type ErrorResult struct {
	OK      bool   `json:"ok"`
	EventID string `json:"eventId"`
	IssueID string `json:"issueId"`
	Cache   string `json:"cache"`
}

// ErrorOutcomes tag the failure branches so the handler can shape the response.
type ErrorKind int

const (
	ErrorInvalid ErrorKind = iota + 1
	ErrorBlocked
	ErrorOversized
	ErrorThrottled
	ErrorFailed
)

// ErrorFailure is a typed collectError failure.
type ErrorFailure struct {
	Kind ErrorKind
	Err  error
}

func (e *ErrorFailure) Error() string { return e.Err.Error() }
func (e *ErrorFailure) Unwrap() error { return e.Err }

var (
	// ErrWebsiteNotFound is shared with the event path.
	ErrInvalidSessionToken = errors.New("invalid session token")
	ErrErrorTimestamp      = errors.New("error timestamp out of range")
	ErrErrorQuota          = errors.New("error quota exceeded")
	ErrErrorTooLarge       = errors.New("error payload too large")
)

// CollectError ports collectError(). `request` carries the headers and the raw
// body so the byte cap can be applied exactly (the reference counts the raw
// stream bytes of the whole envelope, and 48000 exactly is allowed).
func (c *ErrorCollector) CollectError(ctx context.Context, r *ErrorRequest, payload *ErrorPayload) (*ErrorResult, error) {
	fail := func(kind ErrorKind, err error) (*ErrorResult, error) {
		return nil, &ErrorFailure{Kind: kind, Err: err}
	}

	if len(r.Body) > maxErrorBytes {
		return fail(ErrorOversized, ErrErrorTooLarge)
	}

	website, err := c.Store.GetWebsite(ctx, payload.Website)
	if err != nil {
		return fail(ErrorFailed, err)
	}
	if website == nil || website.DeletedAt != nil {
		return fail(ErrorInvalid, ErrWebsiteNotFound)
	}

	now := c.Events.now()
	if payload.Timestamp > now.UnixMilli()+300000 ||
		(website.ResetAt != nil && payload.Timestamp <= website.ResetAt.T.UnixMilli()) {
		return fail(ErrorInvalid, ErrErrorTimestamp)
	}

	var cache *CacheToken
	if header := r.Header.Get("x-umami-cache"); header != "" {
		claims, ok := c.Secret.ParseJWT(header)
		if !ok {
			return fail(ErrorInvalid, ErrInvalidSessionToken)
		}
		ct := &CacheToken{}
		if raw, err := json.Marshal(claims); err == nil {
			_ = json.Unmarshal(raw, ct)
		}
		t, _ := claims["type"].(string)
		if t != "cache" || ct.WebsiteID != payload.Website || ct.SessionID == "" || ct.VisitID == "" {
			return fail(ErrorInvalid, ErrInvalidSessionToken)
		}
		cache = ct
	}

	// getClientInfo(request, {}): no payload overrides on this public route.
	info, err := c.Events.clientInfoHeaders(r.Header, r.RemoteAddr)
	if err != nil {
		return fail(ErrorFailed, err)
	}
	if !c.Events.DisableBotCheck && IsBot(info.UserAgent) {
		return fail(ErrorBlocked, ErrBot)
	}
	if HasBlockedIP(info.IP, c.Events.IgnoreIP) {
		return fail(ErrorBlocked, ErrForbidden)
	}

	limit := errorQuotaLimit(c.ErrorsPerMinute)
	count, err := c.Store.ConsumeErrorQuota(ctx, payload.Website, limit)
	if err != nil {
		return fail(ErrorFailed, err)
	}
	if count > limit {
		return fail(ErrorThrottled, ErrErrorQuota)
	}

	createdAt := time.UnixMilli(payload.Timestamp).UTC()
	// The error path never sets historical:true, so the 30-minute visit rule
	// uses the wall clock, not the event timestamp.
	sess := c.Events.resolveIdentifiedSession(ctx, resolveArgs{
		sourceID: payload.Website, websiteID: payload.Website, ip: info.IP,
		userAgent: info.UserAgent, distinctID: payload.ID, salt: payload.Salt,
		createdAt: createdAt, cache: cache, now: now,
	})

	if err := c.Store.CreateSession(ctx, queries.SessionRow{
		ID: sess.sessionID, WebsiteID: payload.Website,
		Browser:    nilIfEmpty(truncate(info.Browser, LenBrowser)),
		OS:         nilIfEmpty(truncate(info.OS, LenOS)),
		Device:     nilIfEmpty(truncate(info.Device, LenDevice)),
		Screen:     nilIfEmpty(truncate(payload.Screen, LenScreen)),
		Language:   nilIfEmpty(truncate(payload.Language, LenLanguage)),
		DistinctID: nilIfEmpty(truncate(payload.ID, LenDistinctID)),
		CreatedAt:  createdAt,
	}); err != nil {
		return fail(ErrorFailed, err)
	}

	issue, event := BuildErrorRows(payload, ErrorContext{
		SessionID:  sess.sessionID,
		VisitID:    sess.visitID,
		Browser:    info.Browser,
		OS:         info.OS,
		Device:     info.Device,
		ReceivedAt: now,
	})
	if err := c.Store.SaveError(ctx, issue, event); err != nil {
		return fail(ErrorFailed, err)
	}

	sessionLinkID := ""
	if cache != nil {
		sessionLinkID = cache.SessionLinkID
	}
	claims := map[string]any{
		"websiteId": payload.Website,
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
		return fail(ErrorFailed, err)
	}
	return &ErrorResult{OK: true, EventID: payload.EventID, IssueID: issue.ID, Cache: token}, nil
}

// ErrorRequest is the raw request data collectError needs.
type ErrorRequest struct {
	Header     headerSource
	Body       []byte
	RemoteAddr string
}

// headerSource is the tiny slice of http.Header the error path reads.
type headerSource interface{ Get(string) string }

// clientInfoHeaders is getClientInfo(request, {}) with no payload overrides.
func (c *Collector) clientInfoHeaders(h headerGetter, remoteAddr string) (ClientInfo, error) {
	userAgent := h.Get("user-agent")
	ip := getIPAddressHeader(h, IPConfig{
		CloudMode: c.CloudMode, TrustedProxies: c.TrustedProxies,
		ClientIPHeader: c.ClientIPHeader, RemoteAddr: remoteAddr,
	})
	loc, ok := DetectLocation(ip, h, DetectConfig{
		CloudMode: c.CloudMode, SkipLocationHeaders: c.SkipLocationHeaders,
		GeoDBPath: c.GeoDBPath, GeoLookup: c.GeoLookup,
	})
	if !ok {
		return ClientInfo{}, ErrGeoUnavailable
	}
	return ClientInfo{
		UserAgent: userAgent,
		IP:        ip,
		Browser:   BrowserName(userAgent),
		OS:        DetectOS(userAgent),
		Device:    GetDevice(userAgent, ""),
		Location:  loc,
	}, nil
}

var _ = models.Website{}
