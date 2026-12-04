package service

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/glebarez/sqlite"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type capturedPartnerMail struct {
	To      string
	Subject string
	Content string
}

func setupPartnerV2TestDB(t *testing.T) (*gorm.DB, *[]capturedPartnerMail, *sync.Mutex) {
	t.Helper()
	dsn := "file:" + strings.ReplaceAll(t.Name(), "/", "_") + "?mode=memory&cache=shared"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)

	tables := []any{
		&model.Option{},
		&model.SystemTask{},
		&model.User{},
		&model.Log{},
		&model.AuditLog{},
		&model.AuditIntent{},
		&model.PaymentOrder{},
		&model.AdtyBalanceLedger{},
		&model.AdtyFundBatch{},
		&model.AdtyFundAllocation{},
		&model.AdtyUserFingerprint{},
		&model.AdtyAnomalyDisposition{},
		&model.AdtyGiftFulfillment{},
		&model.AdtyTeam{},
		&model.AdtyTeamMember{},
		&model.AdtyTelegramBinding{},
		&model.AdtyOutboxDelivery{},
		&model.BillingOperation{},
		&model.AdtySiteEarningEvent{},
		&model.AdtyNotificationPublication{},
	}
	tables = append(tables, model.ReferralTables()...)
	tables = append(tables, model.AdtySiteTables()...)
	require.NoError(t, db.AutoMigrate(tables...))

	oldDB := model.DB
	oldLogDB := model.LOG_DB
	oldCrypto := common.CryptoSecret
	oldOptionMap := common.OptionMap
	oldRedis := common.RedisEnabled
	oldMemCache := common.MemoryCacheEnabled
	oldEmailVerify := common.EmailVerificationEnabled
	oldSendMail := enqueuePartnerReviewMail

	oldReseller := adty_setting.GetResellerSetting()
	oldReferral := adty_setting.GetReferralSetting()

	var mailMu sync.Mutex
	mails := make([]capturedPartnerMail, 0)
	enqueuePartnerReviewMail = func(_ *gorm.DB, req AdtySystemEmailRequest) error {
		mailMu.Lock()
		mails = append(mails, capturedPartnerMail{To: req.Recipient, Subject: req.Subject, Content: req.Content})
		mailMu.Unlock()
		return nil
	}

	common.RedisEnabled = false
	common.MemoryCacheEnabled = false
	common.OptionMapRWMutex.Lock()
	common.OptionMap = map[string]string{}
	common.OptionMapRWMutex.Unlock()
	common.CryptoSecret = "partner-v2-test-secret-key-32b!"
	common.EmailVerificationEnabled = false
	model.DB = db
	model.LOG_DB = db
	InvalidateAdtySiteCache()

	t.Cleanup(func() {
		restoreOpts := map[string]string{
			"adty_reseller_setting.enabled":                      strconv.FormatBool(oldReseller.Enabled),
			"adty_reseller_setting.partner_referral_freeze_days": strconv.Itoa(oldReseller.PartnerReferralFreezeDays),
			"adty_reseller_setting.self_use_check_enabled":       strconv.FormatBool(oldReseller.SelfUseCheckEnabled),
			"adty_reseller_setting.migration_check_enabled":      strconv.FormatBool(oldReseller.MigrationCheckEnabled),
			"adty_reseller_setting.fingerprint_window_days":      strconv.Itoa(oldReseller.FingerprintWindowDays),
			"adty_referral_setting.enabled":                      strconv.FormatBool(oldReferral.Enabled),
			"adty_referral_setting.freeze_days":                  strconv.Itoa(oldReferral.FreezeDays),
			"adty_referral_setting.default_rate":                 "null",
		}
		if oldReseller.PartnerReferralDefaultRate != nil {
			restoreOpts["adty_reseller_setting.partner_referral_default_rate"] = strconv.FormatFloat(*oldReseller.PartnerReferralDefaultRate, 'f', -1, 64)
		} else {
			restoreOpts["adty_reseller_setting.partner_referral_default_rate"] = "null"
		}
		if oldReferral.DefaultRate != nil {
			restoreOpts["adty_referral_setting.default_rate"] = oldReferral.DefaultRate.Decimal.String()
		}
		if len(oldReseller.RootDomains) > 0 {
			if raw, mErr := common.Marshal(oldReseller.RootDomains); mErr == nil {
				restoreOpts["adty_reseller_setting.root_domains"] = string(raw)
			}
		}
		common.OptionMapRWMutex.Lock()
		if common.OptionMap == nil {
			common.OptionMap = map[string]string{}
		}
		common.OptionMapRWMutex.Unlock()
		_ = model.ApplyOptionValues(restoreOpts)

		enqueuePartnerReviewMail = oldSendMail
		common.EmailVerificationEnabled = oldEmailVerify
		model.DB = oldDB
		model.LOG_DB = oldLogDB
		common.CryptoSecret = oldCrypto
		common.RedisEnabled = oldRedis
		common.MemoryCacheEnabled = oldMemCache
		common.OptionMapRWMutex.Lock()
		common.OptionMap = oldOptionMap
		common.OptionMapRWMutex.Unlock()
		InvalidateAdtySiteCache()
		_ = sqlDB.Close()
	})
	return db, &mails, &mailMu
}

func seedPartnerV2ThreeTiers(t *testing.T) {
	t.Helper()
	cfDiamond := decimal.RequireFromString("0.9")
	cfStar := decimal.RequireFromString("0.8")
	cfKing := decimal.RequireFromString("0.7")
	prDiamond := decimal.RequireFromString("1")
	prStar := decimal.RequireFromString("2")
	prKing := decimal.RequireFromString("3")
	require.NoError(t, SaveAdtySiteTiers([]model.AdtySiteTier{
		{
			Code:                "diamond",
			Name:                "钻石分站",
			MinPrincipalUSD:     decimal.Zero,
			DepositUSD:          decimal.Zero,
			CostFactor:          &cfDiamond,
			PartnerReferralRate: &prDiamond,
			Enabled:             true,
			SortOrder:           1,
		},
		{
			Code:                "starlight",
			Name:                "星耀分站",
			MinPrincipalUSD:     decimal.NewFromInt(3000),
			DepositUSD:          decimal.NewFromInt(300),
			CostFactor:          &cfStar,
			PartnerReferralRate: &prStar,
			Enabled:             true,
			SortOrder:           2,
		},
		{
			Code:                "king",
			Name:                "王者分站",
			MinPrincipalUSD:     decimal.NewFromInt(5000),
			DepositUSD:          decimal.NewFromInt(500),
			CostFactor:          &cfKing,
			PartnerReferralRate: &prKing,
			Enabled:             true,
			SortOrder:           3,
		},
	}))
}

func TestPartnerV2SelfServeLeadValidationRiskAndOneClickApprove(t *testing.T) {
	db, mails, mailMu := setupPartnerV2TestDB(t)
	seedPartnerV2ThreeTiers(t)
	require.NoError(t, model.ApplyOptionValues(map[string]string{
		"adty_reseller_setting.enabled":                 "true",
		"adty_reseller_setting.root_domains":            `["adtyai-fz.top"]`,
		"adty_reseller_setting.fingerprint_window_days": "30",
	}))

	now := time.Now().Unix()
	root := model.User{Id: 1, Username: "v2_root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	ownerA := model.User{
		Id: 101, Username: "v2_owner_a", Email: "ownera@partner-demo.org",
		Role: common.RoleCommonUser, Status: common.UserStatusEnabled,
	}
	require.NoError(t, db.Create(&root).Error)
	require.NoError(t, db.Create(&ownerA).Error)

	codeA := "PTNRV2A001"
	siteA := model.AdtySite{
		OwnerUserId: ownerA.Id, Subdomain: "alpha-v2", RootDomain: "adtyai-fz.top",
		Status: model.AdtySiteStatusActive, PartnerCode: &codeA, ContactInfo: "telegram: @ownera_tg",
		TierCode: "diamond", CreatedAt: now - 3600,
	}
	require.NoError(t, db.Create(&siteA).Error)
	require.NoError(t, db.Create(&model.AdtyUserFingerprint{
		UserId:     ownerA.Id,
		IpHash:     HashReferralRiskValue("203.0.113.50"),
		DeviceHash: HashReferralRiskValue("dev-owner-a"),
		Kind:       "login",
		CreatedAt:  now - 300,
	}).Error)

	// 1. Password strength and uniqueness checks (existing user / email / subdomain).
	for _, tc := range []struct {
		name  string
		input AdtyPartnerLeadInput
	}{
		{
			name: "weak password rejected",
			input: AdtyPartnerLeadInput{
				ContactName: "Weak", ContactChannel: "telegram", ContactValue: "@weak_u",
				OwnerUsername: "new_weak_u", OwnerPassword: "123", OwnerEmail: "weak@demo.org",
			},
		},
		{
			name: "duplicate existing username rejected",
			input: AdtyPartnerLeadInput{
				ContactName: "DupUser", ContactChannel: "telegram", ContactValue: "@dup_u",
				OwnerUsername: "v2_owner_a", OwnerPassword: "StrongPass123!@#", OwnerEmail: "dupuser@demo.org",
			},
		},
		{
			name: "duplicate existing email rejected",
			input: AdtyPartnerLeadInput{
				ContactName: "DupEmail", ContactChannel: "telegram", ContactValue: "@dup_e",
				OwnerUsername: "fresh_user_e", OwnerPassword: "StrongPass123!@#", OwnerEmail: "OWNERa@partner-demo.org",
			},
		},
		{
			name: "duplicate existing subdomain rejected",
			input: AdtyPartnerLeadInput{
				ContactName: "DupSub", ContactChannel: "telegram", ContactValue: "@dup_s",
				OwnerUsername: "fresh_user_s", OwnerPassword: "StrongPass123!@#", OwnerEmail: "dupsub@demo.org",
				DesiredSubdomain: "alpha-v2",
			},
		},
	} {
		_, _, err := SubmitAdtyPartnerLead(tc.input, "198.51.100.1", codeA)
		assert.Error(t, err, tc.name)
	}

	// 2. Main-site email OTP enforcement: wrong code rejected, valid single-use OTP accepted, replay rejected.
	common.OptionMapRWMutex.Lock()
	common.EmailVerificationEnabled = true
	common.OptionMapRWMutex.Unlock()

	plainPass := "NewPartnerPass2026!@#"
	cleanEmail := "clean-owner@demo.org"
	require.NoError(t, common.RegisterVerificationCodeWithKey(
		model.SiteEmailCodeKey(cleanEmail, 0), "654321", common.PartnerApplyEmailPurpose,
	))

	_, _, err := SubmitAdtyPartnerLead(AdtyPartnerLeadInput{
		ContactName: "Clean Owner", ContactChannel: "telegram", ContactValue: "@clean_owner",
		OwnerUsername: "clean_owner", OwnerPassword: plainPass, OwnerEmail: cleanEmail,
		VerificationCode: "000000", DesiredSubdomain: "clean-v2", DesiredSiteName: "Clean Cloud",
	}, "198.51.100.10", codeA)
	require.Error(t, err, "wrong OTP code must be rejected")

	cleanLead, _, err := SubmitAdtyPartnerLead(AdtyPartnerLeadInput{
		ContactName: "Clean Owner", ContactChannel: "telegram", ContactValue: "@clean_owner",
		OwnerUsername: "clean_owner", OwnerPassword: plainPass, OwnerEmail: cleanEmail,
		VerificationCode: "654321", DesiredSubdomain: "clean-v2", DesiredSiteName: "Clean Cloud",
		OwnerDisplayName: "Clean Boss", DeviceHash: "dev-clean-owner",
	}, "198.51.100.10", codeA)
	require.NoError(t, err)
	assert.Empty(t, cleanLead.OwnerPasswordHash, "SubmitAdtyPartnerLead must scrub hash in return value")
	assert.Equal(t, siteA.Id, cleanLead.ReferrerSiteId)

	var dbLead model.AdtyPartnerLead
	require.NoError(t, db.First(&dbLead, cleanLead.Id).Error)
	assert.True(t, strings.HasPrefix(dbLead.OwnerPasswordHash, "$argon2id$"), "password must be stored as Argon2id hash")
	assert.True(t, common.ValidatePasswordAndHash(plainPass, dbLead.OwnerPasswordHash))

	// Pending lead duplicate checks (username / email / subdomain).
	for _, dupCase := range []struct {
		name  string
		input AdtyPartnerLeadInput
	}{
		{
			name: "pending username collision",
			input: AdtyPartnerLeadInput{
				ContactName: "P1", ContactChannel: "telegram", ContactValue: "@p1",
				OwnerUsername: "clean_owner", OwnerPassword: plainPass, OwnerEmail: "p1@demo.org",
				VerificationCode: "111111",
			},
		},
		{
			name: "pending email collision",
			input: AdtyPartnerLeadInput{
				ContactName: "P2", ContactChannel: "telegram", ContactValue: "@p2",
				OwnerUsername: "p2_owner", OwnerPassword: plainPass, OwnerEmail: cleanEmail,
				VerificationCode: "111111",
			},
		},
		{
			name: "pending subdomain collision",
			input: AdtyPartnerLeadInput{
				ContactName: "P3", ContactChannel: "telegram", ContactValue: "@p3",
				OwnerUsername: "p3_owner", OwnerPassword: plainPass, OwnerEmail: "p3@demo.org",
				DesiredSubdomain: "clean-v2", VerificationCode: "111111",
			},
		},
	} {
		require.NoError(t, common.RegisterVerificationCodeWithKey(
			model.SiteEmailCodeKey(dupCase.input.OwnerEmail, 0), "111111", common.PartnerApplyEmailPurpose,
		))
		_, _, dupErr := SubmitAdtyPartnerLead(dupCase.input, "198.51.100.11", codeA)
		assert.Error(t, dupErr, dupCase.name)
	}

	// Single-use OTP replay must be rejected even after previous lead is rejected.
	replayEmail := "otp-replay@demo.org"
	require.NoError(t, common.RegisterVerificationCodeWithKey(
		model.SiteEmailCodeKey(replayEmail, 0), "246810", common.PartnerApplyEmailPurpose,
	))
	replayLead, _, err := SubmitAdtyPartnerLead(AdtyPartnerLeadInput{
		ContactName: "Replay Applicant", ContactChannel: "telegram", ContactValue: "@replay_one",
		OwnerUsername: "replay_one", OwnerPassword: plainPass, OwnerEmail: replayEmail,
		VerificationCode: "246810",
	}, "198.51.100.12", codeA)
	require.NoError(t, err)
	_, err = RejectAdtyPartnerLead(replayLead.Id, root.Id, "release email for replay test")
	require.NoError(t, err)

	_, _, err = SubmitAdtyPartnerLead(AdtyPartnerLeadInput{
		ContactName: "Replay Attempt", ContactChannel: "telegram", ContactValue: "@replay_two",
		OwnerUsername: "replay_two", OwnerPassword: plainPass, OwnerEmail: replayEmail,
		VerificationCode: "246810",
	}, "198.51.100.12", codeA)
	require.Error(t, err, "replaying a consumed email OTP must be rejected")

	// Turn off email verification for same-source risk fixture submissions.
	common.OptionMapRWMutex.Lock()
	common.EmailVerificationEnabled = false
	common.OptionMapRWMutex.Unlock()

	// 3. Same-source risk signals (same_ip, same_device, same_contact, same_email) & hash scrubbing in ListAdtyPartnerLeads.
	riskLead1, _, err := SubmitAdtyPartnerLead(AdtyPartnerLeadInput{
		ContactName: "Risk IP Dev Contact", ContactChannel: "telegram", ContactValue: "@ownera_tg",
		OwnerUsername: "risk_owner_1", OwnerPassword: plainPass, OwnerEmail: "risk1@demo.org",
		DeviceHash: "dev-owner-a",
	}, "203.0.113.50", codeA)
	require.NoError(t, err)

	riskLead2, _, err := SubmitAdtyPartnerLead(AdtyPartnerLeadInput{
		ContactName: "Risk Email", ContactChannel: "email", ContactValue: "ownera@partner-demo.org",
		OwnerUsername: "risk_owner_2", OwnerPassword: plainPass, OwnerEmail: "risk2@demo.org",
		DeviceHash: "dev-other-2",
	}, "198.51.100.99", codeA)
	require.NoError(t, err)

	items, total, err := ListAdtyPartnerLeads(model.AdtyPartnerLeadStatusPending, 1, 20)
	require.NoError(t, err)
	assert.Equal(t, int64(3), total)
	byID := make(map[int64]AdtyPartnerLeadAdminItem, len(items))
	for _, it := range items {
		assert.Empty(t, it.OwnerPasswordHash, "ListAdtyPartnerLeads must never expose OwnerPasswordHash")
		assert.True(t, it.HasRegistrationInfo)
		byID[it.Id] = it
	}

	require.Contains(t, byID, riskLead1.Id)
	assert.True(t, byID[riskLead1.Id].SameSourceRisk)
	assert.True(t, slices.Contains(byID[riskLead1.Id].SameSourceReasons, "same_ip"))
	assert.True(t, slices.Contains(byID[riskLead1.Id].SameSourceReasons, "same_device"))
	assert.True(t, slices.Contains(byID[riskLead1.Id].SameSourceReasons, "same_contact"))

	require.Contains(t, byID, riskLead2.Id)
	assert.True(t, byID[riskLead2.Id].SameSourceRisk)
	assert.True(t, slices.Contains(byID[riskLead2.Id].SameSourceReasons, "same_email"))

	require.Contains(t, byID, cleanLead.Id)
	assert.False(t, byID[cleanLead.Id].SameSourceRisk)
	assert.Empty(t, byID[cleanLead.Id].SameSourceReasons)

	// 4. ApproveAdtyPartnerLeadWithAudit one-click provisioning + optional initial margin + password login check.
	initMargin := decimal.NewFromInt(120)
	captureMail := enqueuePartnerReviewMail
	enqueuePartnerReviewMail = func(_ *gorm.DB, _ AdtySystemEmailRequest) error {
		return fmt.Errorf("outbox temporarily unavailable")
	}
	openedSite, eventID, replayed, err := ApproveAdtyPartnerLeadWithAudit(cleanLead.Id, root.Id, AdtyPartnerLeadApproveInput{
		InitialMarginUSD: &initMargin,
		MarginReason:     "initial margin deposit",
		ReviewNote:       "verified partner",
		IdempotencyKey:   "approve-clean-v2",
	}, "127.0.0.1")
	require.NoError(t, err)
	assert.False(t, replayed)
	assert.NotEmpty(t, eventID)
	require.NotNil(t, openedSite)
	assert.Equal(t, model.AdtySiteStatusActive, openedSite.Status)
	assert.Equal(t, "clean-v2", openedSite.Subdomain)
	assert.Equal(t, siteA.Id, openedSite.ReferrerSiteId)
	assert.Equal(t, "Clean Cloud", AdtyBrandFor(openedSite).Name)

	var createdOwner model.User
	require.NoError(t, db.First(&createdOwner, openedSite.OwnerUserId).Error)
	assert.Equal(t, "clean_owner", createdOwner.Username)
	assert.Equal(t, cleanEmail, createdOwner.Email)
	assert.Equal(t, 0, createdOwner.SiteId)
	assert.True(t, common.ValidatePasswordAndHash(plainPass, createdOwner.Password), "owner must be able to authenticate with submitted password")

	var marginWallet model.AdtySiteWallet
	require.NoError(t, db.Where("site_id = ? AND kind = ?", openedSite.Id, model.AdtySiteWalletMargin).First(&marginWallet).Error)
	assert.True(t, marginWallet.Balance.Equal(decimal.NewFromInt(120)), "initial margin=%s", marginWallet.Balance)

	var approvedLead model.AdtyPartnerLead
	require.NoError(t, db.First(&approvedLead, cleanLead.Id).Error)
	assert.Equal(t, model.AdtyPartnerLeadStatusApproved, approvedLead.Status)
	assert.Equal(t, openedSite.Id, approvedLead.OpenedSiteId)
	assert.Equal(t, "verified partner", approvedLead.ReviewNote)
	assert.Empty(t, approvedLead.OwnerPasswordHash, "approved lead must scrub stored password hash")
	require.True(t, approvedLead.ReviewMailPending)
	enqueuePartnerReviewMail = captureMail
	retryPartnerReviewMail(context.Background(), 0)
	require.NoError(t, db.First(&approvedLead, cleanLead.Id).Error)
	require.False(t, approvedLead.ReviewMailPending)

	// Idempotent replay with same key & params succeeds; changing initial margin must return conflict.
	replayedSite, _, isReplay, replayErr := ApproveAdtyPartnerLeadWithAudit(cleanLead.Id, root.Id, AdtyPartnerLeadApproveInput{
		InitialMarginUSD: &initMargin,
		MarginReason:     "initial margin deposit",
		ReviewNote:       "verified partner",
		IdempotencyKey:   "approve-clean-v2",
	}, "127.0.0.1")
	require.NoError(t, replayErr)
	assert.True(t, isReplay)
	assert.Equal(t, openedSite.Id, replayedSite.Id)

	diffMargin := decimal.NewFromInt(999)
	_, _, _, conflictErr := ApproveAdtyPartnerLeadWithAudit(cleanLead.Id, root.Id, AdtyPartnerLeadApproveInput{
		InitialMarginUSD: &diffMargin,
		MarginReason:     "initial margin deposit",
		ReviewNote:       "verified partner",
		IdempotencyKey:   "approve-clean-v2",
	}, "127.0.0.1")
	require.ErrorIs(t, conflictErr, model.ErrAdtyIdempotencyConflict)

	mailMu.Lock()
	var approvedMail *capturedPartnerMail
	for i := range *mails {
		if (*mails)[i].To == cleanEmail {
			assert.Nil(t, approvedMail, "replaying the approval must not queue another message")
			cp := (*mails)[i]
			approvedMail = &cp
		}
	}
	mailMu.Unlock()
	require.NotNil(t, approvedMail, "approval email must be sent to owner")
	assert.NotContains(t, approvedMail.Content, plainPass, "approval email must never contain plaintext password")
}

func TestPartnerV2DualConditionTierUpgradeRealtimeRefreshAndProgress(t *testing.T) {
	db, _, _ := setupPartnerV2TestDB(t)
	seedPartnerV2ThreeTiers(t)

	now := time.Now().Unix()
	oneUSD := common.QuotaPerUnitDecimal().IntPart()
	root := model.User{Id: 1, Username: "tier_root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	owner1 := model.User{Id: 201, Username: "tier_owner_1", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	owner2 := model.User{Id: 202, Username: "tier_owner_2", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	cust1 := model.User{Id: 211, Username: "tier_cust_1", SiteId: 1, Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	cust2 := model.User{Id: 212, Username: "tier_cust_2", SiteId: 2, Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	for _, u := range []model.User{root, owner1, owner2, cust1, cust2} {
		require.NoError(t, db.Create(&u).Error)
	}

	cf09 := decimal.RequireFromString("0.9")
	site1 := model.AdtySite{
		Id: 1, OwnerUserId: owner1.Id, Subdomain: "tier-s1", RootDomain: "adtyai-fz.top",
		Status: model.AdtySiteStatusActive, TierCode: "diamond", TierMode: AdtySiteTierModeAuto,
		TierCostFactor: &cf09, CreatedAt: now - 3600,
	}
	site2 := model.AdtySite{
		Id: 2, OwnerUserId: owner2.Id, Subdomain: "tier-s2", RootDomain: "adtyai-fz.top",
		Status: model.AdtySiteStatusActive, TierCode: "diamond", TierMode: AdtySiteTierModeAuto,
		TierCostFactor: &cf09, CreatedAt: now - 3600,
	}
	require.NoError(t, db.Create(&site1).Error)
	require.NoError(t, db.Create(&site2).Error)
	require.NoError(t, ensureAdtySiteWalletsTx(db, site1.Id))
	require.NoError(t, ensureAdtySiteWalletsTx(db, site2.Id))
	require.NoError(t, db.Model(&model.AdtySiteWallet{}).
		Where("site_id = ? AND kind = ?", site1.Id, model.AdtySiteWalletEarnings).
		Update("balance", decimal.NewFromInt(500)).Error)

	// Site 1: Principal = $3500 (>= $3000 starlight), Margin = $0 (< $300) -> stays on diamond.
	require.NoError(t, db.Create(&model.PaymentOrder{
		TradeNo: "TIER_S1_TOPUP_1", UserId: cust1.Id, SiteId: site1.Id,
		Provider: model.PaymentProviderAdtyBEpusdt, Business: model.AdtyBusinessWalletTopup,
		Status: common.TopUpStatusSuccess, FaceUSD: decimal.NewFromInt(3500), CreditQuota: 3500 * oneUSD,
	}).Error)

	refreshed, err := RefreshAdtySiteAutoTier(site1.Id, now)
	require.NoError(t, err)
	assert.Equal(t, "diamond", refreshed.TierCode)

	prog1, err := GetAdtyOwnerSiteTierProgress(site1.Id)
	require.NoError(t, err)
	assert.Equal(t, "diamond", prog1.TierCode)
	assert.True(t, prog1.EffectivePrincipalUSD.Equal(decimal.NewFromInt(3500)))
	assert.True(t, prog1.MarginBalanceUSD.IsZero())
	assert.True(t, prog1.PartnerReferralRate.Equal(decimal.NewFromInt(1)))
	require.Len(t, prog1.Tiers, 3)
	assert.True(t, prog1.Tiers[0].IsDefault)
	assert.True(t, prog1.Tiers[0].IsCurrent)
	assert.False(t, prog1.Tiers[1].IsDefault)
	assert.True(t, prog1.Tiers[1].PrincipalMet)
	assert.False(t, prog1.Tiers[1].DepositMet)
	assert.False(t, prog1.Tiers[1].Qualified)
	require.NotNil(t, prog1.NextTier)
	assert.Equal(t, "starlight", prog1.NextTier.Code)
	assert.True(t, prog1.NextTier.PrincipalRemainingUSD.IsZero())
	assert.True(t, prog1.NextTier.DepositRemainingUSD.Equal(decimal.NewFromInt(300)))

	// Transfer $300 earnings -> margin triggers real-time upgrade to starlight (0.8, 2%).
	require.NoError(t, TransferAdtyEarningToMargin(site1.Id, owner1.Id, decimal.NewFromInt(300), "e2m-starlight"))

	var s1AfterStar model.AdtySite
	require.NoError(t, db.First(&s1AfterStar, site1.Id).Error)
	assert.Equal(t, "starlight", s1AfterStar.TierCode)
	require.NotNil(t, s1AfterStar.TierCostFactor)
	assert.True(t, s1AfterStar.TierCostFactor.Equal(decimal.RequireFromString("0.8")))

	prog1Star, err := GetAdtyOwnerSiteTierProgress(site1.Id)
	require.NoError(t, err)
	assert.Equal(t, "starlight", prog1Star.TierCode)
	assert.True(t, prog1Star.CostFactor.Equal(decimal.RequireFromString("0.8")))
	assert.True(t, prog1Star.PartnerReferralRate.Equal(decimal.NewFromInt(2)))
	require.NotNil(t, prog1Star.NextTier)
	assert.Equal(t, "king", prog1Star.NextTier.Code)
	assert.True(t, prog1Star.NextTier.PrincipalRemainingUSD.Equal(decimal.NewFromInt(1500)))
	assert.True(t, prog1Star.NextTier.DepositRemainingUSD.Equal(decimal.NewFromInt(200)))

	// Add $2000 more principal (total $5500), then Root credits $200 margin (total $500) -> immediately upgrades to king (0.7, 3%).
	require.NoError(t, db.Create(&model.PaymentOrder{
		TradeNo: "TIER_S1_TOPUP_2", UserId: cust1.Id, SiteId: site1.Id,
		Provider: model.PaymentProviderAdtyEpay, Business: model.AdtyBusinessWalletTopup,
		Status: common.TopUpStatusSuccess, FaceUSD: decimal.NewFromInt(2000), CreditQuota: 2000 * oneUSD,
	}).Error)
	_, _, _, err = CreditAdtySiteMarginByRootWithAudit(site1.Id, root.Id, decimal.NewFromInt(200), "upgrade to king", "root-credit-king")
	require.NoError(t, err)

	prog1King, err := GetAdtyOwnerSiteTierProgress(site1.Id)
	require.NoError(t, err)
	assert.Equal(t, "king", prog1King.TierCode)
	assert.True(t, prog1King.CostFactor.Equal(decimal.RequireFromString("0.7")))
	assert.True(t, prog1King.PartnerReferralRate.Equal(decimal.NewFromInt(3)))
	assert.Nil(t, prog1King.NextTier)

	// Site 2: Only $100 principal + $500 margin -> stays on diamond (dual condition not met).
	require.NoError(t, db.Create(&model.PaymentOrder{
		TradeNo: "TIER_S2_TOPUP_1", UserId: cust2.Id, SiteId: site2.Id,
		Provider: model.PaymentProviderAdtyBEpusdt, Business: model.AdtyBusinessWalletTopup,
		Status: common.TopUpStatusSuccess, FaceUSD: decimal.NewFromInt(100), CreditQuota: 100 * oneUSD,
	}).Error)
	_, _, _, err = CreditAdtySiteMarginByRootWithAudit(site2.Id, root.Id, decimal.NewFromInt(500), "high deposit low principal", "root-credit-s2")
	require.NoError(t, err)

	prog2, err := GetAdtyOwnerSiteTierProgress(site2.Id)
	require.NoError(t, err)
	assert.Equal(t, "diamond", prog2.TierCode)
	assert.True(t, prog2.CostFactor.Equal(decimal.RequireFromString("0.9")))
	assert.False(t, prog2.Tiers[1].PrincipalMet)
	assert.True(t, prog2.Tiers[1].DepositMet)
	assert.False(t, prog2.Tiers[1].Qualified)
	require.NotNil(t, prog2.NextTier)
	assert.Equal(t, "starlight", prog2.NextTier.Code)
	assert.True(t, prog2.NextTier.PrincipalRemainingUSD.Equal(decimal.NewFromInt(2900)))
	assert.True(t, prog2.NextTier.DepositRemainingUSD.IsZero())

	// Minimal-schema guard: loadAdtySiteTierStatsTx must gracefully skip absent users/payment_orders/billing_operations tables.
	t.Run("minimal_schema_without_optional_tables", func(t *testing.T) {
		minDB := setupB2ServiceTestDB(t, &model.AdtySite{}, &model.AdtySiteTier{}, &model.AdtySiteWallet{})
		cf := decimal.RequireFromString("0.9")
		require.NoError(t, minDB.Create(&model.AdtySiteTier{
			Code: "diamond", Name: "钻石分站", Enabled: true, CostFactor: &cf,
		}).Error)
		require.NoError(t, minDB.Create(&model.AdtySite{
			Id: 88, OwnerUserId: 880, Subdomain: "min-tier", Status: model.AdtySiteStatusActive,
			TierCode: "diamond", TierMode: AdtySiteTierModeAuto, TierCostFactor: &cf,
			TierPrincipalAdjustmentUSD: decimal.NewFromInt(1200),
		}).Error)
		require.NoError(t, minDB.Create(&model.AdtySiteWallet{
			Domain: model.AdtyAccountDomainSiteOwner, SiteId: 88, Kind: model.AdtySiteWalletMargin,
			Balance: decimal.NewFromInt(250),
		}).Error)
		stats, statErr := ComputeAdtySiteTierStats(88)
		require.NoError(t, statErr)
		assert.Equal(t, int64(0), stats.EffectiveUsers)
		assert.True(t, stats.OnlinePrincipalUSD.IsZero())
		assert.True(t, stats.PrincipalUSD.Equal(decimal.NewFromInt(1200)))
		assert.True(t, stats.MarginBalanceUSD.Equal(decimal.NewFromInt(250)))
		assert.True(t, stats.ConsumptionUSD.IsZero())
	})
}

func TestPartnerV2TieredCommissionRateFreezeReleaseRefundAndVoid(t *testing.T) {
	db, _, _ := setupPartnerV2TestDB(t)
	seedPartnerV2ThreeTiers(t)
	require.NoError(t, model.ApplyOptionValues(map[string]string{
		"adty_reseller_setting.partner_referral_default_rate": "5",
		"adty_reseller_setting.partner_referral_freeze_days":  "7",
	}))

	loc, _ := time.LoadLocation("Asia/Shanghai")
	h1Start := time.Date(2026, 11, 10, 9, 0, 0, 0, loc)
	h2Start := h1Start.Add(time.Hour)
	h3Start := h2Start.Add(time.Hour)
	h4Start := h3Start.Add(time.Hour)
	h5Start := h4Start.Add(time.Hour)
	h6Start := h5Start.Add(time.Hour)
	oneUSD := common.QuotaPerUnitDecimal().IntPart()

	for _, u := range []model.User{
		{Id: 1, Username: "p_root", Role: common.RoleRootUser, Status: common.UserStatusEnabled},
		{Id: 301, Username: "p_owner_a", Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
		{Id: 302, Username: "p_owner_d", Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
		{Id: 303, Username: "p_owner_s", Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
		{Id: 304, Username: "p_owner_k", Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
		{Id: 305, Username: "p_owner_o", Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
		{Id: 306, Username: "p_owner_g", Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
		{Id: 320, Username: "p_cust", Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
	} {
		require.NoError(t, db.Create(&u).Error)
	}

	codeA := "PTNRTIER01"
	overrideRate := decimal.RequireFromString("4.5")
	siteA := model.AdtySite{
		Id: 10, OwnerUserId: 301, Subdomain: "ref-a", RootDomain: "adtyai-fz.top",
		Status: model.AdtySiteStatusActive, PartnerCode: &codeA, TierCode: "king", CreatedAt: h1Start.Unix() - 7200,
	}
	siteDiamond := model.AdtySite{
		Id: 11, OwnerUserId: 302, Subdomain: "sub-diamond", RootDomain: "adtyai-fz.top",
		Status: model.AdtySiteStatusActive, TierCode: "diamond", ReferrerSiteId: siteA.Id, ReferrerBoundAt: h1Start.Unix() - 3600,
	}
	siteStar := model.AdtySite{
		Id: 12, OwnerUserId: 303, Subdomain: "sub-star", RootDomain: "adtyai-fz.top",
		Status: model.AdtySiteStatusActive, TierCode: "starlight", ReferrerSiteId: siteA.Id, ReferrerBoundAt: h1Start.Unix() - 3600,
	}
	siteKing := model.AdtySite{
		Id: 13, OwnerUserId: 304, Subdomain: "sub-king", RootDomain: "adtyai-fz.top",
		Status: model.AdtySiteStatusActive, TierCode: "king", ReferrerSiteId: siteA.Id, ReferrerBoundAt: h1Start.Unix() - 3600,
	}
	siteOverride := model.AdtySite{
		Id: 14, OwnerUserId: 305, Subdomain: "sub-ovr", RootDomain: "adtyai-fz.top",
		Status: model.AdtySiteStatusActive, TierCode: "diamond", ReferrerSiteId: siteA.Id, ReferrerRate: &overrideRate, ReferrerBoundAt: h1Start.Unix() - 3600,
	}
	siteGlobal := model.AdtySite{
		Id: 15, OwnerUserId: 306, Subdomain: "sub-global", RootDomain: "adtyai-fz.top",
		Status: model.AdtySiteStatusActive, TierCode: "", ReferrerSiteId: siteA.Id, ReferrerBoundAt: h1Start.Unix() - 3600,
	}
	for _, s := range []model.AdtySite{siteA, siteDiamond, siteStar, siteKing, siteOverride, siteGlobal} {
		require.NoError(t, db.Create(&s).Error)
		require.NoError(t, ensureAdtySiteWalletsTx(db, s.Id))
	}

	// 1. Rate resolution priority: site override > tier partner_referral_rate > global default.
	for _, tc := range []struct {
		name   string
		site   *model.AdtySite
		rate   string
		source string
	}{
		{"site override wins over tier", &siteOverride, "4.5", "site_override"},
		{"diamond tier rate 1%", &siteDiamond, "1", "tier"},
		{"starlight tier rate 2%", &siteStar, "2", "tier"},
		{"king tier rate 3%", &siteKing, "3", "tier"},
		{"no tier falls back to global default 5%", &siteGlobal, "5", "global_default"},
	} {
		gotRate, gotSrc, rateErr := resolveAdtyPartnerRatePercentTx(db, tc.site)
		require.NoError(t, rateErr, tc.name)
		assert.True(t, gotRate.Equal(decimal.RequireFromString(tc.rate)), "%s: got %s", tc.name, gotRate)
		assert.Equal(t, tc.source, gotSrc, tc.name)
	}

	// 2. 7-day freeze on hourly settlement (siteStar = 2% on $1000 supply -> $20 pending, $0 wallet).
	require.NoError(t, db.Create(&model.AdtySiteEarningEvent{
		OperationKey: "ev-star-h1", RootOperationKey: "ev-star-h1",
		SiteId: siteStar.Id, SiteOwnerUserId: siteStar.OwnerUserId, UserId: 320,
		Day: "2026-11-10", Quota: int(1200 * oneUSD), Markup: 1.2, CostFactor: 0.8,
		CreatedAt: h1Start.Add(15 * time.Minute).Unix(),
	}).Error)
	h1SettleNow := h1Start.Add(65 * time.Minute)
	summary1, err := RunAdtyHourlySettlement(h1SettleNow)
	require.NoError(t, err)
	assert.Equal(t, 1, summary1.PartnerSettled)

	var commH1 model.ReferralCommission
	require.NoError(t, db.Where("program_kind = ? AND site_id = ? AND referred_site_id = ? AND hour_slot = ?",
		model.ReferralProgramSitePartner, siteA.Id, siteStar.Id, h1Start.Format("2006-01-02T15")).First(&commH1).Error)
	assert.Equal(t, model.ReferralCommissionStatusPending, commH1.Status)
	assert.True(t, commH1.Rate.Equal(decimal.NewFromInt(2)))
	assert.True(t, commH1.CommissionAmount.Equal(decimal.NewFromInt(20)))
	assert.True(t, commH1.CreditedUSD.IsZero())
	assert.Equal(t, h1SettleNow.Unix()+7*86400, commH1.AvailableAt)

	var earnA model.AdtySiteWallet
	require.NoError(t, db.Where("site_id = ? AND kind = ?", siteA.Id, model.AdtySiteWalletEarnings).First(&earnA).Error)
	assert.True(t, earnA.Balance.IsZero(), "earnings wallet must stay 0 while frozen")

	overviewA, err := GetAdtyOwnerPartnerOverview(&siteA)
	require.NoError(t, err)
	assert.True(t, overviewA.TotalEarnedUSD.IsZero())
	assert.True(t, overviewA.FrozenUSD.Equal(decimal.NewFromInt(20)))

	// Releasing before 7 days elapse must release 0 rows.
	relEarly, err := ReleaseAdtySitePartnerCommissions(h1SettleNow.Unix() + 6*86400)
	require.NoError(t, err)
	assert.Equal(t, 0, relEarly)

	// 3. Second hour H2 (+$500 supply -> $10 pending) followed by H3 refund (-$700 supply -> -$14)
	// must deduct unreleased pending rows first (H2 $10 -> void, H1 offset $4 -> $16 remaining pending).
	require.NoError(t, db.Create(&model.AdtySiteEarningEvent{
		OperationKey: "ev-star-h2", RootOperationKey: "ev-star-h2",
		SiteId: siteStar.Id, SiteOwnerUserId: siteStar.OwnerUserId, UserId: 320,
		Day: "2026-11-10", Quota: int(600 * oneUSD), Markup: 1.2, CostFactor: 0.8,
		CreatedAt: h2Start.Add(15 * time.Minute).Unix(),
	}).Error)
	h2SettleNow := h2Start.Add(65 * time.Minute)
	_, err = RunAdtyHourlySettlement(h2SettleNow)
	require.NoError(t, err)

	require.NoError(t, db.Create(&model.AdtySiteEarningEvent{
		OperationKey: "ev-star-h3-refund", RootOperationKey: "ev-star-h2",
		SiteId: siteStar.Id, SiteOwnerUserId: siteStar.OwnerUserId, UserId: 320,
		Day: "2026-11-10", Quota: int(-840 * oneUSD), Markup: 1.2, CostFactor: 0.8,
		CreatedAt: h3Start.Add(15 * time.Minute).Unix(),
	}).Error)
	h3SettleNow := h3Start.Add(65 * time.Minute)
	_, err = RunAdtyHourlySettlement(h3SettleNow)
	require.NoError(t, err)

	var commH2 model.ReferralCommission
	require.NoError(t, db.Where("program_kind = ? AND site_id = ? AND referred_site_id = ? AND hour_slot = ?",
		model.ReferralProgramSitePartner, siteA.Id, siteStar.Id, h2Start.Format("2006-01-02T15")).First(&commH2).Error)
	assert.Equal(t, "settled", commH2.Status)
	assert.True(t, commH2.ClawedUSD.Equal(decimal.NewFromInt(10)), "H2 clawed=%s", commH2.ClawedUSD)
	assert.True(t, commH2.OffsetAppliedUSD.IsZero(), "H2 offset=%s", commH2.OffsetAppliedUSD)

	require.NoError(t, db.First(&commH1, commH1.Id).Error)
	assert.Equal(t, model.ReferralCommissionStatusPending, commH1.Status)
	assert.True(t, commH1.ClawedUSD.Equal(decimal.NewFromInt(4)), "H1 clawed=%s", commH1.ClawedUSD)
	assert.True(t, commH1.OffsetAppliedUSD.IsZero(), "H1 offset=%s", commH1.OffsetAppliedUSD)

	var offCount int64
	require.NoError(t, db.Model(&model.AdtyCommissionOffset{}).
		Where("scope = ? AND pending_negative_usd > 0", model.AdtyCommissionOffsetScopeSitePartner).
		Count(&offCount).Error)
	assert.Equal(t, int64(0), offCount, "refund fully absorbed by pending rows should leave no offset debt")

	// 4. After 7 days elapse, ReleaseAdtySitePartnerCommissions credits remaining $16 to siteA earnings wallet.
	relDue, err := ReleaseAdtySitePartnerCommissions(h1SettleNow.Unix() + 7*86400 + 60)
	require.NoError(t, err)
	assert.Equal(t, 1, relDue)

	require.NoError(t, db.First(&commH1, commH1.Id).Error)
	assert.Equal(t, "settled", commH1.Status)
	assert.True(t, commH1.CreditedUSD.Equal(decimal.NewFromInt(16)), "credited=%s", commH1.CreditedUSD)

	require.NoError(t, db.Where("site_id = ? AND kind = ?", siteA.Id, model.AdtySiteWalletEarnings).First(&earnA).Error)
	assert.True(t, earnA.Balance.Equal(decimal.NewFromInt(16)), "wallet balance=%s", earnA.Balance)

	// Re-running release is idempotent.
	relAgain, err := ReleaseAdtySitePartnerCommissions(h1SettleNow.Unix() + 7*86400 + 120)
	require.NoError(t, err)
	assert.Equal(t, 0, relAgain)

	// 5. Root single-row void (VoidAdtySitePartnerCommissionWithAudit) and batch stop+void (VoidPending).
	require.NoError(t, db.Create(&model.AdtySiteEarningEvent{
		OperationKey: "ev-diamond-h4", RootOperationKey: "ev-diamond-h4",
		SiteId: siteDiamond.Id, SiteOwnerUserId: siteDiamond.OwnerUserId, UserId: 320,
		Day: "2026-11-10", Quota: int(1000 * oneUSD), Markup: 1.0, CostFactor: 0.9,
		CreatedAt: h4Start.Add(15 * time.Minute).Unix(),
	}).Error)
	h4SettleNow := h4Start.Add(65 * time.Minute)
	_, err = RunAdtyHourlySettlement(h4SettleNow)
	require.NoError(t, err)

	var commDiamond model.ReferralCommission
	require.NoError(t, db.Where("program_kind = ? AND site_id = ? AND referred_site_id = ? AND hour_slot = ?",
		model.ReferralProgramSitePartner, siteA.Id, siteDiamond.Id, h4Start.Format("2006-01-02T15")).First(&commDiamond).Error)
	assert.Equal(t, model.ReferralCommissionStatusPending, commDiamond.Status)
	assert.True(t, commDiamond.Rate.Equal(decimal.NewFromInt(1)))
	assert.True(t, commDiamond.CommissionAmount.Equal(decimal.NewFromInt(10)))

	_, err = VoidAdtySitePartnerCommissionWithAudit(int64(commDiamond.Id), 1, "")
	require.Error(t, err, "voiding partner commission without reason must fail")
	_, err = VoidAdtySitePartnerCommissionWithAudit(int64(commDiamond.Id), 1, "wash trading detected", "127.0.0.1")
	require.NoError(t, err)

	// Two pending rows on siteKing (3% * $1000 = $30 each) voided in batch via Stop + VoidPending.
	for i, hs := range []time.Time{h5Start, h6Start} {
		require.NoError(t, db.Create(&model.AdtySiteEarningEvent{
			OperationKey: fmt.Sprintf("ev-king-%d", i), RootOperationKey: fmt.Sprintf("ev-king-%d", i),
			SiteId: siteKing.Id, SiteOwnerUserId: siteKing.OwnerUserId, UserId: 320,
			Day: "2026-11-10", Quota: int(1000 * oneUSD), Markup: 1.0, CostFactor: 0.7,
			CreatedAt: hs.Add(15 * time.Minute).Unix(),
		}).Error)
		_, err = RunAdtyHourlySettlement(hs.Add(65 * time.Minute))
		require.NoError(t, err)
	}
	stoppedKing, err := ManageAdtySitePartnerReferral(siteKing.Id, 1, AdtySitePartnerManageInput{
		Stop:        true,
		VoidPending: true,
		Reason:      "arbitrage ring confirmed",
	})
	require.NoError(t, err)
	assert.Greater(t, stoppedKing.ReferrerStoppedAt, int64(0))

	var pendingKingCount int64
	require.NoError(t, db.Model(&model.ReferralCommission{}).
		Where("program_kind = ? AND site_id = ? AND referred_site_id = ? AND status = ?",
			model.ReferralProgramSitePartner, siteA.Id, siteKing.Id, model.ReferralCommissionStatusPending).
		Count(&pendingKingCount).Error)
	assert.Equal(t, int64(0), pendingKingCount)

	// Advancing clock well past 7 days must not release any voided commissions.
	relAfterVoid, err := ReleaseAdtySitePartnerCommissions(h6Start.Add(20 * 24 * time.Hour).Unix())
	require.NoError(t, err)
	assert.Equal(t, 0, relAfterVoid)

	require.NoError(t, db.Where("site_id = ? AND kind = ?", siteA.Id, model.AdtySiteWalletEarnings).First(&earnA).Error)
	assert.True(t, earnA.Balance.Equal(decimal.NewFromInt(16)), "voided commissions must never credit wallet, got %s", earnA.Balance)
}

func TestPartnerV2MainReferralAndSiteInviteSevenDayFreezeAndRelease(t *testing.T) {
	db, _, _ := setupPartnerV2TestDB(t)
	require.NoError(t, model.ApplyOptionValues(map[string]string{
		"adty_referral_setting.enabled":      "true",
		"adty_referral_setting.default_rate": "10",
		"adty_referral_setting.freeze_days":  "7",
	}))

	loc, _ := time.LoadLocation("Asia/Shanghai")
	oneUSD := common.QuotaPerUnitDecimal().IntPart()
	// Anchor H1 at 7 days + 2 hours ago so after 7-day release the row is also past AvailableAt vs time.Now().
	h1Start := time.Now().In(loc).Add(-7*24*time.Hour - 2*time.Hour).Truncate(time.Hour)
	h1EventTime := h1Start.Add(15 * time.Minute).Unix()
	h1SettleNow := h1Start.Add(65 * time.Minute)

	for _, u := range []model.User{
		{Id: 401, Username: "m_aff", Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
		{Id: 402, Username: "m_inv", Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
		{Id: 410, Username: "s_owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
		{Id: 411, Username: "s_inviter", SiteId: 40, Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
		{Id: 412, Username: "s_invitee", SiteId: 40, Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
	} {
		require.NoError(t, db.Create(&u).Error)
	}

	// Main-site referral binding (10% default rate, 7-day freeze).
	mAff := model.ReferralAffiliate{
		UserId: 401, InviteCode: "MAINV2AFF", Status: model.ReferralAffiliateStatusApproved,
		AcquisitionEnabled: true, SettlementEnabled: true, WithdrawalEnabled: true,
	}
	require.NoError(t, db.Create(&mAff).Error)
	require.NoError(t, model.CreateReferralCommissionAccountTx(db, &model.ReferralCommissionAccount{AffiliateId: mAff.Id, UserId: 401}))
	require.NoError(t, db.Create(&model.ReferralBinding{AffiliateId: mAff.Id, InviterUserId: 401, InviteeUserId: 402, BindCode: mAff.InviteCode}).Error)

	// Subsite customer invite setup (10%, cap $500, 7-day observation).
	siteS := model.AdtySite{
		Id: 40, OwnerUserId: 410, Subdomain: "sinv-v2", RootDomain: "adtyai-fz.top",
		Status: model.AdtySiteStatusActive, CreatedAt: h1Start.Unix() - 3600,
	}
	require.NoError(t, db.Create(&siteS).Error)
	require.NoError(t, ensureAdtySiteWalletsTx(db, siteS.Id))
	require.NoError(t, db.Model(&model.AdtySiteWallet{}).
		Where("site_id = ? AND kind = ?", siteS.Id, model.AdtySiteWalletEarnings).
		Update("balance", decimal.NewFromInt(200)).Error)
	for _, uid := range []int{411, 412} {
		require.NoError(t, db.Create(&model.AdtySiteCustomer{SiteId: siteS.Id, UserId: uid}).Error)
	}
	require.NoError(t, SaveAdtyOwnerSiteMarketingWithAudit(siteS.Id, 410, AdtySiteMarketingUpdate{
		Rate:               strPtr("0.10"),
		PendingCoverageCap: strPtr("500"),
		ObservationDays:    strPtr("7"),
		Enabled:            boolPtr(true),
	}, "127.0.0.1", "test"))
	require.NoError(t, BindSiteInviteFromIP(siteS.Id, 411, 412, "ip-sinv-v2"))

	// Seed $100 real paid consumption on main site and $100 on subsite in H1.
	require.NoError(t, db.Create(&model.AdtyOperatingPrincipalEvent{
		EventType: model.AdtyPrincipalEventTypeConsume, OperationKey: "m-v2-h1", Direction: "spend",
		SiteId: 0, UserId: 402, Quota: 100 * oneUSD, AmountUSD: decimal.NewFromInt(100), CreatedAt: h1EventTime,
	}).Error)
	require.NoError(t, db.Create(&model.AdtyOperatingPrincipalEvent{
		EventType: model.AdtyPrincipalEventTypeConsume, OperationKey: "s-v2-h1", Direction: "spend",
		SiteId: siteS.Id, UserId: 412, Quota: 100 * oneUSD, AmountUSD: decimal.NewFromInt(100), CreatedAt: h1EventTime,
	}).Error)

	summary, err := RunAdtyHourlySettlement(h1SettleNow)
	require.NoError(t, err)
	assert.Equal(t, 1, summary.MainRefSettled)
	assert.Equal(t, 1, summary.SiteRefSettled)

	// 1. Main referral: pending during 7-day freeze -> released to available after 7 days.
	var mainComm model.ReferralCommission
	require.NoError(t, db.Where("program_kind IN ('', ?) AND affiliate_id = ?", model.ReferralProgramMain, mAff.Id).First(&mainComm).Error)
	assert.Equal(t, model.ReferralCommissionStatusPending, mainComm.Status)
	assert.Equal(t, h1SettleNow.Unix()+7*86400, mainComm.SettleAt)

	acc, err := model.FindReferralCommissionAccount(db, mAff.Id)
	require.NoError(t, err)
	assert.True(t, acc.PendingAmount.Equal(decimal.NewFromInt(10)))
	assert.True(t, acc.AvailableAmount.IsZero())

	earlyMain, err := RunReferralSettlementOnce(h1SettleNow.Unix()+6*86400, 100)
	require.NoError(t, err)
	assert.Equal(t, 0, earlyMain)

	// Maturity falls at five past the hour. A scheduler restart or admin run
	// before the next hour must keep both balances frozen.
	midHour := h1SettleNow.Add(7*24*time.Hour + time.Minute)
	RunAdtyTopUpMaintenanceOnce(midHour.Unix())
	_, err = RunAdtyHourlySettlement(midHour)
	require.NoError(t, err)
	mainSite := 0
	released, err := ReleaseMainReferralsAfterHourlyRefunds(midHour, &mainSite)
	require.NoError(t, err)
	require.Zero(t, released)
	require.NoError(t, db.First(&mainComm, mainComm.Id).Error)
	require.Equal(t, model.ReferralCommissionStatusPending, mainComm.Status)

	var siteComm model.ReferralCommission
	require.NoError(t, db.Where("program_kind = ? AND site_id = ? AND affiliate_user_id = ?",
		model.ReferralProgramSiteInvite, siteS.Id, 411).First(&siteComm).Error)
	assert.Equal(t, model.AdtySiteCommissionCovered, siteComm.Status)
	assert.True(t, siteComm.CoveredUSD.Equal(decimal.NewFromInt(10)))
	assert.Equal(t, h1SettleNow.Unix()+7*86400, siteComm.AvailableAt)

	convBefore := siteComm.ToAdtySiteInviteCommission()
	assert.False(t, SiteInviteCommissionWithdrawable(&convBefore, h1SettleNow.Add(6*24*time.Hour)))
	require.Error(t, ConvertAdtySiteInviteCommission(411, int64(siteComm.Id), decimal.NewFromInt(5), "early-cvt"), "covered commission must not convert before release")

	require.NoError(t, ReleaseAdtySiteInviteCommissions(h1SettleNow.Add(6*24*time.Hour)))
	require.NoError(t, db.First(&siteComm, siteComm.Id).Error)
	assert.Equal(t, model.AdtySiteCommissionCovered, siteComm.Status)

	// A refund posted between maturity and the hour must reduce the first releasable amount.
	for i, uid := range []int{402, 412} {
		sid := 0
		if i == 1 {
			sid = siteS.Id
		}
		require.NoError(t, db.Create(&model.AdtyOperatingPrincipalEvent{EventType: model.AdtyPrincipalEventTypeConsume,
			OperationKey: fmt.Sprintf("refund-before-release-%d", uid), Direction: "refund", UserId: uid, SiteId: sid,
			Quota: -20 * oneUSD, AmountUSD: decimal.NewFromInt(-20), CreatedAt: midHour.Unix()}).Error)
	}
	_, err = RunAdtyHourlySettlement(midHour.Truncate(time.Hour).Add(time.Hour))
	require.NoError(t, err)
	require.NoError(t, db.First(&mainComm, mainComm.Id).Error)
	assert.Equal(t, model.ReferralCommissionStatusAvailable, mainComm.Status)
	acc, err = model.FindReferralCommissionAccount(db, mAff.Id)
	require.NoError(t, err)
	assert.True(t, acc.PendingAmount.IsZero())
	assert.True(t, acc.AvailableAmount.Equal(decimal.NewFromInt(8)))

	require.NoError(t, db.First(&siteComm, siteComm.Id).Error)
	assert.Equal(t, model.AdtySiteCommissionAvailable, siteComm.Status)
	afterRelease := siteComm.ToAdtySiteInviteCommission()
	require.True(t, SiteInviteCommissionWithdrawableAmount(&afterRelease, time.Now()).Equal(decimal.NewFromInt(8)))

	require.NoError(t, ConvertAdtySiteInviteCommission(411, int64(siteComm.Id), decimal.NewFromInt(5), "due-cvt"))
	var inviterAfter model.User
	require.NoError(t, db.First(&inviterAfter, 411).Error)
	assert.Equal(t, int(5*oneUSD), inviterAfter.Quota)
}

func TestPartnerV2RootMarginDebitWithdrawFloorAndCrossSiteRisk(t *testing.T) {
	db, _, _ := setupPartnerV2TestDB(t)
	seedPartnerV2ThreeTiers(t)
	require.NoError(t, model.ApplyOptionValues(map[string]string{
		"adty_reseller_setting.self_use_check_enabled":  "true",
		"adty_reseller_setting.migration_check_enabled": "true",
		"adty_reseller_setting.fingerprint_window_days": "30",
	}))

	now := time.Now().Unix()
	oneUSD := common.QuotaPerUnitDecimal().IntPart()
	for _, u := range []model.User{
		{Id: 1, Username: "risk_root", Role: common.RoleRootUser, Status: common.UserStatusEnabled},
		{Id: 501, Username: "risk_owner_a", Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
		{Id: 502, Username: "risk_owner_b", Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
		{Id: 503, Username: "risk_owner_c", Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
		{Id: 511, Username: "risk_paid_a", SiteId: 50, Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
		{Id: 512, Username: "risk_cust_b", SiteId: 51, Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
	} {
		require.NoError(t, db.Create(&u).Error)
	}

	cf08 := decimal.RequireFromString("0.8")
	siteA := model.AdtySite{
		Id: 50, OwnerUserId: 501, Subdomain: "risk-a", RootDomain: "adtyai-fz.top",
		Status: model.AdtySiteStatusActive, TierCode: "diamond", TierMode: AdtySiteTierModeAuto, CreatedAt: now - 7200,
	}
	siteB := model.AdtySite{
		Id: 51, OwnerUserId: 502, Subdomain: "risk-b", RootDomain: "adtyai-fz.top",
		Status: model.AdtySiteStatusActive, TierCode: "starlight", TierMode: AdtySiteTierModeAuto,
		TierCostFactor: &cf08, ReferrerSiteId: siteA.Id, ReferrerBoundAt: now - 3600, CreatedAt: now - 3600,
	}
	siteC := model.AdtySite{
		Id: 52, OwnerUserId: 503, Subdomain: "risk-c", RootDomain: "adtyai-fz.top",
		Status: model.AdtySiteStatusActive, TierCode: "starlight", TierMode: AdtySiteTierModeManual,
		TierCostFactor: &cf08, ReferrerSiteId: siteA.Id, ReferrerBoundAt: now - 3600, CreatedAt: now - 3600,
	}
	for _, s := range []model.AdtySite{siteA, siteB, siteC} {
		require.NoError(t, db.Create(&s).Error)
		require.NoError(t, ensureAdtySiteWalletsTx(db, s.Id))
	}
	InvalidateAdtySiteCache()

	// 1. Root margin debit with reason, frozen-margin protection, ledger, owner notice, and auto tier fallback.
	require.NoError(t, db.Create(&model.PaymentOrder{
		TradeNo: "DEBIT_B_PRINCIPAL", UserId: 512, SiteId: siteB.Id,
		Provider: model.PaymentProviderAdtyBEpusdt, Business: model.AdtyBusinessWalletTopup,
		Status: common.TopUpStatusSuccess, FaceUSD: decimal.NewFromInt(3500), CreditQuota: 3500 * oneUSD,
	}).Error)
	require.NoError(t, db.Model(&model.AdtySiteWallet{}).
		Where("site_id = ? AND kind = ?", siteB.Id, model.AdtySiteWalletMargin).
		Updates(map[string]any{
			"balance":          decimal.NewFromInt(400),
			"frozen_usd":       decimal.NewFromInt(150),
			"required_balance": decimal.NewFromInt(300),
			"cycle_tier_usd":   decimal.NewFromInt(300),
		}).Error)

	_, _, _, err := DebitAdtySiteMarginByRootWithAudit(siteB.Id, 1, decimal.NewFromInt(50), "   ", "debit-no-reason")
	require.ErrorIs(t, err, ErrAdtySiteWalletInvalidOperation)

	// Available margin is 400 - 150 = 250; attempting to debit $260 must fail without touching frozen guarantee.
	_, _, _, err = DebitAdtySiteMarginByRootWithAudit(siteB.Id, 1, decimal.NewFromInt(260), "exceeds available", "debit-over-avail")
	require.ErrorIs(t, err, ErrAdtySiteWalletInsufficient)

	ledger, eventID, replayed, err := DebitAdtySiteMarginByRootWithAudit(siteB.Id, 1, decimal.NewFromInt(200), "policy violation penalty", "debit-ok-1")
	require.NoError(t, err)
	assert.NotEmpty(t, eventID)
	assert.False(t, replayed)
	require.NotNil(t, ledger)
	assert.Equal(t, "margin_root_debit", ledger.Type)
	assert.True(t, ledger.Delta.Equal(decimal.NewFromInt(-200)))
	assert.True(t, ledger.BalanceAfter.Equal(decimal.NewFromInt(200)))

	// Idempotent replay returns existing ledger without double-debiting.
	_, _, replayed2, err := DebitAdtySiteMarginByRootWithAudit(siteB.Id, 1, decimal.NewFromInt(200), "policy violation penalty", "debit-ok-1")
	require.NoError(t, err)
	assert.True(t, replayed2)

	var notice model.AdtyNotificationPublication
	require.NoError(t, db.Where("business = ? AND target_site_id = ?", "margin_root_debit", siteB.Id).First(&notice).Error)
	assert.Equal(t, "user:502", notice.TargetSiteName)
	assert.Contains(t, notice.Content, "policy violation penalty")
	assert.Contains(t, notice.Content, "200.00")

	// Remaining margin ($200) < starlight requirement ($300) -> auto site immediately falls back to diamond (0.9).
	var siteBAfter model.AdtySite
	require.NoError(t, db.First(&siteBAfter, siteB.Id).Error)
	assert.Equal(t, "diamond", siteBAfter.TierCode)
	require.NotNil(t, siteBAfter.TierCostFactor)
	assert.True(t, siteBAfter.TierCostFactor.Equal(decimal.RequireFromString("0.9")))

	// 2. Active-site withdrawal margin floor check & partner_payout_overlap anomaly detection.
	_, err = SaveAdtySiteWithdrawRulesWithAudit(AdtySiteWithdrawRules{MinUSD: "10", Networks: []string{"TRC20"}, USDTNetworkFees: common.USDTNetworkFees{"TRC20": "1"}}, 1)
	require.NoError(t, err)

	require.NoError(t, db.Model(&model.AdtySiteWallet{}).
		Where("site_id = ? AND kind = ?", siteC.Id, model.AdtySiteWalletEarnings).
		Update("balance", decimal.NewFromInt(100)).Error)
	require.NoError(t, db.Model(&model.AdtySiteWallet{}).
		Where("site_id = ? AND kind = ?", siteC.Id, model.AdtySiteWalletMargin).
		Updates(map[string]any{"balance": decimal.NewFromInt(200), "required_balance": decimal.NewFromInt(300)}).Error)

	sharedAddr := "T9yD14Nj9j7xAB4dbGeiX9h8unkKHxuWwb"
	_, err = CreateAdtySiteWithdrawal(AdtySiteWithdrawInput{
		SiteID: siteC.Id, OwnerID: 503, AmountUSD: decimal.NewFromInt(50),
		Method: "usdt", Network: "TRC20", AccountNo: sharedAddr,
		ExpectedFee: new(decimal.NewFromInt(1)), ExpectedPayout: new(decimal.NewFromInt(49)), IdempotencyKey: "wd-c-low-margin",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Margin balance is below your current site level requirement")

	// Top up site C margin to $300 -> withdrawal succeeds.
	_, _, _, err = CreditAdtySiteMarginByRootWithAudit(siteC.Id, 1, decimal.NewFromInt(100), "restore margin", "credit-c-floor")
	require.NoError(t, err)

	require.NoError(t, db.Model(&model.AdtySiteWallet{}).Where("site_id = ? AND kind = ?", siteC.Id, model.AdtySiteWalletMargin).
		Update("excess_frozen_usd", decimal.NewFromInt(20)).Error)
	wdC, err := CreateAdtySiteWithdrawal(AdtySiteWithdrawInput{
		SiteID: siteC.Id, OwnerID: 503, AmountUSD: decimal.NewFromInt(50),
		Method: "usdt", Network: "TRC20", AccountNo: sharedAddr,
		ExpectedFee: new(decimal.NewFromInt(1)), ExpectedPayout: new(decimal.NewFromInt(49)), IdempotencyKey: "wd-c-ok",
	})
	require.NoError(t, err)
	require.NotNil(t, wdC)

	// Referrer site A submits withdrawal to the exact same payout address -> partner_payout_overlap anomaly logged.
	require.NoError(t, db.Model(&model.AdtySiteWallet{}).
		Where("site_id = ? AND kind = ?", siteA.Id, model.AdtySiteWalletEarnings).
		Update("balance", decimal.NewFromInt(100)).Error)
	wdA, err := CreateAdtySiteWithdrawal(AdtySiteWithdrawInput{
		SiteID: siteA.Id, OwnerID: 501, AmountUSD: decimal.NewFromInt(50),
		Method: "usdt", Network: "TRC20", AccountNo: sharedAddr,
		ExpectedFee: new(decimal.NewFromInt(1)), ExpectedPayout: new(decimal.NewFromInt(49)), IdempotencyKey: "wd-a-overlap",
	})
	require.NoError(t, err)
	require.NotNil(t, wdA)

	var overlapDisp model.AdtyAnomalyDisposition
	require.NoError(t, db.Where("kind = ? AND site_id = ?", "partner_payout_overlap", siteA.Id).First(&overlapDisp).Error)
	assert.Equal(t, adtyAnomalyDispositionOpen, overlapDisp.Status)
	assert.Contains(t, overlapDisp.Evidence, fmt.Sprintf(`"matched_site_ids":[%d]`, siteC.Id))

	// 3. Cross-site customer risk check (partner_overlap against referrer owner IP/device and referrer paying customer device).
	require.NoError(t, db.Create(&model.AdtyUserFingerprint{
		UserId: 501, IpHash: "ip-ref-owner-a", DeviceHash: "dev-ref-owner-a", Kind: "login", CreatedAt: now - 100,
	}).Error)
	require.NoError(t, db.Create(&model.PaymentOrder{
		TradeNo: "RISK_PAID_A_1", UserId: 511, SiteId: siteA.Id,
		Provider: model.PaymentProviderAdtyBEpusdt, Status: common.TopUpStatusSuccess,
		FaceUSD: decimal.NewFromInt(50), CreditQuota: 50 * oneUSD,
	}).Error)
	require.NoError(t, db.Create(&model.AdtyUserFingerprint{
		UserId: 511, IpHash: "ip-paid-a", DeviceHash: "dev-ref-paid-a", Kind: "login", CreatedAt: now - 100,
	}).Error)

	flagOwnerIP, reasonOwnerIP := adtyCheckSiteCustomerRisk(siteB.Id, 599, "ip-ref-owner-a", "dev-unique-1")
	assert.Equal(t, model.AdtySiteRiskPartnerOverlap, flagOwnerIP)
	assert.Contains(t, reasonOwnerIP, "referrer site owner")

	flagOwnerDev, reasonOwnerDev := adtyCheckSiteCustomerRisk(siteB.Id, 599, "ip-unique-2", "dev-ref-owner-a")
	assert.Equal(t, model.AdtySiteRiskPartnerOverlap, flagOwnerDev)
	assert.Contains(t, reasonOwnerDev, "referrer site owner")

	flagPaidCust, reasonPaidCust := adtyCheckSiteCustomerRisk(siteB.Id, 599, "ip-unique-3", "dev-ref-paid-a")
	assert.Equal(t, model.AdtySiteRiskPartnerOverlap, flagPaidCust)
	assert.Contains(t, reasonPaidCust, "paying customer of the referrer site")

	flagClean, _ := adtyCheckSiteCustomerRisk(siteB.Id, 599, "ip-clean", "dev-clean")
	assert.Empty(t, flagClean)
}

func TestPartnerV2PG18RealDatabaseEndToEndAcceptance(t *testing.T) {
	db := openIsolatedServicePG18DB(t)
	require.NoError(t, db.AutoMigrate(
		&model.Log{},
		&model.BillingOperation{},
		&model.AdtyUserFingerprint{},
		&model.AdtySiteEarningEvent{},
	))
	model.ResetAdtyTableExistsCache()
	t.Cleanup(model.ResetAdtyTableExistsCache)

	// Capture outgoing partner emails without hitting external SMTP.
	var mailMu sync.Mutex
	var mails []capturedPartnerMail
	oldSendMail := enqueuePartnerReviewMail
	enqueuePartnerReviewMail = func(_ *gorm.DB, req AdtySystemEmailRequest) error {
		mailMu.Lock()
		mails = append(mails, capturedPartnerMail{To: req.Recipient, Subject: req.Subject, Content: req.Content})
		mailMu.Unlock()
		return nil
	}
	t.Cleanup(func() { enqueuePartnerReviewMail = oldSendMail })

	// Configure reseller & withdrawal settings for PG18 acceptance.
	setTestPartnerFreezeDays(t, 7)
	setTestReferralFreezeDays(t, 7)
	oldReseller := adty_setting.GetResellerSetting()
	require.NoError(t, model.ApplyOptionValues(map[string]string{
		"adty_reseller_setting.enabled":                       "true",
		"adty_reseller_setting.root_domains":                  `["adtyai-fz.top"]`,
		"adty_reseller_setting.partner_referral_default_rate": "5",
		"adty_reseller_setting.fingerprint_window_days":       "30",
	}))
	t.Cleanup(func() {
		restore := map[string]string{
			"adty_reseller_setting.enabled":                 strconv.FormatBool(oldReseller.Enabled),
			"adty_reseller_setting.fingerprint_window_days": strconv.Itoa(oldReseller.FingerprintWindowDays),
		}
		if oldReseller.PartnerReferralDefaultRate != nil {
			restore["adty_reseller_setting.partner_referral_default_rate"] = strconv.FormatFloat(*oldReseller.PartnerReferralDefaultRate, 'f', -1, 64)
		} else {
			restore["adty_reseller_setting.partner_referral_default_rate"] = "null"
		}
		if len(oldReseller.RootDomains) > 0 {
			if raw, mErr := common.Marshal(oldReseller.RootDomains); mErr == nil {
				restore["adty_reseller_setting.root_domains"] = string(raw)
			}
		}
		_ = model.ApplyOptionValues(restore)
	})

	root := model.User{Username: "pg18_v2_root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	refOwner := model.User{Username: "pg18_v2_ref_owner", Email: "ref@pg18.example", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&root).Error)
	require.NoError(t, db.Create(&refOwner).Error)

	_, err := SaveAdtySiteWithdrawRulesWithAudit(AdtySiteWithdrawRules{
		MinUSD:   "10",
		Networks: []string{"TRC20"}, USDTNetworkFees: common.USDTNetworkFees{"TRC20": "1"},
	}, root.Id)
	require.NoError(t, err)

	seedPartnerV2ThreeTiers(t)

	// Create referrer site A.
	codeA := "PG18REFA01"
	siteA := model.AdtySite{
		OwnerUserId: refOwner.Id, Subdomain: "pg18-ref-a", RootDomain: "adtyai-fz.top",
		Status: model.AdtySiteStatusActive, PartnerCode: &codeA, ContactInfo: "telegram: @pg18refa",
		TierCode: "diamond", TierMode: AdtySiteTierModeAuto,
		CreatedAt: time.Now().Add(-20 * 24 * time.Hour).Unix(),
	}
	require.NoError(t, db.Create(&siteA).Error)
	require.NoError(t, ensureAdtySiteWalletsTx(db, siteA.Id))

	// Record fingerprint for referrer owner to validate SameSourceRisk on PG18.
	now := time.Now().Unix()
	require.NoError(t, db.Create(&model.AdtyUserFingerprint{
		UserId: refOwner.Id, IpHash: HashReferralRiskValue("203.0.113.88"), DeviceHash: HashReferralRiskValue("pg18-same-dev"),
		Kind: "login", CreatedAt: now - 60,
	}).Error)

	// 1. Self-serve partner application with credentials + referral code + same IP risk signal.
	plainPass := "Pg18Strong!2026"
	lead, _, err := SubmitAdtyPartnerLead(AdtyPartnerLeadInput{
		ContactName:      "PG18 Site B",
		ContactChannel:   "telegram",
		ContactValue:     "@pg18siteb",
		Note:             "pg18 acceptance",
		OwnerUsername:    "pg18_site_b_owner",
		OwnerPassword:    plainPass,
		OwnerEmail:       "owner-b@pg18.example",
		OwnerDisplayName: "PG18 Boss B",
		DesiredSiteName:  "PG18 Cloud",
		DesiredSubdomain: "pg18-site-b",
		DeviceHash:       "pg18-clean-dev",
	}, "203.0.113.88", codeA)
	require.NoError(t, err)
	assert.Empty(t, lead.OwnerPasswordHash)

	items, total, err := ListAdtyPartnerLeads(model.AdtyPartnerLeadStatusPending, 1, 20)
	require.NoError(t, err)
	assert.Equal(t, int64(1), total)
	require.Len(t, items, 1)
	assert.True(t, items[0].SameSourceRisk)
	assert.Contains(t, items[0].SameSourceReasons, "same_ip")
	assert.Empty(t, items[0].OwnerPasswordHash)

	// 2. Root one-click approve -> provisions owner + active subsite + binds referrer + credits initial margin $350.
	initMargin := decimal.NewFromInt(350)
	siteB, eventID, replayed, err := ApproveAdtyPartnerLeadWithAudit(lead.Id, root.Id, AdtyPartnerLeadApproveInput{
		InitialMarginUSD: &initMargin,
		MarginReason:     "pg18 initial deposit",
		ReviewNote:       "approved in pg18 acceptance",
		IdempotencyKey:   "pg18-approve-b",
	}, "127.0.0.1")
	require.NoError(t, err)
	assert.False(t, replayed)
	assert.NotEmpty(t, eventID)
	require.NotNil(t, siteB)
	assert.Equal(t, siteA.Id, siteB.ReferrerSiteId)
	assert.Equal(t, model.AdtySiteStatusActive, siteB.Status)
	assert.Equal(t, "diamond", siteB.TierCode)

	// Provisioned owner can authenticate with submitted password and email excludes password.
	var ownerB model.User
	require.NoError(t, db.First(&ownerB, siteB.OwnerUserId).Error)
	assert.True(t, common.ValidatePasswordAndHash(plainPass, ownerB.Password))
	mailMu.Lock()
	require.NotEmpty(t, mails)
	assert.NotContains(t, mails[len(mails)-1].Content, plainPass)
	mailMu.Unlock()

	// 3. Dual-condition upgrade on PG18: adding $3000 principal upgrades Diamond -> Starlight (margin already $350 >= $300).
	oneUSD := common.QuotaPerUnitDecimal().IntPart()
	custB := model.User{Username: "pg18_cust_b", SiteId: siteB.Id, Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&custB).Error)
	require.NoError(t, db.Create(&model.AdtySiteCustomer{SiteId: siteB.Id, UserId: custB.Id}).Error)
	require.NoError(t, db.Create(&model.PaymentOrder{
		TradeNo: "PG18_TOPUP_B_1", UserId: custB.Id, SiteId: siteB.Id,
		Provider: model.PaymentProviderAdtyBEpusdt, Business: model.AdtyBusinessWalletTopup,
		Status: common.TopUpStatusSuccess, FaceUSD: decimal.NewFromInt(3000), CreditQuota: 3000 * oneUSD,
	}).Error)
	refreshedB, err := RefreshAdtySiteAutoTier(siteB.Id, now)
	require.NoError(t, err)
	assert.Equal(t, "starlight", refreshedB.TierCode)

	progressB, err := GetAdtyOwnerSiteTierProgress(siteB.Id)
	require.NoError(t, err)
	assert.Equal(t, "starlight", progressB.TierCode)
	assert.True(t, progressB.PartnerReferralRate.Equal(decimal.NewFromInt(2)))
	require.NotNil(t, progressB.NextTier)
	assert.Equal(t, "king", progressB.NextTier.Code)

	// 4. Tiered partner referral rate (Starlight = 2%), 7-day freeze & idempotent release on PG18.
	loc, _ := time.LoadLocation("Asia/Shanghai")
	h1Start := time.Now().In(loc).Add(time.Hour).Truncate(time.Hour)
	postingTime := h1Start.Add(65 * time.Minute)
	db.Config.NowFunc = func() time.Time { return postingTime }
	require.NoError(t, db.Create(&model.AdtySiteEarningEvent{
		OperationKey: "pg18-b-h1", RootOperationKey: "pg18-b-h1",
		SiteId: siteB.Id, SiteOwnerUserId: siteB.OwnerUserId, UserId: custB.Id,
		Day: h1Start.Format("2006-01-02"), Quota: int(1200 * oneUSD), Markup: 1.2, CostFactor: 0.8,
		CreatedAt: h1Start.Add(15 * time.Minute).Unix(),
	}).Error)
	_, err = RunAdtyHourlySettlement(postingTime)
	require.NoError(t, err)

	var pRow model.ReferralCommission
	require.NoError(t, db.Where("program_kind = ? AND site_id = ? AND referred_site_id = ?",
		model.ReferralProgramSitePartner, siteA.Id, siteB.Id).First(&pRow).Error)
	assert.Equal(t, model.ReferralCommissionStatusPending, pRow.Status)
	assert.True(t, pRow.CommissionAmount.Equal(decimal.NewFromInt(20)), "2%% of 1000 supply cost = 20, got %s", pRow.CommissionAmount)

	// Release after 7 days credits site A earnings wallet idempotently on PG18.
	postingTime = postingTime.Add(7*24*time.Hour + time.Minute)
	relCount, err := ReleaseAdtySitePartnerCommissions(postingTime.Unix())
	require.NoError(t, err)
	assert.Equal(t, 1, relCount)
	relCountAgain, err := ReleaseAdtySitePartnerCommissions(postingTime.Add(time.Minute).Unix())
	require.NoError(t, err)
	assert.Equal(t, 0, relCountAgain)

	var earnA model.AdtySiteWallet
	require.NoError(t, db.Where("site_id = ? AND kind = ?", siteA.Id, model.AdtySiteWalletEarnings).First(&earnA).Error)
	assert.True(t, earnA.Balance.Equal(decimal.NewFromInt(20)))

	// 5. Root margin debit with reason reduces $350 -> $250, downgrades Starlight -> Diamond, records reason.
	debitLedger, _, replayed, err := DebitAdtySiteMarginByRootWithAudit(
		siteB.Id, root.Id, decimal.NewFromInt(100), "PG18 policy penalty", "pg18-debit-1",
	)
	require.NoError(t, err)
	assert.False(t, replayed)
	assert.True(t, debitLedger.BalanceAfter.Equal(decimal.NewFromInt(250)))
	var siteBAfter model.AdtySite
	require.NoError(t, db.First(&siteBAfter, siteB.Id).Error)
	assert.Equal(t, "diamond", siteBAfter.TierCode)

	// 6. Active site withdrawal margin floor check & partner_payout_overlap detection on PG18.
	require.NoError(t, db.Model(&model.AdtySite{}).Where("id = ?", siteB.Id).Updates(map[string]any{
		"tier_mode": AdtySiteTierModeManual,
		"tier_code": "starlight",
	}).Error)
	require.NoError(t, db.Model(&model.AdtySiteWallet{}).Where("site_id = ? AND kind = ?", siteB.Id, model.AdtySiteWalletMargin).
		Update("required_balance", decimal.NewFromInt(300)).Error)
	sharedAddr := "T9yD14Nj9j7xAB4dbGeiX9h8unkKHxuWwb"
	_, err = CreateAdtySiteWithdrawal(AdtySiteWithdrawInput{
		SiteID: siteB.Id, OwnerID: siteB.OwnerUserId, AmountUSD: decimal.NewFromInt(50),
		Method: "usdt", Network: "TRC20", AccountNo: sharedAddr,
		ExpectedFee: new(decimal.NewFromInt(1)), ExpectedPayout: new(decimal.NewFromInt(49)), IdempotencyKey: "pg18-wd-blocked",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Margin balance is below your current site level requirement")

	// Top up $50 margin ($250 -> $300) -> withdraw allowed, then site A withdraws to same address -> overlap anomaly.
	_, _, _, err = CreditAdtySiteMarginByRootWithAudit(siteB.Id, root.Id, decimal.NewFromInt(50), "restore margin", "pg18-credit-restore")
	require.NoError(t, err)
	_, err = CreateAdtySiteWithdrawal(AdtySiteWithdrawInput{
		SiteID: siteB.Id, OwnerID: siteB.OwnerUserId, AmountUSD: decimal.NewFromInt(50),
		Method: "usdt", Network: "TRC20", AccountNo: sharedAddr,
		ExpectedFee: new(decimal.NewFromInt(1)), ExpectedPayout: new(decimal.NewFromInt(49)), IdempotencyKey: "pg18-wd-b-ok",
	})
	require.NoError(t, err)
	_, err = CreateAdtySiteWithdrawal(AdtySiteWithdrawInput{
		SiteID: siteA.Id, OwnerID: siteA.OwnerUserId, AmountUSD: decimal.NewFromInt(16),
		Method: "usdt", Network: "TRC20", AccountNo: sharedAddr,
		ExpectedFee: new(decimal.NewFromInt(1)), ExpectedPayout: new(decimal.NewFromInt(15)), IdempotencyKey: "pg18-wd-a-overlap",
	})
	require.NoError(t, err)
	var overlap model.AdtyAnomalyDisposition
	require.NoError(t, db.Where("kind = ? AND site_id = ?", "partner_payout_overlap", siteA.Id).First(&overlap).Error)
	assert.Equal(t, adtyAnomalyDispositionOpen, overlap.Status)

	// 7. Cross-site customer partner_overlap check on PG18.
	riskFlag, _ := adtyCheckSiteCustomerRisk(siteB.Id, 99999, HashReferralRiskValue("203.0.113.88"), HashReferralRiskValue("pg18-other-dev"))
	assert.Equal(t, model.AdtySiteRiskPartnerOverlap, riskFlag)
}

func TestPartnerV2AuditFixesP0P1Regression(t *testing.T) {
	db, _, _ := setupPartnerV2TestDB(t)
	seedPartnerV2ThreeTiers(t)
	setTestPartnerFreezeDays(t, 7)
	setTestReferralFreezeDays(t, 7)

	now := time.Now().Unix()
	oneUSD := common.QuotaPerUnitDecimal().IntPart()

	// 1. [P0-6] Cross-tier monotonicity validation rejects inverted thresholds/cost factors; SelectAdtySiteTier prefers lower CostFactor.
	cf09 := decimal.RequireFromString("0.9")
	cf08 := decimal.RequireFromString("0.8")
	cf07 := decimal.RequireFromString("0.7")
	nonMonoErr := SaveAdtySiteTiers([]model.AdtySiteTier{
		{Code: "diamond", Name: "钻石", MinPrincipalUSD: decimal.Zero, DepositUSD: decimal.Zero, CostFactor: &cf09, Enabled: true, SortOrder: 1},
		{Code: "king", Name: "王者", MinPrincipalUSD: decimal.NewFromInt(3000), DepositUSD: decimal.NewFromInt(300), CostFactor: &cf07, Enabled: true, SortOrder: 2},
		{Code: "starlight", Name: "星耀", MinPrincipalUSD: decimal.NewFromInt(5000), DepositUSD: decimal.NewFromInt(500), CostFactor: &cf08, Enabled: true, SortOrder: 3},
	})
	require.ErrorIs(t, nonMonoErr, ErrAdtySiteTierNonMonotonic)

	selectedBest := SelectAdtySiteTier([]model.AdtySiteTier{
		{Id: 1, Code: "starlight", MinPrincipalUSD: decimal.NewFromInt(5000), DepositUSD: decimal.NewFromInt(300), CostFactor: &cf08, Enabled: true, SortOrder: 2},
		{Id: 2, Code: "king", MinPrincipalUSD: decimal.NewFromInt(3000), DepositUSD: decimal.NewFromInt(300), CostFactor: &cf07, Enabled: true, SortOrder: 1},
	}, AdtySiteTierStats{PrincipalUSD: decimal.NewFromInt(6000), MarginBalanceUSD: decimal.NewFromInt(500)})
	require.NotNil(t, selectedBest)
	assert.Equal(t, "king", selectedBest.Code, "lower cost factor must win when multiple tiers are met")

	// Seed users and sites for P0-1, P0-2, P0-3, P0-5, P1-15 tests.
	for _, u := range []model.User{
		{Id: 801, Username: "audit_root", Role: common.RoleRootUser, Status: common.UserStatusEnabled},
		{Id: 802, Username: "audit_owner_a", Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
		{Id: 803, Username: "audit_owner_b", Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
		{Id: 804, Username: "audit_inviter", SiteId: 80, Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
		{Id: 805, Username: "audit_invitee", SiteId: 80, Role: common.RoleCommonUser, Status: common.UserStatusEnabled},
	} {
		require.NoError(t, db.Create(&u).Error)
	}
	siteA := model.AdtySite{
		Id: 80, OwnerUserId: 802, Subdomain: "audit-a", RootDomain: "adtyai-fz.top",
		Status: model.AdtySiteStatusActive, TierCode: "starlight", TierMode: AdtySiteTierModeManual,
		TierCostFactor: &cf08, CreatedAt: now - 86400,
	}
	siteB := model.AdtySite{
		Id: 81, OwnerUserId: 803, Subdomain: "audit-b", RootDomain: "adtyai-fz.top",
		Status: model.AdtySiteStatusActive, TierCode: "starlight", TierMode: AdtySiteTierModeAuto,
		TierCostFactor: &cf08, ReferrerSiteId: siteA.Id, ReferrerBoundAt: now - 86400, CreatedAt: now - 86400,
	}
	require.NoError(t, db.Create(&siteA).Error)
	require.NoError(t, db.Create(&siteB).Error)
	require.NoError(t, ensureAdtySiteWalletsTx(db, siteA.Id))
	require.NoError(t, ensureAdtySiteWalletsTx(db, siteB.Id))

	// 2. A root debit that leaves the balance under the cycle tier converges cycle_tier_usd to that balance and keeps legal occupancy on cycle carry.
	require.NoError(t, db.Model(&model.AdtySiteWallet{}).
		Where("site_id = ? AND kind = ?", siteA.Id, model.AdtySiteWalletMargin).
		Updates(map[string]any{
			"balance":          decimal.NewFromInt(300),
			"required_balance": decimal.NewFromInt(300),
			"cycle_tier_usd":   decimal.NewFromInt(300),
			"cycle_used_usd":   decimal.NewFromInt(260),
		}).Error)
	debitLedger, _, _, err := DebitAdtySiteMarginByRootWithAudit(siteA.Id, 801, decimal.NewFromInt(250), "manual-tier penalty", "audit-p05-debit")
	require.NoError(t, err)
	assert.True(t, debitLedger.BalanceAfter.Equal(decimal.NewFromInt(50)))
	var marginA model.AdtySiteWallet
	require.NoError(t, db.Where("site_id = ? AND kind = ?", siteA.Id, model.AdtySiteWalletMargin).First(&marginA).Error)
	assert.True(t, marginA.CycleTierUSD.Equal(decimal.NewFromInt(50)), "root debit below the cycle tier must converge cycle_tier_usd to the remaining balance, got %s", marginA.CycleTierUSD)
	assert.True(t, marginA.CycleCarryFrozenUSD.GreaterThanOrEqual(decimal.NewFromInt(260)), "legal occupancy must stay on cycle carry, got %s", marginA.CycleCarryFrozenUSD)

	// 3. [P0-1 & P1-15a] Normal covered site_invite commission in freeze period cannot be voided by owner or prematurely released by restore_settlement.
	require.NoError(t, db.Create(&model.AdtySiteCustomer{SiteId: siteA.Id, UserId: 804}).Error)
	require.NoError(t, db.Create(&model.AdtySiteCustomer{SiteId: siteA.Id, UserId: 805}).Error)
	require.NoError(t, db.Create(&model.ReferralAffiliate{
		SiteId: siteA.Id, UserId: 804, Status: model.AdtySiteAffiliateStatusApproved,
		AcquisitionEnabled: true, SettlementEnabled: true, WithdrawalEnabled: true,
	}).Error)
	normalCovered := model.ReferralCommission{
		ProgramKind:      model.ReferralProgramSiteInvite,
		SiteId:           siteA.Id,
		AffiliateUserId:  804,
		InviteeUserId:    805,
		SourceType:       "consume_hourly",
		SourceTradeNo:    "audit-p01-comm",
		CommissionAmount: decimal.NewFromInt(15),
		CoveredUSD:       decimal.NewFromInt(15),
		EarningsHoldUSD:  decimal.NewFromInt(15),
		Status:           model.AdtySiteCommissionCovered,
		ObservationDays:  7,
		CoveredAt:        now - 3600,
		AvailableAt:      now + 6*86400,
		CreatedAt:        now - 3600,
	}
	require.NoError(t, db.Create(&normalCovered).Error)
	voidNormalErr := VoidSiteInviteRiskHeldCommission(siteA.Id, siteA.OwnerUserId, int64(normalCovered.Id), "owner tries to steal", "127.0.0.1", "test")
	require.Error(t, voidNormalErr)
	assert.Contains(t, voidNormalErr.Error(), "Normal commissions in freeze period cannot be voided by site owner")

	// restore_settlement must NOT prematurely release covered rows whose available_at is still in the future.
	err = UpdateAdtyOwnerSiteReferralAffiliate(siteA.Id, siteA.OwnerUserId, 804, AdtySiteAffiliateUpdateInput{
		Action: "restore_settlement",
	}, "127.0.0.1", "test")
	require.NoError(t, err)
	var afterRestore model.ReferralCommission
	require.NoError(t, db.First(&afterRestore, normalCovered.Id).Error)
	assert.Equal(t, model.AdtySiteCommissionCovered, afterRestore.Status)
	assert.Equal(t, int64(7), afterRestore.ObservationDays)

	// 4. [P0-2 & P0-3] site_partner pending commission must NOT prematurely offset platform debt, voiding restores cross-hour refund offset, and voided hour refunds must NOT double-clawback.
	partnerOffsetKey := fmt.Sprintf("partner:%d:%d", siteA.Id, siteB.Id)
	require.NoError(t, db.Create(&model.AdtyCommissionOffset{
		OwnerKey:           partnerOffsetKey,
		Scope:              model.AdtyCommissionOffsetScopeSitePartner,
		PendingNegativeUSD: decimal.NewFromInt(5),
	}).Error)
	loc, _ := time.LoadLocation("Asia/Shanghai")
	h1 := time.Now().In(loc).Add(-3 * time.Hour).Truncate(time.Hour)
	h2 := h1.Add(time.Hour)
	require.NoError(t, db.Create(&model.AdtySiteEarningEvent{
		OperationKey: "audit-p02-h1", RootOperationKey: "audit-p02-h1",
		SiteId: siteB.Id, SiteOwnerUserId: siteB.OwnerUserId, UserId: 805,
		Day: h1.Format("2006-01-02"), Quota: int(1200 * oneUSD), Markup: 1.2, CostFactor: 0.8,
		CreatedAt: h1.Add(10 * time.Minute).Unix(),
	}).Error)
	_, err = RunAdtyHourlySettlement(h1.Add(65 * time.Minute))
	require.NoError(t, err)

	var pH1 model.ReferralCommission
	require.NoError(t, db.Where("program_kind = ? AND site_id = ? AND referred_site_id = ? AND hour_slot = ?",
		model.ReferralProgramSitePartner, siteA.Id, siteB.Id, h1.Format("2006-01-02T15")).First(&pH1).Error)
	assert.Equal(t, model.ReferralCommissionStatusPending, pH1.Status)
	assert.True(t, pH1.OffsetAppliedUSD.IsZero(), "frozen pending commission must not prematurely consume cross-bucket debt, got offset=%s", pH1.OffsetAppliedUSD)
	var offAfterH1 model.AdtyCommissionOffset
	require.NoError(t, db.Where("owner_key = ? AND scope = ?", partnerOffsetKey, model.AdtyCommissionOffsetScopeSitePartner).First(&offAfterH1).Error)
	assert.True(t, offAfterH1.PendingNegativeUSD.Equal(decimal.NewFromInt(5)), "platform debt must remain $5 while commission is frozen")

	// Cross-hour refund in H2 (-$6 commission) absorbs into H1 pending (clawed_usd = 6, offset_applied_usd = 0),
	// then Root voids H1 -> MUST NOT falsely charge real earnings wallet or inflate offset debt ($5 stays $5).
	require.NoError(t, db.Create(&model.AdtySiteEarningEvent{
		OperationKey: "audit-p02-h2-ref", RootOperationKey: "audit-p02-h1",
		SiteId: siteB.Id, SiteOwnerUserId: siteB.OwnerUserId, UserId: 805,
		Day: h2.Format("2006-01-02"), Quota: int(-360 * oneUSD), Markup: 1.2, CostFactor: 0.8,
		CreatedAt: h2.Add(10 * time.Minute).Unix(),
	}).Error)
	_, err = RunAdtyHourlySettlement(h2.Add(65 * time.Minute))
	require.NoError(t, err)
	require.NoError(t, db.First(&pH1, pH1.Id).Error)
	assert.True(t, pH1.ClawedUSD.Equal(decimal.NewFromInt(6)), "H2 refund should claw $6 into H1 pending, got %s", pH1.ClawedUSD)
	assert.True(t, pH1.OffsetAppliedUSD.IsZero(), "H2 refund self-absorption must not pollute offset_applied_usd, got %s", pH1.OffsetAppliedUSD)

	_, err = VoidAdtySitePartnerCommissionWithAudit(int64(pH1.Id), 801, "fraud confirmed")
	require.NoError(t, err)
	require.NoError(t, db.Where("owner_key = ? AND scope = ?", partnerOffsetKey, model.AdtyCommissionOffsetScopeSitePartner).First(&offAfterH1).Error)
	assert.True(t, offAfterH1.PendingNegativeUSD.Equal(decimal.NewFromInt(5)), "voiding H1 must NOT inflate platform debt beyond $5, got %s", offAfterH1.PendingNegativeUSD)

	// Late same-hour refund hitting already-voided H1 must self-absorb into voided residual without increasing debt further.
	require.NoError(t, db.Create(&model.AdtySiteEarningEvent{
		OperationKey: "audit-p03-h1-late-ref", RootOperationKey: "audit-p02-h1",
		SiteId: siteB.Id, SiteOwnerUserId: siteB.OwnerUserId, UserId: 805,
		Day: h1.Format("2006-01-02"), Quota: int(-240 * oneUSD), Markup: 1.2, CostFactor: 0.8,
		CreatedAt: h1.Add(20 * time.Minute).Unix(),
	}).Error)
	_, err = RunAdtyHourlySettlement(h2.Add(75 * time.Minute))
	require.NoError(t, err)
	require.NoError(t, db.Where("owner_key = ? AND scope = ?", partnerOffsetKey, model.AdtyCommissionOffsetScopeSitePartner).First(&offAfterH1).Error)
	assert.True(t, offAfterH1.PendingNegativeUSD.Equal(decimal.NewFromInt(5)), "late refund on voided hour must not double-clawback, got %s", offAfterH1.PendingNegativeUSD)
}

func TestPartnerV2Round2AuditFixesRegression(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.Option{},
		&model.User{},
		&model.AdtySite{},
		&model.AdtySiteTier{},
		&model.AdtyAccount{},
		&model.AdtyAccountLedger{},
		&model.AdtyCommissionOffset{},
		&model.AdtySiteEarningEvent{},
		&model.AdtyAnomalyDisposition{},
		&model.ReferralCommission{},
		&model.AuditLog{},
		&model.AuditIntent{},
	)
	setTestPartnerFreezeDays(t, 7)

	rate5 := decimal.NewFromInt(5)
	require.NoError(t, db.Create(&model.User{Id: 9101, Username: "r2refowner", Status: common.UserStatusEnabled}).Error)
	require.NoError(t, db.Create(&model.User{Id: 9102, Username: "r2childowner", Status: common.UserStatusEnabled}).Error)
	siteA := &model.AdtySite{Id: 911, OwnerUserId: 9101, Subdomain: "r2ref", Status: model.AdtySiteStatusActive}
	siteB := &model.AdtySite{Id: 912, OwnerUserId: 9102, Subdomain: "r2child", Status: model.AdtySiteStatusActive, ReferrerSiteId: siteA.Id, ReferrerRate: &rate5, ReferrerBoundAt: 1}
	require.NoError(t, db.Create(siteA).Error)
	require.NoError(t, db.Create(siteB).Error)
	require.NoError(t, db.Create(&model.AdtySiteWallet{
		Domain: model.AdtyAccountDomainSiteOwner, SiteId: siteA.Id, Kind: model.AdtySiteWalletEarnings, Currency: "USD", Balance: decimal.NewFromInt(100),
	}).Error)
	require.NoError(t, db.Create(&model.AdtySiteWallet{
		Domain: model.AdtyAccountDomainSiteOwner, SiteId: siteA.Id, Kind: model.AdtySiteWalletMargin, Currency: "USD", Balance: decimal.Zero,
	}).Error)

	// 1. [P0-4] Negative cross-hour refund with NO prior referral_commissions rows must NOT debit unrelated earnings balance.
	_, err := settleSitePartnerHourTxWithCutoff(db, siteA, siteB, "2026-12-01T08", decimal.NewFromInt(-200), "no-prior", 1000, true)
	require.NoError(t, err)
	var earnA model.AdtySiteWallet
	require.NoError(t, db.Where("site_id = ? AND kind = ?", siteA.Id, model.AdtySiteWalletEarnings).First(&earnA).Error)
	assert.True(t, earnA.Balance.Equal(decimal.NewFromInt(100)), "P0-4: refund without prior partner rows must not touch unrelated balance, got %s", earnA.Balance)

	// 2. [P0-3 & P1-05] Pending row H1 (+$20) clawed by H2 (-$10 -> clawed=10), then same-hour H1 refund (-$20) external-clawbacks $10;
	// H1 transitions to settled (not void) and clears moved clawed_usd, so late same-hour positive +$10 is NOT double-deducted.
	// First establish prior netCap via H0 settled (+$50) then reset wallet to $0 so external clawback writes offset debt.
	require.NoError(t, db.Create(&model.ReferralCommission{
		ProgramKind: model.ReferralProgramSitePartner, SiteId: siteA.Id, ReferredSiteId: siteB.Id,
		HourSlot: "2026-12-01T09", SourceType: "partner_hourly", SourceTradeNo: "2026-12-01T09:911:912",
		BaseAmount: decimal.NewFromInt(1000), Rate: rate5, CommissionAmount: decimal.NewFromInt(50),
		CreditedUSD: decimal.NewFromInt(50), Status: "settled", AvailableAt: 1000, SettleAt: 1000,
	}).Error)
	require.NoError(t, db.Model(&model.AdtySiteWallet{}).Where("site_id = ? AND kind = ?", siteA.Id, model.AdtySiteWalletEarnings).Update("balance", decimal.Zero).Error)

	ok, err := settleSitePartnerHourTxWithCutoff(db, siteA, siteB, "2026-12-01T10", decimal.NewFromInt(400), "h1-b1", 2000, true)
	require.NoError(t, err)
	require.True(t, ok)
	ok, err = settleSitePartnerHourTxWithCutoff(db, siteA, siteB, "2026-12-01T11", decimal.NewFromInt(-200), "h2-ref", 2100, true)
	require.NoError(t, err)
	require.True(t, ok)
	ok, err = settleSitePartnerHourTxWithCutoff(db, siteA, siteB, "2026-12-01T10", decimal.NewFromInt(-400), "h1-b2-ref", 2200, true)
	require.NoError(t, err)
	require.True(t, ok)

	var h1Row model.ReferralCommission
	require.NoError(t, db.Where("program_kind = ? AND site_id = ? AND referred_site_id = ? AND hour_slot = ?",
		model.ReferralProgramSitePartner, siteA.Id, siteB.Id, "2026-12-01T10").First(&h1Row).Error)
	assert.Equal(t, "settled", h1Row.Status, "P1-05: refund-exhausted pending slot must be settled, not void")
	assert.True(t, h1Row.ClawedUSD.IsZero(), "P0-3: external clawback must reduce moved clawed_usd to 0, got %s", h1Row.ClawedUSD)

	// Late same-hour positive +$200 supply (+$10 commission) arrives in H1 -> must become pending with full $10 unreleased!
	ok, err = settleSitePartnerHourTxWithCutoff(db, siteA, siteB, "2026-12-01T10", decimal.NewFromInt(200), "h1-b3-pos", 2300, true)
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, db.First(&h1Row, h1Row.Id).Error)
	assert.Equal(t, model.ReferralCommissionStatusPending, h1Row.Status)
	unreleased := h1Row.CommissionAmount.Sub(h1Row.OffsetAppliedUSD).Sub(h1Row.CreditedUSD).Sub(h1Row.ClawedUSD)
	assert.True(t, unreleased.Equal(decimal.NewFromInt(10)), "P0-3: late positive batch must retain full $10 unreleased, got %s", unreleased)

	// 3. [P1-10] Closed referrer site releasing pending partner commission clears residual offset debt and resolves close-negative anomaly.
	require.NoError(t, db.Model(&model.AdtySite{}).Where("id = ?", siteA.Id).Updates(map[string]any{
		"status":    model.AdtySiteStatusClosed,
		"closed_at": 2400,
	}).Error)
	require.NoError(t, db.Create(&model.AdtyAnomalyDisposition{
		Kind:   AdtyAnomalyBalanceLedgerGap,
		Ref:    fmt.Sprintf("site:%d:close-negative", siteA.Id),
		Status: "open",
	}).Error)
	relCount, err := ReleaseAdtySitePartnerCommissions(2300 + 7*86400 + 60)
	require.NoError(t, err)
	assert.Equal(t, 1, relCount)

	var anom model.AdtyAnomalyDisposition
	require.NoError(t, db.Where("kind = ? AND ref = ?", AdtyAnomalyBalanceLedgerGap, fmt.Sprintf("site:%d:close-negative", siteA.Id)).First(&anom).Error)
	assert.Equal(t, "resolved", anom.Status, "P1-10: releasing partner commission that clears closed-site debt must resolve close-negative anomaly")
}

func TestModeF_P0_PartnerReReleaseIdempotencyAndSameHourNonWalletClawback(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.Option{},
		&model.User{},
		&model.AdtySite{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.AdtySiteEarningEvent{},
		&model.ReferralCommission{},
		&model.AdtyCommissionOffset{},
		&model.AdtyAnomalyDisposition{},
	)
	setTestPartnerFreezeDays(t, 7)

	rate10 := decimal.NewFromInt(10)
	require.NoError(t, db.Create(&model.User{Id: 9201, Username: "p0refowner", Status: common.UserStatusEnabled}).Error)
	require.NoError(t, db.Create(&model.User{Id: 9202, Username: "p0childowner", Status: common.UserStatusEnabled}).Error)
	siteA := &model.AdtySite{Id: 921, OwnerUserId: 9201, Subdomain: "p0ref", Status: model.AdtySiteStatusActive}
	siteB := &model.AdtySite{Id: 922, OwnerUserId: 9202, Subdomain: "p0child", Status: model.AdtySiteStatusActive, ReferrerSiteId: siteA.Id, ReferrerRate: &rate10, ReferrerBoundAt: 1}
	require.NoError(t, db.Create(siteA).Error)
	require.NoError(t, db.Create(siteB).Error)
	require.NoError(t, db.Create(&model.AdtySiteWallet{
		Domain: model.AdtyAccountDomainSiteOwner, SiteId: siteA.Id, Kind: model.AdtySiteWalletEarnings, Currency: "USD", Balance: decimal.Zero,
	}).Error)
	require.NoError(t, db.Create(&model.AdtySiteWallet{
		Domain: model.AdtyAccountDomainSiteOwner, SiteId: siteA.Id, Kind: model.AdtySiteWalletMargin, Currency: "USD", Balance: decimal.Zero,
	}).Error)

	// --- Case A (NEW-P0-01): Re-released hour slot after wallet clawback back to CreditedUSD=0 ---
	// 1. H1 earns +$10 (supply +$100 @ 10%), matures and releases +$10 to earnings wallet.
	ok, err := settleSitePartnerHourTxWithCutoff(db, siteA, siteB, "2026-12-02T01", decimal.NewFromInt(100), "h1-init", 1000, true)
	require.NoError(t, err)
	require.True(t, ok)
	rel, err := ReleaseAdtySitePartnerCommissions(1000 + 7*86400 + 10)
	require.NoError(t, err)
	assert.Equal(t, 1, rel)

	var earnA model.AdtySiteWallet
	require.NoError(t, db.Where("site_id = ? AND kind = ?", siteA.Id, model.AdtySiteWalletEarnings).First(&earnA).Error)
	require.True(t, earnA.Balance.Equal(decimal.NewFromInt(10)), "after 1st release balance=%s", earnA.Balance)

	// 2. Same-hour refund -$100 claws -$10 from earnings wallet -> balance=0, CreditedUSD=0.
	ok, err = settleSitePartnerHourTxWithCutoff(db, siteA, siteB, "2026-12-02T01", decimal.NewFromInt(-100), "h1-refund", 2000, true)
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, db.Where("site_id = ? AND kind = ?", siteA.Id, model.AdtySiteWalletEarnings).First(&earnA).Error)
	require.True(t, earnA.Balance.IsZero(), "after wallet clawback balance=%s", earnA.Balance)

	// 3. Same-hour positive catch-up +$100 reopens H1 as pending ($10), then matures -> MUST credit +$10 (not silently swallow!).
	ok, err = settleSitePartnerHourTxWithCutoff(db, siteA, siteB, "2026-12-02T01", decimal.NewFromInt(100), "h1-catchup-same", 3000, true)
	require.NoError(t, err)
	require.True(t, ok)
	rel, err = ReleaseAdtySitePartnerCommissions(3000 + 7*86400 + 10)
	require.NoError(t, err)
	assert.Equal(t, 1, rel)
	require.NoError(t, db.Where("site_id = ? AND kind = ?", siteA.Id, model.AdtySiteWalletEarnings).First(&earnA).Error)
	assert.True(t, earnA.Balance.Equal(decimal.NewFromInt(10)), "NEW-P0-01: same-amount re-release must credit $10, got %s", earnA.Balance)

	// 4. Refund -$100 again then catch-up DIFFERENT amount (+$50 -> +$5) -> MUST NOT fail with idempotency conflict!
	ok, err = settleSitePartnerHourTxWithCutoff(db, siteA, siteB, "2026-12-02T01", decimal.NewFromInt(-100), "h1-refund2", 4000, true)
	require.NoError(t, err)
	require.True(t, ok)
	ok, err = settleSitePartnerHourTxWithCutoff(db, siteA, siteB, "2026-12-02T01", decimal.NewFromInt(50), "h1-catchup-diff", 5000, true)
	require.NoError(t, err)
	require.True(t, ok)
	rel, err = ReleaseAdtySitePartnerCommissions(5000 + 7*86400 + 10)
	require.NoError(t, err)
	assert.Equal(t, 1, rel)
	require.NoError(t, db.Where("site_id = ? AND kind = ?", siteA.Id, model.AdtySiteWalletEarnings).First(&earnA).Error)
	assert.True(t, earnA.Balance.Equal(decimal.NewFromInt(5)), "NEW-P0-01: different-amount re-release must credit $5, got %s", earnA.Balance)

	// --- Case B (NEW-P0-02): Same-hour negative-then-positive settlement via non-wallet clawback ---
	// 1. Seed H2 pending +$100 (supply +$1000 @ 10%).
	ok, err = settleSitePartnerHourTxWithCutoff(db, siteA, siteB, "2026-12-02T02", decimal.NewFromInt(1000), "h2-pos", 6000, true)
	require.NoError(t, err)
	require.True(t, ok)
	// 2. New row H3 starts negative (-$1000 supply -> -$100), fully collected by clawing H2 pending ($100 -> H2.ClawedUSD=100, wallet untouched!).
	ok, err = settleSitePartnerHourTxWithCutoff(db, siteA, siteB, "2026-12-02T03", decimal.NewFromInt(-1000), "h3-neg", 6100, true)
	require.NoError(t, err)
	require.True(t, ok)
	// 3. Same-hour positive catch-up arrives in H3 (+$1000 supply -> +$100). Net supply across H2+H3 is +$1000 (+$100 deserved),
	//    H2 was already clawed to 0, so H3 MUST release full +$100 (not 0!).
	ok, err = settleSitePartnerHourTxWithCutoff(db, siteA, siteB, "2026-12-02T03", decimal.NewFromInt(1000), "h3-pos", 6200, true)
	require.NoError(t, err)
	require.True(t, ok)
	rel, err = ReleaseAdtySitePartnerCommissions(6200 + 7*86400 + 10)
	require.NoError(t, err)
	assert.Equal(t, 1, rel)
	require.NoError(t, db.Where("site_id = ? AND kind = ?", siteA.Id, model.AdtySiteWalletEarnings).First(&earnA).Error)
	assert.True(t, earnA.Balance.Equal(decimal.NewFromInt(105)), "NEW-P0-02: H3 catch-up must credit full $100 (total 5+100=105), got %s", earnA.Balance)

	// --- Case C (NEW-P0-02 settled row + offset carry): H4 settled & withdrawn, then -$100 offset carry, then +$100 catch-up ---
	// Zero out wallet to simulate full withdrawal of prior earnings.
	require.NoError(t, db.Model(&model.AdtySiteWallet{}).Where("site_id = ? AND kind = ?", siteA.Id, model.AdtySiteWalletEarnings).Update("balance", decimal.Zero).Error)
	// H3 is now settled with CreditedUSD=100; hit H3 with -$1000 refund -> wallet empty -> $100 goes to adty_commission_offsets.
	ok, err = settleSitePartnerHourTxWithCutoff(db, siteA, siteB, "2026-12-02T03", decimal.NewFromInt(-1000), "h3-neg2", 7000, true)
	require.NoError(t, err)
	require.True(t, ok)
	// Now H3 gets +$1000 positive catch-up -> must reopen pending for $100, and on release MUST wipe the $100 offset debt!
	ok, err = settleSitePartnerHourTxWithCutoff(db, siteA, siteB, "2026-12-02T03", decimal.NewFromInt(1000), "h3-pos2", 7100, true)
	require.NoError(t, err)
	require.True(t, ok)
	rel, err = ReleaseAdtySitePartnerCommissions(7100 + 7*86400 + 10)
	require.NoError(t, err)
	assert.Equal(t, 1, rel)
	var remainingOff decimal.Decimal
	require.NoError(t, db.Model(&model.AdtyCommissionOffset{}).
		Select("COALESCE(SUM(pending_negative_usd), 0)").
		Where("scope = ? AND owner_key LIKE ?", model.AdtyCommissionOffsetScopeSitePartner, fmt.Sprintf("partner:%d:%%", siteA.Id)).
		Scan(&remainingOff).Error)
	assert.True(t, remainingOff.IsZero(), "NEW-P0-02: H3 settled-row catch-up must pay off $100 offset debt, remaining=%s", remainingOff)
}
