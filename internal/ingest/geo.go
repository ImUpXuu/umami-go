package ingest

// maxVisitIdleSeconds is resolveCollectionSession's 30-minute visit window:
// `(!historical && now - iat > 1800)` starts a new visit.
const maxVisitIdleSeconds = 1800

// geoProviderHeaders ports the PROVIDER_HEADERS table of src/lib/detect.ts. The
// cloud-only x-umami-* pair is prepended when CLOUD_MODE is set; only the first
// provider whose country header is present wins.
type geoProvider struct {
	country string
	region  string
	city    string
}

var geoProviders = []geoProvider{
	{country: "cf-ipcountry", region: "cf-region-code", city: "cf-ipcity"},
	{country: "x-vercel-ip-country", region: "x-vercel-ip-country-region", city: "x-vercel-ip-city"},
	{country: "cloudfront-viewer-country", region: "cloudfront-viewer-country-region", city: "cloudfront-viewer-city"},
	{country: "eo-ipcountry", region: "eo-region-code", city: "eo-ipcity"},
}

var cloudGeoProvider = geoProvider{
	country: "x-umami-client-country",
	region:  "x-umami-client-region",
	city:    "x-umami-client-city",
}

// Location is the geo triple written into `session` and `website_event`.
type Location struct {
	Country string
	Region  string
	City    string
}

// DetectLocation mirrors getLocation(). The reference behaviour we reproduce is
// the one that is observable on a server *without* a MaxMind database:
//
//   - local, private or invalid IPs get no location at all (the lookup is
//     skipped, so no error surfaces);
//   - with SKIP_LOCATION_HEADERS unset, the CDN headers above are honoured;
//   - a public IP with no provider header and no geo DB makes the reference
//     throw (ENOENT on geo/GeoLite2-City.mmdb) and the whole request 500s.
//
// The third case is reported as ok=false so the handler can reproduce that
// 500 instead of silently writing a row without a country.
func DetectLocation(ip string, h headerGetter, cfg DetectConfig) (Location, bool) {
	cleanIP := stripPort(ip)
	if cleanIP == "" {
		return Location{}, true
	}
	if _, ok := normalizeIP(cleanIP); !ok {
		return Location{}, true // ipaddr.isValid() false: ignored
	}
	if IsLocalIP(cleanIP) {
		return Location{}, true
	}

	if !cfg.SkipLocationHeaders {
		providers := geoProviders
		if cfg.CloudMode {
			providers = append([]geoProvider{cloudGeoProvider}, providers...)
		}
		for _, p := range providers {
			if country := h.Get(p.country); country != "" {
				decoded := decodeLatin1(country)
				region := decodeLatin1(h.Get(p.region))
				city := decodeLatin1(h.Get(p.city))
				return Location{
					Country: decoded,
					Region:  regionCode(decoded, region),
					City:    city,
				}, true
			}
		}
	}

	if cfg.GeoDBPath != "" && cfg.GeoLookup != nil {
		if loc, found := cfg.GeoLookup(cleanIP); found {
			return loc, true
		}
	}
	// No geo database: the reference throws here.
	return Location{}, false
}

// headerGetter is the slice of http.Header the detection code needs.
type headerGetter interface{ Get(string) string }

// DetectConfig carries the environment switches of detect.ts.
type DetectConfig struct {
	CloudMode           bool
	SkipLocationHeaders bool
	GeoDBPath           string
	GeoLookup           func(ip string) (Location, bool)
}

// regionCode mirrors getRegionCode(): `US-CA`, never double-prefixed.
func regionCode(country, region string) string {
	if country == "" || region == "" {
		return ""
	}
	if containsDash(region) {
		return region
	}
	return country + "-" + region
}

func containsDash(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] == '-' {
			return true
		}
	}
	return false
}

// decodeLatin1 reinterprets header bytes as latin1 and re-encodes as UTF-8,
// which is what `Buffer.from(s, 'latin1').toString('utf-8')` does.
func decodeLatin1(s string) string {
	var out []byte
	for i := 0; i < len(s); i++ {
		out = appendUTF8(out, rune(s[i]))
	}
	return string(out)
}

func appendUTF8(dst []byte, r rune) []byte {
	switch {
	case r < 0x80:
		return append(dst, byte(r))
	case r < 0x800:
		return append(dst, byte(0xC0|r>>6), byte(0x80|r&0x3F))
	default:
		return append(dst, byte(0xE0|r>>12), byte(0x80|(r>>6)&0x3F), byte(0x80|r&0x3F))
	}
}
