package service

import (
	"context"
	"errors"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestWave1B3QuotaSettingChannelTypesToolPricesAndMinClamp(t *testing.T) {
	// GAP-P0-06: Quota setting hard bounds.
	require.Error(t, operation_setting.ValidateQuotaOption("quota_setting.pre_consume_multiplier", "0.5"))
	require.NoError(t, operation_setting.ValidateQuotaOption("quota_setting.pre_consume_multiplier", "1"))
	require.Error(t, operation_setting.ValidateQuotaOption("quota_setting.enable_free_model_pre_consume", "false"))
	require.NoError(t, operation_setting.ValidateQuotaOption("quota_setting.enable_free_model_pre_consume", "true"))
	require.Error(t, operation_setting.ValidateQuotaOption("quota_setting.trust_quota_usd", "10"))
	require.NoError(t, operation_setting.ValidateQuotaOption("quota_setting.trust_quota_usd", "0"))
	qs := operation_setting.GetQuotaSetting()
	assert.True(t, qs.EnableFreeModelPreConsume)
	assert.Equal(t, float64(0), qs.TrustQuotaUSD)

	// GAP-P0-06: All 6 non-text/task channels must NOT fall back to OpenAI.
	for _, chType := range []int{
		constant.ChannelTypeMidjourney,
		constant.ChannelTypeKling,
		constant.ChannelTypeJimeng,
		constant.ChannelTypeVidu,
		constant.ChannelTypeDoubaoVideo,
		constant.ChannelTypeTaskPlugin,
	} {
		apiType, ok := common.ChannelType2APIType(chType)
		assert.False(t, ok, "channel type %d must not map cleanly", chType)
		assert.Equal(t, -1, apiType, "channel type %d must not fall back to OpenAI", chType)
	}

	// GAP-P0-07: Zhipu & Alibaba search defaults must be normalized to USD (< 10$/1K),
	// and frozen RequestPriceSnapshot.ToolPrices must isolate settlement from mid-request edits.
	operation_setting.RebuildToolPriceIndex()
	for _, key := range []string{
		"search_std", "search_pro", "search_pro_sogou", "search_pro_quark",
		"search_strategy_turbo", "search_strategy_max", "search_strategy_agent", "search_strategy_agent_max",
	} {
		p := operation_setting.GetToolPrice(key)
		assert.Greater(t, p, 0.0, "tool %s must be positive", key)
		assert.Less(t, p, 10.0, "tool %s must be normalized to USD (not CNY)", key)
	}
	frozenTools := operation_setting.SnapshotToolPricesForModel("glm-4.5")
	origPrice := frozenTools["search_std"]
	require.NotEmpty(t, origPrice)
	origVal := operation_setting.GetToolPrice("search_std")
	defer operation_setting.SetToolPriceForTest("search_std", origVal)
	operation_setting.SetToolPriceForTest("search_std", 999)
	assert.Equal(t, 999.0, operation_setting.GetToolPrice("search_std"))
	assert.Equal(t, origPrice, frozenTools["search_std"])

	// GAP-P1-11 #4: DEC-001 positive due rounding to 0 clamps to 1 Quota; exact 0 stays 0.
	qZero, clampZero := common.QuotaFromPositiveDecimalChecked(decimal.Zero)
	assert.Equal(t, 0, qZero)
	assert.Nil(t, clampZero)

	qTiny, clampTiny := common.QuotaFromPositiveDecimalChecked(decimal.RequireFromString("0.0001"))
	assert.Equal(t, 1, qTiny)
	assert.Nil(t, clampTiny)
}

func TestWave1B3TaskPollingAuthTransientNoAutoRefundAndArtifactDomain(t *testing.T) {
	db := setupEpayQueryTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Task{}, &model.AdtySite{}, &model.AdtySiteDomain{}, &model.Option{}))
	prevMax := constant.TaskPollMaxFailures
	constant.TaskPollMaxFailures = 3
	t.Cleanup(func() { constant.TaskPollMaxFailures = prevMax })

	task := &model.Task{
		TaskID:    "task-wave1b3-auth",
		Platform:  constant.TaskPlatform("kling"),
		UserId:    1,
		ChannelId: 1,
		Status:    model.TaskStatusInProgress,
		PrivateData: model.TaskPrivateData{
			PollFailures: 2,
		},
	}
	require.NoError(t, db.Create(task).Error)

	// GAP-P1-18 / rules 02 §4.2 and §6: Auth / transient / transport poll failures at
	// max failures MUST NOT mark FAILURE or trigger refund. Polling backs off and the
	// reason is recorded for operators, but the task stays in the poll set and in
	// the 72h timeout sweep so an upstream recovery or the sweep can still end it.
	before := time.Now().Unix()
	err := recordPollFailure(context.Background(), nil, task, model.TaskStatusInProgress, pollClassAuth, 401, "unauthorized")
	require.NoError(t, err)
	var reloaded model.Task
	require.NoError(t, db.First(&reloaded, task.ID).Error)
	assert.Equal(t, model.TaskStatus(model.TaskStatusInProgress), reloaded.Status)
	assert.Contains(t, reloaded.PrivateData.PollReviewReason, "manual verification")
	assert.Empty(t, reloaded.PrivateData.BillingReviewReason)
	assert.GreaterOrEqual(t, reloaded.PrivateData.PollRetryAt, before+60)
	assert.Empty(t, reloaded.FailReason)
	pollable := model.GetAllUnFinishSyncTasks(10)
	require.Len(t, pollable, 1)
	assert.Equal(t, task.ID, pollable[0].ID)
	require.NoError(t, db.Model(&model.Task{}).Where("id = ?", task.ID).Update("submit_time", before-1).Error)
	assert.Len(t, model.GetTimedOutUnfinishedTasks(before, 10), 1)

	// GAP-P1-11 #3: CacheGetChannel distinguishes transient DB error (not ErrRecordNotFound)
	// from genuine missing channel (wraps gorm.ErrRecordNotFound).
	_, transientErr := model.CacheGetChannel(999999)
	require.Error(t, transientErr)
	assert.False(t, errors.Is(transientErr, gorm.ErrRecordNotFound))
	require.NoError(t, db.AutoMigrate(&model.Channel{}))
	_, chErr := model.CacheGetChannel(999999)
	require.Error(t, chErr)
	assert.True(t, errors.Is(chErr, gorm.ErrRecordNotFound))

	// GAP-P1-19 #4: Artifact URL never falls back to ServerAddress; uses dedicated API domain.
	prevSecret := common.CryptoSecret
	prevServer := system_setting.ServerAddress
	prevTaskAddr := system_setting.TaskPublicAddress
	common.CryptoSecret = "wave1b3-test-secret-0123456789abcdef"
	system_setting.ServerAddress = "https://web.example.com"
	system_setting.TaskPublicAddress = ""
	t.Cleanup(func() {
		common.CryptoSecret = prevSecret
		system_setting.ServerAddress = prevServer
		system_setting.TaskPublicAddress = prevTaskAddr
	})
	require.Error(t, ValidateTaskPublicAddressURL("https://web.example.com"))

	// Without api_base_url or TaskPublicAddress, main site refuses ServerAddress fallback.
	common.OptionMapRWMutex.Lock()
	if common.OptionMap == nil {
		common.OptionMap = map[string]string{}
	}
	common.OptionMapRWMutex.Unlock()
	prevAPIBase := adty_setting.GetSiteSetting().APIBaseURL
	require.NoError(t, model.ApplyOptionValues(map[string]string{"adty_site_setting.api_base_url": ""}))
	t.Cleanup(func() {
		_ = model.ApplyOptionValues(map[string]string{"adty_site_setting.api_base_url": prevAPIBase})
	})
	_, err = BuildTaskArtifactContentURLForSite("task-1", "out", 0)
	require.Error(t, err)

	require.NoError(t, model.ApplyOptionValues(map[string]string{"adty_site_setting.api_base_url": "https://api.example.com"}))
	artURL, err := BuildTaskArtifactContentURLForSite("task-1", "out", 0)
	require.NoError(t, err)
	assert.Contains(t, artURL, "https://api.example.com/v1/tasks/task-1/artifacts/out/content?access=")
}

func TestWave1B3RealtimeRevalidationAndViolationNoPrincipalOrEarning(t *testing.T) {
	db := setupEpayQueryTestDB(t)
	require.NoError(t, db.AutoMigrate(
		&model.User{},
		&model.Token{},
		&model.AdtySite{},
		&model.AdtyTeam{},
		&model.AdtyTeamMember{},
		&model.AdtyFundBatch{},
		&model.AdtyFundAllocation{},
		&model.AdtyOperatingPrincipalEvent{},
		&model.AdtySiteEarningEvent{},
	))

	ratio_setting.UpdateGroupRatioByJSONString(`{"default":1}`)

	user := &model.User{
		Username: "rt_user",
		Status:   common.UserStatusEnabled,
		Quota:    100000,
	}
	require.NoError(t, db.Create(user).Error)
	tok := &model.Token{
		UserId:         user.Id,
		Key:            "rtkeywave1b3",
		Status:         common.TokenStatusEnabled,
		UnlimitedQuota: true,
		ExpiredTime:    -1,
		Group:          "default",
	}
	require.NoError(t, db.Create(tok).Error)

	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	info := &relaycommon.RelayInfo{
		UserId:     user.Id,
		TokenId:    tok.Id,
		UsingGroup: "default",
	}
	require.NoError(t, RevalidateRealtimeTurnAccess(c, info))

	// A connection opened on personal funds cannot authorize new turns against a newly bound team.
	require.NoError(t, db.Model(tok).Updates(map[string]any{"team_id": 47, "team_key_status": model.AdtyTeamMemberActive}).Error)
	require.ErrorContains(t, RevalidateRealtimeTurnAccess(c, info), "payer changed")
	require.NoError(t, db.Model(tok).Update("team_id", 0).Error)

	// Expired token blocked.
	require.NoError(t, db.Model(tok).Update("expired_time", time.Now().Add(-time.Minute).Unix()).Error)
	require.Error(t, RevalidateRealtimeTurnAccess(c, info))
	require.NoError(t, db.Model(tok).Update("expired_time", -1).Error)

	// Token group changed blocked.
	require.NoError(t, db.Model(tok).Update("group", "vip").Error)
	require.Error(t, RevalidateRealtimeTurnAccess(c, info))
	require.NoError(t, db.Model(tok).Update("group", "default").Error)

	// Disabled user blocked.
	require.NoError(t, db.Model(user).Update("status", common.UserStatusDisabled).Error)
	require.Error(t, RevalidateRealtimeTurnAccess(c, info))
	require.NoError(t, db.Model(user).Update("status", common.UserStatusEnabled).Error)

	// Zero balance blocked.
	require.NoError(t, db.Model(user).Update("quota", 0).Error)
	require.Error(t, RevalidateRealtimeTurnAccess(c, info))

	// NEW-P1-15: violation: operation key creates zero principal consume events.
	require.NoError(t, adtyRecordPrincipalConsumeEventsTx(db, user.Id, "violation:req-1:1", []model.AdtyPrincipalBatchDelta{
		{Source: "topup", SiteId: 0, Quota: 50000},
	}))
	var cnt int64
	require.NoError(t, db.Model(&model.AdtyOperatingPrincipalEvent{}).Count(&cnt).Error)
	assert.Equal(t, int64(0), cnt)
}
