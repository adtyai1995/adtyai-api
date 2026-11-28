package service

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// setupAdtyServiceTestDB opens an isolated in-memory SQLite database, migrates
// the requested models, swaps global DB/cache/secret state, and restores
// everything cleanly on t.Cleanup.
func setupAdtyServiceTestDB(t *testing.T, tables ...any) *gorm.DB {
	t.Helper()
	dsn := fmt.Sprintf("file:%s_%d?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"), time.Now().UnixNano())
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)

	if len(tables) > 0 {
		require.NoError(t, db.AutoMigrate(tables...))
	}

	oldDB := model.DB
	oldLogDB := model.LOG_DB
	oldRedis := common.RedisEnabled
	oldMem := common.MemoryCacheEnabled
	oldSessionSecret := common.SessionSecret
	oldCryptoSecret := common.CryptoSecret

	common.OptionMapRWMutex.Lock()
	oldOptionMap := make(map[string]string, len(common.OptionMap))
	for k, v := range common.OptionMap {
		oldOptionMap[k] = v
	}
	if common.OptionMap == nil {
		common.OptionMap = map[string]string{}
	}
	common.OptionMapRWMutex.Unlock()

	common.RedisEnabled = false
	common.MemoryCacheEnabled = false
	if strings.TrimSpace(common.SessionSecret) == "" {
		common.SessionSecret = "wave-a4-test-session-secret-0123456789"
	}
	if strings.TrimSpace(common.CryptoSecret) == "" {
		common.CryptoSecret = "wave-a4-test-crypto-secret-0123456789"
	}
	if len(os.Getenv("CRYPTO_SECRET")) < 32 {
		t.Setenv("CRYPTO_SECRET", "wave-a4-test-crypto-secret-0123456789")
	}
	model.DB = db
	model.LOG_DB = db
	InvalidateAdtySiteCache()

	t.Cleanup(func() {
		InvalidateAdtySiteCache()
		model.DB = oldDB
		model.LOG_DB = oldLogDB
		common.RedisEnabled = oldRedis
		common.MemoryCacheEnabled = oldMem
		common.SessionSecret = oldSessionSecret
		common.CryptoSecret = oldCryptoSecret

		common.OptionMapRWMutex.Lock()
		common.OptionMap = oldOptionMap
		common.OptionMapRWMutex.Unlock()

		_ = sqlDB.Close()
	})
	return db
}

// withAdtyFetchSetting temporarily configures fetch_setting SSRF options for a test.
func withAdtyFetchSetting(t *testing.T, enableSSRF, allowPrivate bool, allowedPorts []string) {
	t.Helper()
	prev := system_setting.GetFetchSetting()
	apply := func(en, priv bool, ports []string) {
		rawPorts, err := common.Marshal(ports)
		require.NoError(t, err)
		boolStr := func(v bool) string {
			if v {
				return "true"
			}
			return "false"
		}
		require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
			"fetch_setting.enable_ssrf_protection": boolStr(en),
			"fetch_setting.allow_private_ip":       boolStr(priv),
			"fetch_setting.allowed_ports":          string(rawPorts),
		}))
	}
	apply(enableSSRF, allowPrivate, allowedPorts)
	t.Cleanup(func() {
		apply(prev.EnableSSRFProtection, prev.AllowPrivateIp, prev.AllowedPorts)
	})
}
