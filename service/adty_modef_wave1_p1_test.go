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

func TestModeF_P1_03_SiteInviteReserveAndSettleSucceedWithCanonicalLockOrder(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.Option{},
		&model.User{},
		&model.Token{},
		&model.AdtySite{},
		&model.AdtySiteCustomer{},
		&model.AdtyAccount{},
		&model.AdtyAccountLedger{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.AdtyFundBatch{},
		&model.AdtyFundAllocation{},
		&model.AdtyBalanceLedger{},
		&model.AdtyOperatingPrincipalEvent{},
		&model.AdtySiteEarningEvent{},
		&model.AdtyCommissionOffset{},
		&model.BillingOperation{},
		&model.PaymentOrder{},
		&model.ReferralAffiliate{},
		&model.ReferralBinding{},
		&model.ReferralCommission{},
	)
	InitAdtyHooks()

	now := time.Now().Unix()
	owner := model.User{Id: 9101, Username: "p103_owner", Password: "x", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	inviter := model.User{Id: 9102, Username: "p103_inviter", Password: "x", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, SiteId: 910}
	invitee := model.User{Id: 9103, Username: "p103_invitee", Password: "x", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, SiteId: 910, Quota: 5_000_000}
	for _, u := range []*model.User{&owner, &inviter, &invitee} {
		require.NoError(t, db.Create(u).Error)
	}
	site := model.AdtySite{
		Id:                       910,
		OwnerUserId:              owner.Id,
		Status:                   model.AdtySiteStatusActive,
		InviteFundingStartedAtUS: now * 1_000_000,
		ReferralRateConfig: model.AdtyJSONObject[model.AdtySiteReferralRateStored]{
			Data: &model.AdtySiteReferralRateStored{Enabled: true, Rate: decimal.RequireFromString("0.1")},
		},
	}
	require.NoError(t, db.Create(&site).Error)
	require.NoError(t, db.Create(&model.AdtySiteCustomer{SiteId: site.Id, UserId: invitee.Id}).Error)
	require.NoError(t, db.Create(&model.AdtySiteWallet{
		Domain: model.AdtyAccountDomainSiteOwner, SiteId: site.Id, OwnerId: int64(site.Id),
		Kind: model.AdtySiteWalletEarnings, Balance: decimal.NewFromInt(20),
	}).Error)
	require.NoError(t, db.Create(&model.AdtySiteWallet{
		Domain: model.AdtyAccountDomainSiteOwner, SiteId: site.Id, OwnerId: int64(site.Id),
		Kind: model.AdtySiteWalletMargin, Balance: decimal.NewFromInt(50),
	}).Error)
	require.NoError(t, db.Create(&model.AdtySiteWallet{
		Domain: model.AdtyAccountDomainSiteOwner, SiteId: site.Id, OwnerId: int64(site.Id),
		Kind: model.AdtySiteWalletOperating, Balance: decimal.NewFromInt(10),
	}).Error)
	require.NoError(t, db.Create(&model.ReferralBinding{
		SiteId: site.Id, InviterUserId: inviter.Id, InviteeUserId: invitee.Id,
	}).Error)
	require.NoError(t, db.Create(&model.PaymentOrder{
		TradeNo: "ORD-P103", UserId: invitee.Id, SiteId: site.Id,
		Provider: model.PaymentProviderAdtyBEpusdt, Status: common.TopUpStatusSuccess,
		FaceUSD: decimal.NewFromInt(10),
	}).Error)
	siteIDVal := site.Id
	require.NoError(t, db.Create(&model.AdtyFundBatch{
		OwnerType: model.AdtyBalanceOwnerUser, OwnerId: int64(invitee.Id), UserId: invitee.Id,
		SiteId: &siteIDVal, Kind: model.AdtyFundBatchKindPrincipal, Source: "ORD-P103",
		Original: 5_000_000, Remaining: 5_000_000,
	}).Error)

	spec := model.BillingOperation{
		OperationKey:           "op-p103-invite-1",
		UserId:                 invitee.Id,
		SiteId:                 site.Id,
		SiteMarkup:             1.2,
		SiteCostFactor:         0.8,
		SiteInviteQuotaCeiling: 2_000_000, // $4 ceiling -> $0.40 invite funding
	}
	reserved, err := model.ReserveBillingOperation(spec, 1_000_000)
	require.NoError(t, err)
	require.NotNil(t, reserved.SiteInviteFunding.Data)
	assert.True(t, reserved.EarningRiskFrozen, "freezeBillingEarningRiskTx must still freeze earning risk after invite funding lock")
	assert.Equal(t, "0.4", reserved.SiteInviteFunding.Data.EarningsUSD.String())

	// Settle at half the ceiling ($2 = 1_000_000 quota -> $0.20 keep, releasing $0.20 hold).
	require.NoError(t, db.Model(&model.BillingOperation{}).
		Where("operation_key = ?", reserved.OperationKey).
		Updates(map[string]any{"state": model.BillingSettlePending, "actual_quota": 1_000_000}).Error)

	settled, applied, err := model.ApplyBillingSettlement(reserved.OperationKey)
	require.NoError(t, err)
	assert.True(t, applied)
	require.NotNil(t, settled.SiteInviteFunding.Data)
	assert.Equal(t, "0.2", settled.SiteInviteFunding.Data.EarningsUSD.String())

	var wallet model.AdtySiteWallet
	require.NoError(t, db.Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletEarnings).First(&wallet).Error)
	assert.Equal(t, "0.2", wallet.FrozenUSD.String())
}

func TestModeF_P1_04_VoidPartnerCommissionUpdatesEventsLIFOInCanonicalOrder(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.Option{},
		&model.User{},
		&model.AdtySite{},
		&model.AdtySiteEarningEvent{},
		&model.ReferralCommission{},
		&model.AuditLog{},
		&model.AuditIntent{},
	)
	now := time.Now().Unix()
	parent := model.AdtySite{Id: 9201, OwnerUserId: 92001, Subdomain: "p104-parent", Status: model.AdtySiteStatusActive}
	child := model.AdtySite{Id: 9202, OwnerUserId: 92002, Subdomain: "p104-child", Status: model.AdtySiteStatusActive, ReferrerSiteId: parent.Id}
	root := model.User{Id: 92000, Username: "p104_root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&root).Error)
	require.NoError(t, db.Create(&parent).Error)
	require.NoError(t, db.Create(&child).Error)

	comm := model.ReferralCommission{
		ProgramKind:      model.ReferralProgramSitePartner,
		SiteId:           parent.Id,
		ReferredSiteId:   child.Id,
		HourSlot:         "2026-12-16T10",
		Rate:             decimal.NewFromInt(5),
		CommissionAmount: decimal.NewFromInt(10),
		CreditedUSD:      decimal.NewFromInt(4), // $4 already released; $6 unreleased to void
		Status:           model.ReferralCommissionStatusPending,
		CreatedAt:        now - 3600,
	}
	require.NoError(t, db.Create(&comm).Error)

	zero := decimal.Zero
	evOld := model.AdtySiteEarningEvent{
		OperationKey: "op-a-old", SiteId: child.Id, UserId: 1, Quota: 1000,
		HourSlot: comm.HourSlot, Projected: true, CreatedAt: now - 3500,
		PartnerAccounting: model.AdtyJSONObject[model.AdtyPartnerEventAccounting]{
			Data: &model.AdtyPartnerEventAccounting{
				Version: 1, Settled: true,
				Basis: &model.AdtyPartnerSpendBasis{
					CommissionID: comm.Id, EligibleQuota: 1000, RatePercent: decimal.NewFromInt(5),
					PostedGrossUSD: decimal.NewFromInt(6), ReversedGrossUSD: &zero,
				},
			},
		},
	}
	zero2 := decimal.Zero
	evNew := model.AdtySiteEarningEvent{
		OperationKey: "op-b-new", SiteId: child.Id, UserId: 1, Quota: 1000,
		HourSlot: comm.HourSlot, Projected: true, CreatedAt: now - 3400,
		PartnerAccounting: model.AdtyJSONObject[model.AdtyPartnerEventAccounting]{
			Data: &model.AdtyPartnerEventAccounting{
				Version: 1, Settled: true,
				Basis: &model.AdtyPartnerSpendBasis{
					CommissionID: comm.Id, EligibleQuota: 1000, RatePercent: decimal.NewFromInt(5),
					PostedGrossUSD: decimal.NewFromInt(4), ReversedGrossUSD: &zero2,
				},
			},
		},
	}
	require.NoError(t, db.Create(&evOld).Error)
	require.NoError(t, db.Create(&evNew).Error)

	_, err := VoidAdtySitePartnerCommissionWithAudit(int64(comm.Id), root.Id, "verify LIFO void")
	require.NoError(t, err)

	var afterOld, afterNew model.AdtySiteEarningEvent
	require.NoError(t, db.Where("operation_key = ?", "op-a-old").First(&afterOld).Error)
	require.NoError(t, db.Where("operation_key = ?", "op-b-new").First(&afterNew).Error)
	// LIFO: newest event ($4) voided in full, older event ($6) voided by remaining $2.
	assert.Equal(t, "4", afterNew.PartnerAccounting.Data.Basis.VoidedGrossUSD.String())
	assert.Equal(t, "2", afterOld.PartnerAccounting.Data.Basis.VoidedGrossUSD.String())
}

func TestModeF_P1_05_UserDeleteForfeitFlushesPendingOperatingRefundBeforeDebit(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.Option{},
		&model.User{},
		&model.Token{},
		&model.AdtySite{},
		&model.AdtyAccount{},
		&model.AdtyAccountLedger{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.AdtyFundBatch{},
		&model.AdtyBalanceLedger{},
		&model.AdtyOperatingPrincipalEvent{},
		&model.PaymentOrder{},
		&model.ReferralAffiliate{},
		&model.ReferralBinding{},
		&model.ReferralCommission{},
		&model.AdtyWithdrawal{},
		&model.AdtyAnomalyDisposition{},
		&model.AdtyCommissionOffset{},
	)
	now := time.Now().Unix()
	site := model.AdtySite{Id: 9301, OwnerUserId: 93001, Status: model.AdtySiteStatusActive}
	user := model.User{Id: 93002, Username: "p105_user", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, SiteId: site.Id, Quota: 5_000_000}
	require.NoError(t, db.Create(&site).Error)
	require.NoError(t, db.Create(&user).Error)

	// Operating wallet currently has $4 (after a prior $6 consume), while a $6 refund event
	// is still unsettled in adty_operating_principal_events. User holds $10 (5_000_000 quota) principal.
	require.NoError(t, db.Create(&model.AdtySiteWallet{
		Domain: model.AdtyAccountDomainSiteOwner, SiteId: site.Id, OwnerId: int64(site.Id),
		Kind: model.AdtySiteWalletOperating, Balance: decimal.NewFromInt(4),
	}).Error)
	require.NoError(t, db.Create(&model.AdtyOperatingPrincipalEvent{
		OperationKey: "op-refund-p105",
		EventType:    model.AdtyPrincipalEventTypeOperating,
		SiteId:       site.Id,
		UserId:       user.Id,
		Direction:    "refund",
		Quota:        3_000_000, // +$6 unsettled operating refund
		Settled:      false,
		CreatedAt:    now - 60,
	}).Error)
	sid := site.Id
	require.NoError(t, db.Create(&model.AdtyFundBatch{
		OwnerType: model.AdtyBalanceOwnerUser, OwnerId: int64(user.Id), UserId: user.Id,
		SiteId: &sid, Kind: model.AdtyFundBatchKindPrincipal, Source: "ORD-P105",
		Original: 5_000_000, Remaining: 5_000_000,
	}).Error)

	err := db.Transaction(func(tx *gorm.DB) error {
		return forfeitUserAssetsServiceTx(tx, user.Id)
	})
	require.NoError(t, err)

	var opWallet model.AdtySiteWallet
	require.NoError(t, db.Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletOperating).First(&opWallet).Error)
	assert.True(t, opWallet.Balance.IsZero(), "operating wallet must be exactly $0 after preflush (+$6) and forfeit debit (-$10), got %s", opWallet.Balance.String())

	var reloadedSite model.AdtySite
	require.NoError(t, db.First(&reloadedSite, site.Id).Error)
	assert.False(t, reloadedSite.HasAdtySettlementHold(), "must not trigger false operating_shortfall hold when unsettled refund covers balance")

	var ev model.AdtyOperatingPrincipalEvent
	require.NoError(t, db.Where("operation_key = ?", "op-refund-p105").First(&ev).Error)
	assert.True(t, ev.Settled, "pending operating refund event must be marked settled")
}
