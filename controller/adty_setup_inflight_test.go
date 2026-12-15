package controller

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// A Root that exists while setup is unfinished can be retried anonymously with
// the Root credentials. That retry compares a password, so it must take the same
// in-flight attempt slots as the login: otherwise a burst of concurrent requests
// all pass the lock check and each gets a guess past the failure limit.
func TestPostSetupHalfInitializedRootRetryTakesInFlightAttemptSlots(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Option{}, &model.Setup{}))

	oldDB := model.DB
	oldRedis, oldClient := common.RedisEnabled, common.RDB
	model.DB = db
	common.RedisEnabled, common.RDB = false, nil
	common.ResetLoginFailuresForTest()
	setSetupCompletedFlag(false, nil)
	t.Cleanup(func() {
		setSetupCompletedFlag(false, nil)
		common.ResetLoginFailuresForTest()
		common.RedisEnabled, common.RDB = oldRedis, oldClient
		model.DB = oldDB
		_ = sqlDB.Close()
	})

	const password = "SetupRetryPass123!"
	hash, err := common.HashAccountPassword(password)
	require.NoError(t, err)
	root := model.User{
		Username: "setup_root",
		Password: hash,
		Role:     common.RoleRootUser,
		Status:   common.UserStatusEnabled,
	}
	require.NoError(t, db.Create(&root).Error)

	post := func() map[string]any {
		body := `{"username":"setup_root","password":"` + password + `","confirmPassword":"` + password + `"}`
		rec := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(rec)
		ctx.Request = httptest.NewRequest(http.MethodPost, "/api/setup", strings.NewReader(body))
		ctx.Request.Header.Set("Content-Type", "application/json")
		PostSetup(ctx)
		var out map[string]any
		require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &out))
		return out
	}

	// Concurrent guesses that have not been counted yet occupy every slot.
	var held []*common.LoginAttempt
	for i := 0; i < common.LoginLockLimit; i++ {
		attempt, ok := common.BeginLoginAttempt(root.Username, root.SiteId, root.Id)
		require.True(t, ok)
		held = append(held, attempt)
	}
	blocked := post()
	assert.Equal(t, false, blocked["success"])
	assert.Nil(t, model.GetSetup(), "no password comparison may finish setup while the slots are used up")

	// Once the other attempts are done the correct Root credentials finish setup.
	for _, attempt := range held {
		attempt.Done()
	}
	finished := post()
	assert.Equal(t, true, finished["success"])
	assert.NotNil(t, model.GetSetup())
}

func TestPostSetupRecoversHalfInitializedStateAcrossRestartAndPrematureMarker(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Option{}, &model.Setup{}))

	oldDB := model.DB
	oldRedis, oldClient := common.RedisEnabled, common.RDB
	model.DB = db
	common.RedisEnabled, common.RDB = false, nil
	common.ResetLoginFailuresForTest()
	setSetupCompletedFlag(false, nil)
	t.Cleanup(func() {
		setSetupCompletedFlag(false, nil)
		common.ResetLoginFailuresForTest()
		common.RedisEnabled, common.RDB = oldRedis, oldClient
		model.DB = oldDB
		_ = sqlDB.Close()
	})

	const password = "SetupRecoverPass123!"
	hash, err := common.HashAccountPassword(password)
	require.NoError(t, err)
	require.NoError(t, db.Create(&model.User{
		Username: "recover_root",
		Password: hash,
		Role:     common.RoleRootUser,
		Status:   common.UserStatusEnabled,
	}).Error)

	getStatus := func() Setup {
		rec := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(rec)
		ctx.Request = httptest.NewRequest(http.MethodGet, "/api/setup", nil)
		GetSetup(ctx)
		var out struct {
			Success bool  `json:"success"`
			Data    Setup `json:"data"`
		}
		require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &out))
		require.True(t, out.Success)
		return out.Data
	}

	postSetup := func(selfUse bool) bool {
		body, marshalErr := common.Marshal(map[string]any{
			"username":           "recover_root",
			"password":           password,
			"confirmPassword":    password,
			"SelfUseModeEnabled": selfUse,
			"DemoSiteEnabled":    false,
		})
		require.NoError(t, marshalErr)
		rec := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(rec)
		ctx.Request = httptest.NewRequest(http.MethodPost, "/api/setup", strings.NewReader(string(body)))
		ctx.Request.Header.Set("Content-Type", "application/json")
		PostSetup(ctx)
		var out struct {
			Success bool `json:"success"`
		}
		require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &out))
		return out.Success
	}

	// Simulate restart after Root was persisted without mode options.
	model.CheckSetup()
	assert.Nil(t, model.GetSetup())
	assert.False(t, model.IsSetupComplete())
	status := getStatus()
	assert.False(t, status.Status)
	assert.True(t, status.RootInit)

	// Even if a premature setup row already exists without mode options (e.g.
	// written by an older process), another node must still allow the original
	// Root to resume and finish writing both mode options.
	require.NoError(t, model.SaveSetupTx(db, &model.Setup{ID: 1, Version: "old", InitializedAt: 1}))
	setSetupCompletedFlag(false, nil)
	model.CheckSetup()
	assert.False(t, model.IsSetupComplete())
	assert.False(t, getStatus().Status)

	require.True(t, postSetup(true))
	assert.True(t, model.IsSetupComplete())
	assert.True(t, getStatus().Status)
	// Subsequent replays are rejected once both mode options and setup row exist.
	assert.False(t, postSetup(false))
}
