// Package cache is a string cache with per-entry expiry, shared by many
// goroutines.
package cache

import (
	"sync"
	"time"
)

type entry struct {
	value   string
	expires time.Time
}

// Cache maps keys to values that expire. It is safe for concurrent use.
type Cache struct {
	mu    sync.Mutex
	items map[string]entry
	now   func() time.Time
}

// New returns an empty cache using now as its clock.
func New(now func() time.Time) *Cache {
	return &Cache{items: map[string]entry{}, now: now}
}

// Set stores v under k for ttl.
func (c *Cache) Set(k, v string, ttl time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.items[k] = entry{v, c.now().Add(ttl)}
}

// Get returns k's value if it has not expired, and drops it if it has.
func (c *Cache) Get(k string) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.items[k]
	if !ok {
		return "", false
	}
	if !c.now().Before(e.expires) {
		delete(c.items, k)
		return "", false
	}
	return e.value, true
}

// Len counts entries that have not expired.
func (c *Cache) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n, now := 0, c.now()
	for _, e := range c.items {
		if now.Before(e.expires) {
			n++
		}
	}
	return n
}
