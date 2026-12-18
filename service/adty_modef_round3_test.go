package service

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModeF_R3_01_PreCutoverCrossHourMultiEventDoesNotViolateUniqueIndex(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.Option{},
		&model.User{},
		&model.AdtySite{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.AdtyOperatingPrincipalEvent{},
		&model.BillingOperation{},
		&model.ReferralBinding{},
		&model.ReferralAffiliate{},
		&model.ReferralCommission{},
		&model.AdtyCommissionOffset{},
	)

	owner := model.User{Id: 9701, Username: "r3_01_owner", Password: "x", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	inviter := model.User{Id: 9702, Username: "r3_01_inviter", Password: "x", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, SiteId: 971}
	invitee := model.User{Id: 9703, Username: "r3_01_invitee", Password: "x", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, SiteId: 971}
	require.NoError(t, db.Create(&owner).Error)
	require.NoError(t, db.Create(&inviter).Error)
	require.NoError(t, db.Create(&invitee).Error)

	site := model.AdtySite{
		Id:          971,
		Subdomain:   "r3-legacy-multi",
		OwnerUserId: owner.Id,
		Status:      model.AdtySiteStatusActive,
		ReferralRateConfig: model.AdtyJSONObject[model.AdtySiteReferralRateStored]{
			Data: &model.AdtySiteReferralRateStored{Enabled: true, Rate: decimal.RequireFromString("0.1")},
		},
	}
	require.NoError(t, db.Create(&site).Error)
	require.NoError(t, db.Create(&model.AdtySiteWallet{
		Domain: model.AdtyAccountDomainSiteOwner, SiteId: site.Id, OwnerId: int64(site.Id),
		Kind: model.AdtySiteWalletEarnings, Balance: decimal.NewFromInt(100),
	}).Error)
	require.NoError(t, db.Create(&model.AdtySiteWallet{
		Domain: model.AdtyAccountDomainSiteOwner, SiteId: site.Id, OwnerId: int64(site.Id),
		Kind: model.AdtySiteWalletMargin, Balance: decimal.NewFromInt(100),
	}).Error)
	require.NoError(t, db.Create(&model.ReferralBinding{
		SiteId: site.Id, InviterUserId: inviter.Id, InviteeUserId: invitee.Id,
	}).Error)

	rootKey := "request:r3-legacy-rt-1"
	require.NoError(t, db.Create(&model.BillingOperation{
		OperationKey: rootKey,
		UserId:       invitee.Id,
		SiteId:       site.Id,
		Kind:         "request",
		State:        model.BillingSettled,
		SiteInviteFunding: model.AdtyJSONObject[model.SiteInviteFundingSnapshot]{
			Data: &model.SiteInviteFundingSnapshot{
				Version:       model.SiteInviteFundingLegacy,
				Reason:        "pre_cutover",
				TermsCaptured: true,
				Eligible:      true,
				InviterID:     inviter.Id,
				Rate:          decimal.RequireFromString("0.1"),
			},
		},
	}).Error)
	require.NoError(t, db.Create(&model.BillingOperation{
		OperationKey:   "direct:r3-legacy-rt-1:1",
		EarningRootKey: rootKey,
		UserId:         invitee.Id,
		SiteId:         site.Id,
		Kind:           "direct",
		State:          model.BillingSettled,
	}).Error)
	require.NoError(t, db.Create(&model.BillingOperation{
		OperationKey:   "direct:r3-legacy-rt-1:2",
		EarningRootKey: rootKey,
		UserId:         invitee.Id,
		SiteId:         site.Id,
		Kind:           "direct",
		State:          model.BillingSettled,
	}).Error)

	h1 := time.Date(2026, 12, 18, 1, 0, 0, 0, time.UTC)
	h2 := h1.Add(time.Hour)
	h3 := h2.Add(time.Hour)
	ev1 := model.AdtyOperatingPrincipalEvent{
		EventType: model.AdtyPrincipalEventTypeConsume, SiteId: site.Id, UserId: invitee.Id,
		OperationKey: "direct:r3-legacy-rt-1:1", Direction: "spend",
		Quota: 500000, AmountUSD: decimal.NewFromInt(1), CreatedAt: h1.Unix() + 60,
	}
	ev2 := model.AdtyOperatingPrincipalEvent{
		EventType: model.AdtyPrincipalEventTypeConsume, SiteId: site.Id, UserId: invitee.Id,
		OperationKey: "direct:r3-legacy-rt-1:2", Direction: "spend",
		Quota: 1000000, AmountUSD: decimal.NewFromInt(2), CreatedAt: h2.Unix() + 60,
	}
	require.NoError(t, db.Create(&ev1).Error)
	require.NoError(t, db.Create(&ev2).Error)

	// Hour 1 settles ev1 and marks snapshot.Posted = true.
	settled1, err := settleSiteInviteConsumeHourTx("2026-12-18T01", h2.Unix(), h2.Unix()+10, site.Id)
	require.NoError(t, err)
	assert.Equal(t, 1, settled1)

	// Hour 2 settles ev2 under the SAME pre-cutover root op — must NOT hit UNIQUE violation.
	settled2, err := settleSiteInviteConsumeHourTx("2026-12-18T02", h3.Unix(), h3.Unix()+10, site.Id)
	require.NoError(t, err)
	assert.Equal(t, 1, settled2)

	var comms []model.ReferralCommission
	require.NoError(t, db.Where("program_kind = ? AND site_id = ? AND invitee_user_id = ?",
		model.ReferralProgramSiteInvite, site.Id, invitee.Id).Order("id ASC").Find(&comms).Error)
	require.Len(t, comms, 2)
	assert.Equal(t, "site_invite_legacy:"+rootKey, comms[0].SourceTradeNo)
	assert.NotEqual(t, comms[0].SourceTradeNo, comms[1].SourceTradeNo)
	assert.True(t, comms[0].CommissionAmount.Equal(decimal.RequireFromString("0.1")))
	assert.True(t, comms[1].CommissionAmount.Equal(decimal.RequireFromString("0.2")))

	var reloadedEv2 model.AdtyOperatingPrincipalEvent
	require.NoError(t, db.First(&reloadedEv2, ev2.Id).Error)
	assert.True(t, reloadedEv2.Settled)
}

func TestModeF_R3_02_ZhipuClaudeWebSearchIncludedInSiteInviteToolLimit(t *testing.T) {
	claudeInfo := &relaycommon.RelayInfo{
		RelayFormat: types.RelayFormatClaude,
	}
	assert.Equal(t, relaycommon.MaxBillableToolCallCount,
		siteInviteToolLimit(claudeInfo, constant.ChannelTypeZhipu, false, dto.BuildInToolWebSearch),
		"Zhipu /v1/messages (Claude format) delegates to claude.Adaptor and bills web_search")

	openaiInfo := &relaycommon.RelayInfo{
		RelayFormat: types.RelayFormatOpenAI,
	}
	assert.Equal(t, 0,
		siteInviteToolLimit(openaiInfo, constant.ChannelTypeZhipu, false, dto.BuildInToolWebSearch),
		"Zhipu non-Responses OpenAI chat format does not record web_search")
}

func TestModeF_R3_03_SiteOwnerAndMarginRefundSupplementKeysDoNotCollide(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
	)
	siteID := 973
	require.NoError(t, db.Create(&model.AdtySiteWallet{
		Domain: model.AdtyAccountDomainSiteOwner, SiteId: siteID, OwnerId: int64(siteID),
		Kind: model.AdtySiteWalletEarnings, Balance: decimal.Zero,
	}).Error)
	require.NoError(t, db.Create(&model.AdtySiteWallet{
		Domain: model.AdtyAccountDomainSiteOwner, SiteId: siteID, OwnerId: int64(siteID),
		Kind: model.AdtySiteWalletMargin, Balance: decimal.Zero,
	}).Error)

	sharedIdemKey := "same-owner-clearance-key-1"
	earningsRow := &model.AdtySiteWithdrawal{
		Id:                    101,
		Domain:                model.AdtyWithdrawalDomainSiteOwner,
		SiteId:                siteID,
		IdempotencyKey:        sharedIdemKey,
		PlatformSupplementUSD: decimal.RequireFromString("0.000001"),
	}
	marginRow := &model.AdtySiteWithdrawal{
		Id:                    102,
		Domain:                model.AdtyWithdrawalDomainSiteOwnerMarginRefund,
		SiteId:                siteID,
		IdempotencyKey:        sharedIdemKey,
		PlatformSupplementUSD: decimal.RequireFromString("0.000002"),
	}

	wKind1, _, _, _, _, suppPrefix1, refType1, _ := adtySiteWithdrawalWalletParams(earningsRow)
	wKind2, _, _, _, _, suppPrefix2, refType2, _ := adtySiteWithdrawalWalletParams(marginRow)
	assert.NotEqual(t, suppPrefix1, suppPrefix2)

	require.NoError(t, appendAdtySitePlatformSupplementTx(db, earningsRow, wKind1, suppPrefix1, refType1, 1))
	require.NoError(t, appendAdtySitePlatformSupplementTx(db, marginRow, wKind2, suppPrefix2, refType2, 1))

	var ledgers []model.AdtySiteWalletLedger
	require.NoError(t, db.Where("site_id = ? AND type = ?", siteID, "withdraw_platform_supplement").Order("id ASC").Find(&ledgers).Error)
	require.Len(t, ledgers, 2)
	assert.Equal(t, int64(101), ledgers[0].WithdrawalId)
	assert.Equal(t, int64(102), ledgers[1].WithdrawalId)
	assert.NotEqual(t, ledgers[0].IdempotencyKey, ledgers[1].IdempotencyKey)
}

func TestModeF_R3_04_ExternalReversalBlockedByReviewingClosedSiteCommissionShortfall(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.User{},
		&model.AdtySite{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.PaymentOrder{},
		&model.AdtyFundBatch{},
		&model.AdtyFundAllocation{},
		&model.AdtyOperatingPrincipalEvent{},
		&model.AdtySiteEarningDaily{},
		&model.ReferralCommission{},
		&model.AdtyCommissionOffset{},
		&model.AdtyFinancialAdjustment{},
		&model.AdtyManualRefund{},
		&model.PaymentOrphanEvent{},
		&model.AdtyAnomalyDisposition{},
		&model.AdtyBalanceLedger{},
		&model.AuditLog{},
		&model.AuditIntent{},
	)

	root := model.User{Id: 9741, Username: "r3_04_root", Password: "x", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	owner := model.User{Id: 9742, Username: "r3_04_owner", Password: "x", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	inviter := model.User{Id: 9743, Username: "r3_04_inviter", Password: "x", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	customer := model.User{Id: 9744, Username: "r3_04_cust", Password: "x", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Quota: 0}
	require.NoError(t, db.Create(&root).Error)
	require.NoError(t, db.Create(&owner).Error)
	require.NoError(t, db.Create(&inviter).Error)
	require.NoError(t, db.Create(&customer).Error)

	closedSite := model.AdtySite{
		Id:          974,
		Subdomain:   "r3-04-closed",
		OwnerUserId: owner.Id,
		Status:      model.AdtySiteStatusClosed,
		ClosedAt:    time.Now().Unix() - 3600,
	}
	require.NoError(t, db.Create(&closedSite).Error)
	require.NoError(t, db.Create(&model.AdtySiteWallet{
		Domain: model.AdtyAccountDomainSiteOwner, SiteId: closedSite.Id, OwnerId: int64(closedSite.Id),
		Kind: model.AdtySiteWalletEarnings, Balance: decimal.Zero,
	}).Error)
	require.NoError(t, db.Create(&model.AdtySiteWallet{
		Domain: model.AdtyAccountDomainSiteOwner, SiteId: closedSite.Id, OwnerId: int64(closedSite.Id),
		Kind: model.AdtySiteWalletMargin, Balance: decimal.Zero,
	}).Error)

	order := model.PaymentOrder{
		TradeNo:      "R3_04_ORDER_1",
		UserId:       customer.Id,
		SiteId:       closedSite.Id,
		Status:       common.TopUpStatusSuccess,
		FaceUSD:      decimal.NewFromInt(10),
		PayAmount:    decimal.NewFromInt(10),
		PayCurrency:  "USD",
		PaidAmount:   decimal.NewFromInt(10),
		PaidCurrency: "USD",
		CreditQuota:  5000000,
		Provider:     model.PaymentProviderAdtyBEpusdt,
	}
	require.NoError(t, db.Create(&order).Error)

	siteIDPtr := closedSite.Id
	batch := model.AdtyFundBatch{
		OwnerType: model.AdtyBalanceOwnerUser,
		OwnerId:   int64(customer.Id),
		UserId:    customer.Id,
		SiteId:    &siteIDPtr,
		Source:    order.TradeNo,
		Kind:      model.AdtyFundBatchKindPrincipal,
		Original:  5000000,
		Remaining: 0,
	}
	require.NoError(t, db.Create(&batch).Error)

	opKey := "request:r3-04-spend"
	require.NoError(t, db.Create(&model.AdtyFundAllocation{
		BatchId:     batch.Id,
		OwnerType:   model.AdtyBalanceOwnerUser,
		OwnerId:     int64(customer.Id),
		UserId:      customer.Id,
		OperationId: opKey,
		Kind:        model.AdtyFundBatchKindPrincipal,
		Source:      order.TradeNo,
		Settled:     5000000,
	}).Error)

	commTradeNo := "consume:2026-12-18T00:site974:r3_04"
	comm := model.ReferralCommission{
		ProgramKind:      model.ReferralProgramSiteInvite,
		SiteId:           closedSite.Id,
		AffiliateUserId:  inviter.Id,
		InviteeUserId:    customer.Id,
		SourceType:       model.ReferralProgramSiteInvite,
		SourceTradeNo:    commTradeNo,
		BaseAmount:       decimal.NewFromInt(10),
		Rate:             decimal.RequireFromString("0.1"),
		CommissionAmount: decimal.NewFromInt(1),
		Status:           model.AdtySiteCommissionPendingCoverage,
	}
	require.NoError(t, db.Create(&comm).Error)

	basisBytes, err := common.Marshal(referralSpendBasis{
		TradeNo: commTradeNo,
		Gross:   decimal.NewFromInt(1),
		Quota:   5000000,
	})
	require.NoError(t, err)
	require.NoError(t, db.Create(&model.AdtyOperatingPrincipalEvent{
		EventType:    model.AdtyPrincipalEventTypeConsume,
		SiteId:       closedSite.Id,
		UserId:       customer.Id,
		OperationKey: opKey,
		Direction:    "spend",
		Quota:        5000000,
		AmountUSD:    decimal.NewFromInt(10),
		Settled:      true,
		Metadata:     string(basisBytes),
	}).Error)

	anom := model.AdtyAnomalyDisposition{
		Kind:      "closed_site_commission_shortfall",
		Ref:       "site:974:comm:1",
		OrderRef:  commTradeNo,
		SiteId:    closedSite.Id,
		AccountId: inviter.Id,
		Status:    "reviewing",
	}
	require.NoError(t, db.Create(&anom).Error)

	_, err = ApplyAdtyExternalReversalForActor(model.AdtyExternalReversalInput{
		TradeNo:                  order.TradeNo,
		ExternalEventID:          "ext-rev-r3-04",
		CumulativeExternalAmount: "10",
		ExternalCurrency:         "USD",
		Proof:                    "proof-r3-04",
		Reason:                   "chargeback",
		IdempotencyKey:           "r3-04-idem-1",
		Actor: model.AdtyRefundActor{
			OperatorID: root.Id,
			Role:       common.RoleRootUser,
		},
	})
	require.Error(t, err)
	assert.ErrorIs(t, err, model.ErrAdtyFundWriteRestricted)

	var afterAnom model.AdtyAnomalyDisposition
	require.NoError(t, db.First(&afterAnom, anom.Id).Error)
	assert.Equal(t, "reviewing", afterAnom.Status, "reviewing closed_site_commission_shortfall must not be bypassed or auto-resolved")
}
