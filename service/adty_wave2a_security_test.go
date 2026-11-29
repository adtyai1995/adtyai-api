package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestWave2AAllVerificationScopesRegistered(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.TwoFA{}, &model.Option{}, &model.AdtySite{}, &model.AdtySiteStaff{}, &model.UserAccessToken{}))

	oldDB := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = oldDB })

	InitAdtyHooks()

	rootUser := &model.User{
		Username:    "wave2a_root",
		Password:    "$2a$10$abcdefghijklmnopqrstuv",
		Email:       "root@example.com",
		Role:        common.RoleRootUser,
		Status:      common.UserStatusEnabled,
		AuthVersion: 1,
	}
	require.NoError(t, db.Create(rootUser).Error)

	// Sweep EVERY defined VerificationScope* constant so no scope can ever silently fall through to ErrProofScope.
	allScopes := []string{
		VerificationScopeChannelKeyRead,
		VerificationScopeOptionSecurityUpdate,
		VerificationScopeTwoFASetup,
		VerificationScopeTwoFADisable,
		VerificationScopeTwoFABackupCodes,
		VerificationScopeLogin,
		VerificationScopeAccessTokenGenerate,
		VerificationScopeAPIKeyRead,
		VerificationScopeAccessTokenRevoke,
		VerificationScopeAccessTokenUpdate,
		VerificationScopeAccountBind,
		VerificationScopePasswordSet,
		VerificationScopePasswordChange,
		VerificationScopeAccountDelete,
		VerificationScopeAdminUserCreate,
		VerificationScopeAdminUserUpdate,
		VerificationScopeAdminUserDelete,
		VerificationScopeAdminUserQuota,
		VerificationScopeAdminUserManage,
		VerificationScopeAdminUserTwoFADisable,
		VerificationScopeAdminUserBindingClear,
		VerificationScopeAdtyNoticeConfigure,
		VerificationScopeAdtySiteOwnerManage,
		VerificationScopeAdtyStaffCustomerManage,
		VerificationScopeAdtyTopUpRefund,
		VerificationScopeAdtyTopUpManualComplete,
		VerificationScopeAdtyTopUpManualRefundStep,
		VerificationScopeAdtyPaymentOrphanCredit,
		VerificationScopeAdtyPaymentOrphanResolve,
		VerificationScopeAdtyTopUpQuery,
		VerificationScopeAdtySiteEarningReview,
		VerificationScopeAdtyRootGiftGrant,
		VerificationScopeAdtyGiftFulfillmentReview,
		VerificationScopeAdtyAdminSiteMargin,
		VerificationScopeAdtySiteWithdrawalReview,
		VerificationScopeAdtySitePartnerReferral,
		VerificationScopeAdtyEpayChannelWrite,
		VerificationScopeAdtyPaymentSceneUpdate,
		VerificationScopeAdtyOwnerOrderRefund,
		VerificationScopeAdtyOwnerOrderRefundStep,
	}

	rootState := model.UserVerificationState{
		Role:        common.RoleRootUser,
		Status:      common.UserStatusEnabled,
		HasPassword: true,
		HasTwoFA:    false,
		HasEmail:    true,
	}
	for _, scope := range allScopes {
		state := rootState
		if scope == VerificationScopeTwoFADisable || scope == VerificationScopeTwoFABackupCodes {
			state.HasTwoFA = true
		}
		if scope == VerificationScopePasswordSet {
			state.HasPassword = false
		}
		if scope == VerificationScopeAccountDelete {
			state.Role = common.RoleCommonUser
		}
		_, policyErr := securityVerificationPolicy(scope, state)
		assert.NotErrorIs(t, policyErr, ErrProofScope, "scope %q must be registered in securityVerificationPolicy", scope)
	}

	// Verify the 3 previously broken Root financial scopes + payment/security-option scopes work via GetVerificationRequirements
	// for a browser session and are strictly rejected for PAT sessions.
	browserIdentity := AuthIdentity{
		UserID:          rootUser.Id,
		SessionID:       "sess-browser-1",
		UserAuthVersion: rootUser.AuthVersion,
		SessionVersion:  1,
	}
	patIdentity := AuthIdentity{
		UserID:          rootUser.Id,
		SessionID:       model.AccessTokenSessionID(42),
		UserAuthVersion: rootUser.AuthVersion,
		SessionVersion:  1,
	}

	rootBrowserOnlyScopes := []string{
		VerificationScopeAdtyAdminSiteMargin,
		VerificationScopeAdtySiteWithdrawalReview,
		VerificationScopeAdtySitePartnerReferral,
		VerificationScopeAdtyEpayChannelWrite,
		VerificationScopeAdtyPaymentSceneUpdate,
		VerificationScopeOptionSecurityUpdate,
	}
	for _, scope := range rootBrowserOnlyScopes {
		req, err := GetVerificationRequirements(browserIdentity, scope)
		require.NoError(t, err, "Root browser session must get verification requirements for %q", scope)
		require.NotEmpty(t, req.Methods, "scope %q must expose at least one verification method", scope)

		_, patErr := GetVerificationRequirements(patIdentity, scope)
		assert.Error(t, patErr, "PAT session must be denied for Root high-risk scope %q", scope)
	}

	// Root without 2FA retains email_code compatibility on high-risk scopes.
	reqNo2FA, err := GetVerificationRequirements(browserIdentity, VerificationScopeOptionSecurityUpdate)
	require.NoError(t, err)
	methodsNo2FA := make([]string, 0, len(reqNo2FA.Methods))
	for _, m := range reqNo2FA.Methods {
		methodsNo2FA = append(methodsNo2FA, m.Method)
	}
	assert.Contains(t, methodsNo2FA, VerificationMethodPassword)
	assert.Contains(t, methodsNo2FA, VerificationMethodEmailCode)

	// Once Root enables 2FA, high-risk scopes must NOT allow email_code bypass (only 2fa / password).
	require.NoError(t, db.Create(&model.TwoFA{
		UserId:    rootUser.Id,
		Secret:    "JBSWY3DPEHPK3PXP",
		IsEnabled: true,
	}).Error)
	reqWith2FA, err := GetVerificationRequirements(browserIdentity, VerificationScopeOptionSecurityUpdate)
	require.NoError(t, err)
	methodsWith2FA := make([]string, 0, len(reqWith2FA.Methods))
	for _, m := range reqWith2FA.Methods {
		methodsWith2FA = append(methodsWith2FA, m.Method)
	}
	assert.Contains(t, methodsWith2FA, VerificationMethodTwoFA)
	assert.Contains(t, methodsWith2FA, VerificationMethodPassword)
	assert.NotContains(t, methodsWith2FA, VerificationMethodEmailCode, "Root with 2FA enabled must not bypass high-risk verification via email_code")

	// Verify security-boundary option keys cover mail/origin/proxy/auth configuration.
	for _, key := range []string{"EmailProvider", "SMTPServer", "SMTPToken", "ResendApiKey", "ServerAddress", "PasswordLoginEnabled"} {
		assert.True(t, IsSecurityBoundaryOptionKey(key), "option %q must be treated as a security-boundary key", key)
	}
	assert.False(t, IsSecurityBoundaryOptionKey("Footer"))
}

func TestWave2ASiteInviteCloseTradeNoMaxLength(t *testing.T) {
	sum := sha256.Sum256([]byte("huge-close-batch-payload"))
	fullHash := hex.EncodeToString(sum[:])

	cases := []struct {
		hourSlot  string
		siteID    int
		inviteeID int
		batchHash string
	}{
		{"2026-11-29T08", 12, 345, fullHash[:16]},
		{"close-1795900800", 999999999, 999999999, fullHash[:16]},
		{"close-9999999999", 2147483647, 2147483647, fullHash},
		{"close-1795900800-extra-long-slot-identifier-for-stress-test", 999999999, 888888888, fullHash},
	}

	seen := make(map[string]struct{}, len(cases))
	for i, tc := range cases {
		tradeNo := adtySiteInviteConsumeTradeNo(tc.hourSlot, tc.siteID, tc.inviteeID, tc.batchHash)
		assert.NotEmpty(t, tradeNo)
		assert.LessOrEqual(t, len(tradeNo), 64, "case %d trade_no=%q exceeded 64 chars (len=%d)", i, tradeNo, len(tradeNo))
		_, dup := seen[tradeNo]
		assert.False(t, dup, "case %d collided on trade_no=%q", i, tradeNo)
		seen[tradeNo] = struct{}{}
	}
	// Deterministic output for identical inputs.
	a := adtySiteInviteConsumeTradeNo("close-1795900800", 999999999, 999999999, fullHash[:16])
	b := adtySiteInviteConsumeTradeNo("close-1795900800", 999999999, 999999999, fullHash[:16])
	assert.Equal(t, a, b)
}

func TestWave2AEdgeManifestSubdomainEnforcementMainHostAndBadCertETag(t *testing.T) {
	db := setupEdgeTestEnv(t, func(rs *adty_setting.ResellerSetting) {
		rs.RootDomains = []string{"adtyai-fz.top"}
		rs.EdgeMainSiteEnabled = true
		rs.EdgeMainSiteHost = "adtyai.com"
	})

	// Clear any cached bad-cert fingerprints before the test.
	adtyEdgeBadCertMu.Lock()
	adtyEdgeBadCertKeyFingerprints = map[string]struct{}{}
	adtyEdgeBadCertMu.Unlock()

	now := time.Unix(1795900800, 0)

	// 1. Even with 0 active subsites, platform_subdomains_enforced must be true,
	// platform_subdomains must serialize as a non-nil array containing adty-edge-probe.<root>.
	manifest, err := BuildAdtyEdgeManifest(context.Background(), now)
	require.NoError(t, err)
	assert.True(t, manifest.PlatformSubdomainsEnforced)
	assert.Contains(t, manifest.PlatformSubdomains, "adty-edge-probe.adtyai-fz.top")

	rawJSON, err := json.Marshal(manifest)
	require.NoError(t, err)
	var decoded map[string]any
	require.NoError(t, json.Unmarshal(rawJSON, &decoded))
	assert.Equal(t, true, decoded["platform_subdomains_enforced"])
	_, hasSubdomainsKey := decoded["platform_subdomains"]
	assert.True(t, hasSubdomainsKey, "platform_subdomains must never be omitted from JSON")

	// 2. A reseller custom domain matching EdgeMainSiteHost must never shadow main site IsMainSite=true.
	site := &model.AdtySite{
		Subdomain:   "shadow",
		RootDomain:  "adtyai-fz.top",
		Status:      model.AdtySiteStatusActive,
		OwnerUserId: 100,
	}
	require.NoError(t, db.Create(site).Error)
	require.NoError(t, db.Create(&model.AdtySiteDomain{
		SiteId:       site.Id,
		Hostname:     "adtyai.com",
		Role:         model.AdtySiteDomainRoleSite,
		Status:       model.AdtySiteDomainActive,
		ManagedBy:    "owner",
		DesiredState: "serve",
	}).Error)

	// 3. Insert a corrupted/undecryptable cert row for a custom domain and verify Stage1/Stage2 ETag converges.
	require.NoError(t, db.Create(&model.AdtySiteDomain{
		SiteId:       site.Id,
		Hostname:     "badcert.example.org",
		Role:         model.AdtySiteDomainRoleSite,
		Status:       model.AdtySiteDomainActive,
		ManagedBy:    "owner",
		DesiredState: "serve",
	}).Error)
	require.NoError(t, db.Create(&model.AdtyEdgeCert{
		Environment:  model.AdtyEdgeACMEEnvProduction,
		CertName:     "badcert.example.org",
		Kind:         model.AdtyEdgeCertKindCustom,
		Status:       model.AdtyEdgeCertStatusReady,
		CertPEM:      "-----BEGIN CERTIFICATE-----\nINVALID\n-----END CERTIFICATE-----",
		KeyEncrypted: "not-valid-ciphertext-payload",
		NotAfter:     now.Add(30 * 24 * time.Hour).Unix(),
	}).Error)

	manifest1, ver1, unchanged1, err := BuildAdtyEdgeManifestIfModified(context.Background(), now, "")
	require.NoError(t, err)
	assert.False(t, unchanged1)
	require.NotNil(t, manifest1)
	require.NotEmpty(t, ver1)

	mainCount := 0
	for _, cd := range manifest1.CustomDomains {
		if cd.Hostname == "adtyai.com" {
			mainCount++
			assert.True(t, cd.IsMainSite, "main site entry must keep IsMainSite=true")
		}
		if cd.Hostname == "badcert.example.org" {
			assert.Equal(t, "passthrough_cf", cd.Action, "corrupted cert must fall back to passthrough_cf")
		}
	}
	assert.Equal(t, 1, mainCount, "custom domain matching EdgeMainSiteHost must not shadow or duplicate main site")

	// Second call with ETag from manifest1 must converge to 304 (unchanged=true) without oscillating.
	manifest2, ver2, unchanged2, err := BuildAdtyEdgeManifestIfModified(context.Background(), now, fmt.Sprintf(`"%s"`, ver1))
	require.NoError(t, err)
	assert.True(t, unchanged2, "second manifest fetch with matching ETag must return 304 even with a corrupted cert row")
	assert.Nil(t, manifest2)
	assert.Equal(t, ver1, ver2)
}
