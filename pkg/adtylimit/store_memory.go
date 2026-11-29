package adtylimit

import (
	"sync"
	"sync/atomic"
	"time"
)

// MemoryStore 把计数存在进程内存里，只适合单实例。分钟桶只留当前和上一分钟。
type MemoryStore struct {
	handleID atomic.Uint64
	mu       sync.Mutex
	rpm      map[int64]map[int]int64
	tpm      map[int64]map[int]int64
	running  map[int]map[string]time.Time
}

// NewMemoryStore 建一个空的内存计数。
func NewMemoryStore() *MemoryStore {
	s := &MemoryStore{
		rpm:     map[int64]map[int]int64{},
		tpm:     map[int64]map[int]int64{},
		running: map[int]map[string]time.Time{},
	}
	s.handleID.Store(nextStoreHandleID.Add(1))
	return s
}

func (s *MemoryStore) storeHandleID() uint64 {
	return allocateStoreHandleID(&s.handleID)
}

// bucket 取这一分钟的桶，顺手删掉更早的桶；调用方持有锁。
func bucket(buckets map[int64]map[int]int64, minute int64) map[int]int64 {
	for old := range buckets {
		if old < minute-1 {
			delete(buckets, old)
		}
	}
	counts := buckets[minute]
	if counts == nil {
		counts = map[int]int64{}
		buckets[minute] = counts
	}
	return counts
}

func (s *MemoryStore) IncrRPM(userID int, minute int64) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	counts := bucket(s.rpm, minute)
	counts[userID]++
	return counts[userID], nil
}

func (s *MemoryStore) TPM(userID int, minute int64) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.tpm[minute][userID], nil
}

func (s *MemoryStore) AddTPM(userID int, minute int64, tokens int64) error {
	if tokens <= 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	bucket(s.tpm, minute)[userID] += tokens
	return nil
}

func (s *MemoryStore) Renew(userID int, member string, now time.Time, ttl time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	members := s.running[userID]
	if members == nil {
		return nil
	}
	current, exists := members[member]
	if !exists {
		return nil
	}
	if next := now.Add(ttl); next.After(current) {
		members[member] = next
	}
	return nil
}

func (s *MemoryStore) RenewBatch(entries []leaseBatchEntry, ttl time.Duration) error {
	if len(entries) == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, entry := range entries {
		members := s.running[entry.userID]
		if members == nil {
			continue
		}
		current, exists := members[entry.member]
		if !exists {
			continue
		}
		if next := entry.now.Add(ttl); next.After(current) {
			members[entry.member] = next
		}
	}
	return nil
}

func (s *MemoryStore) Acquire(userID int, member string, limit int, now time.Time, ttl time.Duration) (bool, error) {
	if limit <= 0 {
		return false, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	members := s.running[userID]
	if members != nil {
		for name, expireAt := range members {
			if !expireAt.After(now) {
				delete(members, name)
			}
		}
		if len(members) == 0 {
			delete(s.running, userID)
			members = nil
		}
	}
	if len(members) >= limit {
		return false, nil
	}
	if members == nil {
		members = map[string]time.Time{}
		s.running[userID] = members
	}
	members[member] = now.Add(ttl)
	return true, nil
}

func (s *MemoryStore) Release(userID int, member string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if members := s.running[userID]; members != nil {
		delete(members, member)
		if len(members) == 0 {
			delete(s.running, userID)
		}
	}
	return nil
}

// ScopedConcurrencyLimiter enforces an optional global cap and per-key cap on
// in-flight operations in process memory. A non-positive cap disables that check.
type ScopedConcurrencyLimiter struct {
	mu     sync.Mutex
	global int
	byKey  map[string]int
}

// NewScopedConcurrencyLimiter creates an empty ScopedConcurrencyLimiter.
func NewScopedConcurrencyLimiter() *ScopedConcurrencyLimiter {
	return &ScopedConcurrencyLimiter{byKey: make(map[string]int)}
}

// Acquire reserves one global and one per-key slot. When admitted, the caller
// must invoke the returned release function (safe to call multiple times).
func (l *ScopedConcurrencyLimiter) Acquire(key string, maxGlobal, maxPerKey int) (func(), bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if (maxGlobal > 0 && l.global >= maxGlobal) || (maxPerKey > 0 && l.byKey[key] >= maxPerKey) {
		return nil, false
	}
	if l.byKey == nil {
		l.byKey = make(map[string]int)
	}
	l.global++
	l.byKey[key]++
	var once sync.Once
	return func() {
		once.Do(func() {
			l.mu.Lock()
			defer l.mu.Unlock()
			l.global--
			l.byKey[key]--
			if l.byKey[key] <= 0 {
				delete(l.byKey, key)
			}
		})
	}, true
}
