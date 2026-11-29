package adtylimit

import (
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMemoryStoreLimitZeroAndCleanup(t *testing.T) {
	store := NewMemoryStore()
	now := time.Unix(1_700_000_000, 0)

	// S06-P3-02: limit <= 0 must be rejected without leaving an empty user map in s.running.
	ok, err := store.Acquire(42, "req-0", 0, now, time.Minute)
	require.NoError(t, err)
	assert.False(t, ok)

	store.mu.Lock()
	_, exists := store.running[42]
	store.mu.Unlock()
	assert.False(t, exists, "limit <= 0 should not allocate an empty map entry")

	ok, err = store.Acquire(42, "req-neg", -5, now, time.Minute)
	require.NoError(t, err)
	assert.False(t, ok)

	// Acquire, expire, and release clean up empty maps cleanly.
	ok, err = store.Acquire(7, "req-1", 1, now, time.Minute)
	require.NoError(t, err)
	assert.True(t, ok)

	// Over limit while active.
	ok, err = store.Acquire(7, "req-2", 1, now.Add(30*time.Second), time.Minute)
	require.NoError(t, err)
	assert.False(t, ok)

	// After expiry, acquiring again succeeds and expired member is purged.
	ok, err = store.Acquire(7, "req-2", 1, now.Add(2*time.Minute), time.Minute)
	require.NoError(t, err)
	assert.True(t, ok)

	require.NoError(t, store.Release(7, "req-2"))
	store.mu.Lock()
	_, exists = store.running[7]
	store.mu.Unlock()
	assert.False(t, exists)
}

func TestCheckOrderAndCheckKeyIsolation(t *testing.T) {
	store := NewMemoryStore()
	now := time.Unix(1_700_000_010, 0)
	minute := MinuteOf(now)
	assert.Equal(t, int64(30), RetryAfter(now))

	limits := Limits{RPM: 2, TPM: 100, Concurrency: 1}

	rel1, reason, err := Check(store, 10, limits, "m1", now)
	require.NoError(t, err)
	assert.Equal(t, ReasonNone, reason)
	require.NotNil(t, rel1)

	// Second concurrent request is rejected on concurrency BEFORE consuming RPM.
	rel2, reason, err := Check(store, 10, limits, "m2", now)
	require.NoError(t, err)
	assert.Equal(t, ReasonConcurrency, reason)
	assert.Nil(t, rel2)

	// Release first request; second request should still pass RPM (count becomes 2 <= 2).
	rel1()
	rel2, reason, err = Check(store, 10, limits, "m2", now)
	require.NoError(t, err)
	assert.Equal(t, ReasonNone, reason)
	require.NotNil(t, rel2)
	rel2()

	// Third request exceeds RPM (count 3 > 2) and automatically releases its concurrency slot.
	rel3, reason, err := Check(store, 10, limits, "m3", now)
	require.NoError(t, err)
	assert.Equal(t, ReasonRPM, reason)
	assert.Nil(t, rel3)

	// Confirm concurrency slot was rolled back on RPM rejection.
	ok, err := store.Acquire(10, "probe", 1, now, time.Minute)
	require.NoError(t, err)
	assert.True(t, ok)
	require.NoError(t, store.Release(10, "probe"))

	// TPM limit blocks subsequent calls.
	require.NoError(t, store.AddTPM(10, minute, 100))
	_, reason, err = Check(store, 10, limits, "m4", now)
	require.NoError(t, err)
	assert.Equal(t, ReasonTPM, reason)

	// Per-key CheckKey uses negative subject IDs so tokenID=10 does not collide with userID=10.
	assert.Equal(t, -10, KeySubjectID(10))
	assert.Equal(t, 0, KeySubjectID(0))
	keyRel, keyReason, err := CheckKey(store, 10, limits, "k1", now)
	require.NoError(t, err)
	assert.Equal(t, ReasonNone, keyReason)
	require.NotNil(t, keyRel)
	keyRel()

	require.NoError(t, store.AddTPM(KeySubjectID(10), minute, 100))
	_, keyReason, err = CheckKey(store, 10, limits, "k2", now)
	require.NoError(t, err)
	assert.Equal(t, ReasonTPM, keyReason)

	// R2-A-P1-2: SeedIfMissingOrHigher must persist the higher value into the memory bucket.
	var memBucket MemoryMinuteBucket
	assert.Equal(t, int64(5), memBucket.Add(42, minute, 5))
	assert.Equal(t, int64(50), memBucket.SeedIfMissingOrHigher(42, minute, 50))
	got, ok := memBucket.Get(42, minute)
	assert.True(t, ok)
	assert.Equal(t, int64(50), got)
}

func TestLeaseMaxDurationStopsRenewalAndReleases(t *testing.T) {
	prevMax := MaxConcurrencyLeaseDuration()
	SetMaxConcurrencyLeaseDuration(2 * time.Hour)
	t.Cleanup(func() {
		SetMaxConcurrencyLeaseDuration(prevMax)
	})

	store := NewMemoryStore()
	start := time.Unix(1_700_000_000, 0)

	// Acquire a leaked lease started 3 hours before tickNow, and a fresh lease started 30 min before.
	ok, err := store.Acquire(101, "leaked", 1, start, ConcurrencyTTL)
	require.NoError(t, err)
	require.True(t, ok)
	relLeaked := trackActiveLease(store, 101, "leaked", start)
	t.Cleanup(relLeaked)

	freshStart := start.Add(2*time.Hour + 30*time.Minute)
	ok, err = store.Acquire(102, "fresh", 1, freshStart, ConcurrencyTTL)
	require.NoError(t, err)
	require.True(t, ok)
	relFresh := trackActiveLease(store, 102, "fresh", freshStart)
	t.Cleanup(relFresh)

	tickNow := start.Add(3 * time.Hour)
	renewAllActiveLeases(tickNow)

	// Leaked lease exceeded max duration (3h >= 2h): stopped renewing, removed from active map, and released.
	ok, err = store.Acquire(101, "replacement", 1, tickNow, ConcurrencyTTL)
	require.NoError(t, err)
	assert.True(t, ok, "expired lease should have been released from store")
	require.NoError(t, store.Release(101, "replacement"))

	// Fresh lease (age 30m < 2h) was renewed and still holds the concurrency slot.
	ok, err = store.Acquire(102, "blocked", 1, tickNow.Add(10*time.Minute), ConcurrencyTTL)
	require.NoError(t, err)
	assert.False(t, ok, "fresh lease should remain active after renewal")
}

func TestRedisStoreWithMiniredis(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	store := NewRedisStore(rdb)
	now := time.Now()
	minute := MinuteOf(now)

	cnt, err := store.IncrRPM(5, minute)
	require.NoError(t, err)
	assert.Equal(t, int64(1), cnt)

	cnt, err = store.IncrRPM(5, minute)
	require.NoError(t, err)
	assert.Equal(t, int64(2), cnt)

	tpm, err := store.TPM(5, minute)
	require.NoError(t, err)
	assert.Equal(t, int64(0), tpm)

	require.NoError(t, store.AddTPM(5, minute, 250))
	tpm, err = store.TPM(5, minute)
	require.NoError(t, err)
	assert.Equal(t, int64(250), tpm)

	ok, err := store.Acquire(5, "r1", 1, now, time.Minute)
	require.NoError(t, err)
	assert.True(t, ok)

	ok, err = store.Acquire(5, "r2", 1, now, time.Minute)
	require.NoError(t, err)
	assert.False(t, ok)

	// Renew and RenewBatch (including NOSCRIPT reload path) succeed cleanly.
	require.NoError(t, store.Renew(5, "r1", now, time.Minute))
	require.NoError(t, store.RenewBatch([]leaseBatchEntry{
		{userID: 5, member: "r1", now: now},
	}, time.Minute))

	require.NoError(t, store.Release(5, "r1"))
	ok, err = store.Acquire(5, "r2", 1, now, time.Minute)
	require.NoError(t, err)
	assert.True(t, ok)
}
