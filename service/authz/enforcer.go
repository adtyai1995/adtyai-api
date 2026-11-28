package authz

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// policyKey uniquely identifies one (subject, resource, action) authorization cell.
type policyKey struct {
	Subject  string
	Resource string
	Action   string
}

// policySnapshot is an immutable in-memory map loaded from authz_policies.
// Hot-path Can() performs a single lock-free atomic load and O(1) map lookup.
type policySnapshot struct {
	rules map[policyKey]string
}

var (
	currentPolicy atomic.Pointer[policySnapshot]

	policyDBMu sync.RWMutex
	policyDB   *gorm.DB

	// reloadMu serializes database reloads so a slower older reload can never
	// overwrite a newer snapshot and resurrect revoked permissions.
	reloadMu sync.Mutex

	policySyncMu     sync.Mutex
	policySyncCancel context.CancelFunc
)

func Init(db *gorm.DB) error {
	if db == nil {
		return fmt.Errorf("authz database is nil")
	}
	if common.IsMasterNode {
		if err := resetAndSeedBuiltInRolePolicies(db); err != nil {
			return err
		}
	}

	reloadMu.Lock()
	defer reloadMu.Unlock()

	snap, err := loadPolicySnapshot(db)
	if err != nil {
		return err
	}
	policyDBMu.Lock()
	policyDB = db
	policyDBMu.Unlock()
	currentPolicy.Store(snap)
	return nil
}

func currentSnapshot() *policySnapshot {
	return currentPolicy.Load()
}

// ReloadPolicy rebuilds an immutable policy snapshot from the database under
// reloadMu so concurrent reloads are strictly serialized and never reorder
// snapshots, while concurrent Can() calls remain completely lock-free.
func ReloadPolicy() error {
	policyDBMu.RLock()
	db := policyDB
	policyDBMu.RUnlock()
	if db == nil || currentPolicy.Load() == nil {
		return fmt.Errorf("authz enforcer is not initialized")
	}

	reloadMu.Lock()
	defer reloadMu.Unlock()

	policyDBMu.RLock()
	db = policyDB
	policyDBMu.RUnlock()
	if db == nil || currentPolicy.Load() == nil {
		return fmt.Errorf("authz enforcer is not initialized")
	}

	next, err := loadPolicySnapshot(db)
	if err != nil {
		return err
	}
	currentPolicy.Store(next)
	return nil
}

// ScheduleLocalReloadRetry attempts bounded exponential-backoff local reloads
// after a post-commit ReloadPolicy failure so the local node converges even if
// the periodic sync interval is long.
func ScheduleLocalReloadRetry() {
	go func() {
		backoff := time.Second
		for range 5 {
			time.Sleep(backoff)
			if err := ReloadPolicy(); err == nil {
				return
			} else {
				common.SysError(common.LogText("authz policy local retry reload failed: %s", err.Error()))
			}
			backoff = min(backoff*2, 16*time.Second)
		}
	}()
}

// NotifyPolicyChanged asks other nodes to reload. Redis absence keeps the poll.
func NotifyPolicyChanged() {
	if !common.RedisEnabled || common.RDB == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := common.RDB.Publish(ctx, "adty:authz:reload", "1").Err(); err != nil {
		common.SysError(common.LogText("failed to publish authz reload: %s", err.Error()))
	}
}

const (
	policyReloadInitialBackoff = time.Second
	policyReloadMaxBackoff     = 30 * time.Second
)

func subscribePolicyReload(ctx context.Context) {
	if !common.RedisEnabled {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	backoff := policyReloadInitialBackoff
	reconnecting := false
	for {
		if ctx.Err() != nil {
			return
		}
		if !common.RedisEnabled {
			return
		}
		connected, err := consumePolicyReloadSubscription(ctx, reconnecting)
		if ctx.Err() != nil {
			return
		}
		if connected {
			backoff = policyReloadInitialBackoff
		}
		reconnecting = true
		if err != nil {
			common.SysError(common.LogText("authz policy reload subscription interrupted, reconnecting in %s: %s", backoff, err.Error()))
		} else {
			common.SysError(common.LogText("authz policy reload subscription closed unexpectedly, reconnecting in %s", backoff))
		}
		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		backoff = min(backoff*2, policyReloadMaxBackoff)
	}
}

func consumePolicyReloadSubscription(ctx context.Context, reloadOnConnect bool) (bool, error) {
	if common.RDB == nil {
		return false, fmt.Errorf("redis client is not initialized")
	}
	pubsub := common.RDB.Subscribe(ctx, "adty:authz:reload")
	defer func() {
		if err := pubsub.Close(); err != nil {
			common.SysError(common.LogText("failed to close authz reload pubsub: %s", err.Error()))
		}
	}()
	if _, err := pubsub.Receive(ctx); err != nil {
		return false, err
	}
	if reloadOnConnect {
		if err := ReloadPolicy(); err != nil {
			common.SysError(common.LogText("failed to reload authz policy after reconnect: %s", err.Error()))
		}
	}
	ch := pubsub.Channel()
	for {
		select {
		case <-ctx.Done():
			return true, ctx.Err()
		case _, ok := <-ch:
			if !ok {
				return true, nil
			}
			if err := ReloadPolicy(); err != nil {
				common.SysError(common.LogText("failed to reload authz policy: %s", err.Error()))
			}
		}
	}
}

// StopPolicySync cancels any running policy sync goroutines started by StartPolicySync.
func StopPolicySync() {
	policySyncMu.Lock()
	cancel := policySyncCancel
	policySyncCancel = nil
	policySyncMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func StartPolicySync(frequency int) {
	StartPolicySyncWithContext(context.Background(), frequency)
}

func StartPolicySyncWithContext(parent context.Context, frequency int) {
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	policySyncMu.Lock()
	if policySyncCancel != nil {
		policySyncCancel()
	}
	policySyncCancel = cancel
	policySyncMu.Unlock()

	go subscribePolicyReload(ctx)
	if frequency <= 0 {
		return
	}
	ticker := time.NewTicker(time.Duration(frequency) * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := ReloadPolicy(); err != nil {
				common.SysError(common.LogText("failed to reload authz policy: %s", err.Error()))
			}
		}
	}
}
