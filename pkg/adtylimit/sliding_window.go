package adtylimit

import (
	"container/list"
	"context"
	"errors"
	"math"
	"sync"
	"sync/atomic"
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	defaultMaxSlidingWindowEntries  = 100000
	slidingWindowMinInflightLeaseMs = int64(5 * 60 * 1000)
	slidingWindowMaxInflightLeaseMs = int64(24 * 60 * 60 * 1000)
)

type slidingWindowRequest struct {
	next      *slidingWindowRequest
	timestamp int64
}

type slidingWindowQueue struct {
	head   *slidingWindowRequest
	tail   *slidingWindowRequest
	length int
}

func (q *slidingWindowQueue) append(timestamp int64) {
	req := &slidingWindowRequest{timestamp: timestamp}
	if q.tail == nil {
		q.head = req
		q.tail = req
	} else {
		q.tail.next = req
		q.tail = req
	}
	q.length++
}

func (q *slidingWindowQueue) removeExpired(now int64, duration int64) {
	if q.head == nil || now-q.head.timestamp < duration {
		return
	}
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

func (q *slidingWindowQueue) clear() {
	q.head = nil
	q.tail = nil
	q.length = 0
}

type slidingWindowEntry struct {
	lastActive time.Time
	ttl        time.Duration
	element    *list.Element
	requests   slidingWindowQueue
	key        string
}

// SlidingWindowLimiter implements an in-memory sliding-window limiter with
// idle-key LRU eviction and in-flight request reservations.
type SlidingWindowLimiter struct {
	initialized        atomic.Bool
	store              map[string]*slidingWindowEntry
	lru                *list.List
	reservations       map[string]int
	mutex              sync.Mutex
	expirationDuration time.Duration
	failClosedOnCap    bool
	maxEntries         int
	nowFn              func() time.Time
	stopCh             chan struct{}
	doneCh             chan struct{}
	stopOnce           sync.Once
}

func (l *SlidingWindowLimiter) maxEntriesLimit() int {
	if l.maxEntries > 0 {
		return l.maxEntries
	}
	return defaultMaxSlidingWindowEntries
}

func (l *SlidingWindowLimiter) now() time.Time {
	if l.nowFn != nil {
		return l.nowFn()
	}
	return time.Now()
}

func (l *SlidingWindowLimiter) ensureStorageLocked() {
	if l.store == nil {
		l.store = make(map[string]*slidingWindowEntry)
	}
	if l.lru == nil {
		l.lru = list.New()
	}
	if l.reservations == nil {
		l.reservations = make(map[string]int)
	}
}

func (l *SlidingWindowLimiter) evictEntryLocked(el *list.Element, entry *slidingWindowEntry) {
	delete(l.store, entry.key)
	l.lru.Remove(el)
	entry.element = nil
	entry.requests.clear()
}

// SetFailClosedOnCap configures whether new keys are rejected instead of
// evicting live buckets when the limiter reaches capacity.
func (l *SlidingWindowLimiter) SetFailClosedOnCap(enabled bool) {
	l.mutex.Lock()
	l.failClosedOnCap = enabled
	l.mutex.Unlock()
}

// Init initializes the limiter once and starts its background expiration loop
// when expirationDuration > 0. Repeated calls leave the first configuration unchanged.
func (l *SlidingWindowLimiter) Init(expirationDuration time.Duration) {
	if l.initialized.Load() {
		return
	}
	l.mutex.Lock()
	defer l.mutex.Unlock()

	if l.initialized.Load() {
		return
	}
	l.ensureStorageLocked()
	l.expirationDuration = expirationDuration
	if expirationDuration > 0 && l.stopCh == nil {
		stopCh := make(chan struct{})
		doneCh := make(chan struct{})
		l.stopCh = stopCh
		l.doneCh = doneCh
		go l.clearExpiredItems(expirationDuration, stopCh, doneCh)
	}
	l.initialized.Store(true)
}

// Close stops the background cleanup goroutine if running and waits for it to
// exit. Safe to call multiple times or on an uninitialized limiter.
func (l *SlidingWindowLimiter) Close() {
	l.mutex.Lock()
	stopCh := l.stopCh
	doneCh := l.doneCh
	l.mutex.Unlock()
	if stopCh != nil {
		l.stopOnce.Do(func() {
			close(stopCh)
			if doneCh != nil {
				<-doneCh
			}
		})
	}
}

func (l *SlidingWindowLimiter) clearExpiredItems(interval time.Duration, stopCh <-chan struct{}, doneCh chan<- struct{}) {
	defer close(doneCh)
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

func (l *SlidingWindowLimiter) deleteExpiredEntries(now time.Time) {
	l.mutex.Lock()
	defer l.mutex.Unlock()
	if l.expirationDuration <= 0 || l.lru == nil {
		return
	}
	for cur := l.lru.Back(); cur != nil; {
		prev := cur.Prev()
		entry := cur.Value.(*slidingWindowEntry)
		idle := now.Sub(entry.lastActive)
		if idle < l.expirationDuration {
			return
		}
		ttl := max(entry.ttl, l.expirationDuration)
		if idle >= ttl {
			l.evictEntryLocked(cur, entry)
		}
		cur = prev
	}
}

func (l *SlidingWindowLimiter) touchEntryLocked(key string, now time.Time, windowDuration time.Duration) *slidingWindowEntry {
	l.ensureStorageLocked()
	ttl := max(l.expirationDuration, windowDuration)
	if entry, ok := l.store[key]; ok {
		entry.lastActive = now
		if ttl > entry.ttl {
			entry.ttl = ttl
		}
		l.lru.MoveToFront(entry.element)
		return entry
	}

	capLimit := l.maxEntriesLimit()
	if len(l.store) >= capLimit {
		// Reclaim genuinely expired unreserved buckets first (LRU ordered by lastActive).
		for cur := l.lru.Back(); cur != nil && len(l.store) >= capLimit; {
			prev := cur.Prev()
			victim := cur.Value.(*slidingWindowEntry)
			if l.expirationDuration > 0 && now.Sub(victim.lastActive) < l.expirationDuration {
				break
			}
			if l.reservations[victim.key] == 0 {
				vttl := max(victim.ttl, l.expirationDuration)
				if vttl > 0 && now.Sub(victim.lastActive) >= vttl {
					l.evictEntryLocked(cur, victim)
				}
			}
			cur = prev
		}
		if len(l.store) >= capLimit {
			if l.failClosedOnCap {
				return nil
			}
			for cur := l.lru.Back(); cur != nil && len(l.store) >= capLimit; {
				prev := cur.Prev()
				victim := cur.Value.(*slidingWindowEntry)
				if l.reservations[victim.key] == 0 {
					l.evictEntryLocked(cur, victim)
				}
				cur = prev
			}
			if len(l.store) >= capLimit {
				return nil
			}
		}
	}

	entry := &slidingWindowEntry{
		key:        key,
		lastActive: now,
		ttl:        ttl,
	}
	entry.element = l.lru.PushFront(entry)
	l.store[key] = entry
	return entry
}

// Request admits a request against a sliding window of duration seconds.
func (l *SlidingWindowLimiter) Request(key string, maxRequestNum int, duration int64) bool {
	l.mutex.Lock()
	defer l.mutex.Unlock()

	now := l.now()
	entry := l.touchEntryLocked(key, now, time.Duration(duration)*time.Second)
	if entry == nil {
		return false
	}
	entry.requests.removeExpired(now.Unix(), duration)
	if entry.requests.length >= maxRequestNum {
		return false
	}
	entry.requests.append(now.Unix())
	return true
}

// SlidingWindowReservation tracks an in-flight request until its outcome is known.
// Failed requests release the slot without consuming sliding-window quota.
type SlidingWindowReservation struct {
	limiter  *SlidingWindowLimiter
	key      string
	duration int64
	once     sync.Once
}

// Reserve admits a request when accepted requests plus active reservations stay
// below maxRequests. Returns nil when the key is saturated.
func (l *SlidingWindowLimiter) Reserve(key string, maxRequests int, duration int64) *SlidingWindowReservation {
	l.mutex.Lock()
	defer l.mutex.Unlock()

	now := l.now()
	entry := l.touchEntryLocked(key, now, time.Duration(duration)*time.Second)
	if entry == nil {
		return nil
	}
	entry.requests.removeExpired(now.Unix(), duration)
	if entry.requests.length+l.reservations[key] >= maxRequests {
		return nil
	}
	l.reservations[key]++
	return &SlidingWindowReservation{limiter: l, key: key, duration: duration}
}

// Complete releases the reservation. Successful outcomes record the request in
// the sliding window; failed outcomes only release the in-flight slot.
func (r *SlidingWindowReservation) Complete(success bool) {
	if r == nil {
		return
	}
	r.once.Do(func() {
		l := r.limiter
		l.mutex.Lock()
		defer l.mutex.Unlock()
		l.reservations[r.key]--
		if l.reservations[r.key] <= 0 {
			delete(l.reservations, r.key)
		}
		if success {
			now := l.now()
			if entry := l.touchEntryLocked(r.key, now, time.Duration(r.duration)*time.Second); entry != nil {
				entry.requests.append(now.Unix())
			}
		}
	})
}

var redisSlidingWindowReserveScript = redis.NewScript(`
if redis.replicate_commands then
  redis.replicate_commands()
end
local winKey = KEYS[1]
local inflightKey = KEYS[2]
local maxCount = tonumber(ARGV[1])
local durationMs = tonumber(ARGV[2])
local leaseMs = tonumber(ARGV[3])
local reqID = ARGV[4]

if maxCount <= 0 or durationMs <= 0 then
	return 1
end

local t = redis.call('TIME')
local nowMs = tonumber(t[1]) * 1000 + math.floor(tonumber(t[2]) / 1000)

redis.call('ZREMRANGEBYSCORE', winKey, '-inf', nowMs - durationMs)
redis.call('ZREMRANGEBYSCORE', inflightKey, '-inf', nowMs)

local completed = redis.call('ZCARD', winKey)
local inflight = redis.call('ZCARD', inflightKey)
if completed + inflight >= maxCount then
	return 0
end

redis.call('ZADD', inflightKey, nowMs + leaseMs, reqID)
local ttlSec = math.max(1, math.ceil(leaseMs / 1000) + 60)
redis.call('EXPIRE', inflightKey, ttlSec)
return 1
`)

var redisSlidingWindowCompleteScript = redis.NewScript(`
if redis.replicate_commands then
  redis.replicate_commands()
end
local winKey = KEYS[1]
local inflightKey = KEYS[2]
local reqID = ARGV[1]
local succeeded = tonumber(ARGV[2])
local durationMs = tonumber(ARGV[3])

redis.call('ZREM', inflightKey, reqID)
if succeeded == 1 and durationMs > 0 then
	local t = redis.call('TIME')
	local nowMs = tonumber(t[1]) * 1000 + math.floor(tonumber(t[2]) / 1000)
	redis.call('ZREMRANGEBYSCORE', winKey, '-inf', nowMs - durationMs)
	redis.call('ZADD', winKey, nowMs, reqID)
	local ttlSec = math.max(1, math.ceil(durationMs / 1000) + 60)
	redis.call('EXPIRE', winKey, ttlSec)
end
return 1
`)

func slidingWindowDurationMs(durationSeconds int64) int64 {
	if durationSeconds <= 0 {
		return 0
	}
	if durationSeconds > math.MaxInt64/1000 {
		return math.MaxInt64
	}
	return durationSeconds * 1000
}

// ReserveSlidingWindowRedis atomically reserves an in-flight slot against a
// Redis sliding window (winKey + inflightKey) so concurrent bursts cannot exceed
// maxCount before request outcomes are known.
func ReserveSlidingWindowRedis(parentCtx context.Context, client *redis.Client, winKey, inflightKey string, maxCount int, durationSeconds int64, reqID string) (bool, error) {
	if maxCount <= 0 || durationSeconds <= 0 {
		return true, nil
	}
	if client == nil {
		return false, errors.New("Redis client is not initialized")
	}
	if winKey == "" || inflightKey == "" || reqID == "" {
		return false, errors.New("sliding window reservation key or request id is empty")
	}
	durationMs := slidingWindowDurationMs(durationSeconds)
	leaseMs := min(max(durationMs, slidingWindowMinInflightLeaseMs), slidingWindowMaxInflightLeaseMs)

	ctx, cancel := redisTimeoutContext(parentCtx)
	defer cancel()
	res, err := redisSlidingWindowReserveScript.Run(ctx, client, []string{winKey, inflightKey}, maxCount, durationMs, leaseMs, reqID).Int()
	if err != nil {
		return false, err
	}
	return res == 1, nil
}

// CompleteSlidingWindowRedis releases reqID from inflightKey and, when succeeded
// is true, promotes it into winKey for durationSeconds.
func CompleteSlidingWindowRedis(parentCtx context.Context, client *redis.Client, winKey, inflightKey string, durationSeconds int64, reqID string, succeeded bool) error {
	if client == nil {
		return errors.New("Redis client is not initialized")
	}
	if winKey == "" || inflightKey == "" || reqID == "" {
		return nil
	}
	flag := 0
	if succeeded {
		flag = 1
	}
	ctx, cancel := redisTimeoutContext(parentCtx)
	defer cancel()
	return redisSlidingWindowCompleteScript.Run(ctx, client, []string{winKey, inflightKey}, reqID, flag, slidingWindowDurationMs(durationSeconds)).Err()
}
