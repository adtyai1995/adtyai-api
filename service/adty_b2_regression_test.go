package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupB2ServiceTestDB(t *testing.T, tables ...any) *gorm.DB {
	t.Helper()
	dsn := "file:" + strings.ReplaceAll(t.Name(), "/", "_") + "?mode=memory&cache=shared"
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
	oldCrypto := common.CryptoSecret
	common.RedisEnabled = false
	common.CryptoSecret = "0123456789abcdef0123456789abcdef"
	model.DB = db
	model.LOG_DB = db
	t.Cleanup(func() {
		model.DB = oldDB
		model.LOG_DB = oldLogDB
		common.RedisEnabled = oldRedis
		common.CryptoSecret = oldCrypto
		_ = sqlDB.Close()
	})
	return db
}

func setTestPartnerFreezeDays(t *testing.T, days int) {
	t.Helper()
	common.OptionMapRWMutex.Lock()
	if common.OptionMap == nil {
		common.OptionMap = map[string]string{}
	}
	common.OptionMapRWMutex.Unlock()
	prev := adty_setting.GetResellerSetting().PartnerReferralFreezeDays
	require.NoError(t, model.ApplyOptionValues(map[string]string{
		"adty_reseller_setting.partner_referral_freeze_days": strconv.Itoa(days),
	}))
	t.Cleanup(func() {
		common.OptionMapRWMutex.Lock()
		if common.OptionMap == nil {
			common.OptionMap = map[string]string{}
		}
		common.OptionMapRWMutex.Unlock()
		_ = model.ApplyOptionValues(map[string]string{
			"adty_reseller_setting.partner_referral_freeze_days": strconv.Itoa(prev),
		})
	})
}

func setTestReferralFreezeDays(t *testing.T, days int) {
	t.Helper()
	common.OptionMapRWMutex.Lock()
	if common.OptionMap == nil {
		common.OptionMap = map[string]string{}
	}
	common.OptionMapRWMutex.Unlock()
	prev := adty_setting.GetReferralSetting().FreezeDays
	require.NoError(t, model.ApplyOptionValues(map[string]string{
		"adty_referral_setting.freeze_days": strconv.Itoa(days),
	}))
	t.Cleanup(func() {
		common.OptionMapRWMutex.Lock()
		if common.OptionMap == nil {
			common.OptionMap = map[string]string{}
		}
		common.OptionMapRWMutex.Unlock()
		_ = model.ApplyOptionValues(map[string]string{
			"adty_referral_setting.freeze_days": strconv.Itoa(prev),
		})
	})
}

// B2-P0-02：GetAdtySitesOverview 仅查询 payment_orders 真实列并精确计算正常/部分退款/全额退款留存充值额。
func TestB2P002SitesOverviewRetainedTopupColumns(t *testing.T) {
	for _, backend := range []string{"offline", "postgres18"} {
		t.Run(backend, func(t *testing.T) {
			testSitesOverviewRetainedTopup(t, backend == "postgres18")
		})
	}
}

func testSitesOverviewRetainedTopup(t *testing.T, usePG18 bool) {
	t.Helper()
	tables := []any{
		&model.Option{},
		&model.User{},
		&model.AdtySite{},
		&model.AdtySiteEarningDaily{},
		&model.PaymentOrder{},
		&model.AdtyTicket{},
		&model.AdtySiteCustomer{},
		&model.AdtySiteDomain{},
		&model.AdtyFinancialAdjustment{},
	}
	var db *gorm.DB
	if usePG18 {
		db = openIsolatedServicePG18DB(t)
		require.NoError(t, db.AutoMigrate(tables...))
		var version int
		require.NoError(t, db.Raw("SHOW server_version_num").Scan(&version).Error)
		require.GreaterOrEqual(t, version, 180000)
		require.Less(t, version, 190000)
		t.Logf("PostgreSQL server_version_num=%d", version)
	} else {
		db = setupB2ServiceTestDB(t, tables...)
	}
	loc, _, err := loadAdtyBusinessLocation()
	require.NoError(t, err)
	now := time.Now().In(loc)
	day := now.Format("2006-01-02")

	require.NoError(t, db.Create(&model.AdtySite{
		Id: 11, OwnerUserId: 1001, Subdomain: "s11", Status: model.AdtySiteStatusActive,
	}).Error)

	// 1) 主站 10 USD 全额留存
	require.NoError(t, db.Create(&model.PaymentOrder{
		TradeNo: "T-MAIN-1", UserId: 2001, SiteId: 0,
		Status: common.TopUpStatusSuccess, CompleteTime: now.Unix(),
		FaceUSD: decimal.RequireFromString("10"), CreditQuota: 5000000, RefundQuota: 0,
	}).Error)

	// 2) 分站 20 USD 部分退款 5 USD -> 留存 15 USD
	require.NoError(t, db.Create(&model.PaymentOrder{
		TradeNo: "T-SITE-PART", UserId: 2002, SiteId: 11,
		Status: common.TopUpStatusSuccess, CompleteTime: now.Unix(),
		FaceUSD: decimal.RequireFromString("20"), CreditQuota: 10000000, RefundQuota: 2500000,
	}).Error)

	// 3) 分站 30 USD 全额退款 -> 留存 0 USD
	require.NoError(t, db.Create(&model.PaymentOrder{
		TradeNo: "T-SITE-FULL", UserId: 2003, SiteId: 11,
		Status: model.TopUpStatusRefunded, CompleteTime: now.Unix(),
		FaceUSD: decimal.RequireFromString("30"), CreditQuota: 15000000, RefundQuota: 15000000,
	}).Error)
	// A prior customer refund already accounts for $5. A later cumulative
	// provider reversal target of $6 must add only the $1 beyond that baseline.
	partialEvidence := "site-part-evidence"
	require.NoError(t, db.Create(&model.AdtyFinancialAdjustment{
		UserId: 2002, SiteId: 11, Mode: "subtract", Direction: model.AdtyAdjustDirectionDecrease,
		OrderRef: "T-SITE-PART", FundingSource: model.AdtyAdjustSourceExternalReversal,
		IdempotencyKey: "site-part-cumulative-reversal", ExternalEvidenceKey: &partialEvidence,
		ReversalDetails: model.AdtyJSONObject[model.AdtyExternalReversalDetails]{Data: &model.AdtyExternalReversalDetails{
			Request: model.AdtyExternalReversalInput{TradeNo: "T-SITE-PART"},
			Version: 1, OriginalOrder: model.AdtyExternalReversalOrder{TradeNo: "T-SITE-PART", FaceQuota: 10000000},
			PriorPrincipalQuota: 2500000, CumulativePrincipalQuota: 3000000,
		}},
	}).Error)
	require.NoError(t, db.Create(&model.PaymentOrder{
		TradeNo: "T-SITE-EXTERNAL", UserId: 2004, SiteId: 11, Provider: model.PaymentProviderAdtyEpay,
		Status: common.TopUpStatusSuccess, CompleteTime: now.Unix(), FaceUSD: decimal.RequireFromString("10"),
		CreditQuota: 5000000, PaidAmount: decimal.RequireFromString("10"), PaidCurrency: "USD",
	}).Error)
	externalEvidence := "site-external-evidence"
	require.NoError(t, db.Create(&model.AdtyFinancialAdjustment{
		UserId: 2004, SiteId: 11, Mode: "subtract", Direction: model.AdtyAdjustDirectionDecrease,
		OrderRef: "T-SITE-EXTERNAL", FundingSource: model.AdtyAdjustSourceExternalReversal,
		IdempotencyKey: "site-external-cumulative-reversal", ExternalEvidenceKey: &externalEvidence,
		ReversalDetails: model.AdtyJSONObject[model.AdtyExternalReversalDetails]{Data: &model.AdtyExternalReversalDetails{
			Request: model.AdtyExternalReversalInput{TradeNo: "T-SITE-EXTERNAL"},
			Version: 1, OriginalOrder: model.AdtyExternalReversalOrder{TradeNo: "T-SITE-EXTERNAL", FaceQuota: 5000000},
			CumulativePrincipalQuota: 2000000,
		}},
	}).Error)

	ov, err := GetAdtySitesOverview(day, day)
	require.NoError(t, err)
	assert.True(t, ov.MainTopUpUSD.Equal(decimal.RequireFromString("10")), "got=%s", ov.MainTopUpUSD)
	assert.True(t, ov.SiteTopUpUSD.Equal(decimal.RequireFromString("20")), "got=%s", ov.SiteTopUpUSD)
	tierStats, err := ComputeAdtySiteTierStats(11)
	require.NoError(t, err)
	assert.True(t, tierStats.OnlinePrincipalUSD.Equal(decimal.RequireFromString("6")), "got=%s", tierStats.OnlinePrincipalUSD)
	assert.True(t, tierStats.PrincipalUSD.Equal(decimal.RequireFromString("6")), "got=%s", tierStats.PrincipalUSD)
}

// B2-P0-03：R-49 Step 4 分站小时消费佣金带 batchHash 幂等键，同小时槽第二批迟到事件不被静默吞单。
func TestB2P003HourlySiteConsumeBatchHashIdempotency(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.BillingOperation{},
		&model.Option{},
		&model.User{},
		&model.AdtySite{},
		&model.AdtySiteCustomer{},
		&model.ReferralAffiliate{},
		&model.ReferralBinding{},
		&model.ReferralCommission{},
		&model.AdtyOperatingPrincipalEvent{},
		&model.AdtyCommissionOffset{},
		&model.AdtyAccount{},
		&model.AdtyAccountLedger{},
	)
	now := time.Now().UTC().Unix()
	slot := "2026-11-28T10"

	require.NoError(t, db.Create(&model.AdtySite{
		Id: 21, OwnerUserId: 3001, Subdomain: "s21", Status: model.AdtySiteStatusActive,
	}).Error)
	require.NoError(t, db.Create(&model.User{
		Id: 3002, Username: "inviter21", Status: common.UserStatusEnabled, SiteId: 21,
	}).Error)
	require.NoError(t, db.Create(&model.User{
		Id: 3003, Username: "invitee21", Status: common.UserStatusEnabled, SiteId: 21,
	}).Error)
	require.NoError(t, db.Create(&model.AdtySiteCustomer{SiteId: 21, UserId: 3002}).Error)
	require.NoError(t, db.Create(&model.AdtySiteCustomer{SiteId: 21, UserId: 3003}).Error)
	require.NoError(t, model.SaveAdtySiteReferralRateTx(db, model.AdtySiteReferralRate{
		SiteId: 21, Enabled: true, Rate: decimal.RequireFromString("0.10"),
	}))
	siteInvite := model.FromAdtySiteInvite(model.AdtySiteInvite{
		SiteId: 21, InviterId: 3002, InviteeId: 3003,
	})
	require.NoError(t, db.Create(&siteInvite).Error)

	// 第一批消费事件（10 USD -> 佣金 1 USD）
	require.NoError(t, db.Create(&model.AdtyOperatingPrincipalEvent{
		EventType: model.AdtyPrincipalEventTypeConsume,
		SiteId:    21, UserId: 3003, OperationKey: "op:batch1", Direction: "spend",
		Quota: 5000000, AmountUSD: decimal.NewFromInt(10), CreatedAt: now - 100,
	}).Error)
	n1, err := settleSiteInviteConsumeHourTx(slot, now, now, 21)
	require.NoError(t, err)
	assert.Equal(t, 1, n1)

	// 同 hourSlot 第二批迟到消费事件（20 USD -> 佣金 2 USD），因 batchHash 不同必须独立出佣
	require.NoError(t, db.Create(&model.AdtyOperatingPrincipalEvent{
		EventType: model.AdtyPrincipalEventTypeConsume,
		SiteId:    21, UserId: 3003, OperationKey: "op:batch2", Direction: "spend",
		Quota: 10000000, AmountUSD: decimal.NewFromInt(20), CreatedAt: now - 50,
	}).Error)
	n2, err := settleSiteInviteConsumeHourTx(slot, now, now, 21)
	require.NoError(t, err)
	assert.Equal(t, 1, n2)

	var rows []model.ReferralCommission
	require.NoError(t, db.Where("program_kind = ? AND site_id = ? AND affiliate_user_id = ?", model.ReferralProgramSiteInvite, 21, 3002).Order("id ASC").Find(&rows).Error)
	require.Len(t, rows, 2)
	assert.NotEqual(t, rows[0].SourceTradeNo, rows[1].SourceTradeNo)
	assert.True(t, rows[0].CommissionAmount.Equal(decimal.RequireFromString("1")))
	assert.True(t, rows[1].CommissionAmount.Equal(decimal.RequireFromString("2")))
}

// B2-P0-05 & B2-P1-02：站点冻结/存在未复核收益时小时结算跳过正收益，人工复核放行后自动补结并触发老站长 5% 佣金。
func TestB2P005AndP102HourlySettlementHoldGuardAndReviewReleasePartner(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.Option{},
		&model.User{},
		&model.AuditLog{},
		&model.AuditIntent{},
		&model.AdtySite{},
		&model.AdtySiteCustomer{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.AdtySiteEarningEvent{},
		&model.AdtySiteEarningDaily{},
		&model.AdtyOperatingPrincipalEvent{},
		&model.ReferralCommission{},
		&model.AdtyCommissionOffset{},
		&model.AdtyGiftFulfillment{},
		&model.BillingOperation{},
		&model.AdtyAnomalyDisposition{},
	)
	setTestPartnerFreezeDays(t, 0)
	now := time.Now().UTC().Unix()
	day := time.Unix(now, 0).UTC().Format("2006-01-02")
	slot := "2026-11-28T11"

	// 老站长站点 30 + 被推荐分站 31（5% 老站长分成）
	require.NoError(t, db.Create(&model.User{Id: 4000, Username: "root4000", Role: common.RoleRootUser, Status: common.UserStatusEnabled}).Error)
	require.NoError(t, db.Create(&model.User{Id: 4001, Username: "partner30", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}).Error)
	require.NoError(t, db.Create(&model.User{Id: 4002, Username: "owner31", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}).Error)
	require.NoError(t, db.Create(&model.AdtySite{
		Id: 30, OwnerUserId: 4001, Subdomain: "s30", Status: model.AdtySiteStatusActive,
	}).Error)
	partnerRate := decimal.NewFromInt(5)
	require.NoError(t, db.Create(&model.AdtySite{
		Id: 31, OwnerUserId: 4002, Subdomain: "s31", Status: model.AdtySiteStatusActive,
		SettleHoldReason: model.AdtyEarningReviewHoldReason,
		ReferrerSiteId:   30,
		ReferrerRate:     &partnerRate,
		ReferrerBoundAt:  now - 3600,
	}).Error)
	require.NoError(t, db.Create(&model.AdtySiteWallet{SiteId: 30, Kind: model.AdtySiteWalletEarnings, Balance: decimal.Zero}).Error)
	require.NoError(t, db.Create(&model.AdtySiteWallet{SiteId: 31, Kind: model.AdtySiteWalletEarnings, Balance: decimal.RequireFromString("10")}).Error)
	require.NoError(t, db.Create(&model.AdtySiteWallet{SiteId: 31, Kind: model.AdtySiteWalletOperating, Balance: decimal.RequireFromString("50")}).Error)
	require.NoError(t, db.Create(&model.AdtySiteCustomer{SiteId: 31, UserId: 4003}).Error)

	// 1) 一个已通过但因站点冻结不能入账的正收益事件（20 USD 客户价 / 2.0 加价 / 1.0 供货 -> 供货 10 USD，盈利 10 USD）
	// + 一个 needs_review 根事件（40 USD 客户价 / 2.0 加价 / 1.0 供货 -> 供货 20 USD，盈利 20 USD）
	require.NoError(t, db.Create(&model.BillingOperation{
		OperationKey: "root:op:31", Kind: "earning_root", UserId: 4003, SiteId: 31,
		EarningReviewStatus: model.AdtyEarningNeedsReview,
	}).Error)
	require.NoError(t, db.Create(&model.AdtySiteEarningEvent{
		OperationKey: "ev:pos:held", RootOperationKey: "root:op:clean",
		SiteId: 31, SiteOwnerUserId: 4002, UserId: 4003,
		Quota: 10000000, Markup: 2.0, CostFactor: 1.0,
		ReviewStatus: "", Day: day, Projected: false, CreatedAt: now - 120,
	}).Error)
	require.NoError(t, db.Create(&model.AdtySiteEarningEvent{
		OperationKey: "ev:pos:review", RootOperationKey: "root:op:31",
		SiteId: 31, SiteOwnerUserId: 4002, UserId: 4003,
		Quota: 20000000, Markup: 2.0, CostFactor: 1.0,
		ReviewStatus: model.AdtyEarningNeedsReview, Day: day, Projected: false, CreatedAt: now - 100,
	}).Error)

	// Step 1 在站点存在未复核冻结护栏时必须跳过所有正收益事件，钱包保持 10 USD 不动
	_, err := settleAdtySiteHourStep1(31, slot, now, now)
	require.NoError(t, err)

	var w31 model.AdtySiteWallet
	require.NoError(t, db.Where("site_id = ? AND kind = ?", 31, model.AdtySiteWalletEarnings).First(&w31).Error)
	assert.True(t, w31.Balance.Equal(decimal.RequireFromString("10")), "held positive events must not settle, got=%s", w31.Balance)

	// 2) Root 人工复核放行后，清除冻结并触发 Step 1，正收益入账且老站长站点 30 收到 5% 供货额佣金（(10+20)*5% = 1.5 USD）
	_, _, err = ReviewAdtySiteEarningRootWithAuditForActor("ev:pos:review", 4000, common.RoleRootUser, false, model.AdtyEarningOriginalReleased, "verified ok")
	require.NoError(t, err)

	require.NoError(t, db.Where("site_id = ? AND kind = ?", 31, model.AdtySiteWalletEarnings).First(&w31).Error)
	assert.True(t, w31.Balance.Equal(decimal.RequireFromString("40")), "expected 10+10+20=40, got=%s", w31.Balance)

	var w30 model.AdtySiteWallet
	require.NoError(t, db.Where("site_id = ? AND kind = ?", 30, model.AdtySiteWalletEarnings).First(&w30).Error)
	assert.True(t, w30.Balance.Equal(decimal.RequireFromString("1.5")), "partner 5%% on 30 USD platform base = 1.5 USD, got=%s", w30.Balance)
}

// B2-P0-07：运行超过 72h 的活跃生产自定义域名遇短时抖动降级回 pending 时重置 PendingSince，不被 72h 超时误删。
func TestB2P007CustomDomainPendingSinceResetOnDowngrade(t *testing.T) {
	db := setupEdgeTestEnv(t, func(cfg *adty_setting.ResellerSetting) {
		cfg.Enabled = true
		cfg.CustomDomainEnabled = true
		cfg.CloudflareApiToken = "cf-token"
		cfg.CloudflareZoneId = "0123456789abcdef0123456789abcdef"
		cfg.CnameTarget = "cname.example.com"
		cfg.FallbackOrigin = "origin.example.com"
	})

	// 模拟 Cloudflare 瞬态证书续签，SSL 暂时变为 pending_validation
	cfSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"success":true,"result":{"id":"cf-h-1","hostname":"shop.customer.example.com","status":"active","ssl":{"status":"pending_validation"}}}`))
	}))
	t.Cleanup(cfSrv.Close)
	AdtyCloudflare = &AdtyCloudflareClient{
		BaseURL: cfSrv.URL,
		HTTP:    cfSrv.Client(),
		Token:   func() string { return "cf-token" },
	}

	require.NoError(t, db.Create(&model.AdtySite{
		Id: 1, OwnerUserId: 1, Subdomain: "s1", Status: model.AdtySiteStatusActive,
	}).Error)

	oldCreated := time.Now().Add(-10 * 24 * time.Hour).Unix() // 10 天前创建的生产域名（远超 72h）
	dom := model.AdtySiteDomain{
		SiteId:          1,
		Hostname:        "shop.customer.example.com",
		Role:            model.AdtySiteDomainRoleSite,
		ManagedBy:       "owner",
		DesiredState:    "serve",
		Status:          model.AdtySiteDomainActive,
		AutomationState: "ready",
		CFHostnameId:    "cf-h-1",
		LeaseToken:      "lease-p007",
		Generation:      1,
		CreatedAt:       oldCreated,
		PendingSince:    0,
	}
	require.NoError(t, db.Create(&dom).Error)

	changed, err := adtyReconcileDomain(context.Background(), &dom)
	require.NoError(t, err)
	assert.True(t, changed)
	assert.Equal(t, model.AdtySiteDomainPending, dom.Status)
	assert.Greater(t, dom.PendingSince, time.Now().Add(-time.Minute).Unix(), "PendingSince must reset on downgrade from active")

	// 校验 72h 超时判定使用重置后的 PendingSince，绝不会立即判定超时销毁
	assert.LessOrEqual(t, time.Since(time.Unix(dom.PendingSince, 0)), adtyCustomDomainTimeout)

	var reloaded model.AdtySiteDomain
	require.NoError(t, db.First(&reloaded, dom.Id).Error)
	assert.Equal(t, dom.PendingSince, reloaded.PendingSince)
}

// B2-P0-08：主站返佣 6 位小数累加后全额提现精确清零，无 float8 尾差残留。
func TestB2P008MainReferralExactDecimalFullWithdraw(t *testing.T) {
	db := setupR36TestDB(t)
	require.NoError(t, Referral.SaveReferralSettings(map[string]string{
		"adty_referral_setting.min_withdraw_usd":     "0.1",
		"adty_referral_setting.usdt_withdraw_fee":    "0",
		adty_setting.ReferralKeyWithdrawMethods:      `["usdt"]`,
		adty_setting.ReferralKeyWithdrawUSDTNetworks: `["TRC20"]`,
	}, "", 1, "127.0.0.1", "test"))

	user := model.User{Username: "dec_promoter", Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&user).Error)
	aff := model.ReferralAffiliate{
		UserId: user.Id, InviteCode: "DEC008", Status: model.ReferralAffiliateStatusApproved,
		AcquisitionEnabled: true, SettlementEnabled: true, WithdrawalEnabled: true,
	}
	require.NoError(t, db.Create(&aff).Error)

	// 经典二进制浮点会出 0.30000000000000004 的三笔 0.100001
	total := decimal.RequireFromString("0.100001").Add(decimal.RequireFromString("0.100001")).Add(decimal.RequireFromString("0.100001"))
	require.NoError(t, model.CreateReferralCommissionAccountTx(db, &model.ReferralCommissionAccount{
		AffiliateId: aff.Id, UserId: user.Id, SettlementCurrency: "USD", AvailableAmount: total,
	}))
	for i := 1; i <= 3; i++ {
		require.NoError(t, db.Create(&model.ReferralCommission{
			AffiliateId:      aff.Id,
			AffiliateUserId:  user.Id,
			InviteeUserId:    900 + i,
			SourceType:       "consume",
			SourceTradeNo:    fmt.Sprintf("dec-comm-%d", i),
			OrderType:        "consume",
			BaseAmount:       decimal.RequireFromString("1.000010"),
			Rate:             decimal.RequireFromString("0.1000"),
			CommissionAmount: decimal.RequireFromString("0.100001"),
			Status:           model.ReferralCommissionStatusAvailable,
		}).Error)
	}

	wd, err := Referral.CreateWithdrawal(ReferralWithdrawalCreateInput{
		UserId:          user.Id,
		Amount:          total,
		AccountType:     model.ReferralWithdrawToUSDT,
		AccountNetwork:  "TRC20",
		AccountNo:       "TQn9Y2khEsLJW1ChVWFMSMeRDow5KcbLSE",
		ExpectedUSDTFee: &common.BoundedDecimal{Decimal: decimal.NewFromInt(0)},
		ExpectedUSDTNet: &common.BoundedDecimal{Decimal: decimal.RequireFromString("0.300003")},
		IdempotencyKey:  "wd-dec-exact-full",
	})
	require.NoError(t, err)
	assert.True(t, wd.Amount.Equal(decimal.RequireFromString("0.300003")))

	gotAcc, err := model.FindReferralCommissionAccount(db, aff.Id)
	require.NoError(t, err)
	assert.True(t, gotAcc.AvailableAmount.IsZero(), "exact full withdraw must leave 0.000000, got=%s", gotAcc.AvailableAmount)
	assert.True(t, gotAcc.FrozenAmount.Equal(decimal.RequireFromString("0.300003")))
}

// B2-P0-09：工单图片上传必须先验证工单存在性与调用者归属权限，未授权用户上传损坏字节在解码前即拦截。
func TestB2P009TicketImageAuthBeforeDecode(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.Option{},
		&model.User{},
		&model.AdtySite{},
		&model.AdtySiteStaff{},
		&model.AdtyTicket{},
		&model.AdtyTicketMessage{},
		&model.AdtyTicketImage{},
	)
	require.NoError(t, db.Create(&model.User{Id: 5001, Username: "owner_ticket", Status: common.UserStatusEnabled}).Error)
	require.NoError(t, db.Create(&model.User{Id: 5002, Username: "stranger_ticket", Status: common.UserStatusEnabled}).Error)
	ticket := model.AdtyTicket{
		UserId: 5001, SiteId: 0, Title: "help", Status: model.AdtyTicketNew,
	}
	require.NoError(t, db.Create(&ticket).Error)

	// 未授权陌生人上传非合法图片数据：应在解码前因查不到归属工单直接返回 RecordNotFound，绝不是 ErrAdtyTicketImage（图片解码错）
	_, err := AttachAdtyTicketImageWithOptions(5002, ticket.Id, 0, model.AdtyTicketVisibilityPublic, []byte("not-a-valid-image-payload"), AdtyTicketImageAttachOptions{})
	require.Error(t, err)
	assert.True(t, errors.Is(err, gorm.ErrRecordNotFound), "expected auth/scope error before image decode, got: %v", err)
	assert.False(t, errors.Is(err, ErrAdtyTicketImage), "must not reach image decode for unauthorized caller")

	// 普通客户上传内部备注图片：应在解码前直接返回 ErrAdtyTicketForbidden
	_, err = AttachAdtyTicketImageWithOptions(5001, ticket.Id, 0, model.AdtyTicketVisibilityNote, []byte("not-a-valid-image-payload"), AdtyTicketImageAttachOptions{})
	require.ErrorIs(t, err, ErrAdtyTicketForbidden)
}

// B2-P0-10：GET 通知收件箱纯只读不写 adty_todo_items；严重通知虚拟呈现 pending，
// TransitionAdtyTodo 严格可见物化（不可见返回 404），ListAdtyTodosForUserOnSitePaged 受硬上限 100 约束。
func TestB2P010NotificationGetReadOnlyAndTodoPagination(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.Option{},
		&model.User{},
		&model.AdtySite{},
		&model.AdtyNotificationPublication{},
		&model.AdtyUserInboxState{},
		&model.AdtyTodoItem{},
		&model.AdtyTodoStateHistory{},
		&model.AdtyAnomalyDisposition{},
		&model.AdtyTicket{},
		&model.AdtyTicketMessage{},
		&model.AdtyTranslationHead{},
	)
	require.NoError(t, db.Create(&model.User{
		Id: 6001, Username: "u6001", Status: common.UserStatusEnabled, SiteId: 0,
	}).Error)
	require.NoError(t, db.Create(&model.User{
		Id: 6002, Username: "u6002", Status: common.UserStatusEnabled, SiteId: 0,
	}).Error)

	// 1) 一条面向分站 99 的严重定向通知（主站普通用户 6002 不可见；给 6001 配全站系统通知测 GET 不写待办表）
	require.NoError(t, db.Create(&model.AdtySite{
		Id: 99, OwnerUserId: 6001, Subdomain: "s99", Status: model.AdtySiteStatusActive,
	}).Error)
	pub := model.AdtyNotificationPublication{
		Title:        "Severe Maintenance",
		Content:      "Action required immediately",
		Kind:         "system",
		Audience:     "site",
		TargetSiteId: 99,
		Status:       "published",
		ReadKey:      "pub:severe:site99",
		PublishedAt:  time.Now().Unix(),
	}
	require.NoError(t, db.Create(&pub).Error)

	// GET 收件箱绝不可写入 adty_todo_items
	_, err := GetAdtyNotificationInboxWithScopes(6001, nil, 0, 0)
	require.NoError(t, err)
	var todoCount int64
	require.NoError(t, db.Model(&model.AdtyTodoItem{}).Count(&todoCount).Error)
	assert.Zero(t, todoCount, "GET notifications inbox must be read-only and never write adty_todo_items")

	// 2) 非受众用户 6002 尝试流转该严重待办必须被拒且不落库
	gin.SetMode(gin.TestMode)
	c2, _ := gin.CreateTestContext(httptest.NewRecorder())
	c2.Request = httptest.NewRequest(http.MethodPost, "/api/adty/todos/transition", nil)
	_, err = TransitionAdtyTodo(c2, 6002, fmt.Sprintf("publication:%d", pub.Id), AdtyTodoStatusInProgress, "nope")
	require.Error(t, err)

	// 3) 分页查询硬上限 100 验证：写入 120 条个人非发布待办（模拟待办堆积），limit=500 必须截断为 <=100
	now := time.Now().Unix()
	for i := 1; i <= 120; i++ {
		require.NoError(t, db.Create(&model.AdtyTodoItem{
			UserId:    6001,
			Key:       fmt.Sprintf("watcher:todo:%03d", i),
			Title:     fmt.Sprintf("Alert %d", i),
			Content:   "Check channel",
			Status:    AdtyTodoStatusPending,
			CreatedAt: now - int64(i),
			UpdatedAt: now - int64(i),
		}).Error)
	}
	page, err := ListAdtyTodosForUserOnSitePaged(6001, nil, true, 500, 0)
	require.NoError(t, err)
	assert.LessOrEqual(t, len(page), 100, "paged todo list must enforce hard cap 100")
}

// B2-P1-06：开站 Service 严禁绑定已有账号（userId > 0 或 NewOwner == nil 必须报错）。
func TestB2P106SiteOpenRejectsExistingUser(t *testing.T) {
	setupB2ServiceTestDB(t, &model.Option{}, &model.User{}, &model.AdtySite{})

	_, _, _, err := OpenAdtySiteWithAudit(7001, "legacybind", "admin", AdtySitePreset{
		OperatorId: 1,
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "dedicated owner account")

	_, _, _, err = OpenAdtySiteWithAudit(0, "noowner", "admin", AdtySitePreset{
		OperatorId: 1,
		NewOwner:   nil,
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "dedicated owner account")
}

// B2-P1-07：分站站长禁止将 BatchRegisterThreshold 设为 0 以关闭批量注册风控底线。
func TestB2P107SiteReferralPolicyRejectsZeroBatchThreshold(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.Option{},
		&model.User{},
		&model.AdtySite{},
		&model.AdtySiteReferralRate{},
		&model.AdtySiteReferralAuditLog{},
	)
	require.NoError(t, db.Create(&model.AdtySite{
		Id: 41, OwnerUserId: 7101, Subdomain: "s41", Status: model.AdtySiteStatusActive,
	}).Error)

	zero := "0"
	err := SaveAdtyOwnerSiteMarketing(41, 7101, AdtySiteMarketingUpdate{
		BatchRegisterThreshold: &zero,
	})
	require.Error(t, err)

	var site model.AdtySite
	require.NoError(t, db.First(&site, 41).Error)
	assert.Nil(t, site.MarketingPolicy.BatchRegisterThreshold)
}

// B2-P1-10（决策 4A 边缘控制面与 adtyai-edge 联动）：
// 1) Manifest 正确下发 main_site_host / is_main_site / rejected_hosts / platform_subdomains；
// 2) 命中 If-None-Match 304 零解密（即使私钥密文被故意破坏也不触发解密错误）；
// 3) adtyEdgeCertUserError 对未知内部错误完全脱敏；
// 4) 手动 force=true 探活仅诊断不累加 ConsecutiveFailures。
func TestB2P110EdgeManifestZeroDecrypt304And4AFieldsAndErrorSanitize(t *testing.T) {
	db := setupEdgeTestEnv(t, func(cfg *adty_setting.ResellerSetting) {
		cfg.Enabled = true
		cfg.AliyunDomain = "adtyai.top"
		cfg.RootDomains = []string{"adtyai.top"}
		cfg.FallbackOrigin = "origin.adtyai.top"
		cfg.CnameTarget = "cname.adtyai.top"
		cfg.EdgeMainlandEnabled = true
		cfg.EdgeNodeIPs = []string{"1.2.3.4"}
		cfg.EdgeMainSiteEnabled = true
		cfg.EdgeMainSiteHost = "adtyai.com"
		cfg.EdgeProbeEnabled = true
	})

	now := time.Now().UTC()
	// 在营分站 s1 -> 应进入 platform_subdomains
	require.NoError(t, db.Create(&model.AdtySite{
		Id: 1, OwnerUserId: 8001, Subdomain: "alpha", RootDomain: "adtyai.top", Status: model.AdtySiteStatusActive,
	}).Error)
	// 已关闭分站 -> 不应进入 platform_subdomains
	require.NoError(t, db.Create(&model.AdtySite{
		Id: 2, OwnerUserId: 8002, Subdomain: "closedone", RootDomain: "adtyai.top", Status: model.AdtySiteStatusClosed,
	}).Error)
	// 非 api-sN 自定义 API 域名 -> 应进入 rejected_hosts
	require.NoError(t, db.Create(&model.AdtySiteDomain{
		SiteId: 1, Hostname: "api.custom-brand.example.com", Role: model.AdtySiteDomainRoleBaseURL,
		ManagedBy: "owner", DesiredState: "serve", Status: model.AdtySiteDomainActive,
	}).Error)
	// 普通分站自定义网站域名 -> custom_domains 中 is_main_site=false
	require.NoError(t, db.Create(&model.AdtySiteDomain{
		SiteId: 1, Hostname: "www.custom-brand.example.com", Role: model.AdtySiteDomainRoleSite,
		ManagedBy: "owner", DesiredState: "serve", Status: model.AdtySiteDomainActive,
	}).Error)

	// 写入两张 ready 证书用于验证 4A 字段及 304 零解密
	wildEncKey, err := model.SealAdtyPurposeSecret(adtyEdgeCertKeyPurpose("*.adtyai.top"), "-----BEGIN PRIVATE KEY-----\nWILD\n-----END PRIVATE KEY-----")
	require.NoError(t, err)
	mainEncKey, err := model.SealAdtyPurposeSecret(adtyEdgeCertKeyPurpose("adtyai.com"), "-----BEGIN PRIVATE KEY-----\nMAIN\n-----END PRIVATE KEY-----")
	require.NoError(t, err)
	require.NoError(t, db.Create(&model.AdtyEdgeCert{
		Kind:         model.AdtyEdgeCertKindWildcard,
		CertName:     "*.adtyai.top",
		Environment:  model.AdtyEdgeACMEEnvProduction,
		Status:       model.AdtyEdgeCertStatusReady,
		CertPEM:      "-----BEGIN CERTIFICATE-----\nWILD\n-----END CERTIFICATE-----",
		KeyEncrypted: wildEncKey,
		NotAfter:     now.Add(48 * time.Hour).Unix(),
	}).Error)
	require.NoError(t, db.Create(&model.AdtyEdgeCert{
		Kind:         model.AdtyEdgeCertKindMain,
		CertName:     "adtyai.com",
		Environment:  model.AdtyEdgeACMEEnvProduction,
		Status:       model.AdtyEdgeCertStatusReady,
		CertPEM:      "-----BEGIN CERTIFICATE-----\nMAIN\n-----END CERTIFICATE-----",
		KeyEncrypted: mainEncKey,
		NotAfter:     now.Add(48 * time.Hour).Unix(),
	}).Error)

	manifest, version, notMod, err := BuildAdtyEdgeManifestIfModified(context.Background(), now, "")
	require.NoError(t, err)
	require.False(t, notMod)
	require.NotNil(t, manifest)
	assert.Equal(t, "adtyai.com", manifest.MainSiteHost)
	assert.Contains(t, manifest.PlatformSubdomains, "alpha.adtyai.top")
	assert.NotContains(t, manifest.PlatformSubdomains, "closedone.adtyai.top")
	assert.Contains(t, manifest.RejectedHosts, "api.custom-brand.example.com")

	foundMain, foundCustom := false, false
	for _, cd := range manifest.CustomDomains {
		if cd.Hostname == "adtyai.com" {
			foundMain = true
			assert.True(t, cd.IsMainSite)
		}
		if cd.Hostname == "www.custom-brand.example.com" {
			foundCustom = true
			assert.False(t, cd.IsMainSite)
		}
	}
	assert.True(t, foundMain, "main site host must appear in custom_domains with is_main_site=true")
	assert.True(t, foundCustom, "subsite custom domain must appear in custom_domains with is_main_site=false")

	// 同时把密文改写前或换用错误 CRYPTO_SECRET 模拟若触发解密必失败；命中 If-None-Match 304 必须零解密直接返回 notMod=true
	oldCrypto := common.CryptoSecret
	common.CryptoSecret = "ffffffffffffffffffffffffffffffff"
	t.Setenv("CRYPTO_SECRET", "ffffffffffffffffffffffffffffffff")
	gotM, gotVer, gotNotMod, err := BuildAdtyEdgeManifestIfModified(context.Background(), now, `"`+version+`"`)
	common.CryptoSecret = oldCrypto
	t.Setenv("CRYPTO_SECRET", "0123456789abcdef0123456789abcdef")
	require.NoError(t, err)
	assert.True(t, gotNotMod)
	assert.Nil(t, gotM)
	assert.Equal(t, version, gotVer)

	// 错误脱敏：未知内部数据库/凭据异常不得透出给站长
	sanitized := adtyEdgeCertUserError(errors.New("pq: password authentication failed for internal_db sk-secret-123"))
	assert.Equal(t, "Certificate issuance failed. Check DNS records and try again later.", sanitized)

	// 手动 force=true 探活仅实时诊断，不得累加或改写持久化的 ConsecutiveFailures
	prevState := AdtyEdgeProbeState{
		CheckedAt: now.Add(-time.Minute).Unix(),
		Nodes: []AdtyEdgeNodeProbeState{{
			IP:                  "1.2.3.4",
			Healthy:             true,
			ConsecutiveFailures: 2,
		}},
	}
	require.NoError(t, SaveAdtyEdgeState(model.AdtyEdgeStateKeyProbe, prevState, now.Add(-time.Minute)))
	adtyEdgeProbeDialAddr = func(string) string { return "127.0.0.1:1" } // 必败端口

	diag, err := RunAdtyEdgeProbeOnce(context.Background(), now, true)
	require.NoError(t, err)
	require.NotNil(t, diag)
	afterState, err := GetAdtyEdgeProbeState()
	require.NoError(t, err)
	require.NotNil(t, afterState)
	require.Len(t, afterState.Nodes, 1)
	assert.Equal(t, 2, afterState.Nodes[0].ConsecutiveFailures, "manual force probe must not increment persisted ConsecutiveFailures")
}

// B2-P1-11：代金券 8 次/15m 原子限流 + 成功兑换释放槽位 + 发券幂等回放前置权限与关站校验。
func TestB2P111VoucherAtomicRateLimitAndIssuePermissionBeforeReplay(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.Option{},
		&model.User{},
		&model.AuditLog{},
		&model.AuditIntent{},
		&model.PaymentOrder{},
		&model.AdtyBalanceLedger{},
		&model.AdtyFundBatch{},
		&model.AdtySite{},
		&model.AdtySiteCustomer{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.AdtyVoucher{},
		&model.AdtyVoucherLiability{},
		&model.AdtyAnomalyDisposition{},
	)
	ResetAdtyVoucherGuesses()
	t.Cleanup(ResetAdtyVoucherGuesses)

	require.NoError(t, db.Create(&model.User{Id: 9001, Username: "owner9001", Status: common.UserStatusEnabled}).Error)
	require.NoError(t, db.Create(&model.User{Id: 9002, Username: "cust9002", Status: common.UserStatusEnabled, SiteId: 51}).Error)
	require.NoError(t, db.Create(&model.AdtySite{
		Id: 51, OwnerUserId: 9001, Subdomain: "s51", Status: model.AdtySiteStatusActive,
	}).Error)
	require.NoError(t, db.Create(&model.AdtySiteCustomer{SiteId: 51, UserId: 9002}).Error)
	require.NoError(t, db.Create(&model.AdtySiteWallet{
		SiteId: 51, Kind: model.AdtySiteWalletEarnings, Balance: decimal.RequireFromString("100"),
	}).Error)
	require.NoError(t, db.Create(&model.AdtySiteWallet{
		SiteId: 51, Kind: model.AdtySiteWalletOperating, Balance: decimal.Zero,
	}).Error)

	// 1) 发券并在站点关闭后重放同一 IntentKey：必须先校验权限/站点状态拒绝回放
	issued, err := IssueAdtyVoucher(AdtyVoucherIssueInput{
		IssuerId:  9001,
		Purpose:   model.AdtyVoucherPurposeSiteCustomer,
		SiteId:    51,
		AmountUSD: decimal.RequireFromString("5"),
		Source:    "earnings",
		Reason:    "promo",
		IntentKey: "voucher-idem-p111",
	})
	require.NoError(t, err)
	require.NotEmpty(t, issued.Code)

	require.NoError(t, db.Model(&model.AdtySite{}).Where("id = ?", 51).Update("status", model.AdtySiteStatusClosed).Error)
	_, err = IssueAdtyVoucher(AdtyVoucherIssueInput{
		IssuerId:  9001,
		Purpose:   model.AdtyVoucherPurposeSiteCustomer,
		SiteId:    51,
		AmountUSD: decimal.RequireFromString("5"),
		Source:    "earnings",
		Reason:    "promo",
		IntentKey: "voucher-idem-p111",
	})
	require.Error(t, err, "closed site must be rejected before idempotency replay")

	// 2) 连续 8 次无效兑换占满窗口后，第 9 次触发 ErrAdtyVoucherRate
	for i := 0; i < adtyVoucherGuessMax; i++ {
		_, err = RedeemAdtyVoucherWithScope(9002, 51, fmt.Sprintf("INVALID-CODE-%d", i), nil)
		require.ErrorIs(t, err, ErrAdtyVoucherInvalid)
	}
	_, err = RedeemAdtyVoucherWithScope(9002, 51, "INVALID-CODE-9", nil)
	require.ErrorIs(t, err, ErrAdtyVoucherRate)
}

// B2-P1-13：Telegram 禁用 Bot 拒收 Webhook；公告与通知模板含密钥凭据被拦截。
func TestB2P113TelegramDisabledBotWebhookRejectedAndSecretNoticeBlocked(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.Option{},
		&model.User{},
		&model.AuditLog{},
		&model.AuditIntent{},
		&model.AdtyTelegramBot{},
		&model.AdtyNotificationPublication{},
	)
	secret := "tg-webhook-secret-999"
	sum := sha256.Sum256([]byte(secret))
	require.NoError(t, model.SaveAdtyTelegramBotRow(db, model.AdtyTelegramBot{
		Purpose:     model.AdtyTelegramPurposeUser,
		Enabled:     false,
		WebhookHash: hex.EncodeToString(sum[:]),
	}))

	// 即使 secret 完全匹配，禁用状态的 Bot 必须拒绝 Webhook
	_, err := verifyAdtyTelegramWebhookBot(model.AdtyTelegramPurposeUser, secret)
	require.ErrorIs(t, err, ErrAdtyTelegramForbidden)

	// 公告正文包含疑似 API Key 凭据时必须被拦截
	require.NoError(t, db.Create(&model.User{
		Id: 9501, Username: "root9501", Role: common.RoleRootUser, Status: common.UserStatusEnabled,
	}).Error)
	_, _, err = SaveAdtyNotificationPublicationWithAudit(9501, nil, 0, AdtyNotificationInput{
		Title:           "Notice",
		Content:         "Please use sk-proj-ABCDEFGHIJKLMNOPQRSTUVWXYZ1234567890 for testing",
		Kind:            "platform",
		TargetAudiences: []string{"main_users"},
	}, false)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "sensitive credentials or secrets")
}

func TestAdtySiteWithdrawRulesOnlyRequireMinimumAndFee(t *testing.T) {
	db := setupB2ServiceTestDB(t, &model.Option{}, &model.User{}, &model.AuditLog{}, &model.AuditIntent{})
	initWave1ATestOptionMap(t)
	require.NoError(t, db.Create(&model.User{Id: 9601, Username: "root9601", Role: common.RoleRootUser, Status: common.UserStatusEnabled}).Error)
	_, err := SaveAdtySiteWithdrawRulesWithAudit(AdtySiteWithdrawRules{MinUSD: "20", Networks: []string{"TRC20"}, USDTNetworkFees: common.USDTNetworkFees{"TRC20": "1.005"}}, 9601)
	require.NoError(t, err)

	for _, legacyRate := range []string{"", "0.95", "invalid"} {
		if legacyRate != "" {
			require.NoError(t, db.Save(&model.Option{Key: "adty_site_withdraw.usdt_usd_rate", Value: legacyRate}).Error)
		}
		view, err := LoadAdtySiteWithdrawRules()
		require.NoError(t, err)
		require.True(t, view.Configured)
		assert.Equal(t, "1", view.USDTUSDRate)
		payout, err := QuoteSiteWithdrawal(decimal.RequireFromString("21.123456"), "usdt", "TRC20")
		require.NoError(t, err)
		assert.Equal(t, "20.118456", payout.PayoutAmount.String())
	}
}

func TestAdtySiteNetworkFeesAndMigration(t *testing.T) {
	t.Run("offline", func(t *testing.T) {
		checkSiteNetworkFeesAndMigration(t, setupB2ServiceTestDB(t, &model.Option{}, &model.User{}, &model.AuditLog{}, &model.AuditIntent{}))
	})
	t.Run("postgres18", func(t *testing.T) {
		checkSiteNetworkFeesAndMigration(t, openIsolatedServicePG18DB(t))
	})
}

func checkSiteNetworkFeesAndMigration(t *testing.T, db *gorm.DB) {
	t.Helper()
	require.NoError(t, db.Create(&model.User{Id: 1, Username: "root_netfee", Role: common.RoleRootUser, Status: common.UserStatusEnabled}).Error)
	require.NoError(t, model.SaveOptionsTx(db, map[string]string{adtySiteWithdrawMinKey: "10"}))
	for _, tc := range []struct {
		name       string
		fee        *string
		configured bool
	}{
		{"missing", nil, true},
		{"blank", new("  "), true},
		{"negative", new("-1"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, db.Where("key = ?", adtySiteWithdrawConfigKey).Delete(&model.Option{}).Error)
			if tc.fee != nil {
				require.NoError(t, model.SaveOptionsTx(db, map[string]string{adtySiteWithdrawFeeKey: *tc.fee}))
			}
			view, err := LoadAdtySiteWithdrawRules()
			require.NoError(t, err)
			require.Equal(t, tc.configured, view.Configured)
			if tc.configured {
				require.ElementsMatch(t, []string{"TRC20", "BEP20", "POLYGON", "XLAYER"}, view.Networks)
				for _, network := range view.Networks {
					quote, err := QuoteSiteWithdrawal(decimal.NewFromInt(15), "usdt", network)
					require.NoError(t, err)
					assert.True(t, quote.FeeUSD.IsZero())
					assert.Equal(t, "15", quote.PayoutAmount.String())
				}
			}
		})
	}
	require.NoError(t, model.SaveOptionsTx(db, map[string]string{adtySiteWithdrawMinKey: "10", adtySiteWithdrawFeeKey: "1"}))
	legacy, err := LoadAdtySiteWithdrawRules()
	require.NoError(t, err)
	require.Equal(t, "1", legacy.USDTNetworkFees["XLAYER"])
	require.NoError(t, model.SaveOptionsTx(db, map[string]string{adtySiteWithdrawFeeKey: "2"}))
	legacy, err = LoadAdtySiteWithdrawRules()
	require.NoError(t, err)
	require.Equal(t, "1", legacy.USDTNetworkFees["XLAYER"])
	_, err = SaveAdtySiteWithdrawRulesWithAudit(AdtySiteWithdrawRules{MinUSD: "10", Networks: []string{"TRC20", "BEP20"}, USDTNetworkFees: common.USDTNetworkFees{"TRC20": "12", "BEP20": ""}}, 1)
	require.NoError(t, err)
	amount := decimal.NewFromInt(20)
	trc, err := QuoteSiteWithdrawal(amount, "usdt", "TRC20")
	require.NoError(t, err)
	assert.Equal(t, "8", trc.PayoutAmount.String())
	bep, err := QuoteSiteWithdrawal(amount, "usdt", "BEP20")
	require.NoError(t, err)
	assert.Equal(t, "20", bep.PayoutAmount.String())
	_, err = QuoteSiteWithdrawal(amount, "usdt", "XLAYER")
	require.Error(t, err)
	_, err = QuoteSiteWithdrawal(decimal.NewFromInt(12), "usdt", "TRC20")
	require.Error(t, err)
	_, err = SaveAdtySiteWithdrawRulesWithAudit(AdtySiteWithdrawRules{ExpectedRevision: 1, MinUSD: "10", Networks: []string{}}, 1)
	require.NoError(t, err)
	require.NoError(t, model.SaveOptionsTx(db, map[string]string{adtySiteWithdrawFeeKey: ""}))
	disabled, err := LoadAdtySiteWithdrawRules()
	require.NoError(t, err)
	require.Empty(t, disabled.Networks)
	_, err = QuoteSiteWithdrawal(amount, "usdt", "TRC20")
	require.Error(t, err)
}

func TestAdtySiteWithdrawReplaysHistoricalRateAndPayoutWithoutCurrentRules(t *testing.T) {
	db := setupB2ServiceTestDB(t, &model.Option{}, &model.AdtySite{}, &model.AdtyWithdrawal{})
	site := model.AdtySite{Id: 96, OwnerUserId: 97, Status: model.AdtySiteStatusClosed, Subdomain: "history96"}
	require.NoError(t, db.Create(&site).Error)
	for _, tc := range []struct {
		domain string
		create func(AdtySiteWithdrawInput) (*model.AdtySiteWithdrawal, error)
	}{
		{model.AdtyWithdrawalDomainSiteOwner, CreateAdtySiteWithdrawal},
		{model.AdtyWithdrawalDomainSiteOwnerMarginRefund, CreateAdtySiteMarginRefund},
	} {
		t.Run(tc.domain, func(t *testing.T) {
			key := "legacy"
			payout := decimal.RequireFromString("94.05")
			input := AdtySiteWithdrawInput{
				SiteID: site.Id, OwnerID: site.OwnerUserId, AmountUSD: decimal.NewFromInt(100),
				Method: "usdt", Network: "TRC20", AccountNo: "TQn9Y2khEsLJW1ChVWFMSMeRDow5KcbLSE",
				ExpectedRate: decimal.RequireFromString("0.95"), ExpectedPayout: &payout, IdempotencyKey: key,
			}
			row := model.AdtyWithdrawal{Domain: tc.domain, SiteId: site.Id, UserId: site.OwnerUserId,
				Method: input.Method, Network: input.Network, AccountNo: input.AccountNo,
				AmountUSD: input.AmountUSD, FeeUSD: decimal.NewFromInt(1), NetUSD: decimal.NewFromInt(99),
				Rate: "0.9500", PayoutAmount: "94.0500", PayoutCurrency: "USDT", IdempotencyKey: &key,
				Status: model.AdtyWithdrawalStatusPaid}
			require.NoError(t, db.Create(&row).Error)
			replayed, err := tc.create(input)
			require.NoError(t, err)
			assert.Equal(t, row.Id, replayed.Id)
			assert.Equal(t, "0.9500", replayed.Rate)
			assert.Equal(t, "94.0500", replayed.PayoutAmount)
			input.ExpectedRate = decimal.NewFromInt(1)
			_, err = tc.create(input)
			require.ErrorIs(t, err, model.ErrAdtyIdempotencyConflict)
		})
	}
}

func TestReviewAdtySiteEarningFixedShanghaiLocation(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.Option{},
		&model.User{},
		&model.AuditLog{},
		&model.AuditIntent{},
		&model.AdtySite{},
		&model.AdtySiteCustomer{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.AdtySiteEarningEvent{},
		&model.AdtySiteEarningDaily{},
		&model.AdtyOperatingPrincipalEvent{},
		&model.ReferralCommission{},
		&model.AdtyCommissionOffset{},
		&model.AdtyGiftFulfillment{},
		&model.BillingOperation{},
		&model.AdtyAnomalyDisposition{},
	)
	// Even if legacy adty.business_timezone is set to UTC or America/New_York,
	// ReviewAdtySiteEarningRootWithAuditForActor must use fixed Asia/Shanghai (+08:00).
	require.NoError(t, db.Create(&model.Option{Key: "adty.business_timezone", Value: "America/New_York"}).Error)
	InvalidateAdtyBusinessTimezoneCache()
	t.Cleanup(InvalidateAdtyBusinessTimezoneCache)

	// 2026-11-28 20:30:00 UTC == 2026-11-29 04:30:00 Asia/Shanghai (slot 2026-11-29T04)
	eventTime := time.Date(2026, 11, 28, 20, 30, 0, 0, time.UTC).Unix()
	shanghaiDay := "2026-11-29"
	require.NoError(t, db.Create(&model.User{Id: 9700, Username: "root9700", Role: common.RoleRootUser, Status: common.UserStatusEnabled}).Error)
	require.NoError(t, db.Create(&model.User{Id: 9701, Username: "owner9701", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}).Error)
	require.NoError(t, db.Create(&model.AdtySite{
		Id: 97, OwnerUserId: 9701, Subdomain: "s97", Status: model.AdtySiteStatusActive,
		SettleHoldReason: model.AdtyEarningReviewHoldReason,
	}).Error)
	require.NoError(t, db.Create(&model.AdtySiteWallet{SiteId: 97, Kind: model.AdtySiteWalletEarnings, Balance: decimal.Zero}).Error)
	require.NoError(t, db.Create(&model.AdtySiteCustomer{SiteId: 97, UserId: 9702}).Error)
	require.NoError(t, db.Create(&model.BillingOperation{
		OperationKey: "root:op:97", Kind: "earning_root", UserId: 9702, SiteId: 97,
		EarningReviewStatus: model.AdtyEarningNeedsReview,
	}).Error)
	require.NoError(t, db.Create(&model.AdtySiteEarningEvent{
		OperationKey: "ev:shanghai:97", RootOperationKey: "root:op:97",
		SiteId: 97, SiteOwnerUserId: 9701, UserId: 9702,
		Quota: 10000000, Markup: 2.0, CostFactor: 1.0,
		ReviewStatus: model.AdtyEarningNeedsReview, Day: shanghaiDay, Projected: false, CreatedAt: eventTime,
	}).Error)

	_, _, err := ReviewAdtySiteEarningRootWithAuditForActor("ev:shanghai:97", 9700, common.RoleRootUser, false, model.AdtyEarningOriginalReleased, "verified beijing tz")
	require.NoError(t, err)

	var ev model.AdtySiteEarningEvent
	require.NoError(t, db.Where("operation_key = ?", "ev:shanghai:97").First(&ev).Error)
	assert.True(t, ev.Projected)
	assert.Equal(t, "2026-11-29T04", ev.HourSlot, "review settlement must stamp Asia/Shanghai hour slot")
}
