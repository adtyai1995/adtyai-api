package service

import (
	"fmt"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRound2P1_02_UserDeleteForfeitConservesSiteHoldsOperatingAndMainReferral(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.Option{},
		&model.User{},
		&model.Token{},
		&model.AuditIntent{},
		&model.AuditLog{},
		&model.AdtySite{},
		&model.AdtySiteCustomer{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.AdtyFundBatch{},
		&model.AdtyFundAllocation{},
		&model.AdtyBalanceLedger{},
		&model.AdtyGiftFulfillment{},
		&model.PaymentOrder{},
		&model.ReferralAffiliate{},
		&model.ReferralCommission{},
		&model.AdtyCommissionOffset{},
		&model.AdtyWithdrawal{},
		&model.AdtyTeam{},
		&model.AdtyTeamMember{},
		&model.AdtyTeamInvite{},
		&model.AdtyVoucher{},
		&model.AdtySiteStaff{},
		&model.UserAccessToken{},
		&model.UserSession{},
		&model.AuthFlow{},
		&model.TwoFA{},
		&model.AdtyTelegramBinding{},
	)
	oldPreLock := model.AdtyPreLockUserDeleteHook
	oldForfeit := model.AdtyForfeitUserAssetsHook
	model.AdtyPreLockUserDeleteHook = preLockAdtyUserDeleteHook
	model.AdtyForfeitUserAssetsHook = forfeitUserAssetsServiceTx
	t.Cleanup(func() {
		model.AdtyPreLockUserDeleteHook = oldPreLock
		model.AdtyForfeitUserAssetsHook = oldForfeit
	})

	owner := model.User{Id: 5101, Username: "r2_owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	cust := model.User{Id: 5102, Username: "r2_cust", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, SiteId: 51, Quota: 10_000_000}
	require.NoError(t, db.Create(&owner).Error)
	require.NoError(t, db.Create(&cust).Error)
	site := model.AdtySite{Id: 51, OwnerUserId: owner.Id, Subdomain: "r2s51", Status: model.AdtySiteStatusActive}
	require.NoError(t, db.Create(&site).Error)
	require.NoError(t, db.Create(&model.AdtySiteCustomer{SiteId: 51, UserId: cust.Id, Status: model.AdtySiteCustomerActive}).Error)

	// Site wallets: earnings balance=50 frozen=15 (10 from site_invite hold + 5 from gift_reserve), operating=20.
	require.NoError(t, db.Create(&model.AdtySiteWallet{
		Domain: model.AdtyAccountDomainSiteOwner, SiteId: 51, Kind: model.AdtySiteWalletEarnings,
		Balance: decimal.NewFromInt(50), FrozenUSD: decimal.NewFromInt(15),
	}).Error)
	require.NoError(t, db.Create(&model.AdtySiteWallet{
		Domain: model.AdtyAccountDomainSiteOwner, SiteId: 51, Kind: model.AdtySiteWalletMargin,
		Balance: decimal.NewFromInt(100), FrozenUSD: decimal.Zero,
	}).Error)
	require.NoError(t, db.Create(&model.AdtySiteWallet{
		Domain: model.AdtyAccountDomainSiteOwner, SiteId: 51, Kind: model.AdtySiteWalletOperating,
		Balance: decimal.NewFromInt(20), FrozenUSD: decimal.Zero,
	}).Error)

	// Customer has:
	// - $10 principal lot (5,000,000 quota) on site 51
	// - $5 bonus lot (2,500,000 quota) on site 51 backed by order ORD_GIFT_51 with $5 earnings gift_reserve
	siteIDPtr := 51
	require.NoError(t, db.Create(&model.PaymentOrder{
		TradeNo: "ORD_GIFT_51", UserId: cust.Id, SiteId: 51, Provider: model.PaymentProviderAdtyBEpusdt,
		Status: common.TopUpStatusSuccess, FaceUSD: decimal.NewFromInt(10), BonusUSD: decimal.NewFromInt(5),
		GiftReserveEarning: decimal.NewFromInt(5),
	}).Error)
	require.NoError(t, db.Create(&model.AdtySiteWalletLedger{
		Domain: model.AdtyAccountDomainSiteOwner, SiteId: 51, WalletKind: model.AdtySiteWalletEarnings,
		Type: "gift_reserve", RefType: "topup", RefId: "ORD_GIFT_51",
		HoldDelta: decimal.NewFromInt(5), IdempotencyKey: "seed-gift-reserve-51",
	}).Error)
	require.NoError(t, db.Create(&model.AdtyFundBatch{
		OwnerType: "user", OwnerId: int64(cust.Id), UserId: cust.Id, SiteId: &siteIDPtr,
		Kind: model.AdtyFundBatchKindPrincipal, Source: "ORD_GIFT_51",
		Original: 5_000_000, Remaining: 5_000_000, Status: model.AdtyFundBatchStatusActive,
	}).Error)
	require.NoError(t, db.Create(&model.AdtyFundBatch{
		OwnerType: "user", OwnerId: int64(cust.Id), UserId: cust.Id, SiteId: &siteIDPtr,
		Kind: model.AdtyFundBatchKindBonus, Source: "ORD_GIFT_51",
		Original: 2_500_000, Remaining: 2_500_000, Status: model.AdtyFundBatchStatusActive,
	}).Error)

	// 1 unpaid covered site_invite commission ($10 earnings hold) + 1 already-paid covered site_invite commission (0 hold).
	unpaidInv := model.FromAdtySiteInviteCommission(model.AdtySiteInviteCommission{
		SiteId: 51, InviterId: cust.Id, InviteeId: 5199, TradeNo: "INV_UNPAID_51",
		AmountUSD: decimal.NewFromInt(10), Status: model.AdtySiteCommissionCovered,
		EarningsHoldUSD: decimal.NewFromInt(10),
	})
	paidInv := model.FromAdtySiteInviteCommission(model.AdtySiteInviteCommission{
		SiteId: 51, InviterId: cust.Id, InviteeId: 5198, TradeNo: "INV_PAID_51",
		AmountUSD: decimal.NewFromInt(8), Status: model.AdtySiteCommissionCovered,
		EarningsHoldUSD: decimal.Zero, MarginHoldUSD: decimal.Zero,
	})
	require.NoError(t, db.Create(&unpaidInv).Error)
	require.NoError(t, db.Create(&paidInv).Error)

	// 1 main_referral available commission ($7) + account balance ($7).
	mainAff := model.ReferralAffiliate{Id: 510, UserId: cust.Id, InviteCode: "R2MAIN510", Status: model.ReferralAffiliateStatusApproved}
	require.NoError(t, db.Create(&mainAff).Error)
	require.NoError(t, db.Create(&model.AdtyAccount{
		Domain: model.AdtyAccountDomainMainReferral, OwnerId: int64(mainAff.Id), Kind: model.AdtyAccountKindCommission,
		UserId: cust.Id, Currency: "USD", Balance: decimal.NewFromInt(7), FrozenUSD: decimal.Zero,
	}).Error)
	require.NoError(t, db.Create(&model.ReferralCommission{
		ProgramKind: model.ReferralProgramMain, AffiliateId: mainAff.Id, AffiliateUserId: cust.Id,
		InviteeUserId: 5197, SourceTradeNo: "MAIN_51", CommissionAmount: decimal.NewFromInt(7),
		Status: model.ReferralCommissionStatusAvailable,
	}).Error)

	// Admin hard delete must also run full ledger-conserving forfeiture.
	_, err := model.HardDeleteUserByIdForActorWithID(cust.Id, 1, common.RoleRootUser, false)
	require.NoError(t, err)

	// Verify earnings frozen_usd fully released (15 -> 0: 10 site_invite + 5 gift_reserve).
	var earnW, opW model.AdtySiteWallet
	require.NoError(t, db.Where("domain = ? AND site_id = ? AND kind = ?", model.AdtyAccountDomainSiteOwner, 51, model.AdtySiteWalletEarnings).First(&earnW).Error)
	require.NoError(t, db.Where("domain = ? AND site_id = ? AND kind = ?", model.AdtyAccountDomainSiteOwner, 51, model.AdtySiteWalletOperating).First(&opW).Error)
	assert.True(t, earnW.FrozenUSD.IsZero(), "all site earnings holds (site_invite + gift_reserve) must be released, got=%s", earnW.FrozenUSD)
	assert.True(t, opW.Balance.Equal(decimal.NewFromInt(10)), "operating wallet must be debited $10 for forfeited principal (20 -> 10), got=%s", opW.Balance)

	// Verify unpaid site_invite commission voided, while already-paid covered commission stays covered!
	var unpaidAfter, paidAfter model.ReferralCommission
	require.NoError(t, db.First(&unpaidAfter, unpaidInv.Id).Error)
	require.NoError(t, db.First(&paidAfter, paidInv.Id).Error)
	assert.Equal(t, model.ReferralCommissionStatusVoid, unpaidAfter.Status)
	assert.Equal(t, model.AdtySiteCommissionCovered, paidAfter.Status, "already-paid covered commission (0 hold) must NOT be falsely voided")

	// Verify main_referral account balance deducted to 0.
	var mainAcc model.AdtyAccount
	require.NoError(t, db.Where("domain = ? AND owner_id = ?", model.AdtyAccountDomainMainReferral, mainAff.Id).First(&mainAcc).Error)
	assert.True(t, mainAcc.Balance.IsZero(), "main_referral available balance must be zeroed on forfeiture, got=%s", mainAcc.Balance)

	// Verify all fund batches depleted.
	var remainingSum int64
	require.NoError(t, db.Model(&model.AdtyFundBatch{}).Where("user_id = ?", cust.Id).Select("COALESCE(SUM(remaining), 0)").Scan(&remainingSum).Error)
	assert.Equal(t, int64(0), remainingSum)
}

func TestRound2P1_03_PartnerReconcileOnReviewHoldClearMultiBatchAndOneXRefund(t *testing.T) {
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
	loc := model.AdtyBusinessLocation(nil)
	slotTime := time.Date(2026, 11, 20, 10, 15, 0, 0, loc)
	slot1 := slotTime.Format("2006-01-02T15")
	day := slotTime.Format("2006-01-02")
	nowUnix := time.Date(2026, 11, 20, 14, 0, 0, 0, loc).Unix()

	require.NoError(t, db.Create(&model.User{Id: 6100, Username: "r2_root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}).Error)
	require.NoError(t, db.Create(&model.User{Id: 6101, Username: "r2_ref", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}).Error)
	require.NoError(t, db.Create(&model.User{Id: 6102, Username: "r2_child", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}).Error)
	require.NoError(t, db.Create(&model.User{Id: 6103, Username: "r2_cust_a", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, SiteId: 61}).Error)
	require.NoError(t, db.Create(&model.User{Id: 6104, Username: "r2_cust_b", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, SiteId: 62}).Error)

	// Site 61 (referrer A) is held by earning_review_pending!
	require.NoError(t, db.Create(&model.AdtySite{
		Id: 61, OwnerUserId: 6101, Subdomain: "ref61", Status: model.AdtySiteStatusActive,
		SettleHoldReason: model.AdtyEarningReviewHoldReason,
	}).Error)
	rate5 := decimal.NewFromInt(5)
	require.NoError(t, db.Create(&model.AdtySite{
		Id: 62, OwnerUserId: 6102, Subdomain: "child62", Status: model.AdtySiteStatusActive,
		ReferrerSiteId: 61, ReferrerRate: &rate5, ReferrerBoundAt: slotTime.Unix() - 3600,
	}).Error)
	require.NoError(t, db.Create(&model.AdtySiteWallet{SiteId: 61, Kind: model.AdtySiteWalletEarnings, Balance: decimal.Zero}).Error)
	require.NoError(t, db.Create(&model.AdtySiteWallet{SiteId: 62, Kind: model.AdtySiteWalletEarnings, Balance: decimal.Zero}).Error)
	require.NoError(t, db.Create(&model.AdtySiteCustomer{SiteId: 61, UserId: 6103}).Error)
	require.NoError(t, db.Create(&model.AdtySiteCustomer{SiteId: 62, UserId: 6104}).Error)

	// Site 61 has 1 needs_review event (resolved later) + a 1.0x refund event (R2-P2-14).
	require.NoError(t, db.Create(&model.BillingOperation{
		OperationKey: "root:61:rev", Kind: "earning_root", UserId: 6103, SiteId: 61,
		EarningReviewStatus: model.AdtyEarningNeedsReview,
	}).Error)
	require.NoError(t, db.Create(&model.AdtySiteEarningEvent{
		OperationKey: "ev:61:rev", RootOperationKey: "root:61:rev",
		SiteId: 61, SiteOwnerUserId: 6101, UserId: 6103,
		Quota: 5_000_000, Markup: 2.0, CostFactor: 1.0,
		ReviewStatus: model.AdtyEarningNeedsReview, Day: day, Projected: false, CreatedAt: slotTime.Unix(),
	}).Error)
	require.NoError(t, db.Create(&model.AdtySiteEarningEvent{
		OperationKey: "ev:61:ref1x", RootOperationKey: "root:61:1x",
		SiteId: 61, SiteOwnerUserId: 6101, UserId: 6103,
		Quota: -2_000_000, Markup: 1.0, CostFactor: 1.0,
		ReviewStatus: "", Day: day, Projected: false, CreatedAt: slotTime.Unix() + 10,
	}).Error)

	// R2-P2-14: While site 61 is held, its M=1.0 refund (earning=0, quota<0) MUST still project!
	_, err := settleAdtySiteHourStep1(61, slot1, slotTime.Unix()+3600, nowUnix)
	require.NoError(t, err)
	var ref1x model.AdtySiteEarningEvent
	require.NoError(t, db.Where("operation_key = ?", "ev:61:ref1x").First(&ref1x).Error)
	assert.True(t, ref1x.Projected, "M=1.0 refund (quota<0, earning=0) must project even while site is held")

	// Child site 62 settles two batches in slot1 while referrer 61 is held:
	// Batch 1: negative refund (-$10 supply -> -$0.50 partner carry debt, creates ReferralCommission with base_amount=-10)
	// Its original paid consumption predates this slot. A bare negative
	// event without an original commission cannot justify clawing new sales.
	priorSlot := slotTime.Add(-time.Hour).Format("2006-01-02T15")
	require.NoError(t, db.Create(&model.AdtySiteEarningEvent{
		OperationKey: "root:62:b1", RootOperationKey: "root:62:b1", SiteId: 62,
		SiteOwnerUserId: 6102, UserId: 6104, Quota: 5_000_000, Markup: 1, CostFactor: 1,
		Day: day, CreatedAt: slotTime.Unix() - 1800, Projected: true, HourSlot: priorSlot,
		SettledAt: slotTime.Unix() - 900,
	}).Error)
	priorCommission := model.FromAdtySitePartnerEarning(model.AdtySitePartnerEarning{
		HourSlot: priorSlot, ReferrerSiteId: 61, ReferredSiteId: 62,
		SupplyNetUSD: decimal.NewFromInt(10), RatePercent: rate5,
		GrossCommissionUSD: decimal.RequireFromString("0.5"), CreditedUSD: decimal.RequireFromString("0.5"),
		Status: "settled", SettledAt: slotTime.Unix() - 900,
	})
	require.NoError(t, db.Create(&priorCommission).Error)
	require.NoError(t, db.Create(&model.AdtySiteEarningEvent{
		OperationKey: "ev:62:b1", RootOperationKey: "root:62:b1",
		SiteId: 62, SiteOwnerUserId: 6102, UserId: 6104,
		Quota: -5_000_000, Markup: 1.0, CostFactor: 1.0,
		ReviewStatus: "", Day: day, Projected: false, CreatedAt: slotTime.Unix() + 20,
	}).Error)
	_, err = settleAdtySiteHourStep1(62, slot1, slotTime.Unix()+30, nowUnix)
	require.NoError(t, err)

	// Batch 2: positive usage (+$100 supply -> skipped positive partner payout because referrer 61 is held!)
	require.NoError(t, db.Create(&model.AdtySiteEarningEvent{
		OperationKey: "ev:62:b2", RootOperationKey: "root:62:b2",
		SiteId: 62, SiteOwnerUserId: 6102, UserId: 6104,
		Quota: 50_000_000, Markup: 1.0, CostFactor: 1.0,
		ReviewStatus: "", Day: day, Projected: false, CreatedAt: slotTime.Unix() + 40,
	}).Error)
	_, err = settleAdtySiteHourStep1(62, slot1, slotTime.Unix()+3600, nowUnix)
	require.NoError(t, err)

	var w61Before model.AdtySiteWallet
	require.NoError(t, db.Where("site_id = ? AND kind = ?", 61, model.AdtySiteWalletEarnings).First(&w61Before).Error)
	assert.True(t, w61Before.Balance.IsZero(), "referrer 61 earnings must stay 0 while held")

	// Now Root releases site 61's earning review -> clears AdtyEarningReviewHoldReason
	// AND must immediately reconcile deferred multi-batch partner delta for slot1 (+$100 - $10 = +$90 supply -> $4.50 net partner payout)
	// plus site 61's own $5 earnings spread -> total $9.50!
	_, _, err = ReviewAdtySiteEarningRootWithAuditForActor("ev:61:rev", 6100, common.RoleRootUser, false, model.AdtyEarningOriginalReleased, "ok")
	require.NoError(t, err)

	var w61After model.AdtySiteWallet
	require.NoError(t, db.Where("site_id = ? AND kind = ?", 61, model.AdtySiteWalletEarnings).First(&w61After).Error)
	assert.True(t, w61After.Balance.Equal(decimal.RequireFromString("9.5")),
		"expected 5.0 (own spread) + 4.5 (net partner 5%% on 90 USD) = 9.5, got=%s", w61After.Balance)
}

func TestRound2P1_04_CloseAndMarginRefundBlockersCoverPendingGiftsAndSiteInvite(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.Option{},
		&model.User{},
		&model.AdtySite{},
		&model.AdtySiteWallet{},
		&model.PaymentOrder{},
		&model.PaymentOrphanEvent{},
		&model.AdtyAnomalyDisposition{},
		&model.AdtySiteEarningEvent{},
		&model.AdtyGiftFulfillment{},
		&model.ReferralCommission{},
		&model.AdtyWithdrawal{},
		&model.AdtyVoucher{},
		&model.AdtyCommissionOffset{},
	)
	require.NoError(t, db.Create(&model.AdtySite{Id: 71, OwnerUserId: 7101, Subdomain: "s71", Status: model.AdtySiteStatusClosed}).Error)
	require.NoError(t, db.Create(&model.AdtyGiftFulfillment{
		SiteId: 71, UserId: 7102, TradeNo: "GIFT_BLK_71", BonusUSD: decimal.NewFromInt(3),
		BonusQuota: 1_500_000, Status: model.AdtyGiftFulfillmentPending,
	}).Error)
	err := checkAdtySiteCloseBlockersTx(db, 71)
	require.ErrorIs(t, err, ErrAdtySiteCloseBlocked, "pending gift fulfillment must block site close and margin refund")

	require.NoError(t, db.Model(&model.AdtyGiftFulfillment{}).Where("site_id = ?", 71).Update("status", model.AdtyGiftFulfillmentFulfilled).Error)
	require.NoError(t, checkAdtySiteCloseBlockersTx(db, 71))

	order := model.PaymentOrder{SiteId: 71, TradeNo: "EARN_GIFT_71", Status: common.TopUpStatusPending, GiftReserveEarning: decimal.NewFromInt(3)}
	require.NoError(t, db.Create(&order).Error)
	require.NoError(t, checkAdtySiteCloseBlockersTx(db, 71), "an unpaid reservation does not prevent emergency closure")
	require.ErrorIs(t, checkAdtySiteMarginRefundPendingSettlementTx(db, 71), ErrAdtySiteCloseBlocked)
	require.NoError(t, checkAdtySiteMarginRefundPendingSettlementTx(db, 72))
	require.NoError(t, db.Model(&order).Update("status", model.TopUpStatusCanceled).Error)
	require.NoError(t, checkAdtySiteMarginRefundPendingSettlementTx(db, 71), "closed orders keep the original reservation snapshot")
}

func TestRound2P1_06_ResolvePollingChannelVerifiesDBOnStaleCacheMiss(t *testing.T) {
	db := setupB2ServiceTestDB(t, &model.Channel{}, &model.Option{})
	ch := &model.Channel{Name: "r2_live_ch", Type: 1, Status: common.ChannelStatusEnabled, Key: "sk-live"}
	require.NoError(t, db.Create(ch).Error)

	// Enable MemoryCache with an empty/stale snapshot that does NOT include ch.Id.
	oldMem := common.MemoryCacheEnabled
	common.MemoryCacheEnabled = true
	t.Cleanup(func() { common.MemoryCacheEnabled = oldMem })
	// Build snapshot when channel list is empty, then re-insert or query a fresh channel ID.
	other := &model.Channel{Name: "r2_other_ch", Type: 1, Status: common.ChannelStatusEnabled, Key: "sk-other"}
	require.NoError(t, db.Create(other).Error)
	// Populate cache with existing rows, then insert a brand-new channel simulating another node.
	require.NoError(t, model.InitChannelCache())
	late := &model.Channel{Name: "r2_late_node_ch", Type: 1, Status: common.ChannelStatusEnabled, Key: "sk-late"}
	require.NoError(t, db.Create(late).Error)

	// Raw CacheGetChannel misses the newly created channel, returning ErrRecordNotFound.
	_, cacheErr := model.CacheGetChannel(late.Id)
	require.Error(t, cacheErr)

	// ResolvePollingChannel verifies against DB and returns the live channel without failing tasks.
	resolved, missingInDB, err := ResolvePollingChannel(late.Id)
	require.NoError(t, err)
	assert.False(t, missingInDB)
	require.NotNil(t, resolved)
	assert.Equal(t, late.Id, resolved.Id)

	// Truly deleted channel returns missingInDB == true.
	_, missingDel, delErr := ResolvePollingChannel(999999)
	require.Error(t, delErr)
	assert.True(t, missingDel)
}

func TestRound2P1_09_EpayCredentialRotationQueuesOrphanAndBlocksSilentCancel(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.Option{},
		&model.AdtyEpayChannel{},
		&model.PaymentOrder{},
		&model.PaymentOrphanEvent{},
	)
	ch := &model.AdtyEpayChannel{
		Name: "RotateKeyCh", GatewayURL: "https://epay.example.com", MerchantId: "2001",
		MerchantKey: "old-secret", SignType: model.AdtyEpaySignTypeMD5,
		OrderMode: model.AdtyEpayOrderModeAPI, Status: model.AdtyEpayStatusEnabled,
		ConfigVersion: 1,
		Methods: model.AdtyJSONSlice[model.AdtyEpayChannelMethod]{
			{Method: "alipay", TypeCode: "alipay", Enabled: true},
		},
	}
	require.NoError(t, db.Create(ch).Error)
	order := &model.PaymentOrder{
		TradeNo: "EPY_ROTATE_KEY_1", UserId: 88, Provider: model.PaymentProviderAdtyEpay,
		Method: "alipay", ChannelId: ch.Id, ChannelConfigVersion: 1,
		ProviderMerchantId: "2001", CheckoutGateway: "https://epay.example.com",
		Status: common.TopUpStatusPending, PayAmount: decimal.NewFromInt(10), PayCurrency: "CNY",
		ExpireAt: time.Now().Unix() + 600,
	}
	require.NoError(t, db.Create(order).Error)

	// Rotate MerchantKey in-place while keeping MerchantId and GatewayURL identical.
	updated := *ch
	updated.MerchantKey = "new-secret"
	require.NoError(t, model.SaveAdtyEpayChannelWithOptions(&updated, model.AdtyEpayChannelSaveOptions{}))
	assert.Equal(t, int64(2), updated.ConfigVersion)

	// Pending order MUST immediately have a channel_deleted_unknown orphan queued!
	var orphan model.PaymentOrphanEvent
	require.NoError(t, db.Where("reference_id = ? AND event_type = ?", "EPY_ROTATE_KEY_1", "channel_deleted_unknown").First(&orphan).Error)
	assert.Equal(t, model.PaymentOrphanStatusPendingReview, orphan.Status)

	// Attempting provider.Cancel on the stale-config-version order must fail closed.
	cancelErr := (adtyEpayProvider{}).Cancel(order)
	require.Error(t, cancelErr)
	assert.Contains(t, cancelErr.Error(), "configuration changed")

	// Confirm pre-expire helper also refuses silent expiry when config_version drifted.
	requiresRemote, err := adtyOrderRequiresRemoteUnpaidConfirmAt(db, order, order.ExpireAt+120)
	require.NoError(t, err)
	assert.False(t, requiresRemote, fmt.Sprintf("drifted config_version must not be treated as remotely confirmable"))
}
