package service

import (
	"fmt"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

func openModeFR2P1TestDB(t *testing.T) *gorm.DB {
	t.Helper()
	return setupB2ServiceTestDB(t,
		&model.Option{},
		&model.User{},
		&model.AdtySite{},
		&model.AdtySiteCustomer{},
		&model.AdtyAccount{},
		&model.AdtyAccountLedger{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.ReferralAffiliate{},
		&model.ReferralBinding{},
		&model.ReferralCommission{},
		&model.ReferralAdminAuditLog{},
		&model.AdtySiteReferralAuditLog{},
		&model.AdtyCommissionOffset{},
		&model.AdtySiteEarningEvent{},
		&model.AdtyAnomalyDisposition{},
		&model.AuditLog{},
		&model.AuditIntent{},
	)
}

func TestModeF_R2_P1_03_MainReferralPendingManualReleaseAfterMaturity(t *testing.T) {
	db := openModeFR2P1TestDB(t)
	now := time.Now().Unix()

	affUser := &model.User{
		Id: 92001, Username: "aff_main_p103", Password: "x", Role: common.RoleCommonUser, Status: common.UserStatusEnabled,
	}
	adminUser := &model.User{
		Id: 92002, Username: "root_p103", Password: "x", Role: common.RoleRootUser, Status: common.UserStatusEnabled,
	}
	for _, u := range []*model.User{affUser, adminUser} {
		if err := db.Create(u).Error; err != nil {
			t.Fatalf("create user %d: %v", u.Id, err)
		}
	}
	aff := &model.ReferralAffiliate{
		Id: 92101, SiteId: 0, UserId: affUser.Id, InviteCode: "REFP103",
		Status: model.ReferralAffiliateStatusApproved, SettlementEnabled: false, WithdrawalEnabled: true,
	}
	if err := db.Create(aff).Error; err != nil {
		t.Fatalf("create affiliate: %v", err)
	}
	acc := &model.AdtyAccount{
		Domain:     model.AdtyAccountDomainMainReferral,
		SiteId:     0,
		OwnerId:    int64(aff.Id),
		Kind:       model.AdtyAccountKindCommission,
		UserId:     affUser.Id,
		Currency:   "USD",
		PendingUSD: decimal.NewFromInt(12),
		Balance:    decimal.Zero,
	}
	if err := db.Create(acc).Error; err != nil {
		t.Fatalf("create account: %v", err)
	}
	comm := &model.ReferralCommission{
		Id:               92201,
		ProgramKind:      model.ReferralProgramMain,
		SiteId:           0,
		AffiliateId:      aff.Id,
		AffiliateUserId:  affUser.Id,
		InviteeUserId:    92099,
		SourceType:       model.ReferralSourceConsume,
		SourceTradeNo:    "consume:p103:h1",
		BaseAmount:       decimal.NewFromInt(120),
		Rate:             decimal.NewFromInt(10),
		CommissionAmount: decimal.NewFromInt(12),
		Status:           model.ReferralCommissionStatusRiskHeld,
		SettleAt:         now + 7*86400,
	}
	if err := db.Create(comm).Error; err != nil {
		t.Fatalf("create commission: %v", err)
	}

	// Step 1: Release risk_held during freeze window -> moves to pending (preserving SettleAt).
	if err := ReleaseMainReferralRiskHeldCommission(comm.Id, adminUser.Id, "approve during freeze", "127.0.0.1", "test"); err != nil {
		t.Fatalf("release risk_held during freeze: %v", err)
	}
	var afterStep1 model.ReferralCommission
	if err := db.First(&afterStep1, comm.Id).Error; err != nil {
		t.Fatalf("reload comm: %v", err)
	}
	if afterStep1.Status != model.ReferralCommissionStatusPending {
		t.Fatalf("expected status=pending, got %s", afterStep1.Status)
	}

	// Step 2: Early manual release of unexpired pending row must be rejected.
	if err := ReleaseMainReferralRiskHeldCommission(comm.Id, adminUser.Id, "too early", "127.0.0.1", "test"); err == nil {
		t.Fatalf("expected early release of unexpired pending commission to fail")
	}

	// Step 3: Mature SettleAt while affiliate still has SettlementEnabled=false.
	if err := db.Model(&model.ReferralCommission{}).Where("id = ?", comm.Id).Update("settle_at", now-3600).Error; err != nil {
		t.Fatalf("mature settle_at: %v", err)
	}
	// Auto batch skips disabled-settlement affiliates.
	zeroSite := 0
	if _, _, err := RunReferralSettlementOnceBatchForSite(now, 100, &zeroSite, nil); err != nil {
		t.Fatalf("auto settlement batch: %v", err)
	}
	var stillPending model.ReferralCommission
	if err := db.First(&stillPending, comm.Id).Error; err != nil {
		t.Fatalf("reload comm: %v", err)
	}
	if stillPending.Status != model.ReferralCommissionStatusPending {
		t.Fatalf("expected auto settlement to skip settlement_enabled=false affiliate, got %s", stillPending.Status)
	}

	// Step 4: Manual release of matured pending row succeeds and moves PendingUSD -> Balance (AvailableAmount).
	if err := ReleaseMainReferralRiskHeldCommission(comm.Id, adminUser.Id, "release matured pending", "127.0.0.1", "test"); err != nil {
		t.Fatalf("R2-P1-03: manual release of matured pending commission failed: %v", err)
	}
	var finalComm model.ReferralCommission
	if err := db.First(&finalComm, comm.Id).Error; err != nil {
		t.Fatalf("reload final comm: %v", err)
	}
	if finalComm.Status != model.ReferralCommissionStatusAvailable {
		t.Fatalf("expected status=available, got %s", finalComm.Status)
	}
	var finalAcc model.AdtyAccount
	if err := db.Where("domain = ? AND owner_id = ?", model.AdtyAccountDomainMainReferral, aff.Id).First(&finalAcc).Error; err != nil {
		t.Fatalf("reload final account: %v", err)
	}
	if !finalAcc.PendingUSD.IsZero() || !finalAcc.Balance.Equal(decimal.NewFromInt(12)) {
		t.Fatalf("expected pending=0 available=12, got pending=%s available=%s", finalAcc.PendingUSD, finalAcc.Balance)
	}
}

func TestModeF_R2_P1_04_VoidCoveredSiteInviteRestoresOffsetDebt(t *testing.T) {
	db := openModeFR2P1TestDB(t)
	now := time.Now().Unix()

	owner := &model.User{
		Id: 93001, Username: "owner_p104", Password: "x", Role: common.RoleCommonUser, Status: common.UserStatusEnabled,
	}
	inviter := &model.User{
		Id: 93002, Username: "inviter_p104", Password: "x", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, SiteId: 93101,
	}
	admin := &model.User{
		Id: 93003, Username: "root_p104", Password: "x", Role: common.RoleRootUser, Status: common.UserStatusEnabled,
	}
	for _, u := range []*model.User{owner, inviter, admin} {
		if err := db.Create(u).Error; err != nil {
			t.Fatalf("create user %d: %v", u.Id, err)
		}
	}

	site := &model.AdtySite{
		Id: 93101, OwnerUserId: owner.Id, Subdomain: "p104closed", RootDomain: "adtyai-fz.top",
		Status: model.AdtySiteStatusClosed, ClosedAt: now - 3600,
	}
	if err := db.Create(site).Error; err != nil {
		t.Fatalf("create site: %v", err)
	}
	for _, w := range []*model.AdtySiteWallet{
		{Domain: model.AdtyAccountDomainSiteOwner, SiteId: site.Id, Kind: model.AdtySiteWalletEarnings, Balance: decimal.NewFromInt(20), FrozenUSD: decimal.NewFromInt(20)},
		{Domain: model.AdtyAccountDomainSiteOwner, SiteId: site.Id, Kind: model.AdtySiteWalletMargin, Balance: decimal.Zero, FrozenUSD: decimal.Zero},
	} {
		if err := db.Create(w).Error; err != nil {
			t.Fatalf("create wallet %s: %v", w.Kind, err)
		}
	}

	// Historical invitee A offset bucket already reduced to pending=0 (total_negative=10) when C2 absorbed $10.
	if err := db.Create(&model.AdtyCommissionOffset{
		Scope:              model.AdtyCommissionOffsetScopeSiteInvite,
		OwnerKey:           fmt.Sprintf("sinv:%d:%d:%d", site.Id, inviter.Id, 93010),
		PendingNegativeUSD: decimal.Zero,
		TotalNegativeUSD:   decimal.NewFromInt(10),
	}).Error; err != nil {
		t.Fatalf("create offset: %v", err)
	}

	// C0: existing available commission ($10) from invitee D.
	c0 := &model.ReferralCommission{
		Id:               93201,
		ProgramKind:      model.ReferralProgramSiteInvite,
		SiteId:           site.Id,
		AffiliateUserId:  inviter.Id,
		InviteeUserId:    93011,
		SourceType:       model.ReferralProgramSiteInvite,
		SourceTradeNo:    "sinv:c0",
		CommissionAmount: decimal.NewFromInt(10),
		CoveredUSD:       decimal.NewFromInt(10),
		EarningsHoldUSD:  decimal.NewFromInt(10),
		Status:           model.AdtySiteCommissionAvailable,
	}
	// C2: covered commission ($20 gross: $10 offset_applied_usd + $10 covered hold) from invitee B.
	c2 := &model.ReferralCommission{
		Id:               93202,
		ProgramKind:      model.ReferralProgramSiteInvite,
		SiteId:           site.Id,
		AffiliateUserId:  inviter.Id,
		InviteeUserId:    93012,
		SourceType:       model.ReferralProgramSiteInvite,
		SourceTradeNo:    "sinv:c2",
		CommissionAmount: decimal.NewFromInt(20),
		ClawedUSD:        decimal.NewFromInt(10),
		OffsetAppliedUSD: decimal.NewFromInt(10),
		CoveredUSD:       decimal.NewFromInt(10),
		EarningsHoldUSD:  decimal.NewFromInt(10),
		Status:           model.AdtySiteCommissionCovered,
		AvailableAt:      now + 7*86400,
	}
	for _, r := range []*model.ReferralCommission{c0, c2} {
		if err := db.Create(r).Error; err != nil {
			t.Fatalf("create commission %d: %v", r.Id, err)
		}
	}

	// Admin voids covered row C2 on closed site:
	// C2's $10 hold returns to earnings, AND C2's $10 OffsetAppliedUSD MUST be restored to pending_negative_usd,
	// which post-commit settleClosedSitesPendingInviteOffsets immediately nets against available row C0!
	if err := VoidClosedSiteInviteCommissionForActor(int64(c2.Id), admin.Id, common.RoleRootUser, false, "void fraud row", "127.0.0.1", "test"); err != nil {
		t.Fatalf("VoidClosedSiteInviteCommissionForActor: %v", err)
	}

	var gotC2, gotC0 model.ReferralCommission
	if err := db.First(&gotC2, c2.Id).Error; err != nil {
		t.Fatalf("reload c2: %v", err)
	}
	if err := db.First(&gotC0, c0.Id).Error; err != nil {
		t.Fatalf("reload c0: %v", err)
	}
	if gotC2.Status != model.AdtySiteCommissionClawedBack || !gotC2.OffsetAppliedUSD.IsZero() {
		t.Fatalf("R2-P1-04: expected C2 clawed_back with offset_applied_usd=0, got status=%s offset=%s", gotC2.Status, gotC2.OffsetAppliedUSD)
	}
	if gotC0.Status != model.AdtySiteCommissionClawedBack || !gotC0.OffsetAppliedUSD.Equal(decimal.NewFromInt(10)) {
		t.Fatalf("R2-P1-04: expected restored $10 debt to claw back C0, got status=%s offset=%s hold=%s",
			gotC0.Status, gotC0.OffsetAppliedUSD, gotC0.EarningsHoldUSD)
	}
	var gotEarn model.AdtySiteWallet
	if err := db.Where("domain = ? AND site_id = ? AND kind = ?", model.AdtyAccountDomainSiteOwner, site.Id, model.AdtySiteWalletEarnings).First(&gotEarn).Error; err != nil {
		t.Fatalf("reload earnings wallet: %v", err)
	}
	if !gotEarn.FrozenUSD.IsZero() {
		t.Fatalf("R2-P1-04: expected all $20 holds released back to owner earnings (frozen=0), got frozen=%s", gotEarn.FrozenUSD)
	}
	// Verify invitee A's TotalNegativeUSD cap was NOT inflated.
	var origOff model.AdtyCommissionOffset
	if err := db.Where("scope = ? AND owner_key = ?", model.AdtyCommissionOffsetScopeSiteInvite, fmt.Sprintf("sinv:%d:%d:%d", site.Id, inviter.Id, 93010)).First(&origOff).Error; err != nil {
		t.Fatalf("reload orig offset: %v", err)
	}
	if !origOff.TotalNegativeUSD.Equal(decimal.NewFromInt(10)) {
		t.Fatalf("expected original invitee TotalNegativeUSD to stay 10, got %s", origOff.TotalNegativeUSD)
	}

	// Part 2: Active-site owner risk void of covered row also restores OffsetAppliedUSD.
	activeSite := &model.AdtySite{
		Id: 93102, OwnerUserId: owner.Id, Subdomain: "p104active", RootDomain: "adtyai-fz.top", Status: model.AdtySiteStatusActive,
	}
	if err := db.Create(activeSite).Error; err != nil {
		t.Fatalf("create active site: %v", err)
	}
	for _, w := range []*model.AdtySiteWallet{
		{Domain: model.AdtyAccountDomainSiteOwner, SiteId: activeSite.Id, Kind: model.AdtySiteWalletEarnings, Balance: decimal.NewFromInt(10), FrozenUSD: decimal.NewFromInt(10)},
		{Domain: model.AdtyAccountDomainSiteOwner, SiteId: activeSite.Id, Kind: model.AdtySiteWalletMargin, Balance: decimal.Zero, FrozenUSD: decimal.Zero},
	} {
		if err := db.Create(w).Error; err != nil {
			t.Fatalf("create active wallet: %v", err)
		}
	}
	if err := db.Create(&model.ReferralBinding{
		SiteId: activeSite.Id, AffiliateId: 93199, InviterUserId: inviter.Id, InviteeUserId: 93013, RiskFlag: "same_device",
	}).Error; err != nil {
		t.Fatalf("create risk binding: %v", err)
	}
	if err := db.Create(&model.ReferralAffiliate{
		Id: 93199, SiteId: activeSite.Id, UserId: inviter.Id, InviteCode: "P104ACT",
		Status: model.AdtySiteAffiliateStatusApproved, SettlementEnabled: false,
	}).Error; err != nil {
		t.Fatalf("create active aff: %v", err)
	}
	cActive := &model.ReferralCommission{
		Id:               93203,
		ProgramKind:      model.ReferralProgramSiteInvite,
		SiteId:           activeSite.Id,
		AffiliateUserId:  inviter.Id,
		InviteeUserId:    93013,
		SourceType:       model.ReferralProgramSiteInvite,
		SourceTradeNo:    "sinv:cactive",
		CommissionAmount: decimal.NewFromInt(15),
		ClawedUSD:        decimal.NewFromInt(5),
		OffsetAppliedUSD: decimal.NewFromInt(5),
		CoveredUSD:       decimal.NewFromInt(10),
		EarningsHoldUSD:  decimal.NewFromInt(10),
		Status:           model.AdtySiteCommissionCovered,
		AvailableAt:      now + 7*86400,
	}
	if err := db.Create(cActive).Error; err != nil {
		t.Fatalf("create active comm: %v", err)
	}
	if err := VoidSiteInviteRiskHeldCommission(activeSite.Id, owner.Id, int64(cActive.Id), "owner risk void", "127.0.0.1", "test"); err != nil {
		t.Fatalf("VoidSiteInviteRiskHeldCommission: %v", err)
	}
	restoredNeg, err := GetAdtySiteInvitePendingNegativeUSD(activeSite.Id, inviter.Id)
	if err != nil {
		t.Fatalf("get pending neg: %v", err)
	}
	if !restoredNeg.Equal(decimal.NewFromInt(5)) {
		t.Fatalf("R2-P1-04: expected restored pending_negative_usd=5 after active risk void, got %s", restoredNeg)
	}
	var gotActive model.ReferralCommission
	if err := db.First(&gotActive, cActive.Id).Error; err != nil {
		t.Fatalf("reload active comm: %v", err)
	}
	if !gotActive.OffsetAppliedUSD.IsZero() {
		t.Fatalf("expected active voided row offset_applied_usd=0, got %s", gotActive.OffsetAppliedUSD)
	}
}

func TestModeF_R2_P1_05_PartnerSameHourCappedNegativeRecoveryConservation(t *testing.T) {
	db := openModeFR2P1TestDB(t)
	now := time.Now().Unix()

	oldReseller := adty_setting.GetResellerSetting()
	common.OptionMapRWMutex.Lock()
	if common.OptionMap == nil {
		common.OptionMap = map[string]string{}
	}
	common.OptionMapRWMutex.Unlock()
	if err := model.ApplyOptionValues(map[string]string{
		"adty_reseller_setting.partner_referral_freeze_days": "0",
	}); err != nil {
		t.Fatalf("set freeze days=0: %v", err)
	}
	t.Cleanup(func() {
		_ = model.ApplyOptionValues(map[string]string{
			"adty_reseller_setting.partner_referral_freeze_days": fmt.Sprint(oldReseller.PartnerReferralFreezeDays),
		})
	})

	refOwner := &model.User{Id: 94001, Username: "ref_owner_p105", Password: "x", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	childOwner := &model.User{Id: 94002, Username: "child_owner_p105", Password: "x", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	for _, u := range []*model.User{refOwner, childOwner} {
		if err := db.Create(u).Error; err != nil {
			t.Fatalf("create user: %v", err)
		}
	}
	rate10 := decimal.NewFromInt(10)
	refSite := &model.AdtySite{
		Id: 94101, OwnerUserId: refOwner.Id, Subdomain: "refp105", RootDomain: "adtyai-fz.top", Status: model.AdtySiteStatusActive,
	}
	childSite := &model.AdtySite{
		Id: 94102, OwnerUserId: childOwner.Id, Subdomain: "childp105", RootDomain: "adtyai-fz.top", Status: model.AdtySiteStatusActive,
		ReferrerSiteId: refSite.Id, ReferrerRate: &rate10, ReferrerBoundAt: now - 7200,
	}
	for _, s := range []*model.AdtySite{refSite, childSite} {
		if err := db.Create(s).Error; err != nil {
			t.Fatalf("create site: %v", err)
		}
	}
	if err := db.Create(&model.AdtySiteWallet{
		Domain: model.AdtyAccountDomainSiteOwner, SiteId: refSite.Id, Kind: model.AdtySiteWalletEarnings, Balance: decimal.Zero,
	}).Error; err != nil {
		t.Fatalf("create referrer wallet: %v", err)
	}

	runBatch := func(slot, batchHash string, supply decimal.Decimal) {
		t.Helper()
		if err := db.Transaction(func(tx *gorm.DB) error {
			var rSite, cSite model.AdtySite
			if err := tx.First(&rSite, refSite.Id).Error; err != nil {
				return err
			}
			if err := tx.First(&cSite, childSite.Id).Error; err != nil {
				return err
			}
			_, err := settleSitePartnerHourTxWithCutoff(tx, &rSite, &cSite, slot, supply, batchHash, now, false)
			return err
		}); err != nil {
			t.Fatalf("settle slot=%s batch=%s supply=%s: %v", slot, batchHash, supply, err)
		}
	}

	// H0: +$30 supply -> +$3 commission.
	runBatch("2026-12-03T01", "b0", decimal.NewFromInt(30))
	// H1 Batch 1: -$50 refund -> capped at -$3 (netCap = $3).
	runBatch("2026-12-03T02", "b1", decimal.NewFromInt(-50))
	// H1 Batch 2: +$30 approved review catch-up -> cumSupply=-20, cumGross=-2 (<= 0!), MUST restore +$1!
	runBatch("2026-12-03T02", "b2", decimal.NewFromInt(30))

	var wAfterB2 model.AdtySiteWallet
	if err := db.Where("domain = ? AND site_id = ? AND kind = ?", model.AdtyAccountDomainSiteOwner, refSite.Id, model.AdtySiteWalletEarnings).First(&wAfterB2).Error; err != nil {
		t.Fatalf("load wallet after B2: %v", err)
	}
	if !wAfterB2.Balance.Equal(decimal.NewFromInt(1)) {
		t.Fatalf("R2-P1-05: after H0(+30) + H1(-50, +30) expected referrer balance=1.00, got %s", wAfterB2.Balance)
	}

	// H1 Batch 3: +$40 more spend -> cumSupply=+20, cumGross=+2 -> total H0+H1 supply=+50 -> balance MUST be $5.00!
	runBatch("2026-12-03T02", "b3", decimal.NewFromInt(40))
	var wAfterB3 model.AdtySiteWallet
	if err := db.Where("domain = ? AND site_id = ? AND kind = ?", model.AdtyAccountDomainSiteOwner, refSite.Id, model.AdtySiteWalletEarnings).First(&wAfterB3).Error; err != nil {
		t.Fatalf("load wallet after B3: %v", err)
	}
	if !wAfterB3.Balance.Equal(decimal.NewFromInt(5)) {
		t.Fatalf("R2-P1-05: after H0(+30) + H1(-50, +30, +40) expected referrer balance=5.00, got %s", wAfterB3.Balance)
	}
}
