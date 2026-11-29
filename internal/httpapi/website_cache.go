package httpapi

import (
	"context"
	"sync"
	"time"

	"github.com/umami-go/umami/internal/queries"
)

// websiteExistsCache memoises the ingest path's "website exists and is not
// deleted" check. The lookup answers a boolean that changes only on create or
// delete, so a few seconds of staleness is invisible in practice while removing
// one round trip from the first request of every visit.
type websiteExistsCache struct {
	store *queries.Store
	ttl   time.Duration

	mu      sync.RWMutex
	entries map[string]websiteEntry
	max     int
}

type websiteEntry struct {
	ok    bool
	until time.Time
}

func newWebsiteExistsCache(store *queries.Store, ttl time.Duration, max int) *websiteExistsCache {
	return &websiteExistsCache{store: store, ttl: ttl, entries: map[string]websiteEntry{}, max: max}
}

func (c *websiteExistsCache) exists(ctx context.Context, id string) bool {
	now := time.Now()
	c.mu.RLock()
	if e, ok := c.entries[id]; ok && now.Before(e.until) {
		c.mu.RUnlock()
		return e.ok
	}
	c.mu.RUnlock()

	website, err := c.store.GetWebsite(ctx, id)
	if err != nil {
		// Never cache an error: the request fails exactly as it would uncached.
		return false
	}
	ok := website != nil && website.DeletedAt == nil

	c.mu.Lock()
	if len(c.entries) >= c.max {
		c.entries = map[string]websiteEntry{}
	}
	c.entries[id] = websiteEntry{ok: ok, until: now.Add(c.ttl)}
	c.mu.Unlock()
	return ok
}
