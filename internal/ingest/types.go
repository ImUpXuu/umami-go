package ingest

// EventType values (src/lib/constants.ts:125-131).
const (
	TypePageView    = 1
	TypeCustomEvent = 2
	TypeLinkEvent   = 3
	TypePixelEvent  = 4
	TypePerformance = 5
)

// DataType values (src/lib/constants.ts:145-151).
const (
	DataTypeString  = 1
	DataTypeNumber  = 2
	DataTypeBoolean = 3
	DataTypeDate    = 4
	DataTypeArray   = 5
)

// FIELD_LENGTH from src/lib/constants.ts:278-297.
const (
	LenBrowser     = 20
	LenOS          = 20
	LenDevice      = 20
	LenScreen      = 11
	LenLanguage    = 35
	LenCountry     = 2
	LenRegion      = 20
	LenCity        = 50
	LenDistinctID  = 50
	LenURL         = 500
	LenPageTitle   = 500
	LenEventName   = 50
	LenTag         = 50
	LenHostname    = 100
	LenFieldValue  = 255
	LenDataKey     = 500
	LenStringValue = 500
	LenCurrency    = 10
)

// CacheToken is the x-umami-cache payload: a plain HS256 JWT with no expiry.
type CacheToken struct {
	WebsiteID     string `json:"websiteId"`
	SessionID     string `json:"sessionId"`
	VisitID       string `json:"visitId"`
	Iat           int64  `json:"iat"`
	SessionLinkID string `json:"sessionLinkId,omitempty"`
	Type          string `json:"type"`
}

// Payload is the validated payload object of `/api/send` (event/identify/
// performance). Field presence is tracked separately by the validator where the
// distinction matters (e.g. `timestamp` switches the request to historical mode).
type Payload struct {
	Website   string         `json:"website,omitempty"`
	Link      string         `json:"link,omitempty"`
	Pixel     string         `json:"pixel,omitempty"`
	Hostname  string         `json:"hostname,omitempty"`
	Language  string         `json:"language,omitempty"`
	Referrer  string         `json:"referrer,omitempty"`
	Screen    string         `json:"screen,omitempty"`
	Title     string         `json:"title,omitempty"`
	URL       string         `json:"url,omitempty"`
	Name      string         `json:"name,omitempty"`
	Tag       string         `json:"tag,omitempty"`
	IP        string         `json:"ip,omitempty"`
	UserAgent string         `json:"userAgent,omitempty"`
	Timestamp *int64         `json:"timestamp,omitempty"`
	ID        string         `json:"id,omitempty"`
	Salt      string         `json:"salt,omitempty"`
	Browser   string         `json:"browser,omitempty"`
	OS        string         `json:"os,omitempty"`
	Device    string         `json:"device,omitempty"`
	Data      map[string]any `json:"data,omitempty"`
	LCP       *float64       `json:"lcp,omitempty"`
	INP       *float64       `json:"inp,omitempty"`
	CLS       *float64       `json:"cls,omitempty"`
	FCP       *float64       `json:"fcp,omitempty"`
	TTFB      *float64       `json:"ttfb,omitempty"`
}
