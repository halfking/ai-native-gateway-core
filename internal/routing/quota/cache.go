package quota

import (
	"sync"
	"time"
)

// QuotaCache provides an in-memory L1 cache for quota statuses with TTL support.
//
// This cache reduces database load by storing quota information for a configurable
// TTL (typically 60 seconds). It is thread-safe and uses sync.Map for concurrent access.
//
// Design notes:
//   - sync.Map is used for lock-free reads in the common case (cache hit)
//   - Each cache entry includes an expireAt timestamp for TTL enforcement
//   - Expired entries are lazily removed on Get (not via background cleanup)
type QuotaCache struct {
	cache sync.Map      // key: string (tenantID), value: *cacheEntry
	ttl   time.Duration // Time-to-live for cache entries
}

// cacheEntry represents a single cached quota status result with expiration.
type cacheEntry struct {
	statuses []SupplierQuotaStatus
	expireAt time.Time
}

// NewQuotaCache creates a new QuotaCache with the specified TTL.
//
// The TTL determines how long quota information remains valid before requiring
// a fresh database query. A typical value is 60 seconds.
func NewQuotaCache(ttl time.Duration) *QuotaCache {
	return &QuotaCache{
		ttl: ttl,
	}
}

// Get retrieves cached quota statuses for the given tenant.
//
// Returns:
//   - (statuses, true) if the cache entry exists and has not expired
//   - (nil, false) if the entry does not exist or has expired
//
// Expired entries are automatically removed from the cache.
func (c *QuotaCache) Get(tenantID string) ([]SupplierQuotaStatus, bool) {
	value, ok := c.cache.Load(tenantID)
	if !ok {
		return nil, false
	}

	entry := value.(*cacheEntry)

	// Check if entry has expired
	if time.Now().After(entry.expireAt) {
		// Lazily remove expired entry
		c.cache.Delete(tenantID)
		return nil, false
	}

	return entry.statuses, true
}

// Set stores quota statuses in the cache for the given tenant.
//
// The cache entry will expire after the configured TTL from now.
// If an entry already exists for the tenant, it is replaced.
func (c *QuotaCache) Set(tenantID string, statuses []SupplierQuotaStatus) {
	entry := &cacheEntry{
		statuses: statuses,
		expireAt: time.Now().Add(c.ttl),
	}
	c.cache.Store(tenantID, entry)
}

// Invalidate removes the cache entry for the given tenant.
//
// This is useful when quota information is known to have changed and should
// be refreshed on the next query.
func (c *QuotaCache) Invalidate(tenantID string) {
	c.cache.Delete(tenantID)
}
