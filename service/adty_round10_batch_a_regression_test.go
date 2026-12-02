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
	"gorm.io/gorm"
)

func TestRound10P1_01_PartnerZeroRateHourNegativeDeltaPreservesBaseAndRate(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.AdtySite{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.AdtySiteEarningEvent{},
		&model.ReferralCommission{},
		&model.AdtyCommissionOffset{},
	)
	now := time.Now().Unix()
	referrer := model.AdtySite{Id: 1001, OwnerUserId: 2001, Subdomain: "ref-r10", Status: model.AdtySiteStatusActive}
	zeroRate := decimal.Zero
	referred := model.AdtySite{
		Id: 1002, OwnerUserId: 2002, Subdomain: "child-r10",
		Status: model.AdtySiteStatusActive, ReferrerSiteId: referrer.Id, ReferrerRate: &zeroRate,
	}
	require.NoError(t, db.Create(&referrer).Error)
	require.NoError(t, db.Create(&referred).Error)
	require.NoError(t, db.Create(&model.AdtySiteWallet{SiteId: referrer.Id, Kind: model.AdtySiteWalletEarnings, Balance: decimal.NewFromInt(10)}).Error)

	// Prior H0 settled $200 supply at 5% = $10 partner commission.
	prior := model.FromAdtySitePartnerEarning(model.AdtySitePartnerEarning{
		HourSlot:           "2026-12-01T09",
		ReferrerSiteId:     referrer.Id,
		ReferredSiteId:     referred.Id,
		SupplyNetUSD:       decimal.NewFromInt(200),
		RatePercent:        decimal.NewFromInt(5),
		GrossCommissionUSD: decimal.NewFromInt(10),
		CreditedUSD:        decimal.NewFromInt(10),
		SettledAt:          now - 7200,
	})
	require.NoError(t, db.Create(&prior).Error)

	hourSlot := "2026-12-01T10"
	// Batch 1 in 0% hour: +$100 positive supply -> locked at rate=0, base=+100, comm=0.
	err := db.Transaction(func(tx *gorm.DB) error {
		_, sErr := settleSitePartnerHourTxWithCutoff(tx, &referrer, &referred, hourSlot, decimal.NewFromInt(100), "b1", now-100, false)
		return sErr
	})
	require.NoError(t, err)

	// Batch 2 in same 0% hour: -$300 refund -> net excess is -$200 -> clawback -$10, base MUST be -200 (not -100), rate MUST stay 0!
	err = db.Transaction(func(tx *gorm.DB) error {
		_, sErr := settleSitePartnerHourTxWithCutoff(tx, &referrer, &referred, hourSlot, decimal.NewFromInt(-300), "b2", now-50, false)
		return sErr
	})
	require.NoError(t, err)

	var h1 model.ReferralCommission
	require.NoError(t, db.Where("program_kind = ? AND site_id = ? AND referred_site_id = ? AND hour_slot = ?",
		model.ReferralProgramSitePartner, referrer.Id, referred.Id, hourSlot).First(&h1).Error)
	assert.True(t, h1.BaseAmount.Equal(decimal.NewFromInt(-200)), "base_amount must equal -200, got %s", h1.BaseAmount.String())
	assert.True(t, h1.Rate.IsZero(), "0%%-locked hour rate must remain 0, got %s", h1.Rate.String())
	assert.True(t, h1.CommissionAmount.Equal(decimal.NewFromInt(-10)), "commission_amount must equal -10, got %s", h1.CommissionAmount.String())

	// Second refund (-$50) in the same 0% hour must NOT double-clawback past priorNetCap ($0 left) and MUST update base_amount to -250.
	err = db.Transaction(func(tx *gorm.DB) error {
		_, sErr := settleSitePartnerHourTxWithCutoff(tx, &referrer, &referred, hourSlot, decimal.NewFromInt(-50), "b3", now, false)
		return sErr
	})
	require.NoError(t, err)
	require.NoError(t, db.First(&h1, h1.Id).Error)
	assert.True(t, h1.BaseAmount.Equal(decimal.NewFromInt(-250)), "base_amount must equal -250, got %s", h1.BaseAmount.String())
	assert.True(t, h1.Rate.IsZero(), "rate must stay 0, got %s", h1.Rate.String())
	assert.True(t, h1.CommissionAmount.Equal(decimal.NewFromInt(-10)), "commission_amount must remain capped at -10, got %s", h1.CommissionAmount.String())
}

func TestRound10P1_02_And_P2_02_ForfeitPartialAndVoidSiteInviteCommission(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.User{},
		&model.AdtySite{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.ReferralCommission{},
		&model.AdtyAccount{},
		&model.AdtyFundBatch{},
		&model.AdtyWithdrawal{},
		&model.PaymentOrder{},
	)
	now := time.Now().Unix()
	site := model.AdtySite{Id: 1010, OwnerUserId: 2010, Subdomain: "s-forfeit-r10", Status: model.AdtySiteStatusActive}
	user := model.User{Id: 3010, Username: "u_forfeit_r10", SiteId: site.Id, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&site).Error)
	require.NoError(t, db.Create(&user).Error)
	require.NoError(t, db.Create(&model.AdtySiteWallet{SiteId: site.Id, Kind: model.AdtySiteWalletEarnings, Balance: decimal.NewFromInt(20), FrozenUSD: decimal.NewFromInt(16)}).Error)
	require.NoError(t, db.Create(&model.AdtySiteWallet{SiteId: site.Id, Kind: model.AdtySiteWalletMargin, Balance: decimal.Zero}).Error)

	partial := model.FromAdtySiteInviteCommission(model.AdtySiteInviteCommission{
		SiteId: site.Id, InviterId: user.Id, InviteeId: 4010, TradeNo: "T-PART-R10",
		AmountUSD: decimal.NewFromInt(10), CoveredUSD: decimal.NewFromInt(10),
		WithdrawnUSD: decimal.NewFromInt(4), EarningsHoldUSD: decimal.NewFromInt(6),
		Status: model.AdtySiteCommissionAvailable, AvailableAt: now - 60, CreatedAt: now - 120,
	})
	unpaid := model.FromAdtySiteInviteCommission(model.AdtySiteInviteCommission{
		SiteId: site.Id, InviterId: user.Id, InviteeId: 4011, TradeNo: "T-VOID-R10",
		AmountUSD: decimal.NewFromInt(10), CoveredUSD: decimal.NewFromInt(10),
		EarningsHoldUSD: decimal.NewFromInt(10),
		Status:          model.AdtySiteCommissionAvailable, AvailableAt: now - 60, CreatedAt: now - 120,
	})
	require.NoError(t, db.Create(&partial).Error)
	require.NoError(t, db.Create(&unpaid).Error)

	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		return forfeitUserAssetsServiceTx(tx, user.Id)
	}))

	var gotPartial, gotUnpaid model.ReferralCommission
	require.NoError(t, db.First(&gotPartial, partial.Id).Error)
	require.NoError(t, db.First(&gotUnpaid, unpaid.Id).Error)

	// R10-P1-02: partially-settled row stays terminal available with covered_usd == settledAmt.
	assert.Equal(t, model.AdtySiteCommissionAvailable, gotPartial.Status)
	assert.True(t, gotPartial.CommissionAmount.Equal(decimal.NewFromInt(4)))
	assert.True(t, gotPartial.CoveredUSD.Equal(decimal.NewFromInt(4)))
	assert.True(t, gotPartial.EarningsHoldUSD.IsZero())

	// R10-P2-02: fully unpaid row is void with covered_usd == 0 and excluded from report totals.
	assert.Equal(t, model.ReferralCommissionStatusVoid, gotUnpaid.Status)
	assert.True(t, gotUnpaid.CoveredUSD.IsZero())
	invVoid := gotUnpaid.ToAdtySiteInviteCommission()
	p, a, net := classifySiteInviteCommissionRow(&invVoid, time.Now())
	assert.True(t, p.IsZero() && a.IsZero() && net.IsZero(), "void commission must contribute 0 earned")
	assert.Equal(t, model.ReferralCommissionStatusVoid, siteInviteCommissionCoverageStatus(&invVoid))

	items, total, err := ListAdtyOwnerSiteReferralCommissions(site.Id, "void", "", 0, 20, time.Now())
	require.NoError(t, err)
	assert.Equal(t, int64(1), total)
	require.Len(t, items, 1)
	assert.Equal(t, model.ReferralCommissionStatusVoid, items[0].Status)
	assert.Equal(t, model.ReferralCommissionStatusVoid, items[0].CoverageStatus)
}

func TestRound10P1_03_RestoreSettlementImmediatelyReleasesCoveredCommissions(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.User{},
		&model.AdtySite{},
		&model.ReferralAffiliate{},
		&model.ReferralBinding{},
		&model.ReferralCommission{},
		&model.AdtySiteReferralRate{},
		&model.AuditLog{},
		&model.AuditIntent{},
	)
	owner := model.User{Id: 2020, Username: "owner_r10_03", Status: common.UserStatusEnabled}
	affUser := model.User{Id: 3020, Username: "aff_r10_03", SiteId: 1020, Status: common.UserStatusEnabled}
	site := model.AdtySite{Id: 1020, OwnerUserId: owner.Id, Subdomain: "s-r10-03", Status: model.AdtySiteStatusActive}
	require.NoError(t, db.Create(&owner).Error)
	require.NoError(t, db.Create(&affUser).Error)
	require.NoError(t, db.Create(&site).Error)
	aff := model.FromAdtySiteReferralAffiliate(model.AdtySiteReferralAffiliate{
		SiteId: site.Id, UserId: affUser.Id, Status: model.AdtySiteAffiliateStatusApproved,
		SettlementEnabled: false, WithdrawalEnabled: true,
	})
	require.NoError(t, db.Create(&aff).Error)
	comm := model.FromAdtySiteInviteCommission(model.AdtySiteInviteCommission{
		SiteId: site.Id, InviterId: affUser.Id, InviteeId: 4020, TradeNo: "T-COV-R10",
		AmountUSD: decimal.NewFromInt(8), CoveredUSD: decimal.NewFromInt(8),
		EarningsHoldUSD: decimal.NewFromInt(8), Status: model.AdtySiteCommissionCovered,
	})
	require.NoError(t, db.Create(&comm).Error)

	err := UpdateAdtyOwnerSiteReferralAffiliate(site.Id, owner.Id, affUser.Id, AdtySiteAffiliateUpdateInput{
		Action: "restore_settlement",
		Reason: "reviewed ok",
	}, "127.0.0.1", "test")
	require.NoError(t, err)

	var got model.ReferralCommission
	require.NoError(t, db.First(&got, comm.Id).Error)
	assert.Equal(t, model.AdtySiteCommissionAvailable, got.Status)
	assert.Greater(t, got.AvailableAt, int64(0))
}

func TestRound10P1_04_ClosedSiteInviteOffsetsNettedAgainstAvailableHold(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.AdtySite{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.ReferralCommission{},
		&model.AdtyCommissionOffset{},
	)
	now := time.Now().Unix()
	site := model.AdtySite{Id: 1030, OwnerUserId: 2030, Subdomain: "s-closed-sinv", Status: model.AdtySiteStatusClosed, ClosedAt: now - 60}
	require.NoError(t, db.Create(&site).Error)
	require.NoError(t, db.Create(&model.AdtySiteWallet{SiteId: site.Id, Kind: model.AdtySiteWalletEarnings, Balance: decimal.Zero}).Error)
	require.NoError(t, db.Create(&model.AdtySiteWallet{SiteId: site.Id, Kind: model.AdtySiteWalletMargin, Balance: decimal.NewFromInt(100), FrozenUSD: decimal.NewFromInt(10)}).Error)

	comm := model.FromAdtySiteInviteCommission(model.AdtySiteInviteCommission{
		SiteId: site.Id, InviterId: 3030, InviteeId: 4030, TradeNo: "T-CLOSED-NET",
		AmountUSD: decimal.NewFromInt(10), CoveredUSD: decimal.NewFromInt(10),
		MarginHoldUSD: decimal.NewFromInt(10), Status: model.AdtySiteCommissionAvailable,
		AvailableAt: now - 120, CreatedAt: now - 180,
	})
	require.NoError(t, db.Create(&comm).Error)
	off := model.AdtyCommissionOffset{
		Scope:              model.AdtyCommissionOffsetScopeSiteInvite,
		OwnerKey:           fmt.Sprintf("sinv:%d:%d:%d", site.Id, 3030, 4031),
		PendingNegativeUSD: decimal.NewFromInt(10),
	}
	require.NoError(t, db.Create(&off).Error)

	require.NoError(t, settleClosedSitesPendingInviteOffsets(site.Id, "test-close"))

	var gotWallet model.AdtySiteWallet
	require.NoError(t, db.Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletMargin).First(&gotWallet).Error)
	assert.True(t, gotWallet.FrozenUSD.IsZero(), "margin frozen_usd must be released to 0, got %s", gotWallet.FrozenUSD.String())

	var gotOff model.AdtyCommissionOffset
	require.NoError(t, db.First(&gotOff, off.Id).Error)
	assert.True(t, gotOff.PendingNegativeUSD.IsZero(), "sinv pending_negative_usd must be 0, got %s", gotOff.PendingNegativeUSD.String())

	var gotComm model.ReferralCommission
	require.NoError(t, db.First(&gotComm, comm.Id).Error)
	assert.Equal(t, model.AdtySiteCommissionClawedBack, gotComm.Status)
	assert.True(t, gotComm.MarginHoldUSD.IsZero())
	assert.True(t, gotComm.CoveredUSD.IsZero())
}

func TestRound10P2_03_TicketTranslationStatusNoStuckPending(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.User{},
		&model.AdtySite{},
		&model.AdtySiteStaff{},
		&model.AdtyTicket{},
		&model.AdtyTicketMessage{},
		&model.AdtyTicketImage{},
		&model.AdtyTranslationHead{},
		&model.Option{},
	)
	require.NoError(t, db.Create(&model.User{Id: 6001, Username: "t_user_r10", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}).Error)
	ticket := model.AdtyTicket{Id: 5001, SiteId: 0, UserId: 6001, Title: "Test", Status: model.AdtyTicketNew}
	require.NoError(t, db.Create(&ticket).Error)
	histMsg := model.AdtyTicketMessage{Id: 7001, TicketId: ticket.Id, MessageType: model.AdtyTicketMsgTypeMessage, AuthorId: 1, AuthorRole: "platform", Visibility: model.AdtyTicketVisibilityPublic, Body: "历史回复内容"}
	pendMsg := model.AdtyTicketMessage{Id: 7002, TicketId: ticket.Id, MessageType: model.AdtyTicketMsgTypeMessage, AuthorId: 1, AuthorRole: "platform", Visibility: model.AdtyTicketVisibilityPublic, Body: "待翻译回复"}
	readyMsg := model.AdtyTicketMessage{Id: 7003, TicketId: ticket.Id, MessageType: model.AdtyTicketMsgTypeMessage, AuthorId: 1, AuthorRole: "platform", Visibility: model.AdtyTicketVisibilityPublic, Body: "已翻译回复"}
	require.NoError(t, db.Create(&histMsg).Error)
	require.NoError(t, db.Create(&pendMsg).Error)
	require.NoError(t, db.Create(&readyMsg).Error)
	require.NoError(t, db.Create(&model.AdtyTranslationHead{ObjectKey: ticketTranslationKey(pendMsg.Id), Status: model.AdtyTranslationPending}).Error)
	require.NoError(t, db.Create(&model.AdtyTranslationHead{ObjectKey: ticketTranslationKey(readyMsg.Id), Status: model.AdtyTranslationReady, English: "Translated reply", HumanEdited: true}).Error)

	// Case A: auto_translate_tickets=true -> historical reply without head MUST NOT show pending!
	require.NoError(t, db.Create(&model.Option{Key: model.AdtyStoreOptionPrefix + "translation_config", Value: `{"auto_translate_tickets":true}`}).Error)
	detailOn, err := GetAdtyTicket(6001, ticket.Id)
	require.NoError(t, err)
	require.Len(t, detailOn.Messages, 3)
	assert.Equal(t, "", detailOn.Messages[0].TranslationStatus, "historical reply without head must not show pending")
	assert.Equal(t, model.AdtyTranslationPending, detailOn.Messages[1].TranslationStatus)
	assert.Equal(t, model.AdtyTranslationReady, detailOn.Messages[2].TranslationStatus)
	assert.True(t, detailOn.Messages[2].HumanEdited)

	// Case B: auto_translate_tickets=false -> pending head MUST NOT show stuck pending, ready head stays visible!
	require.NoError(t, db.Model(&model.Option{}).Where("key = ?", model.AdtyStoreOptionPrefix+"translation_config").Update("value", `{"auto_translate_tickets":false}`).Error)
	detailOff, err := GetAdtyTicket(6001, ticket.Id)
	require.NoError(t, err)
	require.Len(t, detailOff.Messages, 3)
	assert.Equal(t, "", detailOff.Messages[0].TranslationStatus)
	assert.Equal(t, "", detailOff.Messages[1].TranslationStatus, "pending head must be hidden when auto_translate_tickets=false")
	assert.Equal(t, model.AdtyTranslationReady, detailOff.Messages[2].TranslationStatus)
	assert.Equal(t, "Translated reply", detailOff.Messages[2].English)
}

func TestRound10P2_04_ManualPrincipalReductionQueuesOperatingEvent(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.AdtyOperatingPrincipalEvent{},
	)
	siteID := 1040
	userID := 3040
	require.NoError(t, db.Create(&model.AdtySiteWallet{SiteId: siteID, Kind: model.AdtySiteWalletOperating, Balance: decimal.NewFromInt(40)}).Error)
	// Same-hour unsettled async refund of +$60 -> effective available operating = $100.
	require.NoError(t, db.Create(&model.AdtyOperatingPrincipalEvent{
		EventType: model.AdtyPrincipalEventTypeOperating, OperationKey: "refund-r10-1",
		Direction: "refund", SiteId: siteID, UserId: userID,
		Quota: int64(60 * common.QuotaPerUnit), Settled: false,
	}).Error)

	// Reducing $60 MUST succeed (40 + 60 >= 60) and enqueue a negative operating event without touching operating.Balance.
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		return adtyReduceOperatingPrincipalTx(tx, siteID, userID, int64(60*common.QuotaPerUnit), "financial_adjustment", "1", "adj-r10-1")
	}))

	var w model.AdtySiteWallet
	require.NoError(t, db.Where("site_id = ? AND kind = ?", siteID, model.AdtySiteWalletOperating).First(&w).Error)
	assert.True(t, w.Balance.Equal(decimal.NewFromInt(40)), "operating balance must stay 40 until hourly settle")

	// Attempting another $41 reduction (effective avail is now 40 + 60 - 60 = 40) MUST fail closed.
	err := db.Transaction(func(tx *gorm.DB) error {
		return adtyReduceOperatingPrincipalTx(tx, siteID, userID, int64(41*common.QuotaPerUnit), "financial_adjustment", "2", "adj-r10-2")
	})
	require.ErrorIs(t, err, ErrAdtySiteWalletInsufficient)
}
