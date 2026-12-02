package service

import (
	"fmt"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/shopspring/decimal"
)

func TestModeF_R2_P2_04_DeferredPartnerReconcileResumesSiteInviteCoverage(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.Option{},
		&model.User{},
		&model.AdtySite{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.ReferralCommission{},
		&model.AdtyCommissionOffset{},
		&model.AdtySiteEarningEvent{},
		&model.BillingOperation{},
		&model.AdtyGiftFulfillment{},
	)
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
		t.Fatalf("set freeze days: %v", err)
	}
	t.Cleanup(func() {
		_ = model.ApplyOptionValues(map[string]string{
			"adty_reseller_setting.partner_referral_freeze_days": fmt.Sprint(oldReseller.PartnerReferralFreezeDays),
		})
	})

	refOwner := &model.User{Id: 97001, Username: "ref_p204", Password: "x", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	childOwner := &model.User{Id: 97002, Username: "child_p204", Password: "x", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	for _, u := range []*model.User{refOwner, childOwner} {
		if err := db.Create(u).Error; err != nil {
			t.Fatalf("create user: %v", err)
		}
	}
	rate10 := decimal.NewFromInt(10)
	refSite := &model.AdtySite{
		Id: 97101, OwnerUserId: refOwner.Id, Subdomain: "refp204", RootDomain: "adtyai-fz.top", Status: model.AdtySiteStatusActive,
	}
	childSite := &model.AdtySite{
		Id: 97102, OwnerUserId: childOwner.Id, Subdomain: "childp204", RootDomain: "adtyai-fz.top", Status: model.AdtySiteStatusActive,
		ReferrerSiteId: refSite.Id, ReferrerRate: &rate10, ReferrerBoundAt: now - 7200,
	}
	for _, s := range []*model.AdtySite{refSite, childSite} {
		if err := db.Create(s).Error; err != nil {
			t.Fatalf("create site: %v", err)
		}
	}
	for _, w := range []*model.AdtySiteWallet{
		{Domain: model.AdtyAccountDomainSiteOwner, SiteId: refSite.Id, Kind: model.AdtySiteWalletEarnings, Balance: decimal.Zero},
		{Domain: model.AdtyAccountDomainSiteOwner, SiteId: refSite.Id, Kind: model.AdtySiteWalletMargin, Balance: decimal.Zero},
	} {
		if err := db.Create(w).Error; err != nil {
			t.Fatalf("create wallet: %v", err)
		}
	}

	// Child has an already-projected earning event whose partner commission was previously deferred (no site_partner row yet).
	if err := db.Create(&model.AdtySiteEarningEvent{
		OperationKey:    "p204-ev-1",
		SiteId:          childSite.Id,
		SiteOwnerUserId: childOwner.Id,
		UserId:          97099,
		Quota:           50000000, // $100 retail @ markup=1.0, cost_factor=1.0 => $100 supply => $10 partner commission at 10%
		Markup:          1.0,
		CostFactor:      1.0,
		Day:             "2026-12-03",
		Projected:       true,
		HourSlot:        "2026-12-03T01",
		SettledAt:       now - 1800,
		CreatedAt:       now - 1800,
	}).Error; err != nil {
		t.Fatalf("create earning event: %v", err)
	}
	// Referrer site has an unfunded pending_coverage site_invite commission ($5) waiting for earnings.
	pendingInvite := &model.ReferralCommission{
		Id:               97201,
		ProgramKind:      model.ReferralProgramSiteInvite,
		SiteId:           refSite.Id,
		AffiliateUserId:  97088,
		InviteeUserId:    97089,
		SourceType:       model.ReferralProgramSiteInvite,
		SourceTradeNo:    "sinv:p204:1",
		CommissionAmount: decimal.NewFromInt(5),
		Status:           model.AdtySiteCommissionPendingCoverage,
		ObservationDays:  7,
	}
	if err := db.Create(pendingInvite).Error; err != nil {
		t.Fatalf("create pending invite commission: %v", err)
	}

	settled, err := reconcileAllDeferredPartnerHoursLocked(now)
	if err != nil {
		t.Fatalf("reconcileAllDeferredPartnerHoursLocked: %v", err)
	}
	if settled != 1 {
		t.Fatalf("expected 1 deferred partner slot settled, got %d", settled)
	}
	var gotInvite model.ReferralCommission
	if err := db.First(&gotInvite, pendingInvite.Id).Error; err != nil {
		t.Fatalf("reload invite commission: %v", err)
	}
	if gotInvite.Status != model.AdtySiteCommissionCovered || !gotInvite.CoveredUSD.Equal(decimal.NewFromInt(5)) {
		t.Fatalf("R2-P2-04: expected deferred partner credit to resume site_invite coverage to covered ($5), got status=%s covered=%s",
			gotInvite.Status, gotInvite.CoveredUSD)
	}
}

func TestModeF_R2_P2_05_EditedChineseAnnouncementNeverLeaksStaleEnglish(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.Option{},
		&model.AdtySite{},
		&model.AdtyNotificationPublication{},
		&model.AdtyTranslationHead{},
		&model.AdtyTranslationJob{},
	)
	now := time.Now().Unix()
	oldSrc := "今天全站充值赠送 50%"
	newSrc := "活动已结束，不再赠送"
	oldEn := "50% bonus on all top-ups today"

	row := model.AdtyNotificationPublication{
		Id:            98001,
		Title:         "公告",
		Content:       newSrc,
		ContentFormat: "text",
		PublishedAt:   now,
	}
	objectKey := adtyNotificationTranslationKey(row.Id)
	newHash := adtyTranslationSourceHash(newSrc)
	staleHead := &model.AdtyTranslationHead{
		ObjectKey:  objectKey,
		SiteId:     0,
		Version:    2,
		SourceHash: newHash,
		Source:     newSrc,
		English:    oldEn,
		Status:     model.AdtyTranslationPending,
		Notice:     AdtyTranslationNotReady,
	}
	if err := db.Create(staleHead).Error; err != nil {
		t.Fatalf("seed stale head: %v", err)
	}

	// 1. formatAdtyNotificationItemForViewer must NOT leak stale English while pending or failed.
	for _, st := range []string{model.AdtyTranslationPending, model.AdtyTranslationFailed} {
		if err := db.Model(&model.AdtyTranslationHead{}).Where("object_key = ?", objectKey).Update("status", st).Error; err != nil {
			t.Fatalf("set status=%s: %v", st, err)
		}
		item, err := formatAdtyNotificationItemForViewer(row, nil, nil)
		if err != nil {
			t.Fatalf("formatAdtyNotificationItemForViewer(status=%s): %v", st, err)
		}
		if got, _ := item["english"].(string); got != "" {
			t.Fatalf("R2-P2-05 (status=%s): leaked stale english=%q", st, got)
		}
		if got, _ := item["content_en"].(string); got != "" {
			t.Fatalf("R2-P2-05 (status=%s): leaked stale content_en=%q", st, got)
		}
	}

	// 2. Ready head continues returning English normally.
	if err := db.Model(&model.AdtyTranslationHead{}).Where("object_key = ?", objectKey).Updates(map[string]any{
		"status":  model.AdtyTranslationReady,
		"english": "The promotion has ended.",
	}).Error; err != nil {
		t.Fatalf("set ready: %v", err)
	}
	readyItem, err := formatAdtyNotificationItemForViewer(row, nil, nil)
	if err != nil {
		t.Fatalf("formatAdtyNotificationItemForViewer(ready): %v", err)
	}
	if got, _ := readyItem["content_en"].(string); got != "The promotion has ended." {
		t.Fatalf("expected ready content_en preserved, got %q", got)
	}

	// 3. Verify translateAdtyDynamicInternal clears stale English in DB when source_hash changes.
	editKey := adtyNotificationTranslationKey(98002)
	if err := db.Create(&model.AdtyTranslationHead{
		ObjectKey:  editKey,
		SiteId:     0,
		Version:    1,
		SourceHash: adtyTranslationSourceHash(oldSrc),
		Source:     oldSrc,
		English:    oldEn,
		Status:     model.AdtyTranslationReady,
	}).Error; err != nil {
		t.Fatalf("seed ready head: %v", err)
	}
	_, _ = translateAdtyDynamicInternal(editKey, newSrc, 0, 0, 0)
	var afterEdit model.AdtyTranslationHead
	if err := db.Where("object_key = ?", editKey).First(&afterEdit).Error; err != nil {
		t.Fatalf("reload head after edit: %v", err)
	}
	if afterEdit.English != "" {
		t.Fatalf("R2-P2-05: expected stale English cleared on source change, got %q", afterEdit.English)
	}
}
