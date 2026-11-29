package common

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBoundedGoPoolEnforcesConcurrencyLimit(t *testing.T) {
	pool := newBoundedGoPool("test.bounded", 2, nil)

	var (
		inFlight    atomic.Int32
		maxInFlight atomic.Int32
		completed   atomic.Int32
		wg          sync.WaitGroup
	)
	started := make(chan struct{}, 2)
	release := make(chan struct{})

	const total = 8
	wg.Add(total)
	go func() {
		for i := range total {
			pool.Go(func() {
				defer wg.Done()
				cur := inFlight.Add(1)
				for {
					prev := maxInFlight.Load()
					if cur <= prev || maxInFlight.CompareAndSwap(prev, cur) {
						break
					}
				}
				if i < 2 {
					started <- struct{}{}
					<-release
				}
				inFlight.Add(-1)
				completed.Add(1)
			})
		}
	}()

	// Wait for the first 2 slots to fill, then verify no 3rd task runs while blocked.
	<-started
	<-started
	assert.Equal(t, int32(2), inFlight.Load())
	assert.LessOrEqual(t, maxInFlight.Load(), int32(2))

	close(release)
	wg.Wait()

	assert.Equal(t, int32(total), completed.Load())
	assert.Equal(t, int32(0), inFlight.Load())
	assert.LessOrEqual(t, maxInFlight.Load(), int32(2))
}

func TestBoundedGoPoolRecoversPanicAndReleasesSlot(t *testing.T) {
	var (
		mu       sync.Mutex
		messages []string
	)
	logged := make(chan struct{}, 1)
	restore := SetSysLogSink(func(level, message string) {
		mu.Lock()
		messages = append(messages, level+":"+message)
		mu.Unlock()
		select {
		case logged <- struct{}{}:
		default:
		}
	})
	t.Cleanup(restore)

	pool := newBoundedGoPool("test.panic", 1, nil)
	pool.Go(func() {
		panic("boom")
	})
	<-logged

	// Slot must be released even after panic so a subsequent task completes.
	doneNext := make(chan struct{})
	pool.CtxGo(nil, func() {
		close(doneNext)
	})
	<-doneNext

	// Nil functions must be no-ops without consuming a slot.
	pool.Go(nil)
	pool.CtxGo(context.Background(), nil)

	doneFinal := make(chan struct{})
	pool.Go(func() {
		close(doneFinal)
	})
	<-doneFinal

	mu.Lock()
	defer mu.Unlock()
	require.NotEmpty(t, messages)
	assert.Contains(t, messages[0], "ERROR:panic in test.panic: boom")
}

func TestRelayCtxGoPanicNotifiesStopChan(t *testing.T) {
	var (
		mu       sync.Mutex
		messages []string
	)
	logged := make(chan struct{}, 2)
	restore := SetSysLogSink(func(level, message string) {
		mu.Lock()
		messages = append(messages, level+":"+message)
		mu.Unlock()
		logged <- struct{}{}
	})
	t.Cleanup(restore)

	stopChan := make(chan bool, 1)
	ctx := context.WithValue(context.Background(), "stop_chan", stopChan)
	RelayCtxGo(ctx, func() {
		panic("scanner crashed")
	})

	stopped := <-stopChan
	assert.True(t, stopped)
	<-logged

	// Closed stop_chan must not double-panic inside the panic handler.
	closedChan := make(chan bool)
	close(closedChan)
	RelayCtxGo(context.WithValue(context.Background(), "stop_chan", closedChan), func() {
		panic("closed stop chan")
	})
	<-logged

	// Exported helpers run safely.
	var wg sync.WaitGroup
	wg.Add(3)
	Go(func() { wg.Done() })
	SafeGo(func() { wg.Done() })
	RelayGo(func() { wg.Done() })
	wg.Wait()

	mu.Lock()
	defer mu.Unlock()
	require.Len(t, messages, 2)
	assert.Contains(t, messages[0], "panic in gopool.RelayPool: scanner crashed")
	assert.Contains(t, messages[1], "panic in gopool.RelayPool: closed stop chan")
}
