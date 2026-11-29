package ingest

import "sync"

// uaInfo is the parsed triple the collection path reads from a user agent.
type uaInfo struct {
	browser string
	os      string
	device  string
}

// uaCache is a bounded sync.Map-style cache of UA parses. Real traffic repeats a
// few user agents millions of times and each parse walks long regex tables; the
// profile showed UA parsing at roughly half the /api/send CPU.
//
// Bounded by clearing the whole map when it exceeds the limit: a cache miss is
// cheap (one parse), so losing entries is harmless, and never clearing would let
// a client sending unique UAs grow the process without bound.
type uaParseCache struct {
	mu    sync.RWMutex
	items map[string]uaInfo
	max   int

	// botMu guards bots separately: IsBot and the browser/os/device parses are
	// different lookups and serialising them on one lock showed up on the send
	// path under load.
	botMu sync.RWMutex
	bots  map[string]bool
}

func newUAParseCache(max int) *uaParseCache {
	return &uaParseCache{items: map[string]uaInfo{}, bots: map[string]bool{}, max: max}
}

// getBool returns the cached IsBot verdict, computing it once per UA.
func (c *uaParseCache) getBool(ua string) bool {
	c.botMu.RLock()
	v, ok := c.bots[ua]
	c.botMu.RUnlock()
	if ok {
		return v
	}
	v = isBotUncached(ua)
	c.botMu.Lock()
	if len(c.bots) >= c.max {
		c.bots = map[string]bool{}
	}
	c.bots[ua] = v
	c.botMu.Unlock()
	return v
}

func (c *uaParseCache) get(ua string) uaInfo {
	c.mu.RLock()
	v, ok := c.items[ua]
	c.mu.RUnlock()
	if ok {
		return v
	}
	v = uaInfo{
		browser: browserNameUncached(ua),
		os:      detectOSUncached(ua),
		device:  deviceTypeUncached(ua),
	}
	c.mu.Lock()
	if len(c.items) >= c.max {
		c.items = map[string]uaInfo{}
	}
	c.items[ua] = v
	c.mu.Unlock()
	return v
}
