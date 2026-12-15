package controller

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/console_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMonitorOptionsHTTP(t *testing.T) {
	db := setupOptionBEpusdtTestDB(t)
	old := console_setting.GetConsoleSetting()
	fields, err := config.ConfigToMap(old)
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, config.UpdateConfigFromMap(config.GlobalConfig.Get("console_setting"), fields))
	})
	const enabled = "console_setting.uptime_kuma_enabled"
	const interval = "console_setting.model_probe_interval_minutes"
	const sources = "console_setting.official_status_sources"
	const groups = "console_setting.uptime_kuma_groups"
	require.NoError(t, db.Create(&model.Option{Key: interval, Value: "17"}).Error)
	common.OptionMap[interval] = "20"
	call := func(version string, values map[string]string, want int) model.MonitorOptions {
		method, handler := http.MethodGet, GetMonitorOptions
		if values != nil {
			method, handler = http.MethodPatch, UpdateMonitorOptions
		}
		raw, err := common.Marshal(gin.H{"expected_version": version, "values": values})
		require.NoError(t, err)
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Set("id", 1)
		c.Set("role", common.RoleRootUser)
		c.Request = httptest.NewRequest(method, "/api/option/monitor", bytes.NewReader(raw))
		handler(c)
		require.Equal(t, want, rec.Code, rec.Body.String())
		var response struct {
			Success bool                 `json:"success"`
			Data    model.MonitorOptions `json:"data"`
		}
		require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &response))
		require.Equal(t, want == http.StatusOK, response.Success)
		return response.Data
	}
	base := call("", nil, http.StatusOK)
	require.NotEmpty(t, base.Version)
	assert.Equal(t, "17", base.Values[interval])
	assert.NotEmpty(t, base.Sources)
	for key := range base.Values {
		code, _ := callUpdateOption(t, key, base.Values[key])
		assert.Equal(t, http.StatusBadRequest, code, key)
	}
	for key, value := range map[string]string{"console_setting.faq": "[]", interval: "61", enabled: "1", groups: "null", sources: "null", "console_setting.status_min_samples": "0"} {
		call(base.Version, map[string]string{key: value, "console_setting.traffic_enabled": "false"}, http.StatusBadRequest)
	}
	missingModel := map[string]string{groups: `[{"groupId":"one","monitorMode":"official","sourceId":"codex-api"}]`, interval: "30"}
	call(base.Version, missingModel, http.StatusBadRequest)
	call("", map[string]string{enabled: "false"}, http.StatusConflict)
	assert.Equal(t, base, call("", nil, http.StatusOK))
	assert.Equal(t, old, console_setting.GetConsoleSetting())
	next := call(base.Version, map[string]string{enabled: "false", sources: "[]", groups: `[{"groupId":"gone","enabled":false,"probeModel":"removed"}]`}, http.StatusOK)
	require.NotEqual(t, base.Version, next.Version)
	assert.Equal(t, next, call("", nil, http.StatusOK))
	assert.Empty(t, next.Sources)
	assert.Equal(t, "17", common.OptionMap[interval])
	runtime := console_setting.GetConsoleSetting()
	assert.False(t, runtime.UptimeKumaEnabled)
	assert.Equal(t, 17, runtime.ModelProbeIntervalMinutes)
	assert.Equal(t, "[]", runtime.OfficialStatusSources)
	assert.Equal(t, next.Values[groups], runtime.UptimeKumaGroups)
	call(base.Version, missingModel, http.StatusConflict)
	call(base.Version, map[string]string{interval: "30", enabled: "true"}, http.StatusConflict)
	assert.Equal(t, next, call("", nil, http.StatusOK))
	assert.Equal(t, runtime, console_setting.GetConsoleSetting())
	var count int64
	require.NoError(t, db.Model(&model.AuditIntent{}).Count(&count).Error)
	assert.Equal(t, int64(1), count)
}

func TestMonitorPaidShutdownPG18(t *testing.T) {
	db := openIsolatedControllerPG18DB(t)
	setupOptionControllerTest(t, db)
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.AdtyGroup{}))
	require.NoError(t, db.Create(&model.AdtyGroup{ID: "a", Names: model.AdtyLangText{"en": "A"}, Descs: model.AdtyLangText{}}).Error)
	require.NoError(t, db.Create(&model.Channel{Group: "a", Models: "paid", Type: constant.ChannelTypeOpenAI}).Error)
	previous := console_setting.GetConsoleSetting()
	t.Cleanup(func() {
		common.OptionMapRWMutex.Lock()
		defer common.OptionMapRWMutex.Unlock()
		*config.GlobalConfig.Get("console_setting").(*console_setting.ConsoleSetting) = *previous
	})
	const interval = "console_setting.model_probe_interval_minutes"
	const groups = "console_setting.uptime_kuma_groups"
	const enabled = "console_setting.active_probe_enabled"
	const active = `[{"groupId":"a","enabled":true,"monitorMode":"active","probeModel":"paid"},{"groupId":"b","enabled":false,"monitorMode":"active","probeModel":"gone"}]`
	patch := func(version string, values map[string]string, want int) {
		raw, err := common.Marshal(gin.H{"expected_version": version, "values": values})
		require.NoError(t, err)
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Set("role", common.RoleRootUser)
		c.Set("id", 1)
		c.Request = httptest.NewRequest(http.MethodPatch, "/api/option/monitor", bytes.NewReader(raw))
		UpdateMonitorOptions(c)
		require.Equal(t, want, w.Code, w.Body.String())
	}
	base, err := model.ReadMonitorOptions(db)
	require.NoError(t, err)
	require.NoError(t, db.Model(&model.Channel{}).Where("models = ?", "paid").Update("type", constant.ChannelTypeAzure).Error)
	patch(base.Version, map[string]string{groups: active, enabled: "true"}, 400)
	require.NoError(t, db.Model(&model.Channel{}).Where("models = ?", "paid").Update("type", constant.ChannelTypeOpenAI).Error)
	patch(base.Version, map[string]string{interval: "60", groups: active, enabled: "true"}, 200)
	running, err := model.ReadMonitorOptions(db)
	require.NoError(t, err)
	patch(running.Version, map[string]string{interval: "1", groups: strings.Replace(active, "paid", "gone", 1)}, 400)
	stored, err := model.ReadMonitorOptions(db)
	require.NoError(t, err)
	require.Equal(t, running, stored)
	require.Equal(t, 60, console_setting.GetModelProbeIntervalMinutes())
	// Invalidated assignments cannot block one monitor stopping independently
	// of the others. Re-enabling either source or changing its cadence must fail
	// atomically until the target is repaired.
	const traffic = "console_setting.traffic_enabled"
	const official = "console_setting.official_status_enabled"
	require.NoError(t, db.Model(&model.Channel{}).Where("models = ?", "paid").Update("models", "replacement").Error)
	patch(running.Version, map[string]string{traffic: "false"}, 200)
	running, err = model.ReadMonitorOptions(db)
	require.NoError(t, err)
	patch(running.Version, map[string]string{official: "false"}, 200)
	running, err = model.ReadMonitorOptions(db)
	require.NoError(t, err)
	for _, edit := range []map[string]string{
		{traffic: "true"}, {official: "true"}, {"console_setting.official_status_interval_minutes": "1"},
	} {
		patch(running.Version, edit, 400)
	}
	stored, err = model.ReadMonitorOptions(db)
	require.NoError(t, err)
	require.Equal(t, running, stored)
	require.True(t, console_setting.GetConsoleSetting().ActiveProbeEnabled)
	require.False(t, console_setting.GetConsoleSetting().TrafficEnabled)
	require.False(t, console_setting.GetConsoleSetting().OfficialStatusEnabled)
	stopped := strings.Replace(active, `"enabled":true`, `"enabled":false`, 1)
	patch(running.Version, map[string]string{interval: "1", groups: stopped}, 200)
	patch(running.Version, map[string]string{groups: active}, 409)
	stored, err = model.ReadMonitorOptions(db)
	require.NoError(t, err)
	require.Equal(t, "1", stored.Values[interval])
	require.Equal(t, stopped, stored.Values[groups])
	live := console_setting.GetConsoleSetting()
	require.True(t, live.ActiveProbeEnabled)
	require.Equal(t, 1, live.ModelProbeIntervalMinutes)
	require.Equal(t, stopped, live.UptimeKumaGroups)
	summary, err := service.RunAdtyModelProbesOnce(t.Context(), service.AdtyModelProbeRequest{ExpectedVersion: stored.Version, All: true})
	require.ErrorIs(t, err, model.ErrMonitorConflict)
	require.Zero(t, summary.Probed)
}
