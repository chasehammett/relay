// Package cache is a string cache with per-entry expiry, shared by many
// goroutines.
package cache

import "time"

type entry struct {
	value   string
	expires time.Time
}

// Cache maps keys to values that expire.
type Cache struct {
	items map[string]entry
	now   func() time.Time
}

// New returns an empty cache using now as its clock.
func New(now func() time.Time) *Cache {
	return &Cache{items: map[string]entry{}, now: now}
}

// Set stores v under k for ttl.
func (c *Cache) Set(k, v string, ttl time.Duration) {
	c.items[k] = entry{v, c.now().Add(ttl)}
}

// Get returns k's value if it has not expired.
func (c *Cache) Get(k string) (string, bool) {
	e, ok := c.items[k]
	if !ok || c.now().After(e.expires) {
		return "", false
	}
	return e.value, true
}
