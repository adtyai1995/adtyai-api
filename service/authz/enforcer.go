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

func ReloadPolicy() error {
	enforcerMu.Lock()
	defer enforcerMu.Unlock()
	if enforcer == nil {
		return fmt.Errorf("authz enforcer is not initialized")
	}
	return enforcer.LoadPolicy()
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

func StartPolicySync(frequency int) {
	go subscribePolicyReload(context.Background())
	if frequency <= 0 {
		return
	}
	for {
		time.Sleep(time.Duration(frequency) * time.Second)
		if err := ReloadPolicy(); err != nil {
			common.SysError(common.LogText("failed to reload authz policy: %s", err.Error()))
		}
	}
}
