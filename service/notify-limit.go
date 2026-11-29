package service

import (
	"fmt"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
)

const defaultNotificationLimitDuration = time.Hour

// notifyLimitStore is used for in-memory rate limiting when Redis is disabled.
var (
	notifyLimitMu    sync.Mutex
	notifyLimitStore = make(map[string]limitCount)
	cleanupOnce      sync.Once
)

type limitCount struct {
	Count     int
	Timestamp time.Time
}

func getDuration() time.Duration {
	minute := constant.NotificationLimitDurationMinute
	if minute <= 0 {
		return defaultNotificationLimitDuration
	}
	return time.Duration(minute) * time.Minute
}

// startCleanupTask sweeps expired in-memory counters for the life of the process.
// It must not take a gopool worker: that pool is drained between tests, and a
// worker that sleeps for an hour would never return to zero.
func startCleanupTask() {
	ctx := adtyBackgroundContext()
	go func() {
		ticker := time.NewTicker(time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				now := time.Now()
				duration := getDuration()
				notifyLimitMu.Lock()
				for key, limit := range notifyLimitStore {
					if now.Sub(limit.Timestamp) >= duration {
						delete(notifyLimitStore, key)
					}
				}
				notifyLimitMu.Unlock()
			}
		}
	}()
}

// CheckNotificationLimit checks if the user has exceeded their notification limit
// Returns true if the user can send notification, false if limit exceeded
func CheckNotificationLimit(userId int, notifyType string) (bool, error) {
	if common.RedisEnabled && common.RDB != nil {
		return checkRedisLimit(userId, notifyType)
	}
	return checkMemoryLimit(userId, notifyType)
}

func checkRedisLimit(userId int, notifyType string) (bool, error) {
	ctx, cancel := common.RedisOpContext()
	defer cancel()
	key := fmt.Sprintf("notify_limit:%d:%s", userId, notifyType)

	// SETNX 只在窗口开始时写入过期时间，INCR 会保留原 TTL；放在同一事务里避免产生永不过期的计数
	pipe := common.RDB.TxPipeline()
	pipe.SetNX(ctx, key, 0, getDuration())
	incr := pipe.Incr(ctx, key)
	if _, err := pipe.Exec(ctx); err != nil {
		return false, fmt.Errorf("failed to increment notification count: %w", err)
	}

	count := incr.Val()
	return count <= int64(constant.NotifyLimitCount), nil
}

func checkMemoryLimit(userId int, notifyType string) (bool, error) {
	// Ensure cleanup task is started
	cleanupOnce.Do(startCleanupTask)

	key := fmt.Sprintf("%d:%s", userId, notifyType)
	now := time.Now()
	duration := getDuration()
	limit := constant.NotifyLimitCount

	notifyLimitMu.Lock()
	currentLimit, ok := notifyLimitStore[key]
	if !ok || now.Sub(currentLimit.Timestamp) >= duration {
		currentLimit = limitCount{Count: 0, Timestamp: now}
	}
	currentLimit.Count++
	notifyLimitStore[key] = currentLimit
	allowed := currentLimit.Count <= limit
	notifyLimitMu.Unlock()

	return allowed, nil
}
