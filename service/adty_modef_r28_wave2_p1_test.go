package service

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestModeFR28_P1_01_FundFinancialAdjustmentPrelocksOperatingBeforeCommissionOffset(t *testing.T) {
	db := setupRound2MarginTierTestDB(t)
	oneUSD := common.QuotaPerUnitDecimal().IntPart()

	owner := model.User{Id: 8801, Username: "r28_p101_owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	cust := model.User{Id: 8802, Username: "r28_p101_cust", SiteId: 881, Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	root := model.User{Id: 8803, Username: "r28_p101_root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	for _, u := range []model.User{owner, cust, root} {
		require.NoError(t, db.Create(&u).Error)
	}
	cf := decimal.RequireFromString("0.8")
	site := model.AdtySite{
		Id: 881, OwnerUserId: owner.Id, Subdomain: "r28-p101", RootDomain: "adtyai-fz.top",
		Status: model.AdtySiteStatusActive, TierCode: "diamond", TierMode: AdtySiteTierModeManual,
		TierCostFactor: &cf, CreatedAt: time.Now().Unix() - 3600,
	}
	require.NoError(t, db.Create(&site).Error)
	require.NoError(t, ensureAdtySiteWalletsTx(db, site.Id))
	require.NoError(t, db.Create(&model.PaymentOrder{
		TradeNo: "R28_P101_ORDER", UserId: cust.Id, SiteId: site.Id,
		Provider: model.PaymentProviderAdtyBEpusdt, Business: model.AdtyBusinessWalletTopup,
		Status: common.TopUpStatusSuccess, FaceUSD: decimal.NewFromInt(100), CreditQuota: 100 * oneUSD,
	}).Error)
	require.NoError(t, db.Model(&model.AdtySiteWallet{}).
		Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletEarnings).
		Update("balance", decimal.NewFromInt(50)).Error)
	require.NoError(t, db.Model(&model.AdtySiteWallet{}).
		Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletMargin).
		Update("balance", decimal.NewFromInt(50)).Error)
	require.NoError(t, db.Create(&model.AdtyCommissionOffset{
		Scope:              model.AdtyCommissionOffsetScopeSiteEarning,
		OwnerKey:           "site:881",
		PendingNegativeUSD: decimal.NewFromInt(5),
		TotalNegativeUSD:   decimal.NewFromInt(5),
	}).Error)

	for _, source := range []string{model.AdtyStaffFundingSourceEarnings, model.AdtyStaffFundingSourceMargin} {
		t.Run(source, func(t *testing.T) {
			var lockOrder []string
			cbName := "r28_lock_trace_" + source
			require.NoError(t, db.Callback().Query().After("gorm:query").Register(cbName, func(tx *gorm.DB) {
				sqlText := strings.ToLower(tx.Statement.SQL.String())
				if strings.Contains(sqlText, "adty_commission_offsets") {
					lockOrder = append(lockOrder, "offset")
				}
				if strings.Contains(sqlText, "adty_accounts") && strings.Contains(sqlText, "kind") {
					for _, arg := range tx.Statement.Vars {
						if s, ok := arg.(string); ok && (s == model.AdtySiteWalletEarnings || s == model.AdtySiteWalletMargin || s == model.AdtySiteWalletOperating) {
							lockOrder = append(lockOrder, "wallet:"+s)
						}
					}
				}
			}))
			defer func() { _ = db.Callback().Query().Remove(cbName) }()

			_, err := model.AdjustUserQuotaWithLedgerForActor(
				cust.Id, root.Id, common.RoleRootUser, false,
				"add", int(2*oneUSD), "r28 lock order check", "r28-p101-"+source,
				model.AdtyQuotaAdjustProvenance{OrderRef: "R28_P101_ORDER", FundingSource: source},
			)
			require.NoError(t, err)

			firstOffsetIdx := -1
			firstOperatingIdx := -1
			for i, ev := range lockOrder {
				if ev == "offset" && firstOffsetIdx == -1 {
					firstOffsetIdx = i
				}
				if ev == "wallet:"+model.AdtySiteWalletOperating && firstOperatingIdx == -1 {
					firstOperatingIdx = i
				}
			}
			require.NotEqual(t, -1, firstOffsetIdx, "expected offset lock query, got %v", lockOrder)
			require.NotEqual(t, -1, firstOperatingIdx, "expected operating wallet lock query, got %v", lockOrder)
			assert.Less(t, firstOperatingIdx, firstOffsetIdx, "operating wallet must be pre-locked before adty_commission_offsets: %v", lockOrder)
		})
	}
}

func TestModeFR28_P1_02_ZeroDepositTierDowngradeTracksCycleUsedAndPreservesAccum(t *testing.T) {
	db := setupRound2MarginTierTestDB(t)
	now := time.Now().Unix()
	oneUSD := common.QuotaPerUnitDecimal().IntPart()

	owner := model.User{Id: 8811, Username: "r28_p102_owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	cust := model.User{Id: 8812, Username: "r28_p102_cust", SiteId: 882, Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	for _, u := range []model.User{owner, cust} {
		require.NoError(t, db.Create(&u).Error)
	}
	cfStar := decimal.RequireFromString("0.8")
	site := model.AdtySite{
		Id: 882, OwnerUserId: owner.Id, Subdomain: "r28-p102", RootDomain: "adtyai-fz.top",
		Status: model.AdtySiteStatusActive, TierCode: "starlight", TierMode: AdtySiteTierModeAuto,
		TierCostFactor: &cfStar, CreatedAt: now - 3600,
	}
	require.NoError(t, db.Create(&site).Error)
	require.NoError(t, ensureAdtySiteWalletsTx(db, site.Id))
	require.NoError(t, db.Create(&model.PaymentOrder{
		TradeNo: "R28_P102_PRIN", UserId: cust.Id, SiteId: site.Id,
		Provider: model.PaymentProviderAdtyBEpusdt, Business: model.AdtyBusinessWalletTopup,
		Status: common.TopUpStatusSuccess, FaceUSD: decimal.NewFromInt(3500), CreditQuota: 3500 * oneUSD,
	}).Error)

	// Site already degraded to diamond ($0) in Cycle #1 with CycleUsedUSD=255 and FrozenUSD=15 (from prior starlight $300 cycle).
	cfDia := decimal.RequireFromString("0.9")
	require.NoError(t, db.Model(&model.AdtySite{}).Where("id = ?", site.Id).Updates(map[string]any{
		"tier_code": "diamond", "tier_cost_factor": cfDia,
	}).Error)
	require.NoError(t, db.Model(&model.AdtySiteWallet{}).
		Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletMargin).
		Updates(map[string]any{
			"balance":                        decimal.NewFromInt(295),
			"frozen_usd":                     decimal.NewFromInt(15),
			"required_balance":               decimal.Zero,
			"cycle_tier_usd":                 decimal.Zero,
			"cycle_number":                   int64(1),
			"cycle_used_usd":                 decimal.NewFromInt(255),
			"cycle_carry_frozen_usd":         decimal.NewFromInt(15),
			"cycle_external_topup_accum_usd": decimal.NewFromInt(20),
		}).Error)
	require.NoError(t, db.Model(&model.AdtySiteWallet{}).
		Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletEarnings).
		Update("balance", decimal.NewFromInt(100)).Error)

	// 1. Settling existing $15 F_cycle freeze while at diamond ($0) MUST still record +$15 in CycleUsedUSD (= $270).
	err := db.Transaction(func(tx *gorm.DB) error {
		_, err := applyAdtySiteWalletChangeTx(tx, site.Id, model.AdtySiteWalletMargin, decimal.NewFromInt(-15), AdtySiteWalletChange{
			Type:           "gift_spend",
			RefType:        "topup",
			RefID:          "R28_GIFT_ORDER_B",
			IdempotencyKey: "r28-p102-gift-spend-15",
			HoldDelta:      decimal.NewFromInt(-15),
		})
		return err
	})
	require.NoError(t, err)

	var w model.AdtySiteWallet
	require.NoError(t, db.Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletMargin).First(&w).Error)
	assert.True(t, w.Balance.Equal(decimal.NewFromInt(280)), "got balance=%s", w.Balance)
	assert.True(t, w.CycleUsedUSD.Equal(decimal.NewFromInt(270)), "settling F_cycle freeze at 0-tier must increment cycle_used_usd to 270, got %s", w.CycleUsedUSD)

	// 2. Partial qualified top-up of $5 while still below $300 (remains in diamond) MUST preserve and add to cycle_external_topup_accum_usd ($20 + $5 = $25).
	require.NoError(t, TransferAdtyEarningToMargin(site.Id, owner.Id, decimal.NewFromInt(5), "r28-p102-step1-5"))
	require.NoError(t, db.Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletMargin).First(&w).Error)
	assert.Equal(t, int64(1), w.CycleNumber)
	assert.True(t, w.CycleExternalTopupAccumUSD.Equal(decimal.NewFromInt(25)), "0-tier partial topup must accumulate to 25, got %s", w.CycleExternalTopupAccumUSD)

	// 3. Another $15 qualified top-up brings balance to $300 -> auto-upgrades to starlight ($300) AND cumulative $25+$15=$40 >= $30 (0.1*300) opens Cycle #2!
	require.NoError(t, TransferAdtyEarningToMargin(site.Id, owner.Id, decimal.NewFromInt(15), "r28-p102-step2-15"))
	require.NoError(t, db.Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletMargin).First(&w).Error)
	assert.Equal(t, int64(2), w.CycleNumber, "cumulative $40 >= $30 must open cycle #2")
	assert.True(t, w.CycleTierUSD.Equal(decimal.NewFromInt(300)))
	assert.True(t, w.CycleUsedUSD.IsZero())
}

func TestModeFR28_P1_03_TeamBEpusdtWritebackRaceRecoversDetectedPaymentAndRecordsOrphan(t *testing.T) {
	db := setupRound2MarginTierTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.AdtyTeam{}, &model.AdtyTeamMember{}, &model.PaymentOrphanEvent{}, &model.AdtyOrderPaymentEvent{}))

	leader := model.User{Id: 8821, Username: "r28_team_leader", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&leader).Error)
	team := model.AdtyTeam{Id: 883, Name: "R28Team", SiteId: 0, LeaderUserId: leader.Id, Status: model.AdtyTeamStatusActive, Discount: decimal.NewFromInt(1)}
	require.NoError(t, db.Create(&team).Error)

	var srvURL string
	mode := "paid"
	var cancelCalled atomic.Bool
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/order/create-transaction":
			// Simulate concurrent order cancellation after Tx1 released its lock and while create-transaction was in flight.
			_ = db.Session(&gorm.Session{NewDB: true}).Model(&model.PaymentOrder{}).
				Where("trade_no = ?", mode).Update("status", model.TopUpStatusCanceled).Error
			_, _ = w.Write([]byte(`{"status_code":200,"message":"success","data":{"trade_id":"GW_TEAM_R28","order_id":"` + mode + `","amount":20,"actual_amount":20.01,"token":"TTeamAddrR28","expiration_time":1200,"payment_url":"` + srvURL + `/pay/GW_TEAM_R28","fiat":"USD","trade_type":"usdt.trc20"}}`))
		case "/api/v1/order/cancel-transaction":
			cancelCalled.Store(true)
			if mode == "TM_R28_PAID" {
				_, _ = w.Write([]byte(`{"status_code":400,"message":"status does not allow"}`))
				return
			}
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte(`bad gateway`))
		case "/api/v1/pay/info":
			if strings.HasPrefix(mode, "TM_R28_") {
				status := 1
				if cancelCalled.Load() {
					if mode == "TM_R28_UNCERTAIN" {
						w.WriteHeader(http.StatusBadGateway)
						return
					}
					status = 2
				}
				_, _ = w.Write([]byte(`{"status_code":200,"data":{"trade_id":"GW_TEAM_R28","order_id":"` + mode + `","money":20,"actual_amount":20.01,"fiat":"USD","token":"TTeamAddrR28","trade_type":"usdt.trc20","status":` + string(rune('0'+status)) + `}}`))
				return
			}
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	oldClient := bepusdtHTTPClient
	bepusdtHTTPClient = func() *http.Client { return srv.Client() }
	t.Cleanup(func() {
		bepusdtHTTPClient = oldClient
	})
	t.Cleanup(setting.SetBEpusdtAllowPrivateURLForTest(true))
	setServiceTestBEpusdt(t, true, srv.URL, "r28-bep-secret", []string{"usdt.trc20"})

	now := time.Now().Unix()
	oneUSD := common.QuotaPerUnitDecimal().IntPart()

	// Case 1: Order becomes canceled concurrently right before Tx2 writeback, and remote cancel detects status=2 paid!
	mode = "TM_R28_PAID"
	cancelCalled.Store(false)
	ordPaid := model.PaymentOrder{
		TradeNo: "TM_R28_PAID", UserId: leader.Id, TeamId: team.Id, SiteId: 0,
		Provider: model.PaymentProviderAdtyBEpusdt, Method: "usdt.trc20",
		Business: model.AdtyBusinessTeamTopup, PaymentScene: model.AdtyBusinessTeamTopup,
		FaceUSD: decimal.NewFromInt(20), CreditQuota: 20 * oneUSD,
		PayAmount: decimal.NewFromInt(20), PayCurrency: "USDT", TopupGroupRatio: decimal.NewFromInt(1),
		Status: common.TopUpStatusPending, CheckoutStage: "local",
		CreatedAt: now - 10, ExpireAt: now + 900,
	}
	require.NoError(t, db.Create(&ordPaid).Error)

	_, err := ResumeAdtyTeamTopupPayment(leader.Id, team.Id, "TM_R28_PAID", "127.0.0.1", "pc")
	require.NoError(t, err, "detected payment on discarded BEpusdt checkout must recover order")
	var reloadedPaid model.PaymentOrder
	require.NoError(t, db.Where("trade_no = ?", "TM_R28_PAID").First(&reloadedPaid).Error)
	assert.Equal(t, common.TopUpStatusSuccess, reloadedPaid.Status, "team order must be recovered to success")

	// Case 2: Order becomes canceled concurrently right before Tx2 writeback, and remote cancel fails with 502!
	mode = "TM_R28_UNCERTAIN"
	cancelCalled.Store(false)
	ordUncertain := model.PaymentOrder{
		TradeNo: "TM_R28_UNCERTAIN", UserId: leader.Id, TeamId: team.Id, SiteId: 0,
		Provider: model.PaymentProviderAdtyBEpusdt, Method: "usdt.trc20",
		Business: model.AdtyBusinessTeamTopup, PaymentScene: model.AdtyBusinessTeamTopup,
		FaceUSD: decimal.NewFromInt(20), CreditQuota: 20 * oneUSD,
		PayAmount: decimal.NewFromInt(20), PayCurrency: "USDT", TopupGroupRatio: decimal.NewFromInt(1),
		Status: common.TopUpStatusPending, CheckoutStage: "local",
		CreatedAt: now - 10, ExpireAt: now + 900,
	}
	require.NoError(t, db.Create(&ordUncertain).Error)

	_, err = ResumeAdtyTeamTopupPayment(leader.Id, team.Id, "TM_R28_UNCERTAIN", "127.0.0.1", "pc")
	require.Error(t, err)
	var orphan model.PaymentOrphanEvent
	require.NoError(t, db.Where("event_id = ?", "bepusdt-writeback-uncertain:TM_R28_UNCERTAIN").First(&orphan).Error,
		"unconfirmed cancel on discarded BEpusdt team checkout must record writeback-uncertain orphan")
	assert.Equal(t, "channel_deleted_unknown", orphan.EventType)
	assert.Equal(t, model.PaymentOrphanStatusPendingReview, orphan.Status)
}

func TestModeFR28_P1_04_RestrictedFundWriteBlocksCustomerRiskConvertAndReferralNegativeClawback(t *testing.T) {
	db := setupRound2MarginTierTestDB(t)
	require.NoError(t, db.AutoMigrate(
		&model.AdtySiteEarningDaily{},
		&model.AdtySiteEarningEvent{},
		&model.AdtySiteEarningLine{},
		&model.ReferralAffiliate{},
		&model.ReferralBinding{},
		&model.ReferralCommission{},
		&model.ReferralCommissionLedger{},
		&model.AdtyOperatingPrincipalEvent{},
	))
	now := time.Now().Unix()
	oneUSD := common.QuotaPerUnitDecimal().IntPart()

	root := model.User{Id: 8831, Username: "r28_p104_root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	owner := model.User{Id: 8832, Username: "r28_p104_owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	cust := model.User{Id: 8833, Username: "r28_p104_cust", SiteId: 884, Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	inviter := model.User{Id: 8834, Username: "r28_p104_inviter", SiteId: 0, Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	invitee := model.User{Id: 8835, Username: "r28_p104_invitee", SiteId: 0, Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	for _, u := range []model.User{root, owner, cust, inviter, invitee} {
		require.NoError(t, db.Create(&u).Error)
	}

	cf := decimal.RequireFromString("0.8")
	site := model.AdtySite{
		Id: 884, OwnerUserId: owner.Id, Subdomain: "r28-p104", RootDomain: "adtyai-fz.top",
		Status: model.AdtySiteStatusClosed, ClosedAt: now - 600, TierCode: "diamond", TierMode: AdtySiteTierModeManual,
		TierCostFactor: &cf, CreatedAt: now - 7200,
	}
	require.NoError(t, db.Create(&site).Error)
	require.NoError(t, ensureAdtySiteWalletsTx(db, site.Id))
	require.NoError(t, db.Model(&model.AdtySiteWallet{}).
		Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletMargin).
		Update("balance", decimal.NewFromInt(30)).Error)
	require.NoError(t, db.Create(&model.AdtySiteCustomer{
		SiteId: site.Id, UserId: cust.Id, RiskFlag: "partner_overlap", ArchivedAt: now - 600,
	}).Error)
	require.NoError(t, db.Create(&model.AdtyCommissionOffset{
		Scope:              model.AdtyCommissionOffsetScopeSiteEarning,
		OwnerKey:           "site:884",
		PendingNegativeUSD: decimal.NewFromInt(10),
		TotalNegativeUSD:   decimal.NewFromInt(10),
	}).Error)
	require.NoError(t, db.Create(&model.AdtyAnomalyDisposition{
		Kind: AdtyAnomalyBalanceLedgerGap, Ref: "site:884:close-negative", SiteId: site.Id,
		Status: "reviewing", Difference: "10",
	}).Error)
	require.NoError(t, db.Create(&model.AdtySiteEarningDaily{
		SiteId: site.Id, SiteOwnerUserId: owner.Id, UserId: cust.Id,
		Day: "2026-12-18", Kind: model.AdtySiteEarningSkipped, Status: model.AdtySiteEarningPending,
		Quota: 10 * oneUSD, Revenue: decimal.NewFromInt(20), Platform: decimal.NewFromInt(10), Earning: decimal.NewFromInt(10),
	}).Error)

	// 1. While reviewing anomaly exists on site 884, convertSkipped=true MUST fail with ErrAdtyFundWriteRestricted even on pure offset netting!
	_, err := ReviewAdtySiteCustomerWithAuditForActor(cust.Id, root.Id, common.RoleRootUser, false, true)
	require.ErrorIs(t, err, model.ErrAdtyFundWriteRestricted)

	// Switch close-negative to open (no longer reviewing): convertSkipped=true wipes the $10 PendingNegativeUSD AND resolves close-negative anomaly!
	require.NoError(t, db.Model(&model.AdtyAnomalyDisposition{}).
		Where("ref = ?", "site:884:close-negative").Update("status", "open").Error)
	_, err = ReviewAdtySiteCustomerWithAuditForActor(cust.Id, root.Id, common.RoleRootUser, false, true)
	require.NoError(t, err)
	var anom model.AdtyAnomalyDisposition
	require.NoError(t, db.Where("ref = ?", "site:884:close-negative").First(&anom).Error)
	assert.Equal(t, "resolved", anom.Status, "closed site positive skipped conversion wiping debt must resolve close-negative anomaly")

	// 2. Main referral negative refund clawback must defer under reviewing account anomaly on inviter.
	adty_setting.GetReferralSetting().Enabled = true
	aff := model.ReferralAffiliate{
		UserId: inviter.Id, SiteId: 0, InviteCode: "R28INV", Status: model.ReferralAffiliateStatusApproved,
		SettlementEnabled: true, WithdrawalEnabled: true,
	}
	require.NoError(t, db.Create(&aff).Error)
	require.NoError(t, db.Create(&model.AdtyAccount{
		Domain: model.AdtyAccountDomainMainReferral, SiteId: 0, OwnerId: int64(aff.Id), Kind: model.AdtyAccountKindCommission, UserId: inviter.Id,
		PendingUSD: decimal.NewFromInt(10),
	}).Error)
	require.NoError(t, db.Create(&model.ReferralBinding{
		AffiliateId: aff.Id, InviterUserId: inviter.Id, InviteeUserId: invitee.Id, SiteId: 0, CreatedAt: now - 3600,
	}).Error)
	gross := decimal.NewFromInt(10)
	comm := model.ReferralCommission{
		AffiliateId: aff.Id, AffiliateUserId: inviter.Id, InviteeUserId: invitee.Id, SiteId: 0,
		ProgramKind: model.ReferralProgramMain, SourceType: model.ReferralSourceConsume,
		SourceTradeNo: "consume:2026-12-18T10:u8835:seed", OrderType: "consume", HourSlot: "2026-12-18T10",
		BaseAmount: decimal.NewFromInt(100), SettlementCurrency: "USD", SettlementFxRate: decimal.NewFromInt(1),
		SettlementBaseAmount: decimal.NewFromInt(100), Rate: decimal.NewFromInt(10),
		CommissionAmount: decimal.NewFromInt(10), RefundableCommissionUSD: &gross,
		Status: model.ReferralCommissionStatusPending, SettleAt: now + 86400,
	}
	require.NoError(t, db.Create(&comm).Error)
	require.NoError(t, db.Create(&model.AdtyOperatingPrincipalEvent{
		EventType: model.AdtyPrincipalEventTypeConsume, Direction: "spend",
		SiteId: 0, UserId: invitee.Id, OperationKey: "op-r28-spend-1",
		Quota: 100 * oneUSD, AmountUSD: decimal.NewFromInt(100),
		Settled: true, HourSlot: "2026-12-18T10",
		Metadata:  `{"trade":"consume:2026-12-18T10:u8835:seed","gross":"10","quota":50000000}`,
		CreatedAt: now - 3500,
	}).Error)
	refundEv := model.AdtyOperatingPrincipalEvent{
		EventType: model.AdtyPrincipalEventTypeConsume, Direction: "refund",
		SiteId: 0, UserId: invitee.Id, OperationKey: "op-r28-refund-1",
		Quota: -50 * oneUSD, AmountUSD: decimal.NewFromInt(-50),
		Settled: false, Metadata: `{"sources":{"op-r28-spend-1":25000000}}`,
		CreatedAt: now - 3400,
	}
	require.NoError(t, db.Create(&refundEv).Error)
	require.NoError(t, db.Create(&model.AdtyAnomalyDisposition{
		Kind: "batch_register", Ref: "acct:8834:review", AccountId: inviter.Id,
		Status: "reviewing", Difference: "0",
	}).Error)

	_, settleErr := settleMainReferralConsumeHourTx("2026-12-18T11", now, now)
	require.ErrorIs(t, settleErr, model.ErrAdtyFundWriteRestricted)

	var reloadedRefund model.AdtyOperatingPrincipalEvent
	require.NoError(t, db.First(&reloadedRefund, refundEv.Id).Error)
	assert.False(t, reloadedRefund.Settled, "refund event must remain unsettled while inviter is under reviewing restriction")
	var reloadedComm model.ReferralCommission
	require.NoError(t, db.First(&reloadedComm, comm.Id).Error)
	assert.True(t, reloadedComm.CommissionAmount.Equal(decimal.NewFromInt(10)), "commission row must stay untouched during reviewing")
}
