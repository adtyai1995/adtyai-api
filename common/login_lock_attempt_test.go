package common

import (
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// inMemoryLoginLock runs a test against the per-process counters. Without Redis
// configured the lock keeps its state in memory; with Redis enabled but not
// connected it fails closed, which is a different, already covered, behavior.
func inMemoryLoginLock(t *testing.T) {
	t.Helper()
	previousEnabled, previousClient := RedisEnabled, RDB
	RedisEnabled, RDB = false, nil
	ResetLoginFailuresForTest()
	t.Cleanup(func() {
		ResetLoginFailuresForTest()
		RedisEnabled, RDB = previousEnabled, previousClient
	})
}

func TestLoginAttemptSlotsBoundConcurrentGuessesToTheLockLimit(t *testing.T) {
	inMemoryLoginLock(t)
	// A burst of requests for one account that all arrive before any failure is
	// counted: only LoginLockLimit of them may reach the password comparison.
	const burst = 60
	var (
		wg       sync.WaitGroup
		mu       sync.Mutex
		granted  []*LoginAttempt
		start    = make(chan struct{})
		accepted int
	)
	for i := 0; i < burst; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			attempt, ok := BeginLoginAttempt("burst-user", 0, 4242)
			if !ok {
				return
			}
			mu.Lock()
			accepted++
			granted = append(granted, attempt)
			mu.Unlock()
		}()
	}
	close(start)
	wg.Wait()

	assert.Equal(t, LoginLockLimit, accepted)

	// Slots returned without a failure (a correct password, say) are reusable.
	for _, attempt := range granted {
		attempt.Done()
	}
	again, ok := BeginLoginAttempt("burst-user", 0, 4242)
	require.True(t, ok)
	again.Done()
}

func TestLoginAttemptSlotsCountRecordedFailuresAndBothScopes(t *testing.T) {
	inMemoryLoginLock(t)

	for i := 0; i < LoginLockLimit-2; i++ {
		require.NoError(t, RecordLoginFailureForSite("counted-user", 0))
	}
	first, ok := BeginLoginAttempt("counted-user", 0, 0)
	require.True(t, ok)
	second, ok := BeginLoginAttempt("counted-user", 0, 0)
	require.True(t, ok)
	// Failures plus attempts in flight now equal the limit.
	_, ok = BeginLoginAttempt("counted-user", 0, 0)
	assert.False(t, ok)

	first.Done()
	second.Done()
	third, ok := BeginLoginAttempt("counted-user", 0, 0)
	require.True(t, ok)
	third.Done()

	// The account ID scope is counted too: when the ID is out of attempts the
	// identifier scope it took first is handed back.
	for i := 0; i < LoginLockLimit; i++ {
		require.NoError(t, RecordLoginFailureUser(77))
	}
	_, ok = BeginLoginAttempt("fresh-identifier", 0, 77)
	assert.False(t, ok)
	for i := 0; i < LoginLockLimit; i++ {
		attempt, ok := BeginLoginAttempt("fresh-identifier", 0, 0)
		require.True(t, ok, "attempt %d must not be held by the refused request", i)
		attempt.Done()
	}
}

func TestLoginAttemptDoneIsSafeToRepeat(t *testing.T) {
	inMemoryLoginLock(t)

	attempt, ok := BeginLoginAttempt("repeat-user", 0, 0)
	require.True(t, ok)
	attempt.Done()
	attempt.Done()
	var none *LoginAttempt
	none.Done()

	granted := make([]*LoginAttempt, 0, LoginLockLimit)
	for i := 0; i < LoginLockLimit; i++ {
		next, ok := BeginLoginAttempt("repeat-user", 0, 0)
		require.True(t, ok)
		granted = append(granted, next)
	}
	_, ok = BeginLoginAttempt("repeat-user", 0, 0)
	assert.False(t, ok, "a repeated Done must not return more slots than were taken")
	for _, held := range granted {
		held.Done()
	}
}
