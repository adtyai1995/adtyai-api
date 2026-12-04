package service

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/glebarez/sqlite"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupEpayHealthTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := "file:" + strings.ReplaceAll(t.Name(), "/", "_") + "?mode=memory&cache=shared"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	require.NoError(t, db.AutoMigrate(
		&model.Option{},
		&model.User{},
		&model.PaymentOrder{},
		&model.Log{},
		&model.AuditLog{},
		&model.AdtyBalanceLedger{},
		&model.AdtyFundBatch{},
		&model.AdtyEpayChannel{},
		&model.ReferralCommission{},
		&model.PaymentOrphanEvent{},
	))

	oldDB := model.DB
	oldLogDB := model.LOG_DB
	oldRedis := common.RedisEnabled
	oldMemCache := common.MemoryCacheEnabled
	common.RedisEnabled = false
	common.MemoryCacheEnabled = false
	model.DB = db
	model.LOG_DB = db
	t.Cleanup(func() {
		model.DB = oldDB
		model.LOG_DB = oldLogDB
		common.RedisEnabled = oldRedis
		common.MemoryCacheEnabled = oldMemCache
		_ = sqlDB.Close()
	})
	return db
}

func TestEpayFollowUpCanceledFailedRecoveryOrphanClosingAndTeamHTTP(t *testing.T) {
	db := setupEpayHealthTestDB(t)
	now := time.Now().Unix()

	user := &model.User{Username: "epay_health_user", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(user).Error)

	httpsCh := &model.AdtyEpayChannel{
		Name: "HTTPS-Ch", GatewayURL: "https://pay.example.com", MerchantId: "1001", MerchantKey: "sec",
		SignType: model.AdtyEpaySignTypeMD5, OrderMode: model.AdtyEpayOrderModeAPI, Status: model.AdtyEpayStatusEnabled,
		Methods: []model.AdtyEpayChannelMethod{{Method: "alipay", TypeCode: "alipay", Enabled: true}},
	}
	require.NoError(t, db.Create(httpsCh).Error)

	httpCh := &model.AdtyEpayChannel{
		Name: "HTTP-Ch", GatewayURL: "http://pay.example.com", MerchantId: "1002", MerchantKey: "sec",
		SignType: model.AdtyEpaySignTypeMD5, OrderMode: model.AdtyEpayOrderModeAPI, Status: model.AdtyEpayStatusEnabled,
		Methods: []model.AdtyEpayChannelMethod{{Method: "alipay", TypeCode: "alipay", Enabled: true}},
	}
	require.NoError(t, db.Create(httpCh).Error)

	revokedCh := &model.AdtyEpayChannel{
		Name: "Revoked-Ch", GatewayURL: "https://revoked.example.com", MerchantId: "1003", MerchantKey: "",
		SignType: model.AdtyEpaySignTypeMD5, OrderMode: model.AdtyEpayOrderModeAPI, Status: model.AdtyEpayStatusRevoked,
		Methods: []model.AdtyEpayChannelMethod{{Method: "alipay", TypeCode: "alipay", Enabled: true}},
	}
	require.NoError(t, db.Create(revokedCh).Error)

	// 1. Canceled order within window with retryable team-query orphan that actually got paid -> recovers and closes orphan.
	require.NoError(t, db.Create(&model.PaymentOrder{
		TradeNo: "EPY_CANCELED_PAID", UserId: user.Id, Provider: model.PaymentProviderAdtyEpay,
		Method: "alipay", ChannelId: httpsCh.Id, Status: model.TopUpStatusCanceled,
		FaceUSD: decimal.NewFromInt(10), CreditQuota: 10 * common.QuotaPerUnitDecimal().IntPart(),
		PayAmount: decimal.NewFromInt(70), PayCurrency: "CNY",
		CreatedAt: now - 300, ExpireAt: now + 600,
	}).Error)
	require.NoError(t, db.Create(&model.PaymentOrphanEvent{
		Provider: model.PaymentProviderAdtyEpay, EventID: "team-query:EPY_CANCELED_PAID", EventType: "team_payment_query",
		ReferenceID: "EPY_CANCELED_PAID", Status: model.PaymentOrphanStatusPendingReview,
	}).Error)

	// 1b. Manual/general recovery via completeAdtyRecoveredTopUpWithOrphans still closes all legacy/unified orphan IDs.
	manualRecOrder := &model.PaymentOrder{
		TradeNo: "EPY_MANUAL_ORPHANS", UserId: user.Id, Provider: model.PaymentProviderAdtyEpay,
		Method: "alipay", ChannelId: httpsCh.Id, Status: model.TopUpStatusCanceled,
		FaceUSD: decimal.NewFromInt(10), CreditQuota: 10 * common.QuotaPerUnitDecimal().IntPart(),
		PayAmount: decimal.NewFromInt(70), PayCurrency: "CNY",
		CreatedAt: now - 300, ExpireAt: now + 600,
	}
	require.NoError(t, db.Create(manualRecOrder).Error)
	for _, evID := range []string{"hosted-query:EPY_MANUAL_ORPHANS", "epay-query:EPY_MANUAL_ORPHANS", "team-query:EPY_MANUAL_ORPHANS"} {
		require.NoError(t, db.Create(&model.PaymentOrphanEvent{
			Provider: model.PaymentProviderAdtyEpay, EventID: evID, EventType: "payment_query",
			ReferenceID: "EPY_MANUAL_ORPHANS", Status: model.PaymentOrphanStatusPendingReview,
		}).Error)
	}

	// 2. Failed order within window whose payment amount mismatches -> permanent credit rejection queues hosted-query orphan AND records rejected attempt.
	require.NoError(t, db.Create(&model.PaymentOrder{
		TradeNo: "EPY_FAILED_REJECT", UserId: user.Id, Provider: model.PaymentProviderAdtyEpay,
		Method: "alipay", ChannelId: httpsCh.Id, Status: common.TopUpStatusFailed,
		FaceUSD: decimal.NewFromInt(10), CreditQuota: 10 * common.QuotaPerUnitDecimal().IntPart(),
		PayAmount: decimal.NewFromInt(70), PayCurrency: "CNY",
		CreatedAt: now - 300, ExpireAt: now + 600,
	}).Error)

	// 3. Team order on HTTP channel past deadline -> must NOT queue team-query orphan event.
	require.NoError(t, db.Create(&model.PaymentOrder{
		TradeNo: "EPY_TEAM_HTTP", UserId: user.Id, Provider: model.PaymentProviderAdtyEpay,
		Method: "alipay", ChannelId: httpCh.Id, TeamId: 5, Status: common.TopUpStatusExpired,
		FaceUSD: decimal.NewFromInt(10), CreditQuota: 10 * common.QuotaPerUnitDecimal().IntPart(),
		PayAmount: decimal.NewFromInt(70), PayCurrency: "CNY",
		CreatedAt: now - 900, ExpireAt: now - 100,
	}).Error)

	// 4. Team order on HTTPS channel past deadline whose query errors -> queues deterministic team-query:<trade_no>.
	require.NoError(t, db.Create(&model.PaymentOrder{
		TradeNo: "EPY_TEAM_HTTPS", UserId: user.Id, Provider: model.PaymentProviderAdtyEpay,
		Method: "alipay", ChannelId: httpsCh.Id, TeamId: 5, Status: common.TopUpStatusExpired,
		FaceUSD: decimal.NewFromInt(10), CreditQuota: 10 * common.QuotaPerUnitDecimal().IntPart(),
		PayAmount: decimal.NewFromInt(70), PayCurrency: "CNY",
		CreatedAt: now - 900, ExpireAt: now - 100,
	}).Error)

	// 5. Non-team order on plain HTTP MD5 channel and order on revoked channel -> filtered out in SQL before external query.
	require.NoError(t, db.Create(&model.PaymentOrder{
		TradeNo: "EPY_NONTEAM_HTTP_MD5", UserId: user.Id, Provider: model.PaymentProviderAdtyEpay,
		Method: "alipay", ChannelId: httpCh.Id, Status: common.TopUpStatusPending,
		FaceUSD: decimal.NewFromInt(10), CreditQuota: 10 * common.QuotaPerUnitDecimal().IntPart(),
		PayAmount: decimal.NewFromInt(70), PayCurrency: "CNY",
		CreatedAt: now - 300, ExpireAt: now + 600,
	}).Error)
	require.NoError(t, db.Create(&model.PaymentOrder{
		TradeNo: "EPY_REVOKED_CH", UserId: user.Id, Provider: model.PaymentProviderAdtyEpay,
		Method: "alipay", ChannelId: revokedCh.Id, Status: common.TopUpStatusPending,
		FaceUSD: decimal.NewFromInt(10), CreditQuota: 10 * common.QuotaPerUnitDecimal().IntPart(),
		PayAmount: decimal.NewFromInt(70), PayCurrency: "CNY",
		CreatedAt: now - 300, ExpireAt: now + 600,
	}).Error)

	origQuery := adtyEpayQuery
	t.Cleanup(func() { adtyEpayQuery = origQuery })
	queryCounts := map[string]int{}
	adtyEpayQuery = func(ctx context.Context, ch *model.AdtyEpayChannel, outTradeNo string) (*AdtyEpayQueryResult, error) {
		queryCounts[outTradeNo]++
		switch outTradeNo {
		case "EPY_CANCELED_PAID":
			return &AdtyEpayQueryResult{
				Paid: true, RawStatus: "1", MoneyCNY: decimal.NewFromInt(70),
				TypeCode: "alipay", GatewayTradeNo: "GW_REC_1", OutTradeNo: outTradeNo, MerchantId: ch.MerchantId,
			}, nil
		case "EPY_FAILED_REJECT":
			return &AdtyEpayQueryResult{
				Paid: true, RawStatus: "1", MoneyCNY: decimal.NewFromInt(1), // mismatches 70 CNY
				TypeCode: "alipay", GatewayTradeNo: "GW_REJ_1", OutTradeNo: outTradeNo, MerchantId: ch.MerchantId,
			}, nil
		case "EPY_TEAM_HTTPS":
			return nil, errors.New("gateway timeout")
		default:
			return nil, errEpayOrderAbsent
		}
	}

	runAdtyEpayFollowUpQueries(now)

	// Verify canceled paid order recovered and retryable orphan closed.
	var recovered model.PaymentOrder
	require.NoError(t, db.Where("trade_no = ?", "EPY_CANCELED_PAID").First(&recovered).Error)
	assert.Equal(t, common.TopUpStatusSuccess, recovered.Status)
	var remainingPending int64
	require.NoError(t, db.Model(&model.PaymentOrphanEvent{}).
		Where("reference_id = ? AND status = ?", "EPY_CANCELED_PAID", model.PaymentOrphanStatusPendingReview).
		Count(&remainingPending).Error)
	assert.Zero(t, remainingPending)

	// Verify EPY_MANUAL_ORPHANS (with hosted-query: pending_review) was skipped by background poll,
	// while explicit completeAdtyRecoveredTopUpWithOrphans closes all three orphan IDs.
	assert.Zero(t, queryCounts["EPY_MANUAL_ORPHANS"], "background follow-up must not re-query hosted-query permanent rejects")
	_, _, _, recErr := completeAdtyRecoveredTopUpWithOrphans(manualRecOrder, model.AdtyPaymentFacts{
		Provider: model.PaymentProviderAdtyEpay, Method: "alipay",
		PaidAmount: decimal.NewFromInt(70), PaidCurrency: "CNY",
		GatewayTradeId: "GW_MAN_1", TxHash: "GW_MAN_1", Source: model.AdtyPaymentSourceQuery,
	}, "Recovered by epay order query")
	require.NoError(t, recErr)
	var manualRemaining int64
	require.NoError(t, db.Model(&model.PaymentOrphanEvent{}).
		Where("reference_id = ? AND status = ?", "EPY_MANUAL_ORPHANS", model.PaymentOrphanStatusPendingReview).
		Count(&manualRemaining).Error)
	assert.Zero(t, manualRemaining)

	// Verify failed rejected order queued under hosted-query: AND logged rejected attempt.
	var rejOrphan model.PaymentOrphanEvent
	require.NoError(t, db.Where("event_id = ?", "hosted-query:EPY_FAILED_REJECT").First(&rejOrphan).Error)
	assert.Equal(t, model.PaymentOrphanStatusPendingReview, rejOrphan.Status)
	var rejOrder model.PaymentOrder
	require.NoError(t, db.Where("trade_no = ?", "EPY_FAILED_REJECT").First(&rejOrder).Error)
	foundRejected := false
	for _, ev := range rejOrder.PaymentEvents {
		if ev.Outcome == "rejected" {
			foundRejected = true
			break
		}
	}
	assert.True(t, foundRejected, "expected rejected payment event on EPY_FAILED_REJECT")

	// Verify team HTTP did NOT create orphan event, while team HTTPS created deterministic team-query: event.
	var httpOrphanCount int64
	require.NoError(t, db.Model(&model.PaymentOrphanEvent{}).Where("reference_id = ?", "EPY_TEAM_HTTP").Count(&httpOrphanCount).Error)
	assert.Zero(t, httpOrphanCount)
	var httpsTeamOrphan model.PaymentOrphanEvent
	require.NoError(t, db.Where("event_id = ?", "team-query:EPY_TEAM_HTTPS").First(&httpsTeamOrphan).Error)
	assert.Equal(t, "team_payment_query", httpsTeamOrphan.EventType)

	// Verify non-team plain HTTP MD5 and revoked channel orders were skipped in SQL (last_query_at stays 0).
	var skippedHTTP, skippedRevoked model.PaymentOrder
	require.NoError(t, db.Where("trade_no = ?", "EPY_NONTEAM_HTTP_MD5").First(&skippedHTTP).Error)
	require.NoError(t, db.Where("trade_no = ?", "EPY_REVOKED_CH").First(&skippedRevoked).Error)
	assert.Zero(t, skippedHTTP.LastQueryAt)
	assert.Zero(t, skippedRevoked.LastQueryAt)
	assert.Zero(t, queryCounts["EPY_NONTEAM_HTTP_MD5"])
	assert.Zero(t, queryCounts["EPY_REVOKED_CH"])

	// Second tick after backoff: hosted-query: permanent reject must NOT be queried again,
	// whereas retryable team-query: orphan IS retried.
	assert.Equal(t, 1, queryCounts["EPY_FAILED_REJECT"])
	assert.Equal(t, 1, queryCounts["EPY_TEAM_HTTPS"])
	runAdtyEpayFollowUpQueries(now + 3600)
	assert.Equal(t, 1, queryCounts["EPY_FAILED_REJECT"], "permanently rejected hosted-query orphan must not repeat outbound query")
	assert.Equal(t, 2, queryCounts["EPY_TEAM_HTTPS"], "retryable team-query orphan should continue retrying")
}

// 网关已经给过我们 trade_no（订单在网关侧存在过），之后查单却回「订单不存在」，
// 说明网关侧状态已丢失或被清理，不能当作「确认未付」：取消/到期都不得据此释放预留，需转人工复核。
func TestEpayOrderAbsentAfterGatewayTradeNoIsHeldForReviewNotConfirmedUnpaid(t *testing.T) {
	db := setupEpayHealthTestDB(t)
	now := time.Now().Unix()

	ch := &model.AdtyEpayChannel{
		Name: "Absent-Ch", GatewayURL: "https://pay.example.com", MerchantId: "1001", MerchantKey: "sec",
		SignType: model.AdtyEpaySignTypeMD5, OrderMode: model.AdtyEpayOrderModeAPI, Status: model.AdtyEpayStatusEnabled,
		Methods: []model.AdtyEpayChannelMethod{{Method: "alipay", TypeCode: "alipay", Enabled: true}},
	}
	require.NoError(t, db.Create(ch).Error)
	newOrder := func(tradeNo string) *model.PaymentOrder {
		order := &model.PaymentOrder{
			TradeNo: tradeNo, UserId: 1, Provider: model.PaymentProviderAdtyEpay, Method: "alipay",
			ChannelId: ch.Id, GatewayTradeId: "GW_CREATED", Status: common.TopUpStatusPending,
			FaceUSD: decimal.NewFromInt(10), CreditQuota: 10 * common.QuotaPerUnitDecimal().IntPart(),
			PayAmount: decimal.NewFromInt(70), PayCurrency: "CNY",
			CreatedAt: now - 300, ExpireAt: now + 600,
		}
		require.NoError(t, db.Create(order).Error)
		return order
	}
	orphanCount := func(eventID string) int64 {
		var count int64
		require.NoError(t, db.Model(&model.PaymentOrphanEvent{}).
			Where("event_id = ? AND status = ?", eventID, model.PaymentOrphanStatusPendingReview).Count(&count).Error)
		return count
	}

	origQuery := adtyEpayQuery
	t.Cleanup(func() { adtyEpayQuery = origQuery })
	adtyEpayQuery = func(ctx context.Context, ch *model.AdtyEpayChannel, outTradeNo string) (*AdtyEpayQueryResult, error) {
		return nil, errEpayOrderAbsent
	}

	cancelOrder := newOrder("EPY_ABSENT_CANCEL")
	_, err := (adtyEpayProvider{}).Query(context.Background(), cancelOrder)
	require.ErrorIs(t, err, ErrAdtyEpayOrderMissingAtGateway)
	require.ErrorIs(t, (adtyEpayProvider{}).Cancel(cancelOrder), ErrAdtyEpayOrderMissingAtGateway)
	assert.EqualValues(t, 1, orphanCount("epay-channel-unavailable:EPY_ABSENT_CANCEL"), "cancel must queue a manual-review orphan instead of releasing the reserve")

	followUpOrder := newOrder("EPY_ABSENT_FOLLOWUP")
	runAdtyEpayFollowUpQueries(now)
	var reloaded model.PaymentOrder
	require.NoError(t, db.Where("trade_no = ?", followUpOrder.TradeNo).First(&reloaded).Error)
	for _, ev := range reloaded.PaymentEvents {
		assert.NotEqual(t, "unpaid", ev.Outcome, "a gateway that lost its own order is not a confirmed-unpaid sample that lets expiry release the reserve")
	}
	assert.EqualValues(t, 1, orphanCount("epay-channel-unavailable:EPY_ABSENT_FOLLOWUP"))
	assert.Equal(t, common.TopUpStatusPending, reloaded.Status)
}

func TestConfirmedCancellationCountsOnceAndRollsBackWithChannel(t *testing.T) {
	db := setupEpayHealthTestDB(t)
	ch := &model.AdtyEpayChannel{Name: "streak", Status: model.AdtyEpayStatusEnabled, UnpaidThreshold: 2}
	require.NoError(t, db.Create(ch).Error)
	ord := &model.PaymentOrder{TradeNo: "confirmed-cancel", UserId: 1, Provider: model.PaymentProviderAdtyEpay,
		ChannelId: ch.Id, ChannelConfigVersion: ch.ConfigVersion, Status: common.TopUpStatusPending}
	require.NoError(t, db.Create(ord).Error)
	confirm := func(*model.PaymentOrder) error { return nil }
	require.NoError(t, db.Exec("CREATE TRIGGER fail_streak BEFORE UPDATE OF unpaid_streak ON adty_epay_channels BEGIN SELECT RAISE(ABORT, 'test error'); END").Error)
	_, err := model.CancelAdtyTopUpAfterLock(ord.TradeNo, 1, confirm)
	require.Error(t, err)
	require.NoError(t, db.First(ord, ord.Id).Error)
	require.Equal(t, common.TopUpStatusPending, ord.Status)
	require.False(t, ord.UnpaidCounted)
	require.NoError(t, db.Exec("DROP TRIGGER fail_streak").Error)
	_, err = model.CancelAdtyTopUpAfterLock(ord.TradeNo, 1, confirm)
	require.NoError(t, err)
	_, err = model.CancelAdtyTopUpAfterLock(ord.TradeNo, 1, confirm)
	require.Error(t, err)
	require.NoError(t, db.First(ch, ch.Id).Error)
	require.NoError(t, db.First(ord, ord.Id).Error)
	require.True(t, ord.UnpaidCounted)
	require.Equal(t, 1, ch.UnpaidStreak)
}

func TestRunAdtyEpayProbesDoesNotReviveBrokenChannelAndRestoresAfterThreeOK(t *testing.T) {
	db := setupEpayHealthTestDB(t)
	oldProbe := adtyEpayProbe
	oldSetting := adty_setting.GetEpaySetting()
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
		"adty_epay_setting.probe_enabled":               "true",
		adty_setting.EpaySettingKeyProbeIntervalMinutes: "1",
	}))
	t.Cleanup(func() {
		adtyEpayProbe = oldProbe
		probeEnabled := "false"
		if oldSetting.ProbeEnabled {
			probeEnabled = "true"
		}
		_ = config.GlobalConfig.LoadFromDB(map[string]string{
			"adty_epay_setting.probe_enabled":               probeEnabled,
			adty_setting.EpaySettingKeyProbeIntervalMinutes: "5",
		})
	})

	ch := &model.AdtyEpayChannel{
		Name: "ProbeCh", GatewayURL: "https://pay.example.com", MerchantId: "1001", MerchantKey: "sec",
		SignType: model.AdtyEpaySignTypeMD5, OrderMode: model.AdtyEpayOrderModeAPI,
		ProbeMode: "query", Status: model.AdtyEpayStatusEnabled,
	}
	require.NoError(t, db.Create(ch).Error)

	// 1. Failing probe moves enabled channel to maintenance(probe) and never revives it while failing.
	adtyEpayProbe = func(ctx context.Context, c *model.AdtyEpayChannel) error {
		return errors.New("epay probe failed code -1: 商户密钥错误")
	}
	now := time.Now().Unix()
	runAdtyEpayProbes(now)
	got, err := model.GetAdtyEpayChannel(ch.Id)
	require.NoError(t, err)
	assert.Equal(t, model.AdtyEpayStatusMaintenance, got.Status)
	assert.Equal(t, model.AdtyEpayReasonProbe, got.StatusReason)
	assert.Equal(t, 1, got.ProbeFailCount)

	runAdtyEpayProbes(now + 120)
	got, err = model.GetAdtyEpayChannel(ch.Id)
	require.NoError(t, err)
	assert.Equal(t, model.AdtyEpayStatusMaintenance, got.Status)
	assert.Equal(t, 0, got.ProbeOkCount)

	// 2. Three consecutive verified probe successes restore the probe-maintenance channel.
	adtyEpayProbe = func(ctx context.Context, c *model.AdtyEpayChannel) error { return nil }
	runAdtyEpayProbes(now + 240)
	runAdtyEpayProbes(now + 360)
	got, err = model.GetAdtyEpayChannel(ch.Id)
	require.NoError(t, err)
	assert.Equal(t, model.AdtyEpayStatusMaintenance, got.Status)
	assert.Equal(t, 2, got.ProbeOkCount)

	runAdtyEpayProbes(now + 480)
	got, err = model.GetAdtyEpayChannel(ch.Id)
	require.NoError(t, err)
	assert.Equal(t, model.AdtyEpayStatusEnabled, got.Status)
	assert.Empty(t, got.StatusReason)
	assert.Equal(t, 0, got.ProbeOkCount)
}

func TestIncrementEpayUnpaidAtomicGuardAndPaymentAttemptDeduplication(t *testing.T) {
	db := setupEpayHealthTestDB(t)

	ch := &model.AdtyEpayChannel{
		Name: "AtomicUnpaidCh", GatewayURL: "https://pay.example.com", MerchantId: "1001", MerchantKey: "sec",
		SignType: model.AdtyEpaySignTypeMD5, OrderMode: model.AdtyEpayOrderModeAPI,
		Status: model.AdtyEpayStatusEnabled, UnpaidThreshold: 2, ConfigVersion: 3,
	}
	require.NoError(t, db.Create(ch).Error)

	// Stale config_version must NOT increment or change status.
	moved, _, streak, err := model.IncrementAdtyEpayUnpaidAndMaybeMaintain(ch.Id, 2, 2)
	require.NoError(t, err)
	assert.False(t, moved)
	assert.Zero(t, streak)

	// First matching increment: streak=1, stays enabled.
	moved, _, streak, err = model.IncrementAdtyEpayUnpaidAndMaybeMaintain(ch.Id, 3, 2)
	require.NoError(t, err)
	assert.False(t, moved)
	assert.Equal(t, 1, streak)

	// Second matching increment reaches threshold=2: atomically transitions to maintenance(unpaid).
	moved, name, streak, err := model.IncrementAdtyEpayUnpaidAndMaybeMaintain(ch.Id, 3, 2)
	require.NoError(t, err)
	assert.True(t, moved)
	assert.Equal(t, "AtomicUnpaidCh", name)
	assert.Equal(t, 2, streak)

	reloaded, err := model.GetAdtyEpayChannel(ch.Id)
	require.NoError(t, err)
	assert.Equal(t, model.AdtyEpayStatusMaintenance, reloaded.Status)
	assert.Equal(t, model.AdtyEpayReasonUnpaid, reloaded.StatusReason)
	assert.Equal(t, 2, reloaded.UnpaidStreak)

	// Once already in maintenance, further increments do not report a fresh transition.
	moved, _, streak, err = model.IncrementAdtyEpayUnpaidAndMaybeMaintain(ch.Id, 3, 2)
	require.NoError(t, err)
	assert.False(t, moved)
	assert.Equal(t, 3, streak)

	// RecordAdtyPaymentAttempt deduplicates consecutive automated "failed" and "rejected" outcomes,
	// while preserving state transitions and manual operator attempts (operatorID > 0).
	require.NoError(t, db.Create(&model.PaymentOrder{
		TradeNo: "EPY_DEDUP_EVT", UserId: 1, Provider: model.PaymentProviderAdtyEpay,
		Method: "alipay", Status: common.TopUpStatusPending,
	}).Error)

	require.NoError(t, model.RecordAdtyPaymentAttempt("EPY_DEDUP_EVT", model.PaymentProviderAdtyEpay, model.AdtyPaymentSourceQuery, "failed", 0))
	require.NoError(t, model.RecordAdtyPaymentAttempt("EPY_DEDUP_EVT", model.PaymentProviderAdtyEpay, model.AdtyPaymentSourceQuery, "failed", 0))
	require.NoError(t, model.RecordAdtyPaymentAttempt("EPY_DEDUP_EVT", model.PaymentProviderAdtyEpay, model.AdtyPaymentSourceQuery, "rejected", 0))
	require.NoError(t, model.RecordAdtyPaymentAttempt("EPY_DEDUP_EVT", model.PaymentProviderAdtyEpay, model.AdtyPaymentSourceQuery, "rejected", 0))
	require.NoError(t, model.RecordAdtyPaymentAttempt("EPY_DEDUP_EVT", model.PaymentProviderAdtyEpay, model.AdtyPaymentSourceQuery, "rejected", 99))
	require.NoError(t, model.RecordAdtyPaymentAttempt("EPY_DEDUP_EVT", model.PaymentProviderAdtyEpay, model.AdtyPaymentSourceQuery, "failed", 0))

	var ord model.PaymentOrder
	require.NoError(t, db.Where("trade_no = ?", "EPY_DEDUP_EVT").First(&ord).Error)
	require.Len(t, ord.PaymentEvents, 4)
	assert.Equal(t, "failed", ord.PaymentEvents[0].Outcome)
	assert.Equal(t, 0, ord.PaymentEvents[0].OperatorId)
	assert.Equal(t, "rejected", ord.PaymentEvents[1].Outcome)
	assert.Equal(t, 0, ord.PaymentEvents[1].OperatorId)
	assert.Equal(t, "rejected", ord.PaymentEvents[2].Outcome)
	assert.Equal(t, 99, ord.PaymentEvents[2].OperatorId)
	assert.Equal(t, "failed", ord.PaymentEvents[3].Outcome)
	assert.Equal(t, 0, ord.PaymentEvents[3].OperatorId)
}

func TestExpiredEpayOrdersRespectExpiredQuerySecondsSetting(t *testing.T) {
	db := setupEpayHealthTestDB(t)
	oldQuery := adtyEpayQuery
	oldSetting := adty_setting.GetEpaySetting()
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
		adty_setting.EpaySettingKeyExpiredQuerySeconds: "0",
		adty_setting.EpaySettingKeyQueryAfterSeconds:   "60",
	}))
	t.Cleanup(func() {
		adtyEpayQuery = oldQuery
		_ = config.GlobalConfig.LoadFromDB(map[string]string{
			adty_setting.EpaySettingKeyExpiredQuerySeconds: strconv.Itoa(oldSetting.ExpiredQuerySeconds),
			adty_setting.EpaySettingKeyQueryAfterSeconds:   strconv.Itoa(oldSetting.QueryAfterSeconds),
		})
	})

	ch := &model.AdtyEpayChannel{
		Name: "ExpiredQueryCh", GatewayURL: "https://pay.example.com", MerchantId: "1001", MerchantKey: "sec",
		SignType: model.AdtyEpaySignTypeMD5, OrderMode: model.AdtyEpayOrderModeAPI,
		Status: model.AdtyEpayStatusEnabled,
	}
	require.NoError(t, db.Create(ch).Error)

	now := time.Now().Unix()
	require.NoError(t, db.Create(&model.PaymentOrder{
		TradeNo: "EPY_EXP_RESPECT_SETTING", UserId: 1, Provider: model.PaymentProviderAdtyEpay,
		Method: "alipay", ChannelId: ch.Id, Status: common.TopUpStatusExpired,
		FaceUSD: decimal.NewFromInt(10), CreditQuota: 10 * common.QuotaPerUnitDecimal().IntPart(),
		PayAmount: decimal.NewFromInt(70), PayCurrency: "CNY",
		CreatedAt: now - 900, ExpireAt: now - 300,
	}).Error)

	var queried []string
	adtyEpayQuery = func(ctx context.Context, c *model.AdtyEpayChannel, tradeNo string) (*AdtyEpayQueryResult, error) {
		queried = append(queried, tradeNo)
		return &AdtyEpayQueryResult{Paid: false, RawStatus: "0", OutTradeNo: tradeNo}, nil
	}

	// Default / 0 disables follow-up queries for expired non-team orders.
	runAdtyEpayFollowUpQueriesWithContext(context.Background(), now)
	assert.NotContains(t, queried, "EPY_EXP_RESPECT_SETTING")

	// Configuring a positive window enables follow-up queries within that window.
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
		adty_setting.EpaySettingKeyExpiredQuerySeconds: "3600",
	}))
	runAdtyEpayFollowUpQueriesWithContext(context.Background(), now)
	assert.Contains(t, queried, "EPY_EXP_RESPECT_SETTING")
}

func TestEpayFollowUpQueuesManualReviewOnGatewayRefundedStatus2(t *testing.T) {
	db := setupEpayHealthTestDB(t)
	now := time.Now().Unix()

	ch := &model.AdtyEpayChannel{
		Name: "RefundStatus2Ch", GatewayURL: "https://pay.example.com", MerchantId: "1001", MerchantKey: "sec",
		SignType: model.AdtyEpaySignTypeMD5, OrderMode: model.AdtyEpayOrderModeAPI,
		Status:  model.AdtyEpayStatusEnabled,
		Methods: []model.AdtyEpayChannelMethod{{Method: "alipay", TypeCode: "alipay", Enabled: true}},
	}
	require.NoError(t, db.Create(ch).Error)

	require.NoError(t, db.Create(&model.PaymentOrder{
		TradeNo: "EPY_REFUND_STATUS_2", UserId: 1, Provider: model.PaymentProviderAdtyEpay,
		Method: "alipay", ChannelId: ch.Id, Status: common.TopUpStatusPending,
		FaceUSD: decimal.NewFromInt(10), CreditQuota: 10 * common.QuotaPerUnitDecimal().IntPart(),
		PayAmount: decimal.NewFromInt(70), PayCurrency: "CNY",
		CreatedAt: now - 300, ExpireAt: now + 600,
	}).Error)

	origQuery := adtyEpayQuery
	t.Cleanup(func() { adtyEpayQuery = origQuery })
	adtyEpayQuery = func(ctx context.Context, c *model.AdtyEpayChannel, outTradeNo string) (*AdtyEpayQueryResult, error) {
		return &AdtyEpayQueryResult{
			Paid:           false,
			Refunded:       true,
			RawStatus:      "2",
			TypeCode:       "alipay",
			GatewayTradeNo: "GW_REFUND_ST2",
			OutTradeNo:     outTradeNo,
			MerchantId:     c.MerchantId,
		}, nil
	}

	runAdtyEpayFollowUpQueries(now)

	var orphan model.PaymentOrphanEvent
	require.NoError(t, db.Where("event_id = ?", "reversal:epay-query:EPY_REFUND_STATUS_2").First(&orphan).Error)
	assert.Equal(t, "payment_reversal", orphan.EventType)
	assert.Equal(t, model.PaymentOrphanStatusPendingReview, orphan.Status)
	assert.Contains(t, orphan.Error, ErrAdtyEpayOrderRefunded.Error())

	var ord model.PaymentOrder
	require.NoError(t, db.Where("trade_no = ?", "EPY_REFUND_STATUS_2").First(&ord).Error)
	require.NotEmpty(t, ord.PaymentEvents)
	assert.Equal(t, "rejected", ord.PaymentEvents[len(ord.PaymentEvents)-1].Outcome)
}
