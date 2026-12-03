package controller

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const modeFR7FactoryKlingPluginJS = `export const meta = {
  apiVersion: 1,
  key: "kling-r7",
  name: "Kling R7 Factory",
  version: "1.0.0",
  author: { name: "Test" },
  channelTypes: [52],
  models: ["kling-r7-video"],
  fetchMode: "per_task",
  routes: [{ method: "POST", path: "/kling-r7/v1/videos", type: "submit", decode: "dec", render: "ren" }],
  allowedHosts: ["api.klingai.com"],
};
export const native = {
  dec() { return { kind: "submit", model: "kling-r7-video", requestBody: {} }; },
  ren(ctx, task) { return { id: task.task_id }; },
};
export function buildSubmitRequest() { return { method: "POST", url: "https://api.klingai.com/v1/videos", body: {} }; }
export function parseSubmitResponse() { return { taskId: "t1", taskData: {} }; }
export function buildQueryRequest() { return { method: "GET", url: "https://api.klingai.com/v1/videos/t1" }; }
export function parseTaskResult() { return { status: "SUCCESS", data: {} }; }
`

const modeFR7CustomKlingPluginJS = `export const meta = {
  apiVersion: 1,
  key: "my-kling-r7",
  name: "My Kling R7 Override",
  version: "1.0.0",
  author: { name: "Test" },
  channelTypes: [52],
  models: ["kling-r7-video"],
  fetchMode: "per_task",
  routes: [{ method: "POST", path: "/my-kling-r7/v1/videos", type: "submit", decode: "dec", render: "ren" }],
  allowedHosts: ["api.klingai.com"],
};
export const native = {
  dec() { return { kind: "submit", model: "kling-r7-video", requestBody: {} }; },
  ren(ctx, task) { return { id: task.task_id }; },
};
export function buildSubmitRequest() { return { method: "POST", url: "https://api.klingai.com/v1/videos", body: {} }; }
export function parseSubmitResponse() { return { taskId: "t2", taskData: {} }; }
export function buildQueryRequest() { return { method: "GET", url: "https://api.klingai.com/v1/videos/t2" }; }
export function parseTaskResult() { return { status: "SUCCESS", data: {} }; }
`

const modeFR7CleanOverrideKlingPluginJS = `export const meta = {
  apiVersion: 1,
  key: "kling-r7",
  name: "Kling R7 Non-Conflicting Override",
  version: "2.0.0",
  author: { name: "Test" },
  channelTypes: [59],
  models: ["kling-r7-alt-only"],
  fetchMode: "per_task",
  routes: [{ method: "POST", path: "/kling-r7-alt/v1/videos", type: "submit", decode: "dec", render: "ren" }],
  allowedHosts: ["api.klingai.com"],
};
export const native = {
  dec() { return { kind: "submit", model: "kling-r7-alt-only", requestBody: {} }; },
  ren(ctx, task) { return { id: task.task_id }; },
};
export function buildSubmitRequest() { return { method: "POST", url: "https://api.klingai.com/v1/videos", body: {} }; }
export function parseSubmitResponse() { return { taskId: "t3", taskData: {} }; }
export function buildQueryRequest() { return { method: "GET", url: "https://api.klingai.com/v1/videos/t3" }; }
export function parseTaskResult() { return { status: "SUCCESS", data: {} }; }
`

func TestModeF_R7_P2_03_FactoryReEnableAndDeleteFallbackPreflightConflict(t *testing.T) {
	gin.SetMode(gin.TestMode)

	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(
		&model.Option{},
		&model.User{},
		&model.TwoFA{},
		&model.UserSession{},
		&model.AuthFlow{},
		&model.TaskPlugin{},
		&model.Channel{},
		&model.Task{},
	))

	prevDB := model.DB
	prevRedis := common.RedisEnabled
	prevOptMap := common.OptionMap
	prevSecret := common.SessionSecret
	prevRegistry := jsplugin.DefaultRegistry
	prevDisabled := setting.GetTaskPluginDisabledFactoryKeys()
	common.OptionMapRWMutex.Lock()
	common.OptionMap = map[string]string{}
	common.OptionMapRWMutex.Unlock()
	common.RedisEnabled = false
	if common.SessionSecret == "" {
		common.SessionSecret = "test-session-secret-r7-plugin"
	}
	model.DB = db

	reg := jsplugin.NewRegistry()
	jsplugin.DefaultRegistry = reg
	t.Cleanup(func() {
		jsplugin.DefaultRegistry = prevRegistry
		_ = setting.SetTaskPluginDisabledFactoryKeysOption(prevDisabled)
		model.DB = prevDB
		common.RedisEnabled = prevRedis
		common.SessionSecret = prevSecret
		common.OptionMapRWMutex.Lock()
		common.OptionMap = prevOptMap
		common.OptionMapRWMutex.Unlock()
		if sqlDB, e := db.DB(); e == nil {
			_ = sqlDB.Close()
		}
	})

	_, err = reg.RegisterFactory(modeFR7FactoryKlingPluginJS, jsplugin.Options{Key: "kling-r7", Version: "1.0.0"})
	require.NoError(t, err)

	// 1. Disable factory "kling-r7" and register live replacement "my-kling-r7" on channelType 52 / model "kling-r7-video".
	encodedDisabled, err := setting.EncodeTaskPluginDisabledFactoryKeys([]string{"kling-r7"})
	require.NoError(t, err)
	require.NoError(t, model.UpdateOption(setting.TaskPluginDisabledFactoryKeysKey, encodedDisabled))
	require.NoError(t, setting.SetTaskPluginDisabledFactoryKeysOption([]string{"kling-r7"}))
	reg.SetDisabledFactoryKeys([]string{"kling-r7"})

	_, err = reg.Register(modeFR7CustomKlingPluginJS, jsplugin.Options{Key: "my-kling-r7", Version: "1.0.0"})
	require.NoError(t, err)
	require.NoError(t, db.Create(&model.TaskPlugin{
		Key:     "my-kling-r7",
		Version: "1.0.0",
		Source:  model.LongText(modeFR7CustomKlingPluginJS),
		Active:  true,
		Enabled: true,
	}).Error)

	// Direct registry preflight rejects re-enabling factory "kling-r7".
	require.Error(t, reg.PreflightFactoryKey("kling-r7"))

	rootAuth := seedEpayAdminRootAuth(t, db)

	// 2. PUT /api/task_plugins/kling-r7/status {"enabled": true} without force must fail with routing conflict,
	//    and leave "kling-r7" disabled in TaskPluginDisabledFactoryKeys.
	statusProof := rootAuth.issueProof(t, service.TaskPluginWriteOperation("status", "kling-r7"))
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Params = gin.Params{{Key: "key", Value: "kling-r7"}}
	c.Request = httptest.NewRequest(http.MethodPut, "/api/task_plugins/kling-r7/status", bytes.NewBufferString(`{"enabled":true}`))
	c.Request.Header.Set("Content-Type", "application/json")
	rootAuth.apply(c, statusProof)
	SetTaskPluginStatus(c)

	var statusResp map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &statusResp))
	assert.Equal(t, false, statusResp["success"], "re-enabling conflicting factory plugin must fail preflight: %s", w.Body.String())
	assert.Contains(t, setting.GetTaskPluginDisabledFactoryKeys(), "kling-r7", "factory key must remain disabled after rejected preflight")

	// 3. DeleteTaskPluginVersion on an active non-conflicting override when factory fallback is enabled
	//    must also preflight the factory fallback and reject before deleting.
	encodedEmpty, err := setting.EncodeTaskPluginDisabledFactoryKeys(nil)
	require.NoError(t, err)
	require.NoError(t, model.UpdateOption(setting.TaskPluginDisabledFactoryKeysKey, encodedEmpty))
	require.NoError(t, setting.SetTaskPluginDisabledFactoryKeysOption(nil))
	require.NoError(t, db.Create(&model.TaskPlugin{
		Key:     "kling-r7",
		Version: "2.0.0",
		Source:  model.LongText(modeFR7CleanOverrideKlingPluginJS),
		Active:  true,
		Enabled: true,
	}).Error)
	_, err = reg.Register(modeFR7CleanOverrideKlingPluginJS, jsplugin.Options{Key: "kling-r7", Version: "2.0.0"})
	require.NoError(t, err)
	reg.SetDisabledFactoryKeys(nil)

	delProof := rootAuth.issueProof(t, service.TaskPluginVersionOperation("delete_version", "kling-r7", "2.0.0"))
	w2 := httptest.NewRecorder()
	c2, _ := gin.CreateTestContext(w2)
	c2.Params = gin.Params{{Key: "key", Value: "kling-r7"}, {Key: "version", Value: "2.0.0"}}
	c2.Request = httptest.NewRequest(http.MethodDelete, "/api/task_plugins/kling-r7/versions/2.0.0", nil)
	rootAuth.apply(c2, delProof)
	DeleteTaskPluginVersion(c2)

	var delResp map[string]any
	require.NoError(t, json.Unmarshal(w2.Body.Bytes(), &delResp))
	assert.Equal(t, false, delResp["success"], "deleting active override that falls back to conflicting factory must fail preflight: %s", w2.Body.String())
	stillThere, err := model.GetTaskPluginVersion("kling-r7", "2.0.0")
	require.NoError(t, err)
	assert.NotNil(t, stillThere, "override must not be deleted when fallback preflight fails")
}

func TestModeF_R8_P2_02_CascadeRollbackRestoresUnboundGatewayChannel(t *testing.T) {
	gin.SetMode(gin.TestMode)

	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(
		&model.Option{},
		&model.User{},
		&model.TwoFA{},
		&model.UserSession{},
		&model.AuthFlow{},
		&model.TaskPlugin{},
		&model.Channel{},
		&model.Task{},
	))

	prevDB := model.DB
	prevRedis := common.RedisEnabled
	prevOptMap := common.OptionMap
	prevSecret := common.SessionSecret
	prevRegistry := jsplugin.DefaultRegistry
	prevDisabled := setting.GetTaskPluginDisabledFactoryKeys()
	common.OptionMapRWMutex.Lock()
	common.OptionMap = map[string]string{}
	common.OptionMapRWMutex.Unlock()
	common.RedisEnabled = false
	if common.SessionSecret == "" {
		common.SessionSecret = "test-session-secret-r8-cascade"
	}
	model.DB = db

	reg := jsplugin.NewRegistry()
	jsplugin.DefaultRegistry = reg
	t.Cleanup(func() {
		jsplugin.DefaultRegistry = prevRegistry
		_ = setting.SetTaskPluginDisabledFactoryKeysOption(prevDisabled)
		model.DB = prevDB
		common.RedisEnabled = prevRedis
		common.SessionSecret = prevSecret
		common.OptionMapRWMutex.Lock()
		common.OptionMap = prevOptMap
		common.OptionMapRWMutex.Unlock()
		if sqlDB, e := db.DB(); e == nil {
			_ = sqlDB.Close()
		}
	})

	require.NoError(t, db.Create(&model.TaskPlugin{
		Key:     "kling-r7",
		Version: "1.0.0",
		Source:  model.LongText(modeFR7FactoryKlingPluginJS),
		Active:  true,
		Enabled: true,
	}).Error)

	gwCh := &model.Channel{
		Name:   "Gateway-R8",
		Type:   constant.ChannelTypeNewAPI,
		Status: common.ChannelStatusEnabled,
		Key:    "sk-gw",
	}
	gwCh.SetSetting(dto.ChannelSettings{
		TaskPluginKey:        "kling-r7",
		TaskExtendPluginKeys: []string{"other-plugin", "kling-r7"},
	})
	require.NoError(t, db.Create(gwCh).Error)

	// Verify UnbindTaskPluginWithRollback + RestoreTaskPluginBinding round-trip preserves unrelated keys.
	removedPrimary, removedExtend, changed, err := model.UnbindTaskPluginWithRollback(gwCh.Id, "kling-r7")
	require.NoError(t, err)
	assert.True(t, changed)
	assert.True(t, removedPrimary)
	assert.True(t, removedExtend)

	var afterUnbind model.Channel
	require.NoError(t, db.First(&afterUnbind, gwCh.Id).Error)
	assert.False(t, afterUnbind.GetSetting().BindsTaskPlugin("kling-r7"))
	assert.Contains(t, afterUnbind.GetSetting().TaskExtendPluginKeys, "other-plugin")

	require.NoError(t, model.RestoreTaskPluginBinding(gwCh.Id, "kling-r7", removedPrimary, removedExtend))
	var afterRestore model.Channel
	require.NoError(t, db.First(&afterRestore, gwCh.Id).Error)
	assert.Equal(t, "kling-r7", afterRestore.GetSetting().TaskPluginKey)
	assert.Contains(t, afterRestore.GetSetting().TaskExtendPluginKeys, "kling-r7")
	assert.Contains(t, afterRestore.GetSetting().TaskExtendPluginKeys, "other-plugin")

	// End-to-end SetTaskPluginStatus failure (missing TaskPlugin row causes SetTaskPluginEnabled
	// to fail after the cascade loop already unbound gwCh) must roll back the unbound NewAPI
	// gateway channel binding.
	require.NoError(t, db.Where("key = ?", "kling-r7").Delete(&model.TaskPlugin{}).Error)
	rootAuth := seedEpayAdminRootAuth(t, db)
	proof := rootAuth.issueProof(t, service.TaskPluginWriteOperation("status", "kling-r7"))

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Params = gin.Params{{Key: "key", Value: "kling-r7"}}
	req := httptest.NewRequest(http.MethodPut, "/api/task_plugins/kling-r7/status?cascade=true", bytes.NewBufferString(`{"enabled":false}`))
	req.Header.Set("Content-Type", "application/json")
	c.Request = req
	rootAuth.apply(c, proof)

	SetTaskPluginStatus(c)
	var resp map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, false, resp["success"], "expected SetTaskPluginEnabled failure to trigger cascade rollback: %s", w.Body.String())

	var rolledBack model.Channel
	require.NoError(t, db.First(&rolledBack, gwCh.Id).Error)
	assert.Equal(t, "kling-r7", rolledBack.GetSetting().TaskPluginKey, "gateway channel primary plugin binding must be restored on rollback")
	assert.Contains(t, rolledBack.GetSetting().TaskExtendPluginKeys, "kling-r7", "gateway channel extend plugin binding must be restored on rollback")
	assert.Contains(t, rolledBack.GetSetting().TaskExtendPluginKeys, "other-plugin")
}
