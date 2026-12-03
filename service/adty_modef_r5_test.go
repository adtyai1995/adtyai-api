package service

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

func openModeFR5TestDB(t *testing.T) *gorm.DB {
	t.Helper()
	return setupB2ServiceTestDB(t,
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
		&model.PaymentOrder{},
		&model.ReferralAffiliate{},
		&model.ReferralBinding{},
		&model.ReferralCommission{},
		&model.AdtyWithdrawal{},
		&model.AdtyAnomalyDisposition{},
		&model.AdtyCommissionOffset{},
	)
}

func TestModeF_R5_P1_02_PartiallySettledForfeitAlignsClawedUSD(t *testing.T) {
	db := openModeFR5TestDB(t)
	now := time.Now().Unix()

	site := &model.AdtySite{Id: 9501, Status: model.AdtySiteStatusActive, OwnerUserId: 95001}
	owner := &model.User{Id: 95001, Username: "owner_r5", Password: "x", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	inviter := &model.User{Id: 95002, Username: "inviter_r5", Password: "x", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, SiteId: site.Id}
	invitee := &model.User{Id: 95003, Username: "invitee_r5", Password: "x", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, SiteId: site.Id}
	for _, rec := range []any{site, owner, inviter, invitee} {
		if err := db.Create(rec).Error; err != nil {
			t.Fatalf("seed %T: %v", rec, err)
		}
	}
	for _, w := range []*model.AdtySiteWallet{
		{Domain: model.AdtyAccountDomainSiteOwner, SiteId: site.Id, Kind: model.AdtySiteWalletEarnings, Balance: decimal.NewFromInt(100), FrozenUSD: decimal.RequireFromString("6.2")},
		{Domain: model.AdtyAccountDomainSiteOwner, SiteId: site.Id, Kind: model.AdtySiteWalletMargin, Balance: decimal.Zero, FrozenUSD: decimal.Zero},
	} {
		if err := db.Create(w).Error; err != nil {
			t.Fatalf("seed wallet %s: %v", w.Kind, err)
		}
	}

	// Subcase A: $10 top-up site_invite commission -> $3 withdrawn, 40% prior refund ($2.8 hold released, $1.2 withdrawn recovery).
	tradeA := "TRADE-R5-P1-02-A"
	commA := &model.ReferralCommission{
		ProgramKind:      model.ReferralProgramSiteInvite,
		SiteId:           site.Id,
		AffiliateUserId:  inviter.Id,
		InviteeUserId:    invitee.Id,
		SourceType:       model.ReferralSourceTopup,
		SourceTradeNo:    tradeA,
		Rate:             decimal.RequireFromString("0.1"),
		CommissionAmount: decimal.NewFromInt(10),
		CoveredUSD:       decimal.NewFromInt(10),
		EarningsHoldUSD:  decimal.RequireFromString("4.2"),
		WithdrawnUSD:     decimal.NewFromInt(3),
		ClawedUSD:        decimal.NewFromInt(4),
		RecoveredUSD:     decimal.RequireFromString("2.8"),
		RecoveryUSD:      decimal.RequireFromString("1.2"),
		Status:           model.AdtySiteCommissionAvailable,
		AvailableAt:      now - 3600,
		CreatedAt:        now - 7200,
	}
	if err := db.Create(commA).Error; err != nil {
		t.Fatalf("create commA: %v", err)
	}
	priorRec := model.FromAdtyCommissionRecovery(model.AdtyCommissionRecovery{
		SiteId:         site.Id,
		CommissionId:   int64(commA.Id),
		TradeNo:        tradeA,
		AmountUSD:      decimal.RequireFromString("1.2"),
		Kind:           "withdrawn",
		Status:         "open",
		IdempotencyKey: "commission-recovery:" + tradeA + ":4",
	})
	if err := db.Create(&priorRec).Error; err != nil {
		t.Fatalf("create prior recovery: %v", err)
	}

	// Subcase B: $5 commission where converted $3 was already 100% clawed and $2 hold remains.
	commB := &model.ReferralCommission{
		ProgramKind:        model.ReferralProgramSiteInvite,
		SiteId:             site.Id,
		AffiliateUserId:    inviter.Id,
		InviteeUserId:      invitee.Id,
		SourceType:         model.ReferralSourceTopup,
		SourceTradeNo:      "TRADE-R5-P1-02-B",
		Rate:               decimal.RequireFromString("0.1"),
		CommissionAmount:   decimal.NewFromInt(5),
		CoveredUSD:         decimal.NewFromInt(5),
		EarningsHoldUSD:    decimal.NewFromInt(2),
		ConvertedUSD:       decimal.NewFromInt(3),
		ConvertedClawedUSD: decimal.NewFromInt(3),
		ClawedUSD:          decimal.NewFromInt(3),
		Status:             model.AdtySiteCommissionAvailable,
		AvailableAt:        now - 3600,
		CreatedAt:          now - 7200,
	}
	if err := db.Create(commB).Error; err != nil {
		t.Fatalf("create commB: %v", err)
	}

	// Promoter deletes account: forfeit remaining holds and align commission_amount / clawed_usd.
	if err := db.Transaction(func(tx *gorm.DB) error {
		if err := preLockAdtyUserDeleteHook(tx, inviter.Id); err != nil {
			return err
		}
		return forfeitUserAssetsServiceTx(tx, inviter.Id)
	}); err != nil {
		t.Fatalf("forfeitUserAssetsServiceTx: %v", err)
	}

	var gotA, gotB model.ReferralCommission
	if err := db.First(&gotA, commA.Id).Error; err != nil {
		t.Fatalf("reload commA: %v", err)
	}
	if !gotA.CommissionAmount.Equal(decimal.NewFromInt(3)) ||
		!gotA.CoveredUSD.Equal(decimal.NewFromInt(3)) ||
		!gotA.ClawedUSD.Equal(decimal.RequireFromString("1.2")) ||
		gotA.Status != model.AdtySiteCommissionAvailable {
		t.Fatalf("commA after delete mismatch: amount=%s covered=%s clawed=%s status=%s",
			gotA.CommissionAmount, gotA.CoveredUSD, gotA.ClawedUSD, gotA.Status)
	}

	if err := db.First(&gotB, commB.Id).Error; err != nil {
		t.Fatalf("reload commB: %v", err)
	}
	if !gotB.CommissionAmount.Equal(decimal.NewFromInt(3)) ||
		!gotB.ClawedUSD.Equal(decimal.NewFromInt(3)) ||
		gotB.Status != model.AdtySiteCommissionClawedBack {
		t.Fatalf("commB after delete mismatch: amount=%s clawed=%s status=%s",
			gotB.CommissionAmount, gotB.ClawedUSD, gotB.Status)
	}

	// Subsequent remaining 60% external reversal (100% cumulative) MUST recover the remaining $1.80.
	faceQuota := int64(100) * int64(common.QuotaPerUnit)
	ext := &model.PaymentOrder{
		TradeNo:     tradeA,
		SiteId:      site.Id,
		UserId:      invitee.Id,
		FaceUSD:     decimal.NewFromInt(100),
		CreditQuota: faceQuota,
		RefundQuota: faceQuota,
	}
	if err := db.Transaction(func(tx *gorm.DB) error {
		return adtySiteInviteCommissionAfterRefundTx(tx, ext)
	}); err != nil {
		t.Fatalf("adtySiteInviteCommissionAfterRefundTx: %v", err)
	}

	if err := db.First(&gotA, commA.Id).Error; err != nil {
		t.Fatalf("reload commA after 100%% refund: %v", err)
	}
	if gotA.Status != model.AdtySiteCommissionClawedBack ||
		!gotA.ClawedUSD.Equal(decimal.NewFromInt(3)) ||
		!gotA.RecoveryUSD.Equal(decimal.NewFromInt(3)) {
		t.Fatalf("commA after 100%% refund mismatch: status=%s clawed=%s recovery=%s",
			gotA.Status, gotA.ClawedUSD, gotA.RecoveryUSD)
	}
	withdrawnLive, err := model.SiteInviteCommissionWithdrawnLive(db, int64(commA.Id), gotA.WithdrawnUSD)
	if err != nil {
		t.Fatalf("SiteInviteCommissionWithdrawnLive: %v", err)
	}
	if !withdrawnLive.IsZero() {
		t.Fatalf("expected 0 remaining unrecovered withdrawn amount, got %s", withdrawnLive)
	}
}

func TestModeF_R5_P2_02_VoidSiteInviteSkippedOnRefundAndPreview(t *testing.T) {
	db := openModeFR5TestDB(t)
	now := time.Now().Unix()

	tradeNo := "TRADE-R5-P2-02-VOID"
	comm := &model.ReferralCommission{
		ProgramKind:      model.ReferralProgramSiteInvite,
		SiteId:           9502,
		AffiliateUserId:  95101,
		InviteeUserId:    95102,
		SourceType:       model.ReferralSourceTopup,
		SourceTradeNo:    tradeNo,
		Rate:             decimal.RequireFromString("0.1"),
		CommissionAmount: decimal.NewFromInt(10),
		CoveredUSD:       decimal.Zero,
		EarningsHoldUSD:  decimal.Zero,
		MarginHoldUSD:    decimal.Zero,
		ClawedUSD:        decimal.Zero,
		Status:           model.ReferralCommissionStatusVoid,
		CreatedAt:        now - 3600,
	}
	if err := db.Create(comm).Error; err != nil {
		t.Fatalf("create void comm: %v", err)
	}

	faceQuota := int64(100) * int64(common.QuotaPerUnit)
	preview, err := model.LoadSiteInviteCommissionRefundPreview(db, tradeNo, faceQuota, faceQuota)
	if err != nil {
		t.Fatalf("LoadSiteInviteCommissionRefundPreview: %v", err)
	}
	if preview == nil {
		t.Fatalf("expected non-nil preview for voided subsite commission")
	}
	if preview.RecordedStatus != model.ReferralCommissionStatusVoid {
		t.Fatalf("expected recorded_status=void, got %q", preview.RecordedStatus)
	}
	if len(preview.States) != 0 {
		t.Fatalf("expected empty live states for voided commission, got %+v", preview.States)
	}
	if preview.ExpectedPendingCoverageCancelUSD != "0" || preview.ExpectedClawbackUSD != "0" {
		t.Fatalf("expected zero clawback/cancel preview for voided commission, got cancel=%s claw=%s",
			preview.ExpectedPendingCoverageCancelUSD, preview.ExpectedClawbackUSD)
	}

	ext := &model.PaymentOrder{
		TradeNo:     tradeNo,
		SiteId:      9502,
		UserId:      95102,
		FaceUSD:     decimal.NewFromInt(100),
		CreditQuota: faceQuota,
		RefundQuota: faceQuota,
	}
	if err := db.Transaction(func(tx *gorm.DB) error {
		return adtySiteInviteCommissionAfterRefundTx(tx, ext)
	}); err != nil {
		t.Fatalf("adtySiteInviteCommissionAfterRefundTx: %v", err)
	}

	var got model.ReferralCommission
	if err := db.First(&got, comm.Id).Error; err != nil {
		t.Fatalf("reload void comm: %v", err)
	}
	if got.Status != model.ReferralCommissionStatusVoid || !got.ClawedUSD.IsZero() || len(got.CoverageCancellations) != 0 {
		t.Fatalf("void commission must remain untouched on refund: status=%s clawed=%s cancels=%d",
			got.Status, got.ClawedUSD, len(got.CoverageCancellations))
	}
}
