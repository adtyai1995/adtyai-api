package controller

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModeFR28_P2_07_UpstreamModelUpdatesRequireTaskPluginBindOnType61(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := setupEpayLifecycleTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Ability{}, &model.AuthzPolicy{}))

	admin := model.User{Id: 9501, Username: "r28_chan_admin", Role: common.RoleAdminUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&admin).Error)
	ch := model.Channel{
		Id:            951,
		Name:          "TaskPlugin61",
		Type:          constant.ChannelTypeTaskPlugin,
		Status:        common.ChannelStatusEnabled,
		Models:        "veo-3",
		Group:         "default",
		OtherSettings: `{"upstream_model_update_check_enabled":true,"upstream_model_update_last_detected_models":["veo-4"]}`,
	}
	require.NoError(t, db.Create(&ch).Error)

	// 1. FetchUpstreamModels blocked without task_plugin.bind
	w1 := httptest.NewRecorder()
	c1, _ := gin.CreateTestContext(w1)
	c1.Set("id", admin.Id)
	c1.Set("role", admin.Role)
	c1.Params = gin.Params{{Key: "id", Value: "951"}}
	c1.Request = httptest.NewRequest(http.MethodGet, "/api/channel/fetch_models/951", nil)
	FetchUpstreamModels(c1)
	assert.Contains(t, w1.Body.String(), "task_plugin.bind")

	// 2. DetectChannelUpstreamModelUpdates blocked without task_plugin.bind
	w2 := httptest.NewRecorder()
	c2, _ := gin.CreateTestContext(w2)
	c2.Set("id", admin.Id)
	c2.Set("role", admin.Role)
	c2.Request = httptest.NewRequest(http.MethodPost, "/api/channel/upstream_model_updates/detect", strings.NewReader(`{"id":951}`))
	c2.Request.Header.Set("Content-Type", "application/json")
	DetectChannelUpstreamModelUpdates(c2)
	assert.Contains(t, w2.Body.String(), "task_plugin.bind")

	// 3. ApplyChannelUpstreamModelUpdates blocked without task_plugin.bind
	w3 := httptest.NewRecorder()
	c3, _ := gin.CreateTestContext(w3)
	c3.Set("id", admin.Id)
	c3.Set("role", admin.Role)
	c3.Request = httptest.NewRequest(http.MethodPost, "/api/channel/upstream_model_updates/apply", strings.NewReader(`{"id":951,"add_models":["veo-4"]}`))
	c3.Request.Header.Set("Content-Type", "application/json")
	ApplyChannelUpstreamModelUpdates(c3)
	assert.Contains(t, w3.Body.String(), "task_plugin.bind")

	// 4. ApplyAllChannelUpstreamModelUpdates skips type 61 channel when caller lacks task_plugin.bind
	w4 := httptest.NewRecorder()
	c4, _ := gin.CreateTestContext(w4)
	c4.Set("id", admin.Id)
	c4.Set("role", admin.Role)
	c4.Request = httptest.NewRequest(http.MethodPost, "/api/channel/upstream_model_updates/apply_all", nil)
	ApplyAllChannelUpstreamModelUpdates(c4)
	var reloaded model.Channel
	require.NoError(t, db.First(&reloaded, ch.Id).Error)
	assert.Equal(t, "veo-3", reloaded.Models, "apply_all must skip type 61 channel without task_plugin.bind")
}

func TestModeFR28_P2_08_GroupRatioPreservesHighPrecisionDecimalsAndTaskPrivateDataFlags(t *testing.T) {
	db := setupEpayLifecycleTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.AdtyGroup{}))

	const exactDec = "0.333333333333333333"
	origGroupRatio := ratio_setting.GroupRatio2JSONString()
	t.Cleanup(func() {
		_ = ratio_setting.UpdateGroupRatioByJSONString(origGroupRatio)
	})

	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"vip":`+exactDec+`}`))
	assert.Contains(t, ratio_setting.GroupRatio2JSONString(), `"vip":`+exactDec)

	require.NoError(t, db.Create(&model.Option{Key: "GroupRatio", Value: `{"default":1,"vip":` + exactDec + `}`}).Error)
	require.NoError(t, db.Create(&model.AdtyGroup{ID: "default", Names: model.AdtyLangText{"en": "Default"}}).Error)
	require.NoError(t, db.Create(&model.AdtyGroup{ID: "vip", Names: model.AdtyLangText{"en": "VIP"}}).Error)
	require.NoError(t, db.Create(&model.AdtyGroup{ID: "enterprise", Names: model.AdtyLangText{"en": "Enterprise"}}).Error)

	require.NoError(t, model.SyncActiveAdtyGroupsToOptions())

	var opt model.Option
	require.NoError(t, db.Where("key = ?", "GroupRatio").First(&opt).Error)
	assert.Contains(t, opt.Value, `"vip":`+exactDec, "SyncActiveAdtyGroupsToOptions must preserve 18-decimal GroupRatio literal without float64 truncation")
	assert.Contains(t, opt.Value, `"enterprise":1`)

	// TaskPrivateData.Value() must serialize when only SubmitTrafficExcluded or TrafficOutcomeExcluded is true
	pd1 := model.TaskPrivateData{SubmitTrafficExcluded: true}
	val1, err := pd1.Value()
	require.NoError(t, err)
	require.NotNil(t, val1)
	var decoded1 map[string]any
	require.NoError(t, json.Unmarshal([]byte(val1.(string)), &decoded1))
	assert.Equal(t, true, decoded1["submit_traffic_excluded"])

	pd2 := model.TaskPrivateData{TrafficOutcomeExcluded: true}
	val2, err := pd2.Value()
	require.NoError(t, err)
	require.NotNil(t, val2)
}
