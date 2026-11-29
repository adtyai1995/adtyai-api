package cachex

import (
	"container/list"
	"sync"
	"time"
)

type lruEntry[K comparable, V any] struct {
	key       K
	value     V
	expiresAt time.Time // zero value means no expiration
}

type lruSnapshotItem[K comparable, V any] struct {
	key   K
	value V
}

// LRUCache is a zero-external-dependency, concurrency-safe, bounded LRU cache
// with optional default and per-entry TTL expiration.
type LRUCache[K comparable, V any] struct {
	mu             sync.Mutex
	capacity       int
	defaultTTL     time.Duration
	list           *list.List
	items          map[K]*list.Element
	expirableCount int
	now            func() time.Time
}

// NewLRUCache creates a bounded LRU cache. Non-positive capacity is clamped to 1.
// Non-positive defaultTTL disables default expiration unless per-entry TTL is set via SetWithTTL.
func NewLRUCache[K comparable, V any](capacity int, defaultTTL time.Duration) *LRUCache[K, V] {
	if capacity <= 0 {
		capacity = 1
	}
	if defaultTTL < 0 {
		defaultTTL = 0
	}
	return &LRUCache[K, V]{
		capacity:   capacity,
		defaultTTL: defaultTTL,
		list:       list.New(),
		items:      make(map[K]*list.Element),
		now:        time.Now,
	}
}

func (c *LRUCache[K, V]) nowTime() time.Time {
	if c.now != nil {
		return c.now()
	}
	return time.Now()
}

func isEntryExpired[K comparable, V any](entry *lruEntry[K, V], now time.Time) bool {
	return !entry.expiresAt.IsZero() && !now.Before(entry.expiresAt)
}

func (c *LRUCache[K, V]) removeElementLocked(elem *list.Element) {
	if elem == nil {
		return
	}
	entry := elem.Value.(*lruEntry[K, V])
	c.list.Remove(elem)
	delete(c.items, entry.key)
	if !entry.expiresAt.IsZero() && c.expirableCount > 0 {
		c.expirableCount--
	}
}

func (c *LRUCache[K, V]) pruneExpiredLocked(now time.Time) {
	if c.expirableCount == 0 {
		return
	}
	for elem := c.list.Front(); elem != nil; {
		next := elem.Next()
		if isEntryExpired(elem.Value.(*lruEntry[K, V]), now) {
			c.removeElementLocked(elem)
		}
		elem = next
	}
}

// Capacity returns the maximum number of entries retained by this cache.
func (c *LRUCache[K, V]) Capacity() int {
	return c.capacity
}

// TTL returns the default TTL configured for Set operations.
func (c *LRUCache[K, V]) TTL() time.Duration {
	return c.defaultTTL
}

// Algorithm returns the eviction algorithm name ("lru").
func (c *LRUCache[K, V]) Algorithm() string {
	return "lru"
}

// Get retrieves a non-expired value by key and promotes it to most-recently-used.
func (c *LRUCache[K, V]) Get(key K) (V, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	elem, ok := c.items[key]
	if !ok {
		var zero V
		return zero, false
	}
	entry := elem.Value.(*lruEntry[K, V])
	if !entry.expiresAt.IsZero() && !c.nowTime().Before(entry.expiresAt) {
		c.removeElementLocked(elem)
		var zero V
		return zero, false
	}
	c.list.MoveToFront(elem)
	return entry.value, true
}

// Set stores a key-value pair using the cache's default TTL.
func (c *LRUCache[K, V]) Set(key K, value V) {
	c.SetWithTTL(key, value, c.defaultTTL)
}

// SetWithTTL stores a key-value pair with an explicit TTL.
// A zero TTL stores the entry without expiration (matching Redis SET semantics).
// A negative TTL removes any existing entry for key without inserting.
func (c *LRUCache[K, V]) SetWithTTL(key K, value V, ttl time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if ttl < 0 {
		if elem, ok := c.items[key]; ok {
			c.removeElementLocked(elem)
		}
		return
	}

	var expiresAt time.Time
	if ttl > 0 {
		expiresAt = c.nowTime().Add(ttl)
	}

	if elem, ok := c.items[key]; ok {
		entry := elem.Value.(*lruEntry[K, V])
		wasExpirable := !entry.expiresAt.IsZero()
		isExpirable := !expiresAt.IsZero()
		if wasExpirable && !isExpirable && c.expirableCount > 0 {
			c.expirableCount--
		} else if !wasExpirable && isExpirable {
			c.expirableCount++
		}
		entry.value = value
		entry.expiresAt = expiresAt
		c.list.MoveToFront(elem)
		return
	}

	if len(c.items) >= c.capacity {
		if c.expirableCount > 0 {
			now := c.nowTime()
			for swept := 0; swept < 8 && c.list.Back() != nil; swept++ {
				back := c.list.Back()
				if isEntryExpired(back.Value.(*lruEntry[K, V]), now) {
					c.removeElementLocked(back)
				} else {
					break
				}
			}
		}
		for len(c.items) >= c.capacity && c.list.Back() != nil {
			c.removeElementLocked(c.list.Back())
		}
	}

	entry := &lruEntry[K, V]{
		key:       key,
		value:     value,
		expiresAt: expiresAt,
	}
	elem := c.list.PushFront(entry)
	c.items[key] = elem
	if !expiresAt.IsZero() {
		c.expirableCount++
	}
}

// Delete removes key from the cache and reports whether a live (non-expired) entry was deleted.
func (c *LRUCache[K, V]) Delete(key K) bool {
	c.mu.Lock()
	defer c.mu.Unlock()

	elem, ok := c.items[key]
	if !ok {
		return false
	}
	entry := elem.Value.(*lruEntry[K, V])
	expired := !entry.expiresAt.IsZero() && !c.nowTime().Before(entry.expiresAt)
	c.removeElementLocked(elem)
	return !expired
}

// DeleteMany removes all provided keys under a single lock and returns a per-key deletion result map.
func (c *LRUCache[K, V]) DeleteMany(keys []K) map[K]bool {
	res := make(map[K]bool, len(keys))
	if len(keys) == 0 {
		return res
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	var now time.Time
	nowLoaded := false
	for _, k := range keys {
		if _, seen := res[k]; seen {
			continue
		}
		elem, ok := c.items[k]
		if !ok {
			res[k] = false
			continue
		}
		entry := elem.Value.(*lruEntry[K, V])
		expired := false
		if !entry.expiresAt.IsZero() {
			if !nowLoaded {
				now = c.nowTime()
				nowLoaded = true
			}
			expired = !now.Before(entry.expiresAt)
		}
		c.removeElementLocked(elem)
		res[k] = !expired
	}
	return res
}

// Keys returns all currently non-expired keys in MRU-to-LRU order.
func (c *LRUCache[K, V]) Keys() []K {
	return c.keysLimit(0)
}

func (c *LRUCache[K, V]) keysLimit(maxKeys int) []K {
	c.mu.Lock()
	defer c.mu.Unlock()

	if len(c.items) == 0 {
		return []K{}
	}
	var now time.Time
	if c.expirableCount > 0 {
		now = c.nowTime()
	}
	capHint := len(c.items)
	if maxKeys > 0 && maxKeys < capHint {
		capHint = maxKeys
	}
	keys := make([]K, 0, capHint)
	for elem := c.list.Front(); elem != nil; {
		next := elem.Next()
		entry := elem.Value.(*lruEntry[K, V])
		if !entry.expiresAt.IsZero() && !now.Before(entry.expiresAt) {
			c.removeElementLocked(elem)
			elem = next
			continue
		}
		keys = append(keys, entry.key)
		if maxKeys > 0 && len(keys) >= maxKeys {
			break
		}
		elem = next
	}
	return keys
}

// Len returns the number of currently live (non-expired) entries in the cache.
func (c *LRUCache[K, V]) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.expirableCount > 0 {
		c.pruneExpiredLocked(c.nowTime())
	}
	return len(c.items)
}

// Purge removes all entries from the cache.
func (c *LRUCache[K, V]) Purge() {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.list.Init()
	clear(c.items)
	c.expirableCount = 0
}

func (c *LRUCache[K, V]) purgeCount(maxKeys int) int {
	c.mu.Lock()
	defer c.mu.Unlock()

	if len(c.items) == 0 {
		return 0
	}
	if c.expirableCount > 0 {
		c.pruneExpiredLocked(c.nowTime())
	}
	live := len(c.items)
	if live == 0 {
		return 0
	}
	if maxKeys <= 0 || live <= maxKeys {
		c.list.Init()
		clear(c.items)
		c.expirableCount = 0
		return live
	}
	deleted := 0
	for elem := c.list.Front(); elem != nil && deleted < maxKeys; {
		next := elem.Next()
		c.removeElementLocked(elem)
		deleted++
		elem = next
	}
	return deleted
}

func (c *LRUCache[K, V]) deleteFunc(match func(K) bool, maxKeys int) int {
	if match == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	if len(c.items) == 0 {
		return 0
	}
	var now time.Time
	if c.expirableCount > 0 {
		now = c.nowTime()
	}
	deleted := 0
	for elem := c.list.Front(); elem != nil; {
		next := elem.Next()
		entry := elem.Value.(*lruEntry[K, V])
		if !entry.expiresAt.IsZero() && !now.Before(entry.expiresAt) {
			c.removeElementLocked(elem)
			elem = next
			continue
		}
		if match(entry.key) {
			c.removeElementLocked(elem)
			deleted++
			if maxKeys > 0 && deleted >= maxKeys {
				break
			}
		}
		elem = next
	}
	return deleted
}

// Range invokes fn for each currently live entry in MRU-to-LRU order.
// The callback runs after releasing the internal lock so re-entrant cache calls will not deadlock.
func (c *LRUCache[K, V]) Range(fn func(key K, value V) bool) {
	if fn == nil {
		return
	}
	c.mu.Lock()
	if len(c.items) == 0 {
		c.mu.Unlock()
		return
	}
	if c.expirableCount > 0 {
		c.pruneExpiredLocked(c.nowTime())
	}
	snapshot := make([]lruSnapshotItem[K, V], 0, len(c.items))
	for elem := c.list.Front(); elem != nil; elem = elem.Next() {
		entry := elem.Value.(*lruEntry[K, V])
		snapshot = append(snapshot, lruSnapshotItem[K, V]{
			key:   entry.key,
			value: entry.value,
		})
	}
	c.mu.Unlock()

	for _, item := range snapshot {
		if !fn(item.key, item.value) {
			break
		}
	}
}
