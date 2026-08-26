package media

import (
	"sync"
	"time"
)

type held struct {
	bytes   []byte
	expires time.Time
}

type Cache struct {
	mu      sync.Mutex
	entries map[string]held
	ttl     time.Duration
}

func NewCache(ttl time.Duration) *Cache {
	return &Cache{entries: map[string]held{}, ttl: ttl}
}

func (c *Cache) Get(key string) ([]byte, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	found, ok := c.entries[key]
	if !ok || time.Now().After(found.expires) {
		return nil, false
	}
	return found.bytes, true
}

func (c *Cache) Put(key string, bytes []byte) {
	now := time.Now()
	c.mu.Lock()
	defer c.mu.Unlock()
	for existing, entry := range c.entries {
		if now.After(entry.expires) {
			delete(c.entries, existing)
		}
	}
	c.entries[key] = held{bytes: bytes, expires: now.Add(c.ttl)}
}
