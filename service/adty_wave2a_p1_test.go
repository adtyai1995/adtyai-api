package service

import (
	"strconv"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWave2AAntiBruteForceAndSiteWithdrawRulesAndPublishedAudienceLock(t *testing.T) {
	db := setupEpayQueryTestDB(t)
	require.NoError(t, db.AutoMigrate(
		&model.User{},
		&model.UserSession{},
		&model.TwoFA{},
		&model.AuthFlow{},
		&model.Option{},
		&model.AuditIntent{},
		&model.AuditLog{},
		&model.AdtySite{},
		&model.AdtyNotificationPublication{},
	))

	// GAP-P1-05: requireLiveTOTP malformed (non-6-digit) code must increment TwoFA failed attempts & lock at 5.
	root := &model.User{Username: "w2a_root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(root).Error)
	twoFA := &model.TwoFA{UserId: root.Id, Secret: "JBSWY3DPEHPK3PXP", IsEnabled: true}
	require.NoError(t, db.Create(twoFA).Error)
	require.NoError(t, db.Create(&model.UserSession{
		SID:             "sess-w2a",
		UserID:          root.Id,
		UserAuthVersion: root.AuthVersion,
		Status:          model.UserSessionStatusActive,
		RefreshHash:     "0000000000000000000000000000000000000000000000000000000000000001",
		LoginMethod:     "password",
		ExpiresAt:       time.Now().Add(time.Hour).Unix(),
	}).Error)

	identity := AuthIdentity{UserID: root.Id, SessionID: "sess-w2a", UserAuthVersion: root.AuthVersion}
	for i := 0; i < 4; i++ {
		_, err := VerifySecurityInput(identity, VerificationInput{
			Scope:  VerificationScopeTwoFABackupCodes,
			Method: VerificationMethodTwoFA,
			Code:   "not-six-digits",
		})
		require.ErrorIs(t, err, ErrVerificationFailed)
	}
	_, err := VerifySecurityInput(identity, VerificationInput{
		Scope:  VerificationScopeTwoFABackupCodes,
		Method: VerificationMethodTwoFA,
		Code:   "still-bad",
	})
	require.ErrorIs(t, err, ErrVerificationLocked)

	// NEW-P1-06: Email binding OTP must lock/consume flow after 5 invalid attempts.
	u := &model.User{Username: "w2a_email_u", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, AuthVersion: 1}
	require.NoError(t, db.Create(u).Error)
	require.NoError(t, db.Create(&model.UserSession{
		SID:             "eb-sess",
		UserID:          u.Id,
		Version:         1,
		UserAuthVersion: 1,
		Status:          model.UserSessionStatusActive,
		RefreshHash:     "eb-hash",
		ExpiresAt:       time.Now().Add(time.Hour).Unix(),
	}).Error)
	sessID := model.AuthSessionIdentity{UserID: u.Id, SessionID: "eb-sess", UserAuthVersion: 1, SessionVersion: 1}
	newHash, err := common.Password2Hash("123456")
	require.NoError(t, err)
	tok, _, err := model.CreateEmailBinding(sessID, model.EmailBindingState{
		Authorization: &model.AuthFlowAuthorization{
			AuthSessionIdentity: sessID,
			ProofID:             1,
			Scope:               "account.binding.bind",
			ContextHash:         "ctx-hash",
		},
		SiteID:      0,
		Email:       "bind@example.com",
		NewCodeHash: newHash,
		ResendAt:    time.Now().Unix(),
	})
	require.NoError(t, err)
	// A binding flow must expose the next allowed resend time and reject an
	// immediate resend without rotating the code or extending its deadline.
	bindingFlow, bindingState, err := model.GetEmailBinding(sessID, tok)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, bindingState.ResendAt, time.Now().Add(59*time.Second).Unix())
	_, _, err = model.ResendEmailBinding(sessID, tok, "replacement-hash", "")
	require.Error(t, err)
	unchangedFlow, unchangedState, err := model.GetEmailBinding(sessID, tok)
	require.NoError(t, err)
	assert.Equal(t, bindingFlow.ExpiresAt, unchangedFlow.ExpiresAt)
	assert.Equal(t, bindingState.NewCodeHash, unchangedState.NewCodeHash)
	for i := 0; i < 5; i++ {
		_, bErr := model.CompleteEmailBinding(sessID, tok, "bind@example.com", "000000", "")
		require.ErrorIs(t, bErr, model.ErrEmailBindingCodeInvalid)
	}
	// 6th attempt even with the right code must fail because the flow is consumed/invalidated.
	_, bErr := model.CompleteEmailBinding(sessID, tok, "bind@example.com", "123456", "")
	require.Error(t, bErr)

	// GAP-P1-15: Site withdrawal rules allow a zero fee and reject negative fees.
	common.OptionMapRWMutex.Lock()
	if common.OptionMap == nil {
		common.OptionMap = map[string]string{}
	}
	common.OptionMapRWMutex.Unlock()
	_, err = SaveAdtySiteWithdrawRulesWithAudit(AdtySiteWithdrawRules{MinUSD: "10", Networks: []string{"TRC20"}, USDTNetworkFees: common.USDTNetworkFees{"TRC20": "0"}}, root.Id)
	require.NoError(t, err)
	_, err = SaveAdtySiteWithdrawRulesWithAudit(AdtySiteWithdrawRules{MinUSD: "10", Networks: []string{"TRC20"}, USDTNetworkFees: common.USDTNetworkFees{"TRC20": "-1"}}, root.Id)
	require.Error(t, err)
	// GAP-P1-16: Published announcement audience cannot be changed.
	existing := &model.AdtyNotificationPublication{
		Id:              10,
		Status:          "published",
		Audience:        "main_users",
		TargetAudiences: `["main_users"]`,
		TargetSiteIDs:   `[]`,
	}
	_, err = resolveAdtyNotificationTargets(nil, 0, AdtyNotificationInput{
		TargetAudiences: []string{"main_users", "all_site_owners"},
	}, existing)
	require.Error(t, err)
	resSame, err := resolveAdtyNotificationTargets(nil, 0, AdtyNotificationInput{
		TargetAudiences: []string{"main_users"},
	}, existing)
	require.NoError(t, err)
	assert.Equal(t, "main_users", resSame.Audience)
}

func TestWave2AArchivedMarginRefundOwnerPasswordResetAndDeleteWaiver(t *testing.T) {
	db := setupEpayQueryTestDB(t)
	require.NoError(t, db.AutoMigrate(
		&model.User{},
		&model.UserAccessToken{},
		&model.Token{},
		&model.TwoFA{},
		&model.Option{},
		&model.AuditIntent{},
		&model.AuditLog{},
		&model.AdtySite{},
		&model.AdtySiteDomain{},
		&model.AdtyAccount{},
		&model.AdtyAccountLedger{},
		&model.AdtyWithdrawal{},
		&model.AdtyCommissionOffset{},
		&model.AdtyVoucher{},
		&model.AdtyAnomalyDisposition{},
		&model.PaymentOrder{},
		&model.PaymentOrphanEvent{},
		&model.AdtyTeam{},
		&model.AdtyTeamMember{},
		&model.AdtyFundBatch{},
		&model.AdtyBalanceLedger{},
		&model.ReferralCommission{},
		&model.ReferralAffiliate{},
		&model.AdtyNotificationPublication{},
	))
	common.OptionMapRWMutex.Lock()
	if common.OptionMap == nil {
		common.OptionMap = map[string]string{}
	}
	common.OptionMapRWMutex.Unlock()

	root := &model.User{Username: "w2a_root2", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(root).Error)
	_, err := SaveAdtySiteWithdrawRulesWithAudit(AdtySiteWithdrawRules{MinUSD: "20", Networks: []string{"TRC20"}, USDTNetworkFees: common.USDTNetworkFees{"TRC20": "0"}}, root.Id)
	require.NoError(t, err)

	// GAP-P1-12: Closed site one-shot full USDT margin refund exempt from 0.1T floor.
	owner := &model.User{Username: "w2a_arch_owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(owner).Error)
	closedSite := &model.AdtySite{
		Subdomain: "w2aclosed", RootDomain: "example.com", OwnerUserId: owner.Id,
		Status: model.AdtySiteStatusClosed, ClosedAt: time.Now().Unix(),
	}
	require.NoError(t, db.Create(closedSite).Error)
	require.NoError(t, EnsureAdtySiteWallets(closedSite.Id))
	// Margin wallet has $50 balance, RequiredBalance=$100, CycleTierUSD=$100 (0.1T = $10).
	require.NoError(t, db.Model(&model.AdtySiteWallet{}).
		Where("domain = ? AND site_id = ? AND kind = ?", model.AdtyAccountDomainSiteOwner, closedSite.Id, model.AdtySiteWalletMargin).
		Updates(map[string]any{
			"balance":          decimal.NewFromInt(50),
			"required_balance": decimal.NewFromInt(100),
			"cycle_tier_usd":   decimal.NewFromInt(100),
		}).Error)

	// Archived owner cannot self-delete while margin balance > 0.
	require.ErrorIs(t, model.CheckUserDeletePreconditions(owner.Id), model.ErrUserDeleteArchivedSiteNotCleared)

	// Partial amount must be rejected (must be full one-shot refund).
	_, err = CreateAdtySiteMarginRefund(AdtySiteWithdrawInput{
		SiteID: closedSite.Id, OwnerID: owner.Id, AmountUSD: decimal.NewFromInt(20),
		Method: "usdt", Network: "TRC20", AccountNo: "TQn9Y2khEsLJW1ChVWFMSMeRDow5KcbLSE",
		ExpectedRate: decimal.NewFromInt(1), IdempotencyKey: "mr-partial",
	})
	require.Error(t, err)

	// Full one-shot refund of $50 succeeds despite 0.1T floor ($10).
	expectedPayout := decimal.NewFromInt(50)
	refundInput := AdtySiteWithdrawInput{
		SiteID: closedSite.Id, OwnerID: owner.Id, AmountUSD: decimal.NewFromInt(50),
		Method: "usdt", Network: "TRC20", AccountNo: "TQn9Y2khEsLJW1ChVWFMSMeRDow5KcbLSE",
		ExpectedFee: &decimal.Zero, ExpectedPayout: &expectedPayout, IdempotencyKey: "mr-full-1",
	}
	refundInput.ExpectedFee = new(decimal.RequireFromString("0.00000001"))
	_, err = CreateAdtySiteMarginRefund(refundInput)
	require.ErrorIs(t, err, ErrAdtySiteWithdrawQuoteChanged)
	refundInput.ExpectedFee = &decimal.Zero
	refundRow, err := CreateAdtySiteMarginRefund(refundInput)
	require.NoError(t, err)
	assert.Equal(t, "50", refundRow.PayoutAmount)
	assert.Equal(t, "1", refundRow.Rate)
	assert.Equal(t, model.AdtyWithdrawalDomainSiteOwnerMarginRefund, refundRow.Domain)
	assert.True(t, refundRow.AmountUSD.Equal(decimal.NewFromInt(50)))

	// Disabling the chain affects new requests only. A retry still resolves to the
	// original row, and Root pays its recorded amount and fee.
	_, err = SaveAdtySiteWithdrawRulesWithAudit(AdtySiteWithdrawRules{ExpectedRevision: 1, MinUSD: "100", Networks: []string{}}, root.Id)
	require.NoError(t, err)
	replayed, err := CreateAdtySiteMarginRefund(refundInput)
	require.NoError(t, err)
	assert.Equal(t, refundRow.Id, replayed.Id)
	assert.Equal(t, "50", replayed.PayoutAmount)
	refundInput.IdempotencyKey = "disabled-chain"
	_, err = CreateAdtySiteMarginRefund(refundInput)
	require.ErrorIs(t, err, ErrAdtySiteWithdrawQuoteChanged)
	// Root paying -> paid drains margin wallet to 0 cleanly.
	_, _, err = MarkAdtySiteWithdrawalPayingWithAudit(refundRow.Id, root.Id, 0)
	require.NoError(t, err)
	_, _, err = MarkAdtySiteWithdrawalPaidWithAudit(refundRow.Id, root.Id, "txhash-margin-refund-01", "paid full margin", 1)
	require.NoError(t, err)
	var marginAfter model.AdtySiteWallet
	require.NoError(t, db.Where("domain = ? AND site_id = ? AND kind = ?", model.AdtyAccountDomainSiteOwner, closedSite.Id, model.AdtySiteWalletMargin).First(&marginAfter).Error)
	assert.True(t, marginAfter.Balance.IsZero())
	assert.True(t, marginAfter.FrozenUSD.IsZero())

	// Once margin is 0 and no custom domains remain, archived owner passes delete precheck!
	require.NoError(t, model.CheckUserDeletePreconditions(owner.Id))

	// GAP-P1-16: Active site owner customer password reset blocks active team members, requires reason,
	// validates discrete random length, and sends in-site security notice without setting must_change_password.
	activeOwner := &model.User{Username: "w2a_act_owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(activeOwner).Error)
	activeSite := &model.AdtySite{
		Subdomain: "w2aact", RootDomain: "example.com", OwnerUserId: activeOwner.Id,
		Status: model.AdtySiteStatusActive,
	}
	require.NoError(t, db.Create(activeSite).Error)
	cust := &model.User{Username: "w2a_cust", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, SiteId: activeSite.Id}
	memberCust := &model.User{Username: "w2a_tm", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, SiteId: activeSite.Id}
	require.NoError(t, db.Create(cust).Error)
	require.NoError(t, db.Create(memberCust).Error)
	team := &model.AdtyTeam{SiteId: activeSite.Id, Name: "T1", LeaderUserId: cust.Id + 999, Status: model.AdtyTeamStatusActive}
	require.NoError(t, db.Create(team).Error)
	require.NoError(t, db.Create(&model.AdtyTeamMember{TeamId: team.Id, UserId: memberCust.Id, Role: "member", Status: model.AdtyTeamMemberActive}).Error)

	// Missing reason rejected.
	_, _, err = ResetAdtySiteCustomerPasswordWithAudit(activeSite.Id, activeOwner.Id, cust.Id, "", true, 16, "   ", "1.2.3.4")
	require.ErrorIs(t, err, ErrAdtySiteCustomerPasswordReasonRequired)
	// Invalid random length (14 not in {12,16,20,24}) rejected.
	_, _, err = ResetAdtySiteCustomerPasswordWithAudit(activeSite.Id, activeOwner.Id, cust.Id, "", true, 14, "user forgot", "1.2.3.4")
	require.Error(t, err)
	// Active team member blocked.
	_, _, err = ResetAdtySiteCustomerPasswordWithAudit(activeSite.Id, activeOwner.Id, memberCust.Id, "", true, 16, "user forgot", "1.2.3.4")
	require.ErrorIs(t, err, ErrAdtySiteCustomerTeamMemberProtected)
	// Plain customer succeeds, never sets must_change_password, inserts in-site notice.
	_, gen, err := ResetAdtySiteCustomerPasswordWithAudit(activeSite.Id, activeOwner.Id, cust.Id, "", true, 16, "ticket #42 verified", "1.2.3.4")
	require.NoError(t, err)
	assert.Len(t, gen, 16)
	var custReload model.User
	require.NoError(t, db.First(&custReload, cust.Id).Error)
	assert.False(t, custReload.MustChangePassword)
	var noticeCnt int64
	require.NoError(t, db.Model(&model.AdtyNotificationPublication{}).Where("audience = ? AND target_site_name = ?", "user", "user:"+strconv.Itoa(cust.Id)).Count(&noticeCnt).Error)
	assert.Equal(t, int64(1), noticeCnt)

	// GAP-P1-12: Account deletion with remaining balance requires explicit waiver and zeroes/audits on waiver.
	delUser := &model.User{Username: "w2a_del_u", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Quota: 500000}
	require.NoError(t, db.Create(delUser).Error)
	sum, err := model.GetUserDeletePrecheckSummary(delUser.Id)
	require.NoError(t, err)
	assert.True(t, sum.WaiverRequired)
	assert.Equal(t, int64(500000), sum.PersonalBalanceQuota)
}
