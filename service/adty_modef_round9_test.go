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

func TestModeF_R9_01_ExternalReversalPartnerClawbackPreserves24hSpreadMaturity(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.User{},
		&model.AdtySite{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.AdtyCommissionOffset{},
		&model.AdtyAnomalyDisposition{},
		&model.ReferralCommission{},
	)

	require.NoError(t, db.Create(&model.User{Id: 99001, Username: "r9_ref_owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}).Error)
	refSite := model.AdtySite{Id: 9901, Subdomain: "r9-ref", OwnerUserId: 99001, Status: model.AdtySiteStatusActive}
	require.NoError(t, db.Create(&refSite).Error)
	require.NoError(t, ensureAdtySiteWalletsTx(db, refSite.Id))

	now := time.Now().Unix()
	olderUnlock := now + 5*3600
	newerUnlock := now + 23*3600
	// Wallet has $200 total: $50 mature + $60 unlocking in 5h + $90 unlocking in 23h.
	require.NoError(t, db.Model(&model.AdtySiteWallet{}).
		Where("site_id = ? AND kind = ?", refSite.Id, model.AdtySiteWalletEarnings).
		Updates(map[string]any{
			"balance": decimal.NewFromInt(200),
			"spread_maturities": model.AdtyJSONSlice[model.AdtySpreadMaturity]{
				{UnlockAt: olderUnlock, AmountUSD: decimal.NewFromInt(60)},
				{UnlockAt: newerUnlock, AmountUSD: decimal.NewFromInt(90)},
			},
		}).Error)

	partnerRow := model.FromAdtySitePartnerEarning(model.AdtySitePartnerEarning{
		HourSlot: "2026-12-18T01", ReferrerSiteId: refSite.Id, ReferredSiteId: 9902,
		SupplyNetUSD: decimal.NewFromInt(1000), RatePercent: decimal.NewFromInt(10),
		GrossCommissionUSD: decimal.NewFromInt(100), Status: "settled",
	})
	require.NoError(t, db.Create(&partnerRow).Error)

	// External partner reversal of $100 MUST consume $50 mature first, then $50 of the older (5h) spread,
	// leaving $10 at 5h and ALL $90 at 23h locked (never consuming newest 23h spread first).
	var recovered, carry decimal.Decimal
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		var err error
		recovered, carry, err = recoverExternalPartnerTx(tx, 99100, 99101, &partnerRow, decimal.NewFromInt(100))
		return err
	}))
	assert.True(t, recovered.Equal(decimal.NewFromInt(100)))
	assert.True(t, carry.IsZero())

	var wallet model.AdtySiteWallet
	require.NoError(t, db.Where("site_id = ? AND kind = ?", refSite.Id, model.AdtySiteWalletEarnings).First(&wallet).Error)
	assert.True(t, wallet.Balance.Equal(decimal.NewFromInt(100)))
	maturing, _ := siteSpreadMaturity(&wallet, wallet.Balance, now)
	assert.True(t, maturing.Equal(decimal.NewFromInt(100)), "remaining $100 must remain 100% locked under 24h spread maturity, got %s", maturing.String())
	require.Len(t, wallet.SpreadMaturities, 2)
	assert.Equal(t, olderUnlock, wallet.SpreadMaturities[0].UnlockAt)
	assert.True(t, wallet.SpreadMaturities[0].AmountUSD.Equal(decimal.NewFromInt(10)))
	assert.Equal(t, newerUnlock, wallet.SpreadMaturities[1].UnlockAt)
	assert.True(t, wallet.SpreadMaturities[1].AmountUSD.Equal(decimal.NewFromInt(90)))
}

func TestModeF_R9_03_WithdrawalRejectAndCancelRespectReviewingAnomalies(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.User{},
		&model.AdtySite{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.AdtyAccount{},
		&model.AdtyAccountLedger{},
		&model.ReferralAffiliate{},
		&model.ReferralCommission{},
		&model.AdtyWithdrawal{},
		&model.AdtyCommissionOffset{},
		&model.AdtyAnomalyDisposition{},
		&model.AuditLog{},
		&model.AuditIntent{},
	)

	for _, u := range []model.User{
		{Id: 99101, Username: "r9_main_aff", Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
		{Id: 99102, Username: "r9_site_owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
		{Id: 99103, Username: "r9_site_inviter", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, SiteId: 9911},
		{Id: 99104, Username: "r9_root", Role: common.RoleRootUser, Status: common.UserStatusEnabled},
	} {
		require.NoError(t, db.Create(&u).Error)
	}
	site := model.AdtySite{Id: 9911, Subdomain: "r9-wd", OwnerUserId: 99102, Status: model.AdtySiteStatusActive}
	require.NoError(t, db.Create(&site).Error)
	now := time.Now().Unix()

	// 1. Main referral withdrawal Reject & Cancel blocked by account-scoped reviewing anomaly.
	aff := model.ReferralAffiliate{SiteId: 0, UserId: 99101, InviteCode: "R9WD1", Status: model.ReferralAffiliateStatusApproved, SettlementEnabled: true}
	require.NoError(t, db.Create(&aff).Error)
	require.NoError(t, db.Create(&model.AdtyAccount{
		Domain: model.AdtyAccountDomainMainReferral, SiteId: 0, OwnerId: int64(aff.Id), UserId: 99101,
		Kind: "commission", FrozenUSD: decimal.NewFromInt(20),
	}).Error)
	mainWD := model.AdtyWithdrawal{
		Domain: model.AdtyWithdrawalDomainMainReferral, SiteId: 0, UserId: 99101, AffiliateId: aff.Id,
		Method: "usdt", Status: model.ReferralWithdrawalStatusPending,
		AmountUSD: decimal.NewFromInt(20), NetUSD: decimal.NewFromInt(19),
		SubmittedAt: now, CreatedAt: now, CancelDeadline: now + 1800,
	}
	require.NoError(t, db.Create(&mainWD).Error)
	require.NoError(t, db.Create(&model.AdtyAnomalyDisposition{
		Kind: AdtyAnomalyBalanceLedgerGap, Ref: "user:99101", AccountId: 99101, Status: "reviewing",
	}).Error)

	svc := &ReferralService{}
	err := svc.ReviewWithdrawalForActor(int(mainWD.Id), 99104, common.RoleRootUser, false, false, "reject under review", "127.0.0.1", "test")
	assert.ErrorIs(t, err, model.ErrAdtyFundWriteRestricted)

	err = svc.CancelWithdrawal(int(mainWD.Id), 99101, now)
	assert.ErrorIs(t, err, model.ErrAdtyFundWriteRestricted)

	// 2. Site-invite withdrawal Reject & Cancel blocked by inviter account-scoped reviewing anomaly.
	siteWD := model.AdtyWithdrawal{
		Domain: model.AdtyWithdrawalDomainSiteInvite, SiteId: site.Id, UserId: 99103,
		Method: "usdt", Status: model.AdtySiteInviteWithdrawPending,
		AmountUSD: decimal.NewFromInt(15), NetUSD: decimal.NewFromInt(14),
		CreatedAt: now, CancelDeadline: now + 1800,
	}
	require.NoError(t, db.Create(&siteWD).Error)
	require.NoError(t, db.Create(&model.AdtyAnomalyDisposition{
		Kind: AdtyAnomalyBalanceLedgerGap, Ref: "user:99103", AccountId: 99103, Status: "reviewing",
	}).Error)

	_, _, err = reviewSiteInviteWithdrawalWithAudit(99102, common.RoleCommonUser, false, siteWD.Id, false, "reject under review", false, "", "127.0.0.1", "test")
	assert.ErrorIs(t, err, model.ErrAdtyFundWriteRestricted)

	err = CancelAdtySiteInviteWithdrawal(99103, siteWD.Id, now)
	assert.ErrorIs(t, err, model.ErrAdtyFundWriteRestricted)
}

func TestModeF_R9_04_NegativePartnerHourDefersUnderReviewingWithoutError(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.User{},
		&model.AdtySite{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.AdtyCommissionOffset{},
		&model.AdtyAnomalyDisposition{},
		&model.ReferralCommission{},
	)

	for _, u := range []model.User{
		{Id: 99201, Username: "r9_parent_owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
		{Id: 99202, Username: "r9_child_owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
	} {
		require.NoError(t, db.Create(&u).Error)
	}
	parent := model.AdtySite{Id: 9921, Subdomain: "r9-parent", OwnerUserId: 99201, Status: model.AdtySiteStatusActive}
	child := model.AdtySite{Id: 9922, Subdomain: "r9-child", OwnerUserId: 99202, ReferrerSiteId: parent.Id, Status: model.AdtySiteStatusActive}
	require.NoError(t, db.Create(&parent).Error)
	require.NoError(t, db.Create(&child).Error)
	require.NoError(t, ensureAdtySiteWalletsTx(db, parent.Id))
	require.NoError(t, db.Model(&model.AdtySiteWallet{}).
		Where("site_id = ? AND kind = ?", parent.Id, model.AdtySiteWalletEarnings).
		Update("balance", decimal.NewFromInt(100)).Error)

	// Referrer owner has an account-scoped reviewing anomaly.
	require.NoError(t, db.Create(&model.AdtyAnomalyDisposition{
		Kind: AdtyAnomalyBalanceLedgerGap, Ref: "user:99201", AccountId: 99201, Status: "reviewing",
	}).Error)

	var settled bool
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		var err error
		settled, err = settleSitePartnerHourTxWithCutoff(
			tx, &parent, &child, "2026-12-18T02", decimal.NewFromInt(-50), "hash-r9-neg", time.Now().Unix(), false,
			adtyPartnerHourSnapshot{
				GrossUSD:    decimal.NewFromInt(-5),
				RatePercent: decimal.NewFromInt(10),
			},
		)
		return err
	}))
	assert.False(t, settled, "negative partner hour must defer cleanly (settled=false, err=nil) under referrer reviewing anomaly")

	var wallet model.AdtySiteWallet
	require.NoError(t, db.Where("site_id = ? AND kind = ?", parent.Id, model.AdtySiteWalletEarnings).First(&wallet).Error)
	assert.True(t, wallet.Balance.Equal(decimal.NewFromInt(100)), "referrer earnings wallet must remain untouched")
}

func TestModeF_R9_05_CentralOwnerAccountReviewingBlocksVoucherCancelAndInviteCover(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.User{},
		&model.AdtySite{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.AdtyCommissionOffset{},
		&model.AdtyAnomalyDisposition{},
		&model.AdtyVoucher{},
		&model.ReferralAffiliate{},
		&model.ReferralBinding{},
		&model.ReferralCommission{},
		&model.BillingOperation{},
	)

	for _, u := range []model.User{
		{Id: 99301, Username: "r9_vch_owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
		{Id: 99302, Username: "r9_vch_inviter", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, SiteId: 9931},
		{Id: 99303, Username: "r9_vch_cust", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, SiteId: 9931},
	} {
		require.NoError(t, db.Create(&u).Error)
	}
	site := model.AdtySite{
		Id: 9931, Subdomain: "r9-vch", OwnerUserId: 99301, Status: model.AdtySiteStatusActive,
		InviteFundingStartedAtUS: time.Now().Add(-time.Hour).UnixMicro(),
		ReferralRateConfig:       model.AdtyJSONObject[model.AdtySiteReferralRateStored]{Data: &model.AdtySiteReferralRateStored{Enabled: true, Rate: decimal.RequireFromString("0.1")}},
	}
	require.NoError(t, db.Create(&site).Error)
	require.NoError(t, ensureAdtySiteWalletsTx(db, site.Id))
	require.NoError(t, db.Model(&model.AdtySiteWallet{}).
		Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletEarnings).
		Updates(map[string]any{"balance": decimal.NewFromInt(100), "frozen_usd": decimal.NewFromInt(20)}).Error)

	// Account-scoped reviewing anomaly on site.OwnerUserId (SiteId=0, AccountId=99301).
	ownerAnom := model.AdtyAnomalyDisposition{
		Kind: AdtyAnomalyBalanceLedgerGap, Ref: "user:99301", AccountId: 99301, Status: "reviewing",
	}
	require.NoError(t, db.Create(&ownerAnom).Error)

	voucher := &model.AdtyVoucher{
		CodeHash:          "0123456789abcdef0123456789abcdef",
		SourceKind:        model.AdtyVoucherSourceEarnings,
		SourceSiteId:      site.Id,
		AmountUSD:         decimal.NewFromInt(10),
		FrozenEarningsUSD: decimal.NewFromInt(10),
	}
	// 1. Voucher cancel (releaseAdtyVoucherSourceTx) blocked centrally by owner-account reviewing anomaly.
	err := db.Transaction(func(tx *gorm.DB) error {
		return releaseAdtyVoucherSourceTx(tx, voucher)
	})
	assert.ErrorIs(t, err, model.ErrAdtyFundWriteRestricted)

	// 2. Site-invite coverage: resume=true blocks, resume=false pauses cleanly in pending_coverage.
	comm := model.FromAdtySiteInviteCommission(model.AdtySiteInviteCommission{
		SiteId: site.Id, InviterId: 99302, InviteeId: 99303,
		TradeNo: "R9-COV-1", AmountUSD: decimal.NewFromInt(5),
		Status: model.AdtySiteCommissionPendingCoverage,
	})
	require.NoError(t, db.Create(&comm).Error)
	err = db.Transaction(func(tx *gorm.DB) error {
		_, cErr := coverAdtySiteInviteCommissionTx(tx, int64(comm.Id), time.Now(), true)
		return cErr
	})
	assert.ErrorIs(t, err, model.ErrAdtyFundWriteRestricted)

	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		_, cErr := coverAdtySiteInviteCommissionTx(tx, int64(comm.Id), time.Now(), false)
		return cErr
	}))
	var afterComm model.ReferralCommission
	require.NoError(t, db.First(&afterComm, comm.Id).Error)
	assert.Equal(t, model.AdtySiteCommissionPendingCoverage, afterComm.Status)

	// 3. Pre-consume invite funding maps owner or inviter reviewing anomaly to settlement_hold without aborting customer pre-consume.
	require.NoError(t, db.Create(&model.ReferralBinding{SiteId: site.Id, InviterUserId: 99302, InviteeUserId: 99303}).Error)
	op1 := &model.BillingOperation{OperationKey: "r9-op-owner", UserId: 99303, SiteId: site.Id, PayerKind: model.BillingPayerPersonal}
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		return reserveAdtySiteInviteFundingTx(tx, &site, op1, 1_000_000)
	}))
	assert.Equal(t, "settlement_hold", op1.SiteInviteFunding.Data.Reason)

	// Resolve owner anomaly, open inviter account-scoped anomaly -> reserveAdtySiteInviteFundingTx still maps to settlement_hold.
	require.NoError(t, db.Model(&model.AdtyAnomalyDisposition{}).Where("id = ?", ownerAnom.Id).Update("status", "resolved").Error)
	require.NoError(t, db.Create(&model.AdtyAnomalyDisposition{
		Kind: AdtyAnomalyBalanceLedgerGap, Ref: "user:99302", AccountId: 99302, Status: "reviewing",
	}).Error)
	op2 := &model.BillingOperation{OperationKey: "r9-op-inviter", UserId: 99303, SiteId: site.Id, PayerKind: model.BillingPayerPersonal}
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		return reserveAdtySiteInviteFundingTx(tx, &site, op2, 1_000_000)
	}))
	assert.Equal(t, "settlement_hold", op2.SiteInviteFunding.Data.Reason)
}
