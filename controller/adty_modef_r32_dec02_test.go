package controller

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModeFR32_DEC02_Type60PluginBoundChannelsEnforceWholeChannelTaskPluginBind(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := setupEpayLifecycleTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Model{}, &model.Vendor{}, &model.Channel{}, &model.Ability{}, &model.AuthzPolicy{}, &model.AdtyGroup{}, &model.SystemTask{}, &model.AuditIntent{}, &model.AuditLog{}))
	require.NoError(t, db.Create(&model.AdtyGroup{ID: "default", Names: model.AdtyLangText{"en": "Default"}}).Error)
	require.NoError(t, db.Create(&model.AdtyGroup{ID: "vip", Names: model.AdtyLangText{"en": "VIP"}}).Error)

	subAdmin := model.User{Id: 9601, Username: "r32_chan_no_bind", Role: common.RoleAdminUser, Status: common.UserStatusEnabled}
	bindAdmin := model.User{Id: 9602, Username: "r32_chan_with_bind", Role: common.RoleAdminUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&subAdmin).Error)
	require.NoError(t, db.Create(&bindAdmin).Error)

	authz.AdtyRegisterResources()
	require.NoError(t, authz.Init(db))
	// Grant subAdmin full channel CRUD/sensitive/operate EXCEPT TaskPluginBind.
	require.NoError(t, authz.SetUserPermissionsInTx(db, subAdmin.Id, authz.PermissionsMap{
		authz.ResourceAdtyModel: {authz.ActionDelete: true},
		authz.ResourceChannel: {
			authz.ActionRead:           true,
			authz.ActionCreate:         true,
			authz.ActionWrite:          true,
			authz.ActionSensitiveWrite: true,
			authz.ActionOperate:        true,
			authz.ActionDelete:         true,
		},
	}))
	// Grant bindAdmin the same permissions PLUS TaskPluginBind.
	require.NoError(t, authz.SetUserPermissionsInTx(db, bindAdmin.Id, authz.PermissionsMap{
		authz.ResourceAdtyModel: {authz.ActionDelete: true},
		authz.ResourceChannel: {
			authz.ActionRead:           true,
			authz.ActionCreate:         true,
			authz.ActionWrite:          true,
			authz.ActionSensitiveWrite: true,
			authz.ActionOperate:        true,
			authz.ActionDelete:         true,
		},
		authz.ResourceTaskPlugin: {
			authz.ActionBind: true,
		},
	}))
	require.NoError(t, authz.ReloadPolicy())

	baseURL := "https://example.com"
	cost := 1.0
	boundSetting := `{"task_extend_plugin_keys":["vidu"]}`
	boundCh := model.Channel{
		Id:                   961,
		Name:                 "NewAPI-With-Plugin",
		Type:                 constant.ChannelTypeNewAPI,
		Key:                  "sk-bound-60",
		BaseURL:              &baseURL,
		Status:               common.ChannelStatusEnabled,
		Models:               "gpt-4o",
		Group:                "default",
		Tag:                  common.GetPointer("bound-tag"),
		ChannelSource:        model.ChannelSourceOfficialPool,
		SupplyCostMultiplier: &cost,
		Setting:              &boundSetting,
		OtherSettings:        `{"upstream_model_update_check_enabled":true,"upstream_model_update_last_detected_models":["gpt-4.1"]}`,
	}
	plainCh := model.Channel{
		Id:                   962,
		Name:                 "NewAPI-Plain",
		Type:                 constant.ChannelTypeNewAPI,
		Key:                  "sk-plain-60",
		BaseURL:              &baseURL,
		Status:               common.ChannelStatusEnabled,
		Models:               "gpt-4o",
		Group:                "default",
		ChannelSource:        model.ChannelSourceOfficialPool,
		SupplyCostMultiplier: &cost,
		OtherSettings:        `{"upstream_model_update_check_enabled":true,"upstream_model_update_last_detected_models":["gpt-4.1"]}`,
	}
	require.NoError(t, db.Create(&boundCh).Error)
	require.NoError(t, db.Create(&plainCh).Error)

	// 1. UpdateChannel on plugin-bound type 60 (editing ONLY models/group without touching setting) MUST be rejected for subAdmin.
	updateBody := `{"id":961,"name":"NewAPI-With-Plugin","type":60,"models":"gpt-4o,gpt-4o-mini","group":"vip","channel_source":"official_pool","supply_cost_multiplier":1}`
	wUpdate := httptest.NewRecorder()
	cUpdate, _ := gin.CreateTestContext(wUpdate)
	cUpdate.Set("id", subAdmin.Id)
	cUpdate.Set("role", subAdmin.Role)
	cUpdate.Request = httptest.NewRequest(http.MethodPut, "/api/channel/", strings.NewReader(updateBody))
	cUpdate.Request.Header.Set("Content-Type", "application/json")
	UpdateChannel(cUpdate)
	assert.Contains(t, wUpdate.Body.String(), "task_plugin.bind", "editing models/group on plugin-bound type 60 channel must require task_plugin.bind")

	// Ordinary type 60 channel without plugin bindings remains editable by subAdmin.
	plainUpdateBody := `{"id":962,"name":"NewAPI-Plain","type":60,"models":"gpt-4o,gpt-4o-mini","group":"vip","channel_source":"official_pool","supply_cost_multiplier":1}`
	wPlain := httptest.NewRecorder()
	cPlain, _ := gin.CreateTestContext(wPlain)
	cPlain.Set("id", subAdmin.Id)
	cPlain.Set("role", subAdmin.Role)
	cPlain.Request = httptest.NewRequest(http.MethodPut, "/api/channel/", strings.NewReader(plainUpdateBody))
	cPlain.Request.Header.Set("Content-Type", "application/json")
	UpdateChannel(cPlain)
	assert.Contains(t, wPlain.Body.String(), `"success":true`, "plain type 60 channel without plugin bindings must remain editable without task_plugin.bind")

	// 2. FetchUpstreamModels on plugin-bound type 60 MUST require task_plugin.bind.
	wFetch := httptest.NewRecorder()
	cFetch, _ := gin.CreateTestContext(wFetch)
	cFetch.Set("id", subAdmin.Id)
	cFetch.Set("role", subAdmin.Role)
	cFetch.Params = gin.Params{{Key: "id", Value: "961"}}
	cFetch.Request = httptest.NewRequest(http.MethodGet, "/api/channel/fetch_models/961", nil)
	FetchUpstreamModels(cFetch)
	assert.Contains(t, wFetch.Body.String(), "task_plugin.bind")

	// 3. DetectChannelUpstreamModelUpdates on plugin-bound type 60 MUST require task_plugin.bind.
	wDetect := httptest.NewRecorder()
	cDetect, _ := gin.CreateTestContext(wDetect)
	cDetect.Set("id", subAdmin.Id)
	cDetect.Set("role", subAdmin.Role)
	cDetect.Request = httptest.NewRequest(http.MethodPost, "/api/channel/upstream_updates/detect", strings.NewReader(`{"id":961}`))
	cDetect.Request.Header.Set("Content-Type", "application/json")
	DetectChannelUpstreamModelUpdates(cDetect)
	assert.Contains(t, wDetect.Body.String(), "task_plugin.bind")

	// 4. ApplyChannelUpstreamModelUpdates on plugin-bound type 60 MUST require task_plugin.bind.
	wApply := httptest.NewRecorder()
	cApply, _ := gin.CreateTestContext(wApply)
	cApply.Set("id", subAdmin.Id)
	cApply.Set("role", subAdmin.Role)
	cApply.Request = httptest.NewRequest(http.MethodPost, "/api/channel/upstream_updates/apply", strings.NewReader(`{"id":961,"add_models":["gpt-4.1"]}`))
	cApply.Request.Header.Set("Content-Type", "application/json")
	ApplyChannelUpstreamModelUpdates(cApply)
	assert.Contains(t, wApply.Body.String(), "task_plugin.bind")

	// 5. ApplyAllChannelUpstreamModelUpdates skips plugin-bound type 60 when caller lacks task_plugin.bind,
	// while still applying updates to plain type 60!
	wApplyAll := httptest.NewRecorder()
	cApplyAll, _ := gin.CreateTestContext(wApplyAll)
	cApplyAll.Set("id", subAdmin.Id)
	cApplyAll.Set("role", subAdmin.Role)
	cApplyAll.Request = httptest.NewRequest(http.MethodPost, "/api/channel/upstream_updates/apply_all", nil)
	ApplyAllChannelUpstreamModelUpdates(cApplyAll)

	var reloadedBound, reloadedPlain model.Channel
	require.NoError(t, db.First(&reloadedBound, boundCh.Id).Error)
	require.NoError(t, db.First(&reloadedPlain, plainCh.Id).Error)
	assert.Equal(t, "gpt-4o", reloadedBound.Models, "apply_all without task_plugin.bind must skip plugin-bound type 60 channel")
	assert.Contains(t, reloadedPlain.Models, "gpt-4.1", "apply_all must still apply updates to plain type 60 channel")

	// 6. BatchSetChannelTag & BatchSetChannelSource on plugin-bound type 60 MUST require task_plugin.bind.
	wBatchTag := httptest.NewRecorder()
	cBatchTag, _ := gin.CreateTestContext(wBatchTag)
	cBatchTag.Set("id", subAdmin.Id)
	cBatchTag.Set("role", subAdmin.Role)
	cBatchTag.Request = httptest.NewRequest(http.MethodPost, "/api/channel/batch/tag", strings.NewReader(`{"ids":[961],"tag":"hijacked"}`))
	cBatchTag.Request.Header.Set("Content-Type", "application/json")
	BatchSetChannelTag(cBatchTag)
	assert.Contains(t, wBatchTag.Body.String(), "task_plugin.bind")

	require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", boundCh.Id).UpdateColumn("channel_source", "").Error)
	wBatchSrc := httptest.NewRecorder()
	cBatchSrc, _ := gin.CreateTestContext(wBatchSrc)
	cBatchSrc.Set("id", subAdmin.Id)
	cBatchSrc.Set("role", subAdmin.Role)
	cBatchSrc.Request = httptest.NewRequest(http.MethodPost, "/api/channel/batch/source", strings.NewReader(`{"ids":[961],"channel_source":"official_pool"}`))
	cBatchSrc.Request.Header.Set("Content-Type", "application/json")
	BatchSetChannelSource(cBatchSrc)
	assert.Contains(t, wBatchSrc.Body.String(), "task_plugin.bind")

	// 7. Manual DetectAllChannelUpstreamModelUpdates enqueued by subAdmin without task_plugin.bind skips plugin-bound type 60!
	require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", plainCh.Id).UpdateColumn("status", common.ChannelStatusManuallyDisabled).Error)
	wDetectAll := httptest.NewRecorder()
	cDetectAll, _ := gin.CreateTestContext(wDetectAll)
	cDetectAll.Set("id", subAdmin.Id)
	cDetectAll.Set("role", subAdmin.Role)
	cDetectAll.Request = httptest.NewRequest(http.MethodPost, "/api/channel/upstream_updates/detect_all", nil)
	DetectAllChannelUpstreamModelUpdates(cDetectAll)
	require.Equal(t, http.StatusOK, wDetectAll.Code)

	var sysTask model.SystemTask
	require.NoError(t, db.Where("type = ?", model.SystemTaskTypeModelUpdate).Order("id desc").First(&sysTask).Error)
	require.NoError(t, db.Model(&sysTask).Updates(map[string]any{
		"status":       model.SystemTaskStatusRunning,
		"locked_by":    "r32-runner",
		"locked_until": common.GetTimestamp() + 300,
	}).Error)
	sysTask.Status = model.SystemTaskStatusRunning
	sysTask.LockedBy = "r32-runner"
	sysTask.LockedUntil = common.GetTimestamp() + 300
	(modelUpdateHandler{}).Run(context.Background(), &sysTask, "r32-runner")
	require.NoError(t, db.First(&sysTask, sysTask.ID).Error)
	assert.Contains(t, sysTask.Result, `"checked_channels":0`, "manual detect_all without task_plugin.bind must skip plugin-bound type 60 channel")

	// 8. Admin WITH task_plugin.bind can apply upstream model updates on plugin-bound type 60!
	wBindApply := httptest.NewRecorder()
	cBindApply, _ := gin.CreateTestContext(wBindApply)
	cBindApply.Set("id", bindAdmin.Id)
	cBindApply.Set("role", bindAdmin.Role)
	cBindApply.Request = httptest.NewRequest(http.MethodPost, "/api/channel/upstream_updates/apply", strings.NewReader(`{"id":961,"add_models":["gpt-4.1"]}`))
	cBindApply.Request.Header.Set("Content-Type", "application/json")
	ApplyChannelUpstreamModelUpdates(cBindApply)
	assert.Contains(t, wBindApply.Body.String(), `"success":true`)
	require.NoError(t, db.First(&reloadedBound, boundCh.Id).Error)
	assert.Contains(t, reloadedBound.Models, "gpt-4.1")

	t.Run("multi-key writes follow the binding on the locked channel", func(t *testing.T) {
		ch := model.Channel{Name: "multi", Type: constant.ChannelTypeNewAPI, Key: "k0\nk1", Group: "default", Models: "other", Status: common.ChannelStatusEnabled,
			ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 2}}
		require.NoError(t, db.Create(&ch).Error)
		snapshot, err := model.GetChannelById(ch.Id, true)
		require.NoError(t, err)
		require.NoError(t, db.Model(&ch).Update("setting", boundSetting).Error)
		snapshot.ChannelInfo.MultiKeyStatusList = map[int]int{0: 2}
		require.Error(t, snapshot.SaveMultiKeyManagement())
		manage := func(user model.User, action string) string {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Set("id", user.Id)
			c.Set("role", user.Role)
			c.Request = httptest.NewRequest(http.MethodPost, "/api/channel/multi_key/manage", strings.NewReader(`{"channel_id":`+strconv.Itoa(ch.Id)+`,"action":"`+action+`","key_index":0}`))
			ManageMultiKeys(c)
			return w.Body.String()
		}
		assert.Contains(t, manage(subAdmin, "get_key_status"), `"success":true`)
		assert.Contains(t, manage(subAdmin, "disable_key"), "task_plugin.bind")
		stored, err := model.GetChannelById(ch.Id, true)
		require.NoError(t, err)
		assert.Empty(t, stored.ChannelInfo.MultiKeyStatusList)
		assert.Contains(t, manage(bindAdmin, "disable_key"), `"success":true`)
	})

	t.Run("metadata removal checks only affected channels and rolls back the whole batch", func(t *testing.T) {
		ordinary := model.Model{ModelName: "plain-only"}
		shared := model.Model{ModelName: "gpt-4o"}
		require.NoError(t, db.Create(&ordinary).Error)
		require.NoError(t, db.Create(&shared).Error)
		require.NoError(t, db.Model(&plainCh).Update("models", "plain-only,gpt-4o").Error)
		remove := func(user model.User, ids ...int) string {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Set("id", user.Id)
			c.Set("role", user.Role)
			if len(ids) == 1 {
				c.Params = gin.Params{{Key: "id", Value: strconv.Itoa(ids[0])}}
				c.Request = httptest.NewRequest(http.MethodDelete, "/api/models/"+strconv.Itoa(ids[0])+"?remove_from_channels=true", nil)
				DeleteModelMeta(c)
			} else {
				payload, err := common.Marshal(gin.H{"model_ids": ids, "remove_from_channels": true})
				require.NoError(t, err)
				c.Request = httptest.NewRequest(http.MethodPost, "/api/models/batch_delete", strings.NewReader(string(payload)))
				BatchDeleteModelMeta(c)
			}
			return w.Body.String()
		}
		assert.Contains(t, remove(subAdmin, ordinary.Id, shared.Id), "task_plugin.bind")
		assert.Contains(t, remove(subAdmin, shared.Id), "task_plugin.bind")
		var unchanged model.Channel
		require.NoError(t, db.First(&unchanged, plainCh.Id).Error)
		assert.Equal(t, "plain-only,gpt-4o", unchanged.Models)
		assert.Contains(t, remove(subAdmin, ordinary.Id), `"success":true`)
		assert.Contains(t, remove(bindAdmin, shared.Id), `"success":true`)
	})
}

func TestModeFR32_DEC01_GetAdtyGiftFulfillmentsIncludesClosedSiteFlag(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := setupEpayLifecycleTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.AdtySite{}, &model.AdtyGiftFulfillment{}))

	root := model.User{Id: 9690, Username: "r32_gift_root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	cust := model.User{Id: 9691, Username: "r32_gift_cust", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&root).Error)
	require.NoError(t, db.Create(&cust).Error)

	closedSite := model.AdtySite{OwnerUserId: cust.Id, Subdomain: "r32-gf-closed", Status: model.AdtySiteStatusClosed}
	activeSite := model.AdtySite{OwnerUserId: cust.Id, Subdomain: "r32-gf-active", Status: model.AdtySiteStatusActive}
	require.NoError(t, db.Create(&closedSite).Error)
	require.NoError(t, db.Create(&activeSite).Error)

	require.NoError(t, db.Create(&model.AdtyGiftFulfillment{
		TradeNo:    "GF_CLOSED_" + strconv.Itoa(closedSite.Id),
		UserId:     cust.Id,
		SiteId:     closedSite.Id,
		BonusUSD:   decimal.NewFromInt(3),
		BonusQuota: 1_500_000,
		Status:     model.AdtyGiftFulfillmentPending,
	}).Error)
	require.NoError(t, db.Create(&model.AdtyGiftFulfillment{
		TradeNo:    "GF_ACTIVE_" + strconv.Itoa(activeSite.Id),
		UserId:     cust.Id,
		SiteId:     activeSite.Id,
		BonusUSD:   decimal.NewFromInt(2),
		BonusQuota: 1_000_000,
		Status:     model.AdtyGiftFulfillmentPending,
	}).Error)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Set("id", root.Id)
	c.Set("role", root.Role)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/adty/admin/gift-fulfillments?status=pending", nil)
	GetAdtyGiftFulfillments(c)
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), `"site_closed":true`)
	assert.Contains(t, w.Body.String(), `"site_closed":false`)
}
