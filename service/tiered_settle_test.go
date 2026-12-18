package service

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	hosttypes "github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupBillingServiceTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db := setupAdtyServiceTestDB(t,
		&model.User{},
		&model.Token{},
		&model.Channel{},
		&model.Log{},
		&model.BillingOperation{},
		&model.AdtySite{},
		&model.AdtySiteCustomer{},
		&model.AdtySitePrice{},
		&model.AdtySiteWallet{},
		&model.AdtyTeam{},
		&model.AdtyAnomalyDisposition{},
		&model.AdtyFundBatch{},
		&model.AdtyFundAllocation{},
		&model.PaymentOrder{},
		&model.AdtySiteWalletLedger{},
		&model.AdtySiteEarningEvent{},
		&model.AdtySiteEarningDaily{},
		&model.AdtyOperatingPrincipalEvent{},
		&model.QuotaData{},
		&model.Model{},
	)
	model.InvalidateCatalogModelShelfCache()
	oldLogConsumeEnabled := common.LogConsumeEnabled
	oldBatchUpdate := common.BatchUpdateEnabled
	common.LogConsumeEnabled = true
	common.BatchUpdateEnabled = false
	t.Cleanup(func() {
		common.LogConsumeEnabled = oldLogConsumeEnabled
		common.BatchUpdateEnabled = oldBatchUpdate
		model.InvalidateCatalogModelShelfCache()
	})
	return db
}

func TestOpenRouterClaudeTieredBillingNoDoubleCountAnd200KThreshold(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := setupBillingServiceTestDB(t)

	const claudeExpr = `len <= 200000 ? tier("standard", p * 3 + cr * 0.3 + cc * 3.75 + cc1h * 6 + c * 15) : tier("long_context", p * 6 + cr * 0.6 + cc * 7.5 + cc1h * 12 + c * 22.5)`
	exprHash := billingexpr.ExprHashString(claudeExpr)

	runCase := func(t *testing.T, userID int, reqID string, channelType int, usage *dto.Usage) (quota int, matchedTier string) {
		t.Helper()
		require.NoError(t, db.Create(&model.User{
			Id:       userID,
			Username: reqID,
			Quota:    50_000_000,
			Status:   common.UserStatusEnabled,
		}).Error)
		require.NoError(t, db.Create(&model.Channel{
			Id:     userID,
			Type:   channelType,
			Name:   reqID,
			Status: common.ChannelStatusEnabled,
		}).Error)

		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)

		groupRatio := hosttypes.GroupRatioInfo{GroupRatio: 1}
		groupRatio.SetBilledGroupRatio(decimal.NewFromInt(1))

		info := &relaycommon.RelayInfo{
			UserId:          userID,
			TokenId:         0,
			IsPlayground:    true,
			RequestId:       reqID,
			OriginModelName: "claude-sonnet-4-6",
			UsingGroup:      "default",
			StartTime:       time.Now(),
			RelayFormat:     types.RelayFormatClaude,
			ChannelMeta: &relaycommon.ChannelMeta{
				ChannelId:   userID,
				ChannelType: channelType,
			},
			PriceData: hosttypes.PriceData{
				GroupRatioInfo: groupRatio,
			},
			TieredBillingSnapshot: &billingexpr.BillingSnapshot{
				BillingMode:       billing_setting.BillingModeTieredExpr,
				ModelName:         "claude-sonnet-4-6",
				ExprString:        claudeExpr,
				ExprHash:          exprHash,
				GroupRatio:        1,
				GroupRatioDecimal: "1",
				QuotaPerUnit:      float64(common.FixedQuotaPerUnit),
				ExprVersion:       1,
			},
		}
		require.Nil(t, PreConsumeBilling(c, 1000, info))
		require.NoError(t, PostTextConsumeQuota(c, info, usage, nil))

		var logRow model.Log
		require.NoError(t, db.Where("user_id = ?", userID).Order("id desc").First(&logRow).Error)
		var other map[string]any
		require.NoError(t, common.UnmarshalJsonStr(logRow.Other, &other))
		tier, _ := other["matched_tier"].(string)
		return logRow.Quota, tier
	}

	t.Run("OpenRouter Claude inclusive 150K with cache read/write stays in standard tier and avoids double counting", func(t *testing.T) {
		// OpenRouter reports inclusive prompt_tokens=150,000 containing 100,000 cache read,
		// 20,000 5m cache write, 10,000 1h cache write -> uncached text p = 20,000, len = 150,000 (<= 200,000).
		// USD cost: (20k*3 + 100k*0.3 + 20k*3.75 + 10k*6 + 1k*15) / 1M = (60k + 30k + 75k + 60k + 15k)/1M = $0.24
		// Quota: $0.24 * 500,000 = 120,000
		usage := &dto.Usage{
			PromptTokens:                150_000,
			CompletionTokens:            1_000,
			TotalTokens:                 151_000,
			UsageSemantic:               "anthropic",
			ClaudeCacheCreation5mTokens: 20_000,
			ClaudeCacheCreation1hTokens: 10_000,
			PromptTokensDetails: dto.InputTokenDetails{
				CachedTokens:             100_000,
				CacheCreationInputTokens: 30_000,
			},
		}
		quota, tier := runCase(t, 1001, "req-or-claude-150k", constant.ChannelTypeOpenRouter, usage)
		assert.Equal(t, "standard", tier, "inclusive 150K must not double-count cache into 280K long_context")
		assert.Equal(t, 120_000, quota)
	})

	t.Run("OpenRouter Claude inclusive 210K correctly enters long_context without double counting cache", func(t *testing.T) {
		// prompt_tokens=210,000 (inclusive): cr=100,000, cc=10,000 -> p=100,000, len=210,000 (> 200,000).
		// Long context USD: (100k*6 + 100k*0.6 + 10k*7.5 + 1k*22.5)/1M = (600k + 60k + 75k + 22.5k)/1M = $0.7575
		// Quota: $0.7575 * 500,000 = 378,750
		usage := &dto.Usage{
			PromptTokens:     210_000,
			CompletionTokens: 1_000,
			TotalTokens:      211_000,
			UsageSemantic:    "anthropic",
			PromptTokensDetails: dto.InputTokenDetails{
				CachedTokens:             100_000,
				CacheCreationInputTokens: 10_000,
			},
		}
		quota, tier := runCase(t, 1002, "req-or-claude-210k", constant.ChannelTypeOpenRouter, usage)
		assert.Equal(t, "long_context", tier)
		assert.Equal(t, 378_750, quota)
	})

	t.Run("Native Anthropic exclusive 120K text + 100K cache crosses 200K long_context", func(t *testing.T) {
		// Native Anthropic reports exclusive input_tokens=120,000 + 100,000 cached -> len = 220,000 (> 200,000).
		// Long context USD: (120k*6 + 100k*0.6 + 1k*22.5)/1M = (720k + 60k + 22.5k)/1M = $0.8025
		// Quota: $0.8025 * 500,000 = 401,250
		usage := &dto.Usage{
			PromptTokens:     120_000,
			CompletionTokens: 1_000,
			TotalTokens:      121_000,
			UsageSemantic:    "anthropic",
			PromptTokensDetails: dto.InputTokenDetails{
				CachedTokens: 100_000,
			},
		}
		quota, tier := runCase(t, 1003, "req-ant-claude-220k", constant.ChannelTypeAnthropic, usage)
		assert.Equal(t, "long_context", tier)
		assert.Equal(t, 401_250, quota)
	})
}

func TestTieredBillingClearsLegacyAudioInputPriceInConsumeLog(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := setupBillingServiceTestDB(t)

	require.NoError(t, db.Create(&model.User{
		Id:       2001,
		Username: "audio-tiered-user",
		Quota:    5_000_000,
		Status:   common.UserStatusEnabled,
	}).Error)
	require.NoError(t, db.Create(&model.Channel{
		Id:     2001,
		Type:   constant.ChannelTypeGemini,
		Name:   "gemini-ch",
		Status: common.ChannelStatusEnabled,
	}).Error)

	// Confirm legacy Gemini audio input price table has a non-zero price for gemini-2.5-flash.
	require.Greater(t, operation_setting.GetGeminiInputAudioPricePerMillionTokens("gemini-2.5-flash"), 0.0)

	const geminiExpr = `tier("standard", p * 0.3 + ai * 1 + c * 2.5)`
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

	groupRatio := hosttypes.GroupRatioInfo{GroupRatio: 1}
	groupRatio.SetBilledGroupRatio(decimal.NewFromInt(1))

	info := &relaycommon.RelayInfo{
		UserId:          2001,
		IsPlayground:    true,
		RequestId:       "req-tiered-audio-log",
		OriginModelName: "gemini-2.5-flash",
		UsingGroup:      "default",
		StartTime:       time.Now(),
		RelayFormat:     types.RelayFormatOpenAI,
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelId:   2001,
			ChannelType: constant.ChannelTypeGemini,
		},
		PriceData: hosttypes.PriceData{
			GroupRatioInfo: groupRatio,
		},
		TieredBillingSnapshot: &billingexpr.BillingSnapshot{
			BillingMode:       billing_setting.BillingModeTieredExpr,
			ModelName:         "gemini-2.5-flash",
			ExprString:        geminiExpr,
			ExprHash:          billingexpr.ExprHashString(geminiExpr),
			GroupRatio:        1,
			GroupRatioDecimal: "1",
			QuotaPerUnit:      float64(common.FixedQuotaPerUnit),
			ExprVersion:       1,
		},
	}
	require.Nil(t, PreConsumeBilling(c, 500, info))

	usage := &dto.Usage{
		PromptTokens:     2000,
		CompletionTokens: 1000,
		TotalTokens:      3000,
		PromptTokensDetails: dto.InputTokenDetails{
			AudioTokens: 1000,
		},
	}
	require.NoError(t, PostTextConsumeQuota(c, info, usage, nil))

	var logRow model.Log
	require.NoError(t, db.Where("user_id = ?", 2001).Order("id desc").First(&logRow).Error)
	assert.NotContains(t, logRow.Content, "Audio input cost")
	var other map[string]any
	require.NoError(t, common.UnmarshalJsonStr(logRow.Other, &other))
	assert.NotContains(t, other, "audio_input_seperate_price")
	assert.NotContains(t, other, "audio_input_price")
	assert.Equal(t, billing_setting.BillingModeTieredExpr, other["billing_mode"])
}

func TestPrepareTieredBillingForSelectedGroupFreeToPaidSnapshotConsistency(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := setupBillingServiceTestDB(t)

	require.NoError(t, db.Create(&model.User{
		Id:       3001,
		Username: "autogroup-user",
		Quota:    1_000_000,
		Status:   common.UserStatusEnabled,
	}).Error)

	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

	const expr = `tier("standard", p * 2 + c * 8)`
	acceptedAt := time.Date(2026, 11, 20, 10, 30, 0, 0, time.UTC)

	freeRatio := hosttypes.GroupRatioInfo{GroupRatio: 0}
	freeRatio.SetBilledGroupRatio(decimal.Zero)

	info := &relaycommon.RelayInfo{
		UserId:          3001,
		IsPlayground:    true,
		RequestId:       "req-free-to-paid-retry",
		OriginModelName: "gpt-4.1",
		UsingGroup:      "free-group",
		StartTime:       acceptedAt,
		PriceData: hosttypes.PriceData{
			FreeModel:         true,
			GroupRatioInfo:    freeRatio,
			QuotaToPreConsume: 0,
		},
		TieredBillingSnapshot: &billingexpr.BillingSnapshot{
			BillingMode:                      billing_setting.BillingModeTieredExpr,
			ModelName:                        "gpt-4.1",
			ExprString:                       expr,
			ExprHash:                         billingexpr.ExprHashString(expr),
			GroupRatio:                       0,
			GroupRatioDecimal:                "0",
			EstimatedQuotaBeforeGroup:        1000,
			EstimatedQuotaBeforeGroupDecimal: "1000",
			EstimatedQuotaAfterGroup:         0,
			EstimatedTier:                    "standard",
			EstimatedBillingUnit:             billingexpr.BillingUnitToken,
			QuotaPerUnit:                     float64(common.FixedQuotaPerUnit),
			ExprVersion:                      1,
			AcceptedAt:                       acceptedAt.Unix(),
			BusinessTimezone:                 "Asia/Shanghai",
			AcceptedLocal:                    "2026-11-20T18:30:00+08:00",
		},
	}

	// Step 1: initial free-group acceptance freezes FreeModel=true and creates zero-reserve billing row.
	require.Nil(t, FreezeRequestBillingPayer(c, info))
	initialSnap := AdtyFrozenPriceSnapshot(c)
	require.NotNil(t, initialSnap)
	assert.True(t, initialSnap.FreeModel)
	assert.Equal(t, "free-group", initialSnap.BillingGroup)

	// Step 2: auto_group retry switches to paid-group (ratio 1.5).
	paidRatio := hosttypes.GroupRatioInfo{GroupRatio: 1.5}
	paidRatio.SetBilledGroupRatio(decimal.RequireFromString("1.5"))
	info.UsingGroup = "paid-group"
	info.PriceData.GroupRatioInfo = paidRatio
	adtyRememberPriceFactors(c, adtyDefaultPriceFactors("paid-group", decimal.RequireFromString("1.5")))

	apiErr := PrepareTieredBillingForSelectedGroup(c, info)
	require.Nil(t, apiErr)

	// 1. In-memory RelayInfo + TieredBillingSnapshot updated.
	assert.False(t, info.PriceData.FreeModel)
	assert.Equal(t, 1500, info.PriceData.QuotaToPreConsume)
	assert.Equal(t, 1500, info.TieredBillingSnapshot.EstimatedQuotaAfterGroup)
	assert.Equal(t, "1.5", info.TieredBillingSnapshot.GroupRatioDecimal)
	assert.Equal(t, 1500, info.Billing.GetPreConsumedQuota())

	// 2. Gin context frozen snapshot updated and preserves AcceptedAt.
	ctxSnap := AdtyFrozenPriceSnapshot(c)
	require.NotNil(t, ctxSnap)
	assert.False(t, ctxSnap.FreeModel)
	assert.Equal(t, "paid-group", ctxSnap.BillingGroup)
	assert.Equal(t, "1.5", ctxSnap.BilledGroupRatio)
	assert.Equal(t, acceptedAt.Unix(), ctxSnap.AcceptedAt)

	// 3. Persisted billing_operations.price_snapshot matches Gin context & memory.
	op, err := model.GetBillingOperation("request:" + info.RequestId)
	require.NoError(t, err)
	require.NotNil(t, op)
	dbSnap := model.DecodeRequestPriceSnapshot(op.PriceSnapshot)
	require.NotNil(t, dbSnap)
	assert.False(t, dbSnap.FreeModel)
	assert.Equal(t, "paid-group", dbSnap.BillingGroup)
	assert.Equal(t, "1.5", dbSnap.BilledGroupRatio)
	assert.Equal(t, ctxSnap.RuleVersion, dbSnap.RuleVersion)
}

func TestPreAndPostWssConsumeQuotaPlaygroundAndMultiTurnLenTiers(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := setupBillingServiceTestDB(t)

	t.Run("PreWssConsumeQuota skips token lookup for playground and TokenId<=0", func(t *testing.T) {
		require.NoError(t, db.Create(&model.User{
			Id:       4001,
			Username: "rt-playground-user",
			Quota:    10_000_000,
			Status:   common.UserStatusEnabled,
		}).Error)

		const expr = `tier("standard", p * 4 + c * 24)`
		groupRatio := hosttypes.GroupRatioInfo{GroupRatio: 1}
		groupRatio.SetBilledGroupRatio(decimal.NewFromInt(1))

		for _, tc := range []struct {
			name         string
			reqID        string
			isPlayground bool
			tokenID      int
		}{
			{name: "playground with nonexistent token key", reqID: "req-rt-pg", isPlayground: true, tokenID: 999},
			{name: "non-playground with TokenId=0", reqID: "req-rt-notok", isPlayground: false, tokenID: 0},
		} {
			t.Run(tc.name, func(t *testing.T) {
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				c.Request = httptest.NewRequest(http.MethodGet, "/v1/realtime", nil)
				info := &relaycommon.RelayInfo{
					UserId:          4001,
					TokenId:         tc.tokenID,
					TokenKey:        "sk-nonexistent-key",
					IsPlayground:    tc.isPlayground,
					RequestId:       tc.reqID,
					OriginModelName: "gpt-realtime-2.1",
					UsingGroup:      "default",
					StartTime:       time.Now(),
					PriceData:       hosttypes.PriceData{GroupRatioInfo: groupRatio},
					TieredBillingSnapshot: &billingexpr.BillingSnapshot{
						BillingMode:       billing_setting.BillingModeTieredExpr,
						ModelName:         "gpt-realtime-2.1",
						ExprString:        expr,
						ExprHash:          billingexpr.ExprHashString(expr),
						GroupRatio:        1,
						GroupRatioDecimal: "1",
						QuotaPerUnit:      float64(common.FixedQuotaPerUnit),
						ExprVersion:       1,
					},
				}
				require.Nil(t, PreConsumeBilling(c, 0, info))
				err := PreWssConsumeQuota(c, info, &dto.RealtimeUsage{
					InputTokens:  10_000,
					OutputTokens: 1_000,
					TotalTokens:  11_000,
				})
				require.NoError(t, err)
				assert.Greater(t, info.RealtimeAlreadyCharged, 0)
			})
		}
	})

	t.Run("Multi-turn Realtime session with len-tiered expression bills per turn without triggering long_context", func(t *testing.T) {
		require.NoError(t, db.Create(&model.User{
			Id:       4002,
			Username: "rt-len-tiered-user",
			Quota:    50_000_000,
			Status:   common.UserStatusEnabled,
		}).Error)
		require.NoError(t, db.Create(&model.Channel{
			Id:     4002,
			Type:   constant.ChannelTypeOpenAI,
			Name:   "openai-rt",
			Status: common.ChannelStatusEnabled,
		}).Error)

		const lenTieredExpr = `len <= 200000 ? tier("standard", p * 4 + c * 20) : tier("long_context", p * 8 + c * 40)`
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodGet, "/v1/realtime", nil)

		groupRatio := hosttypes.GroupRatioInfo{GroupRatio: 1}
		groupRatio.SetBilledGroupRatio(decimal.NewFromInt(1))
		info := &relaycommon.RelayInfo{
			UserId:          4002,
			IsPlayground:    true,
			RequestId:       "req-rt-multiturn-len",
			OriginModelName: "gpt-realtime-tiered",
			UsingGroup:      "default",
			StartTime:       time.Now(),
			ChannelMeta: &relaycommon.ChannelMeta{
				ChannelId:   4002,
				ChannelType: constant.ChannelTypeOpenAI,
			},
			PriceData: hosttypes.PriceData{GroupRatioInfo: groupRatio},
			TieredBillingSnapshot: &billingexpr.BillingSnapshot{
				BillingMode:       billing_setting.BillingModeTieredExpr,
				ModelName:         "gpt-realtime-tiered",
				ExprString:        lenTieredExpr,
				ExprHash:          billingexpr.ExprHashString(lenTieredExpr),
				GroupRatio:        1,
				GroupRatioDecimal: "1",
				QuotaPerUnit:      float64(common.FixedQuotaPerUnit),
				ExprVersion:       1,
			},
		}
		require.Nil(t, PreConsumeBilling(c, 0, info))

		// 3 turns of 80K input + 1K output each -> each turn len=80K <= 200K (standard).
		// Per-turn cost: (80k*4 + 1k*20)/1M = $0.34 -> 170,000 quota.
		// Total across 3 turns = 510,000 quota (combined 240K would wrongly cost 1,020,000 in long_context).
		turn := &dto.RealtimeUsage{InputTokens: 80_000, OutputTokens: 1_000, TotalTokens: 81_000}
		for range 3 {
			require.NoError(t, PreWssConsumeQuota(c, info, turn))
		}
		sumUsage := &dto.RealtimeUsage{InputTokens: 240_000, OutputTokens: 3_000, TotalTokens: 243_000}
		require.NoError(t, PostWssConsumeQuota(c, info, "gpt-realtime-tiered", sumUsage, nil))

		var logRow model.Log
		require.NoError(t, db.Where("user_id = ?", 4002).Order("id desc").First(&logRow).Error)
		assert.Equal(t, 510_000, logRow.Quota, "multi-turn session must not trigger 200K long_context tier on summed input")
		var other map[string]any
		require.NoError(t, common.UnmarshalJsonStr(logRow.Other, &other))
		assert.Equal(t, "standard", other["matched_tier"])
	})

	t.Run("Single-tier linear Realtime expression keeps combined settlement behavior unchanged", func(t *testing.T) {
		require.NoError(t, db.Create(&model.User{
			Id:       4003,
			Username: "rt-linear-user",
			Quota:    50_000_000,
			Status:   common.UserStatusEnabled,
		}).Error)
		require.NoError(t, db.Create(&model.Channel{
			Id:     4003,
			Type:   constant.ChannelTypeOpenAI,
			Name:   "openai-rt-linear",
			Status: common.ChannelStatusEnabled,
		}).Error)

		const linearExpr = `tier("standard", p * 4 + c * 20)`
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodGet, "/v1/realtime", nil)

		groupRatio := hosttypes.GroupRatioInfo{GroupRatio: 1}
		groupRatio.SetBilledGroupRatio(decimal.NewFromInt(1))
		info := &relaycommon.RelayInfo{
			UserId:          4003,
			IsPlayground:    true,
			RequestId:       "req-rt-linear",
			OriginModelName: "gpt-realtime-2.1",
			UsingGroup:      "default",
			StartTime:       time.Now(),
			ChannelMeta: &relaycommon.ChannelMeta{
				ChannelId:   4003,
				ChannelType: constant.ChannelTypeOpenAI,
			},
			PriceData: hosttypes.PriceData{GroupRatioInfo: groupRatio},
			TieredBillingSnapshot: &billingexpr.BillingSnapshot{
				BillingMode:       billing_setting.BillingModeTieredExpr,
				ModelName:         "gpt-realtime-2.1",
				ExprString:        linearExpr,
				ExprHash:          billingexpr.ExprHashString(linearExpr),
				GroupRatio:        1,
				GroupRatioDecimal: "1",
				QuotaPerUnit:      float64(common.FixedQuotaPerUnit),
				ExprVersion:       1,
			},
		}
		require.Nil(t, PreConsumeBilling(c, 0, info))
		turn := &dto.RealtimeUsage{InputTokens: 10_000, OutputTokens: 1_000, TotalTokens: 11_000}
		for range 2 {
			require.NoError(t, PreWssConsumeQuota(c, info, turn))
		}
		// Ensure accumulator was not created for linear expression without len.
		_, hasAccum := c.Get(realtimeTieredAccumContextKey)
		assert.False(t, hasAccum)

		sumUsage := &dto.RealtimeUsage{InputTokens: 20_000, OutputTokens: 2_000, TotalTokens: 22_000}
		require.NoError(t, PostWssConsumeQuota(c, info, "gpt-realtime-2.1", sumUsage, nil))

		var logRow model.Log
		require.NoError(t, db.Where("user_id = ?", 4003).Order("id desc").First(&logRow).Error)
		// (20k*4 + 2k*20)/1M * 500k = 0.12 * 500k = 60,000
		assert.Equal(t, 60_000, logRow.Quota)
	})
}
