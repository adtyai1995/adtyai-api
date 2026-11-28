package authz

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/casbin/casbin/v2"
	casbinmodel "github.com/casbin/casbin/v2/model"
	"gorm.io/gorm"
)

var (
	enforcerMu sync.RWMutex
	enforcer   *casbin.SyncedEnforcer
	enforcerDB *gorm.DB

	policySyncMu     sync.Mutex
	policySyncCancel context.CancelFunc
)

const modelText = `
[request_definition]
r = sub, obj, act

[policy_definition]
p = sub, obj, act, eft

[policy_effect]
e = some(where (p.eft == allow))

[matchers]
m = r.sub == p.sub && r.obj == p.obj && r.act == p.act && p.eft == "allow"
`

func Init(db *gorm.DB) error {
	if common.IsMasterNode {
		if err := seedBuiltInRoles(db); err != nil {
			return err
		}
		if err := resetBuiltInRolePolicies(db); err != nil {
			return err
		}
	}
	if isKnownResource(ResourceAdtyUser) {
		if common.IsMasterNode {
			if err := MigrateAdtyActionCatalog(db); err != nil {
				return err
			}
		} else if err := RequireAdtyActionCatalogVersion(db); err != nil {
			return err
		}
	}

	m, err := casbinmodel.NewModelFromString(modelText)
	if err != nil {
		return err
	}
	e, err := casbin.NewSyncedEnforcer(m, newGormAdapter(db))
	if err != nil {
		return err
	}
	e.EnableAutoSave(true)

	enforcerMu.Lock()
	enforcer = e
	enforcerDB = db
	enforcerMu.Unlock()

	if !common.IsMasterNode {
		return nil
	}
	return seedDefaultPolicies()
}

func currentEnforcer() *casbin.SyncedEnforcer {
	enforcerMu.RLock()
	defer enforcerMu.RUnlock()
	return enforcer
}

// ReloadPolicy builds and loads a fresh enforcer outside enforcerMu so DB I/O
// never blocks concurrent authorization checks (S04-P2-04).
func ReloadPolicy() error {
	enforcerMu.RLock()
	db := enforcerDB
	initialized := enforcer != nil
	enforcerMu.RUnlock()
	if !initialized || db == nil {
		return fmt.Errorf("authz enforcer is not initialized")
	}
	m, err := casbinmodel.NewModelFromString(modelText)
	if err != nil {
		return err
	}
	next, err := casbin.NewSyncedEnforcer(m, newGormAdapter(db))
	if err != nil {
		return err
	}
	next.EnableAutoSave(true)
	enforcerMu.Lock()
	if enforcer == nil {
		enforcerMu.Unlock()
		return fmt.Errorf("authz enforcer is not initialized")
	}
	enforcer = next
	enforcerMu.Unlock()
	return nil
}

// StartPolicySync periodically reloads the authorization policy from the database.
// The enforcer keeps an in-memory snapshot, and permission changes are written
// straight to the DB (see SetUserPermissionsInTx) with only the local node's
// snapshot refreshed afterwards. Without this loop other instances in a
// multi-node deployment would keep serving stale permissions (including not
// honoring a revoked grant) until restart. Mirrors model.SyncOptions polling.
// NotifyPolicyChanged asks other nodes to reload. Redis absence keeps the poll.
func NotifyPolicyChanged() {
	if !common.RedisEnabled || common.RDB == nil {
		return
	}
	if err := common.RDB.Publish(context.Background(), "adty:authz:reload", "1").Err(); err != nil {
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
