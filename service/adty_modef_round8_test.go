package service

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestModeF_R8_02_OperatingShortfallReviewAllowsCustomerSettlementButBlocksOwnerExits(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.User{},
		&model.AdtySite{},
		&model.AdtySiteTier{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.AdtyCommissionOffset{},
		&model.AdtyAnomalyDisposition{},
		&model.PaymentOrder{},
		&model.AdtyFundBatch{},
		&model.AdtyFundAllocation{},
		&model.BillingOperation{},
		&model.ReferralAffiliate{},
		&model.ReferralBinding{},
		&model.AuditLog{},
		&model.AuditIntent{},
	)

	for _, u := range []model.User{
		{Id: 98001, Username: "r8_owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
		{Id: 98002, Username: "r8_cust", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, SiteId: 9801},
		{Id: 98003, Username: "r8_inviter", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, SiteId: 9801},
	} {
		require.NoError(t, db.Create(&u).Error)
	}
	site := model.AdtySite{
		Id: 9801, Subdomain: "r8-shortfall", OwnerUserId: 98001, Status: model.AdtySiteStatusActive,
		InviteFundingStartedAtUS: time.Now().Add(-time.Hour).UnixMicro(),
		ReferralRateConfig:       model.AdtyJSONObject[model.AdtySiteReferralRateStored]{Data: &model.AdtySiteReferralRateStored{Enabled: true, Rate: decimal.RequireFromString("0.1")}},
	}
	require.NoError(t, db.Create(&site).Error)
	require.NoError(t, ensureAdtySiteWalletsTx(db, site.Id))
	require.NoError(t, db.Model(&model.AdtySiteWallet{}).
		Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletEarnings).
		Updates(map[string]any{"balance": decimal.NewFromInt(100), "frozen_usd": decimal.NewFromInt(15)}).Error)

	// Site-level operating_shortfall anomaly in reviewing status.
	anom := model.AdtyAnomalyDisposition{
		Kind:   AdtyAnomalyOperatingShortfall,
		Ref:    "site:9801:slot:2026-12-18T01:abc",
		SiteId: site.Id,
		Status: "reviewing",
	}
	require.NoError(t, db.Create(&anom).Error)

	// Seed a permanent USDT bonus topup with a $10 earnings gift guarantee hold.
	tradeNo := "R8-GIFT-ORDER-1"
	order := model.PaymentOrder{
		UserId: 98002, SiteId: site.Id, TradeNo: tradeNo,
		Provider: model.PaymentProviderAdtyBEpusdt,
		FaceUSD: decimal.NewFromInt(100), BonusUSD: decimal.NewFromInt(10),
		GiftReserveEarning: decimal.NewFromInt(10),
		Status:             common.TopUpStatusSuccess,
	}
	require.NoError(t, db.Create(&order).Error)
	require.NoError(t, db.Create(&model.AdtySiteWalletLedger{
		Domain: model.AdtyAccountDomainSiteOwner, SiteId: site.Id, WalletKind: model.AdtySiteWalletEarnings,
		Type: "gift_reserve", RefType: "topup", RefId: tradeNo, IdempotencyKey: "seed-gift-reserve",
		Delta: decimal.Zero, HoldDelta: decimal.NewFromInt(10),
	}).Error)
	sid := site.Id
	require.NoError(t, db.Create(&model.AdtyFundBatch{
		OwnerType: model.AdtyBalanceOwnerUser, OwnerId: 98002, UserId: 98002, SiteId: &sid,
		Kind: model.AdtyFundBatchKindBonus, Source: tradeNo, Original: 5_000_000, Remaining: 2_500_000,
	}).Error)

	// 1. Customer permanent bonus spend & refund MUST settle cleanly despite site-level operating_shortfall reviewing.
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		return applySiteGiftSpendForSourceTx(tx, 98002, tradeNo, 2_500_000, "op-r8-1")
	}))
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		return reverseSiteGiftSpendForSourceTx(tx, 98002, "op-r8-1:refund", tradeNo, 2_500_000, "op-r8-1")
	}))

	// 2. Finalizing an in-flight post-cutover invite hold (stage="final") MUST succeed under operating_shortfall reviewing.
	op := &model.BillingOperation{
		OperationKey: "op-r8-inv-1",
		UserId:       98002,
		SiteId:       site.Id,
		SiteInviteFunding: model.AdtyJSONObject[model.SiteInviteFundingSnapshot]{
			Data: &model.SiteInviteFundingSnapshot{
				Version:     model.SiteInviteFundingV1,
				EarningsUSD: decimal.NewFromInt(5),
			},
		},
	}
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		return reduceSiteInviteFundingTx(tx, op, decimal.Zero, "final")
	}))
	assert.True(t, op.SiteInviteFunding.Data.EarningsUSD.IsZero())

	// 3. New customer pre-consume invite funding MUST gracefully mark settlement_hold instead of aborting pre-consume.
	require.NoError(t, db.Create(&model.ReferralBinding{
		SiteId: site.Id, InviterUserId: 98003, InviteeUserId: 98002,
	}).Error)
	newOp := &model.BillingOperation{
		OperationKey: "op-r8-inv-2",
		UserId:       98002,
		SiteId:       site.Id,
		PayerKind:    model.BillingPayerPersonal,
	}
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		return reserveAdtySiteInviteFundingTx(tx, &site, newOp, 1_000_000)
	}))
	assert.Equal(t, "settlement_hold", newOp.SiteInviteFunding.Data.Reason)
	assert.True(t, newOp.SiteInviteFunding.Data.EarningsUSD.IsZero())

	// 4. Owner cash-out / transfer MUST remain strictly blocked under the same operating_shortfall reviewing.
	err := TransferAdtyEarningToMargin(site.Id, 98001, decimal.NewFromInt(10), "r8-owner-transfer")
	assert.ErrorIs(t, err, model.ErrAdtyFundWriteRestricted)

	// 5. An order-scoped reviewing anomaly MUST still block gift_spend on that order.
	require.NoError(t, db.Create(&model.AdtyAnomalyDisposition{
		Kind: AdtyAnomalyGiftGuaranteeShort, Ref: "order:" + tradeNo, OrderRef: tradeNo, SiteId: site.Id, Status: "reviewing",
	}).Error)
	err = db.Transaction(func(tx *gorm.DB) error {
		return applySiteGiftSpendForSourceTx(tx, 98002, tradeNo, 1_000_000, "op-r8-blocked")
	})
	assert.ErrorIs(t, err, model.ErrAdtyFundWriteRestricted)
}

func TestModeF_R8_05_SettlementAndClosedSiteSweepRespectReviewingAnomalies(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.User{},
		&model.AdtySite{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.AdtyCommissionOffset{},
		&model.AdtyAnomalyDisposition{},
		&model.AdtyOperatingPrincipalEvent{},
		&model.AdtySiteEarningEvent{},
		&model.AdtySiteEarningDaily{},
		&model.Log{},
		&model.BillingOperation{},
		&model.ReferralCommission{},
		&model.AdtySiteDebtRepayment{},
		&model.AuditLog{},
		&model.AuditIntent{},
	)

	for _, u := range []model.User{
		{Id: 98101, Username: "r8_closed_owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
		{Id: 98102, Username: "r8_root", Role: common.RoleRootUser, Status: common.UserStatusEnabled},
	} {
		require.NoError(t, db.Create(&u).Error)
	}
	site := model.AdtySite{Id: 9811, Subdomain: "r8-closed", OwnerUserId: 98101, Status: model.AdtySiteStatusClosed}
	require.NoError(t, db.Create(&site).Error)
	require.NoError(t, ensureAdtySiteWalletsTx(db, site.Id))

	offsetKey := "site:9811"
	require.NoError(t, db.Create(&model.AdtyCommissionOffset{
		Scope:              model.AdtyCommissionOffsetScopeSiteEarning,
		OwnerKey:           offsetKey,
		PendingNegativeUSD: decimal.NewFromInt(10),
	}).Error)
	anom := model.AdtyAnomalyDisposition{
		Kind:   AdtyAnomalyBalanceLedgerGap,
		Ref:    "site:9811:close-negative",
		SiteId: site.Id,
		Status: "reviewing",
	}
	require.NoError(t, db.Create(&anom).Error)

	now := time.Now()
	slotStart := now.Add(-2 * time.Hour)
	// Offset-only hourly positive spread ($10) must be blocked by reviewing and must NOT consume offset or resolve anomaly.
	// Quota = 10_000_000 ($20 at Markup=2.0, CostFactor=1.0 -> retail $20, supply $10 -> spread = $10).
	require.NoError(t, db.Create(&model.AdtySiteEarningEvent{
		SiteId: site.Id, SiteOwnerUserId: 98101, UserId: 98101, OperationKey: "op-r8-step1-1",
		Quota: 10_000_000, Markup: 2.0, CostFactor: 1.0,
		Day: slotStart.Format("2006-01-02"), Projected: false, CreatedAt: slotStart.Unix(),
	}).Error)
	_, err := settleAdtySiteHourStep1(site.Id, slotStart.Format("2006-01-02T15"), now.Unix(), now.Unix())
	assert.ErrorIs(t, err, model.ErrAdtyFundWriteRestricted)

	// Offset-only legacy daily positive earning ($10) must also be blocked.
	require.NoError(t, db.Create(&model.AdtySiteEarningDaily{
		SiteId: site.Id, SiteOwnerUserId: 98101, UserId: 98101,
		Day: slotStart.Format("2006-01-02"), Kind: model.AdtySiteEarningUsage,
		Earning: decimal.NewFromInt(10), Status: model.AdtySiteEarningPending,
	}).Error)
	err = settlePendingAdtySiteEarningDailies(site.Id, now.Add(24*time.Hour))
	assert.ErrorIs(t, err, model.ErrAdtyFundWriteRestricted)

	// Verify PendingNegativeUSD is untouched and reviewing anomaly is still reviewing.
	var offset model.AdtyCommissionOffset
	require.NoError(t, db.Where("scope = ? AND owner_key = ?", model.AdtyCommissionOffsetScopeSiteEarning, offsetKey).First(&offset).Error)
	assert.True(t, offset.PendingNegativeUSD.Equal(decimal.NewFromInt(10)))
	var afterAnom model.AdtyAnomalyDisposition
	require.NoError(t, db.First(&afterAnom, anom.Id).Error)
	assert.Equal(t, "reviewing", afterAnom.Status)

	// Closed-site offset sweep skips restricted sites cleanly and does NOT auto-resolve reviewing even when debt is zero.
	require.NoError(t, db.Model(&model.AdtyCommissionOffset{}).Where("id = ?", offset.Id).Update("pending_negative_usd", decimal.Zero).Error)
	require.NoError(t, settleClosedSitesPendingInviteOffsets(0, "r8-sweep"))
	require.NoError(t, db.First(&afterAnom, anom.Id).Error)
	assert.Equal(t, "reviewing", afterAnom.Status)

	// Dedicated debt-repayment resolver still resolves reviewing close-negative anomalies on Root offline repayment.
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		return resolveSiteCloseNegativeAnomalyOnDebtRepaymentTx(tx, site.Id)
	}))
	require.NoError(t, db.First(&afterAnom, anom.Id).Error)
	assert.Equal(t, "resolved", afterAnom.Status)
}

func TestModeF_R8_06_OwnerAccountScopedReviewingBlocksMarginWritePaths(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.User{},
		&model.AdtySite{},
		&model.AdtySiteTier{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.AdtyCommissionOffset{},
		&model.AdtyAnomalyDisposition{},
		&model.PaymentOrder{},
		&model.AuditLog{},
		&model.AuditIntent{},
	)

	for _, u := range []model.User{
		{Id: 98201, Username: "r8_margin_owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
		{Id: 98202, Username: "r8_margin_root", Role: common.RoleRootUser, Status: common.UserStatusEnabled},
	} {
		require.NoError(t, db.Create(&u).Error)
	}
	site := model.AdtySite{Id: 9821, Subdomain: "r8-margin", OwnerUserId: 98201, Status: model.AdtySiteStatusActive}
	require.NoError(t, db.Create(&site).Error)
	require.NoError(t, ensureAdtySiteWalletsTx(db, site.Id))
	require.NoError(t, db.Model(&model.AdtySiteWallet{}).
		Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletMargin).
		Update("balance", decimal.NewFromInt(200)).Error)

	// Account-scoped reviewing anomaly on the owner user (SiteId=0, OrderRef="", AccountId=98201).
	require.NoError(t, db.Create(&model.AdtyAnomalyDisposition{
		Kind: AdtyAnomalyBalanceLedgerGap, Ref: "user:98201", AccountId: 98201, Status: "reviewing",
	}).Error)

	// 1. owner_margin_topup
	ext := &model.PaymentOrder{
		Business: model.AdtyBusinessOwnerMarginTopup,
		UserId:   98201, SiteId: site.Id, TradeNo: "R8-MARGIN-TOPUP-1",
		FaceUSD: decimal.NewFromInt(50),
	}
	err := db.Transaction(func(tx *gorm.DB) error {
		return creditAdtyOwnerMarginTopUpTx(tx, ext)
	})
	assert.ErrorIs(t, err, model.ErrAdtyFundWriteRestricted)

	// 2. site_margin voucher redemption
	err = db.Transaction(func(tx *gorm.DB) error {
		_, _, mErr := creditAdtyVoucherMarginTx(tx, &site, nil, site.Id, 98201, decimal.NewFromInt(20), "R8-VCH-1", time.Now().Unix())
		return mErr
	})
	assert.ErrorIs(t, err, model.ErrAdtyFundWriteRestricted)

	// 3. Root margin credit
	err = db.Transaction(func(tx *gorm.DB) error {
		_, _, _, cErr := creditAdtySiteMarginByRootInternalTx(tx, &site, 98202, decimal.NewFromInt(25), "root credit", "r8-rc-1", nil, nil)
		return cErr
	})
	assert.ErrorIs(t, err, model.ErrAdtyFundWriteRestricted)

	// 4. Root margin debit
	_, _, _, err = DebitAdtySiteMarginByRootWithAudit(site.Id, 98202, decimal.NewFromInt(25), "root debit", "r8-rd-1")
	assert.ErrorIs(t, err, model.ErrAdtyFundWriteRestricted)
}

func TestModeF_R8_07_ClosedSiteManualReleaseRespectsHourCutoffAndRejectsNoOp(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.User{},
		&model.AdtySite{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.AdtyCommissionOffset{},
		&model.AdtyAnomalyDisposition{},
		&model.AdtyOperatingPrincipalEvent{},
		&model.ReferralAffiliate{},
		&model.ReferralCommission{},
		&model.AuditLog{},
		&model.AuditIntent{},
	)

	for _, u := range []model.User{
		{Id: 98301, Username: "r8_rel_owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
		{Id: 98302, Username: "r8_rel_inviter", Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
		{Id: 98303, Username: "r8_rel_invitee", Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
		{Id: 98304, Username: "r8_rel_root", Role: common.RoleRootUser, Status: common.UserStatusEnabled},
	} {
		require.NoError(t, db.Create(&u).Error)
	}
	site := model.AdtySite{Id: 9831, Subdomain: "r8-rel", OwnerUserId: 98301, Status: model.AdtySiteStatusClosed}
	require.NoError(t, db.Create(&site).Error)
	require.NoError(t, ensureAdtySiteWalletsTx(db, site.Id))

	now := time.Now()
	hourStart := adtySettlementHourStart(now, model.AdtyBusinessLocation(db)).Unix()
	// 1. Covered row whose AvailableAt falls inside the current Asia/Shanghai hour (hourStart < AvailableAt <= now)
	// must NOT be released early intra-hour and must NOT write any Success audit log.
	intraHourAvail := hourStart + 1
	if intraHourAvail > now.Unix() {
		intraHourAvail = now.Unix() + 60
	}
	intraComm := model.FromAdtySiteInviteCommission(model.AdtySiteInviteCommission{
		SiteId: site.Id, InviterId: 98302, InviteeId: 98303,
		TradeNo: "R8-REL-INTRA", AmountUSD: decimal.NewFromInt(5), CoveredUSD: decimal.NewFromInt(5),
		Status: model.AdtySiteCommissionCovered, ObservationDays: 7,
		CoveredAt: hourStart - 7*86400, AvailableAt: intraHourAvail,
	})
	require.NoError(t, db.Create(&intraComm).Error)

	err := ReleaseClosedSiteInviteCommissionForActor(int64(intraComm.Id), 98304, common.RoleRootUser, true, "early release", "127.0.0.1", "test")
	require.NoError(t, err)
	var afterIntra model.ReferralCommission
	require.NoError(t, db.First(&afterIntra, intraComm.Id).Error)
	assert.Equal(t, model.AdtySiteCommissionCovered, afterIntra.Status, "intra-hour covered commission must NOT be released early before Asia/Shanghai hour cutoff")

	// 2. Covered row with ObservationDays=0, AvailableAt=0 blocked by an unsettled prior-hour refund
	// must stay covered until the refund settles (matching PG18 zero-day refund-wait contract).
	require.NoError(t, db.Create(&model.AdtyOperatingPrincipalEvent{
		EventType: model.AdtyPrincipalEventTypeConsume,
		Direction: "refund",
		SiteId:    site.Id,
		UserId:    98303,
		Quota:     500_000,
		Settled:   false,
		CreatedAt: hourStart - 60,
	}).Error)
	zeroObsComm := model.FromAdtySiteInviteCommission(model.AdtySiteInviteCommission{
		SiteId: site.Id, InviterId: 98302, InviteeId: 98303,
		TradeNo: "R8-REL-REFUND-WAIT", AmountUSD: decimal.NewFromInt(4), CoveredUSD: decimal.NewFromInt(4),
		Status: model.AdtySiteCommissionCovered, ObservationDays: 0,
		CoveredAt: hourStart - 120, AvailableAt: 0,
	})
	require.NoError(t, db.Create(&zeroObsComm).Error)

	err = ReleaseClosedSiteInviteCommissionForActor(int64(zeroObsComm.Id), 98304, common.RoleRootUser, true, "refund wait", "127.0.0.1", "test")
	require.NoError(t, err)
	var afterZero model.ReferralCommission
	require.NoError(t, db.First(&afterZero, zeroObsComm.Id).Error)
	assert.Equal(t, model.AdtySiteCommissionCovered, afterZero.Status, "refund-waiting zero-day commission must stay covered")
}
