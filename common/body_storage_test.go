package common

import (
	"bytes"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDiskCacheAtomicReservationAndDecrementClamp(t *testing.T) {
	origCfg := GetDiskCacheConfig()
	t.Cleanup(func() {
		SetDiskCacheConfig(origCfg)
		ResetDiskCacheUsage()
		ResetDiskCacheStats()
	})

	SetDiskCacheConfig(DiskCacheConfig{
		Enabled:     true,
		ThresholdMB: 1,
		MaxSizeMB:   2, // 2 MiB cap
		Path:        t.TempDir(),
	})
	ResetDiskCacheUsage()

	const chunk = 512 << 10 // 512 KiB -> at most 4 reservations fit in 2 MiB
	var (
		wg        sync.WaitGroup
		mu        sync.Mutex
		succeeded int
	)
	for range 16 {
		wg.Go(func() {
			if ReserveDiskCacheBytes(chunk) {
				mu.Lock()
				succeeded++
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	assert.Equal(t, 4, succeeded)
	assert.Equal(t, int64(2<<20), GetDiskCacheStats().CurrentDiskUsageBytes)

	// Concurrent over-decrements must clamp cleanly at 0 without underflow.
	for range 20 {
		wg.Go(func() {
			DecrementDiskFiles(chunk)
		})
	}
	wg.Wait()
	stats := GetDiskCacheStats()
	assert.Equal(t, int64(0), stats.ActiveDiskFiles)
	assert.Equal(t, int64(0), stats.CurrentDiskUsageBytes)
}

func TestCreateBodyStorageFromReaderChunkedStreaming(t *testing.T) {
	origCfg := GetDiskCacheConfig()
	t.Cleanup(func() {
		SetDiskCacheConfig(origCfg)
		ResetDiskCacheUsage()
		ResetDiskCacheStats()
	})

	SetDiskCacheConfig(DiskCacheConfig{
		Enabled:     true,
		ThresholdMB: 1,
		MaxSizeMB:   4,
		Path:        t.TempDir(),
	})
	ResetDiskCacheUsage()

	// Chunked body below threshold stays in memory.
	smallPayload := bytes.Repeat([]byte("a"), 128<<10)
	smallStorage, err := CreateBodyStorageFromReader(bytes.NewReader(smallPayload), -1, 4<<20)
	require.NoError(t, err)
	assert.False(t, smallStorage.IsDisk())
	gotSmall, err := smallStorage.Bytes()
	require.NoError(t, err)
	assert.Equal(t, smallPayload, gotSmall)
	require.NoError(t, smallStorage.Close())

	// Chunked body >= threshold streams to disk and cleans up stats on Close.
	largePayload := bytes.Repeat([]byte("b"), (1<<20)+(64<<10))
	largeStorage, err := CreateBodyStorageFromReader(bytes.NewReader(largePayload), -1, 4<<20)
	require.NoError(t, err)
	assert.True(t, largeStorage.IsDisk())
	assert.Equal(t, int64(len(largePayload)), largeStorage.Size())
	gotLarge, err := largeStorage.Bytes()
	require.NoError(t, err)
	assert.Equal(t, largePayload, gotLarge)
	assert.Equal(t, int64(1), GetDiskCacheStats().ActiveDiskFiles)
	assert.Equal(t, int64(len(largePayload)), GetDiskCacheStats().CurrentDiskUsageBytes)
	require.NoError(t, largeStorage.Close())
	assert.Equal(t, int64(0), GetDiskCacheStats().ActiveDiskFiles)
	assert.Equal(t, int64(0), GetDiskCacheStats().CurrentDiskUsageBytes)

	// Chunked body exceeding maxBytes must fail with ErrRequestBodyTooLarge and leak no quota.
	oversized := bytes.Repeat([]byte("c"), (2<<20)+10)
	_, err = CreateBodyStorageFromReader(bytes.NewReader(oversized), -1, 2<<20)
	require.Error(t, err)
	assert.True(t, IsRequestBodyTooLargeError(err))
	assert.Equal(t, int64(0), GetDiskCacheStats().ActiveDiskFiles)
	assert.Equal(t, int64(0), GetDiskCacheStats().CurrentDiskUsageBytes)
}
