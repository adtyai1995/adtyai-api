package common

import (
	"container/list"
	"sync"
	"time"
)

// rateLimitRequest stores one accepted request in a key's sliding window.
type rateLimitRequest struct {
	next      *rateLimitRequest
	timestamp int64
}

// rateLimitQueue keeps accepted requests ordered from oldest to newest.
type rateLimitQueue struct {
	head   *rateLimitRequest
	tail   *rateLimitRequest
	length int
}

// append adds an accepted request without preallocating for the configured limit.
func (q *rateLimitQueue) append(timestamp int64) {
	request := &rateLimitRequest{timestamp: timestamp}
	if q.tail == nil {
		q.head = request
		q.tail = request
	} else {
		q.tail.next = request
		q.tail = request
	}
	q.length++
}

// removeExpired releases every expired request at the front of the queue.
func (q *rateLimitQueue) removeExpired(now int64, duration int64) {
	if q.head == nil || now-q.head.timestamp < duration {
		return
	}

	// Requests are time ordered, so an expired tail means the whole queue expired.
	if now-q.tail.timestamp >= duration {
		q.clear()
		return
	}

	for now-q.head.timestamp >= duration {
		expired := q.head
		q.head = expired.next
		expired.next = nil
		q.length--
	}
}

// clear releases the whole request chain when its key expires.
func (q *rateLimitQueue) clear() {
	q.head = nil
	q.tail = nil
	q.length = 0
}

// rateLimitEntry is both a rate-limit bucket and a node in the key-level LRU.
type rateLimitEntry struct {
	lastActive time.Time
	ttl        time.Duration
	element    *list.Element
	requests   rateLimitQueue
	key        string
}

// InMemoryRateLimiter implements a sliding-window limiter with idle-key eviction.
// Reservations are tracked apart from the LRU so an in-flight request survives
// its key being evicted while it is still running.
type InMemoryRateLimiter struct {
	store              map[string]*rateLimitEntry
	lru                *list.List
	reservations       map[string]int
	mutex              sync.Mutex
	expirationDuration time.Duration
	failClosedOnCap    bool
	stopCh             chan struct{}
	stopOnce           sync.Once
}

// SetFailClosedOnCap configures whether new keys are rejected instead of
// evicting live buckets when the in-memory limiter reaches capacity.
func (l *InMemoryRateLimiter) SetFailClosedOnCap(enabled bool) {
	l.mutex.Lock()
	l.failClosedOnCap = enabled
	l.mutex.Unlock()
}

// Init initializes the limiter once. Repeated calls leave the first configuration unchanged.
func (l *InMemoryRateLimiter) Init(expirationDuration time.Duration) {
	l.mutex.Lock()
	defer l.mutex.Unlock()

	if l.store != nil {
		return
	}

	l.store = make(map[string]*rateLimitEntry)
	l.lru = list.New()
	l.reservations = make(map[string]int)
	l.expirationDuration = expirationDuration
	if expirationDuration > 0 {
		stopCh := make(chan struct{})
		l.stopCh = stopCh
		go l.clearExpiredItems(expirationDuration, stopCh)
	}
}

// Close stops the background cleanup goroutine if running. Safe to call multiple times.
func (l *InMemoryRateLimiter) Close() {
	l.mutex.Lock()
	stopCh := l.stopCh
	l.mutex.Unlock()
	if stopCh != nil {
		l.stopOnce.Do(func() {
			close(stopCh)
		})
	}
}

// clearExpiredItems periodically removes expired entries from the LRU tail.
func (l *InMemoryRateLimiter) clearExpiredItems(interval time.Duration, stopCh <-chan struct{}) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-stopCh:
			return
		case now := <-ticker.C:
			l.deleteExpiredEntries(now)
		}
	}
}

// deleteExpiredEntries walks from the oldest LRU entry, honoring per-entry
// window TTLs so entries with windows longer than l.expirationDuration are
// never evicted early (R12-019).
func (l *InMemoryRateLimiter) deleteExpiredEntries(now time.Time) {
	if l.expirationDuration <= 0 {
		return
	}

	l.mutex.Lock()
	defer l.mutex.Unlock()

	for cur := l.lru.Back(); cur != nil; {
		prev := cur.Prev()
		entry := cur.Value.(*rateLimitEntry)
		idle := now.Sub(entry.lastActive)
		if idle < l.expirationDuration {
			return
		}
		ttl := entry.ttl
		if ttl < l.expirationDuration {
			ttl = l.expirationDuration
		}
		if idle >= ttl {
			delete(l.store, entry.key)
			l.lru.Remove(cur)
			entry.element = nil
			entry.requests.clear()
		}
		cur = prev
	}
}

const maxInMemoryRateLimitEntries = 100000

// touchEntry returns the key's bucket, creating it on demand, and marks it as
// the most recently active key. The caller must hold the mutex.
func (l *InMemoryRateLimiter) touchEntry(key string, now time.Time, windowDuration time.Duration) *rateLimitEntry {
	ttl := l.expirationDuration
	if windowDuration > ttl {
		ttl = windowDuration
	}
	entry, ok := l.store[key]
	if !ok {
		if len(l.store) >= maxInMemoryRateLimitEntries {
			// First reclaim genuinely expired buckets (honoring per-entry TTL).
			// The LRU is ordered by lastActive, and every entry's effective TTL
			// is at least l.expirationDuration, so we can break in O(1) once the
			// tail entry is still within l.expirationDuration.
			for cur := l.lru.Back(); cur != nil && len(l.store) >= maxInMemoryRateLimitEntries; {
				prev := cur.Prev()
				victim := cur.Value.(*rateLimitEntry)
				if l.expirationDuration > 0 && now.Sub(victim.lastActive) < l.expirationDuration {
					break
				}
				if l.reservations[victim.key] == 0 {
					vttl := victim.ttl
					if vttl < l.expirationDuration {
						vttl = l.expirationDuration
					}
					if vttl > 0 && now.Sub(victim.lastActive) >= vttl {
						delete(l.store, victim.key)
						l.lru.Remove(cur)
						victim.element = nil
						victim.requests.clear()
					}
				}
				cur = prev
			}
			if len(l.store) >= maxInMemoryRateLimitEntries {
				if l.failClosedOnCap {
					return nil
				}
				for cur := l.lru.Back(); cur != nil && len(l.store) >= maxInMemoryRateLimitEntries; {
					prev := cur.Prev()
					victim := cur.Value.(*rateLimitEntry)
					if l.reservations[victim.key] == 0 {
						delete(l.store, victim.key)
						l.lru.Remove(cur)
						victim.element = nil
						victim.requests.clear()
					}
					cur = prev
				}
				if len(l.store) >= maxInMemoryRateLimitEntries {
					return nil
				}
			}
		}
		entry = &rateLimitEntry{
			key:        key,
			lastActive: now,
			ttl:        ttl,
		}
		entry.element = l.lru.PushFront(entry)
		l.store[key] = entry
		return entry
	}
	entry.lastActive = now
	if ttl > entry.ttl {
		entry.ttl = ttl
	}
	l.lru.MoveToFront(entry.element)
	return entry
}

// Request parameter duration's unit is seconds
func (l *InMemoryRateLimiter) Request(key string, maxRequestNum int, duration int64) bool {
	l.mutex.Lock()
	defer l.mutex.Unlock()

	now := time.Now()
	entry := l.touchEntry(key, now, time.Duration(duration)*time.Second)
	if entry == nil {
		return false
	}
	entry.requests.removeExpired(now.Unix(), duration)

	allowed := entry.requests.length < maxRequestNum
	if allowed {
		entry.requests.append(now.Unix())
	}

	return allowed
}

// RateLimitReservation counts an active request towards admission until its
// outcome is known. Failed requests release the slot without consuming quota.
type RateLimitReservation struct {
	limiter  *InMemoryRateLimiter
	key      string
	duration int64
	once     sync.Once
}

// Reserve admits a request when the key's accepted requests plus its in-flight
// reservations stay below maxRequests. It returns nil when the key is saturated.
func (l *InMemoryRateLimiter) Reserve(key string, maxRequests int, duration int64) *RateLimitReservation {
	l.mutex.Lock()
	defer l.mutex.Unlock()

	now := time.Now()
	entry := l.touchEntry(key, now, time.Duration(duration)*time.Second)
	if entry == nil {
		return nil
	}
	entry.requests.removeExpired(now.Unix(), duration)
	if entry.requests.length+l.reservations[key] >= maxRequests {
		return nil
	}
	l.reservations[key]++
	return &RateLimitReservation{limiter: l, key: key, duration: duration}
}

// Complete releases the reservation. A successful outcome records the request
// in the key's sliding window; a failed one only frees the slot.
func (r *RateLimitReservation) Complete(success bool) {
	if r == nil {
		return
	}
	r.once.Do(func() {
		l := r.limiter
		l.mutex.Lock()
		defer l.mutex.Unlock()
		l.reservations[r.key]--
		if l.reservations[r.key] == 0 {
			delete(l.reservations, r.key)
		}
		if success {
			now := time.Now()
			if entry := l.touchEntry(r.key, now, time.Duration(r.duration)*time.Second); entry != nil {
				entry.requests.append(now.Unix())
			}
		}
	})
}
