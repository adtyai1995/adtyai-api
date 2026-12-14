package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/gin-gonic/gin"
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
		VerificationScopeTaskPluginWrite,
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
		VerificationScopeAdtyTopUpManualComplete,
		VerificationScopeAdtyPaymentOrphanCredit,
		VerificationScopeAdtyPaymentOrphanResolve,
		VerificationScopeAdtyTopUpQuery,
		VerificationScopeAdtySiteEarningReview,
		VerificationScopeTaskBillingResolve,
		VerificationScopeAdtyGiftFulfillmentReview,
		VerificationScopeAdtyAdminSiteMargin,
		VerificationScopeAdtySiteWithdrawalReview,
		VerificationScopeAdtySitePartnerReferral,
		VerificationScopeAdtyEpayChannelWrite,
		VerificationScopeAdtyEpayChannelStatus,
		VerificationScopeAdtyPaymentSceneUpdate,
		VerificationScopeAdtyReferralAdminWrite,
		VerificationScopeAdtyAdminDataRetention,
		VerificationScopeAdtyAdminPricingPolicy,
		VerificationScopeAdtyAdminVoucherIssue,
		VerificationScopeAdtyAdminSiteLifecycle,
		VerificationScopeAdtyAdminResellerSettings,
		VerificationScopeAdtyAdminWithdrawSettings,
		VerificationScopeAdtyAdminBonusMethodWrite,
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
		VerificationScopeTaskBillingResolve,
		VerificationScopeAdtyAdminSiteMargin,
		VerificationScopeAdtySiteWithdrawalReview,
		VerificationScopeAdtySitePartnerReferral,
		VerificationScopeAdtyEpayChannelWrite,
		VerificationScopeAdtyEpayChannelStatus,
		VerificationScopeAdtyPaymentSceneUpdate,
		VerificationScopeAdtyReferralAdminWrite,
		VerificationScopeOptionSecurityUpdate,
		VerificationScopeTaskPluginWrite,
		VerificationScopeAdtyAdminDataRetention,
		VerificationScopeAdtyAdminPricingPolicy,
		VerificationScopeAdtyAdminVoucherIssue,
		VerificationScopeAdtyAdminSiteLifecycle,
		VerificationScopeAdtyAdminResellerSettings,
		VerificationScopeAdtyAdminWithdrawSettings,
		VerificationScopeAdtyAdminBonusMethodWrite,
	}
	for _, scope := range rootBrowserOnlyScopes {
		patScope, listed := AccessTokenVerificationScope(scope)
		assert.True(t, listed, "scope %q must be registered in accessTokenVerificationScopes", scope)
		assert.Equal(t, "", patScope, "Root browser-only scope %q must register empty PAT scope", scope)

		req, err := GetVerificationRequirements(browserIdentity, scope)
		require.NoError(t, err, "Root browser session must get verification requirements for %q", scope)
		require.NotEmpty(t, req.Methods, "scope %q must expose at least one verification method", scope)

		_, patErr := GetVerificationRequirements(patIdentity, scope)
		assert.Error(t, patErr, "PAT session must be denied for Root high-risk scope %q", scope)
	}

	// Root MUST NEVER degrade to email_code on high-risk scopes, even when 2FA is not enrolled (P1-9).
	rootNoEmailScopes := []string{
		VerificationScopeTaskBillingResolve,
		VerificationScopeOptionSecurityUpdate,
		VerificationScopeTaskPluginWrite,
		VerificationScopeAdtyAdminVoucherIssue,
		VerificationScopeAdtyAdminSiteLifecycle,
		VerificationScopeAdtyAdminResellerSettings,
		VerificationScopeAdtyAdminWithdrawSettings,
		VerificationScopeAdtyAdminBonusMethodWrite,
		VerificationScopeChannelKeyRead,
		VerificationScopeAccessTokenGenerate,
		VerificationScopeAccessTokenUpdate,
		VerificationScopeAccessTokenRevoke,
		VerificationScopeAccountBind,
		VerificationScopePasswordChange,
		VerificationScopeTwoFASetup,
		VerificationScopeAPIKeyRead,
	}
	for _, scope := range rootNoEmailScopes {
		reqNo2FA, err := GetVerificationRequirements(browserIdentity, scope)
		require.NoError(t, err, "Root without 2FA should still retrieve step-up methods for %q", scope)
		methodsNo2FA := make([]string, 0, len(reqNo2FA.Methods))
		for _, m := range reqNo2FA.Methods {
			methodsNo2FA = append(methodsNo2FA, m.Method)
		}
		assert.Contains(t, methodsNo2FA, VerificationMethodPassword, "scope %q must keep password step-up for Root", scope)
		assert.NotContains(t, methodsNo2FA, VerificationMethodEmailCode, "Root without 2FA must not use email_code on high-risk scope %q", scope)

		_, emailErr := RequireVerificationMethod(browserIdentity, scope, VerificationMethodEmailCode)
		assert.ErrorIs(t, emailErr, ErrProofMethod, "Root email_code verification must be rejected on %q", scope)
	}

	// Non-Root users still retain email_code on personal security scopes such as PAT generation.
	commonUser := &model.User{
		Username:    "wave2a_common",
		Password:    "$2a$10$abcdefghijklmnopqrstuv",
		Email:       "common@example.com",
		Role:        common.RoleCommonUser,
		Status:      common.UserStatusEnabled,
		AuthVersion: 1,
	}
	require.NoError(t, db.Create(commonUser).Error)
	commonIdentity := AuthIdentity{
		UserID:          commonUser.Id,
		SessionID:       "sess-common-1",
		UserAuthVersion: commonUser.AuthVersion,
		SessionVersion:  1,
	}
	commonReq, err := GetVerificationRequirements(commonIdentity, VerificationScopeAccessTokenGenerate)
	require.NoError(t, err)
	commonMethods := make([]string, 0, len(commonReq.Methods))
	for _, m := range commonReq.Methods {
		commonMethods = append(commonMethods, m.Method)
	}
	assert.Contains(t, commonMethods, VerificationMethodEmailCode)

	// Enrolled Root accounts must use 2FA for these high-risk operations.
	require.NoError(t, db.Create(&model.TwoFA{
		UserId:    rootUser.Id,
		Secret:    "JBSWY3DPEHPK3PXP",
		IsEnabled: true,
	}).Error)
	for _, scope := range []string{VerificationScopeOptionSecurityUpdate, VerificationScopeAccessTokenGenerate} {
		reqWith2FA, err := GetVerificationRequirements(browserIdentity, scope)
		require.NoError(t, err)
		methodsWith2FA := make([]string, 0, len(reqWith2FA.Methods))
		for _, m := range reqWith2FA.Methods {
			methodsWith2FA = append(methodsWith2FA, m.Method)
		}
		assert.Contains(t, methodsWith2FA, VerificationMethodTwoFA)
		assert.NotContains(t, methodsWith2FA, VerificationMethodPassword)
		_, passwordErr := RequireVerificationMethod(browserIdentity, scope, VerificationMethodPassword)
		assert.ErrorIs(t, passwordErr, ErrProofMethod, "scope %q must reject password fallback", scope)
		assert.NotContains(t, methodsWith2FA, VerificationMethodEmailCode, "Root with 2FA enabled must not bypass high-risk verification via email_code on %q", scope)
	}

	// Verify security-boundary option keys cover mail/origin/proxy/auth and BEpusdt payment gateway configuration (P1-10).
	for _, key := range []string{
		"EmailProvider", "SMTPServer", "SMTPToken", "ResendApiKey", "ServerAddress", "PasswordLoginEnabled",
		"adty_bepusdt.enabled", "adty_bepusdt.base_url", "adty_bepusdt.secret", "adty_bepusdt.trade_types",
	} {
		assert.True(t, IsSecurityBoundaryOptionKey(key), "option %q must be treated as a security-boundary key", key)
	}
	assert.False(t, IsSecurityBoundaryOptionKey("Footer"))
}

func TestWave2AControlPlaneStepUpScopesBindingAndAuthz(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.TwoFA{}, &model.UserSession{}, &model.AuthFlow{}, &model.UserAccessToken{}))

	oldDB := model.DB
	oldSecret := common.SessionSecret
	oldRedis := common.RedisEnabled
	oldPassLogin := common.PasswordLoginEnabled
	model.DB = db
	common.SessionSecret = "wave2a-control-plane-stepup-secret"
	common.RedisEnabled = false
	common.PasswordLoginEnabled = true
	t.Cleanup(func() {
		model.DB = oldDB
		common.SessionSecret = oldSecret
		common.RedisEnabled = oldRedis
		common.PasswordLoginEnabled = oldPassLogin
		_ = sqlDB.Close()
	})
	InitAdtyHooks()

	// 1. Strict context binding, normalization, and invalid-input rejection for all 6 scopes.
	t.Run("task_plugin.write", func(t *testing.T) {
		shaA := fmt.Sprintf("%x", sha256.Sum256([]byte("plugin-a")))
		shaB := fmt.Sprintf("%x", sha256.Sum256([]byte("plugin-b")))
		createOp := TaskPluginUploadOperation("create", shaA)
		assert.JSONEq(t, fmt.Sprintf(`{"action":"create","source_sha256":%q}`, shaA), string(createOp.Context))
		createBind, err := BindVerificationOperation(createOp)
		require.NoError(t, err)

		createOmitted, err := BindVerificationOperation(VerificationOperation{
			Scope:   VerificationScopeTaskPluginWrite,
			Context: json.RawMessage(fmt.Sprintf(`{"action":" CREATE ","source_sha256":%q}`, strings.ToUpper(shaA))),
		})
		require.NoError(t, err)
		assert.Equal(t, createBind.ContextHash, createOmitted.ContextHash)

		updateBind, err := BindVerificationOperation(TaskPluginUploadOperation("update", shaA))
		require.NoError(t, err)
		assert.NotEqual(t, createBind.ContextHash, updateBind.ContextHash)

		diffHashBind, err := BindVerificationOperation(TaskPluginUploadOperation("create", shaB))
		require.NoError(t, err)
		assert.NotEqual(t, createBind.ContextHash, diffHashBind.ContextHash)

		actBind, err := BindVerificationOperation(TaskPluginVersionOperation("activate", "hailuo", "1.0.0"))
		require.NoError(t, err)
		actRaw, err := BindVerificationOperation(VerificationOperation{
			Scope:   VerificationScopeTaskPluginWrite,
			Context: json.RawMessage(`{"action":"ACTIVATE","key":" hailuo ","version":" 1.0.0 "}`),
		})
		require.NoError(t, err)
		assert.Equal(t, actBind.ContextHash, actRaw.ContextHash)

		actOther, err := BindVerificationOperation(TaskPluginVersionOperation("activate", "vidu", "1.0.0"))
		require.NoError(t, err)
		assert.NotEqual(t, actBind.ContextHash, actOther.ContextHash)

		for _, bad := range []string{
			`{}`,
			`{"action":"create"}`,
			`{"action":"create","source_sha256":"not-hex"}`,
			`{"action":"create","key":"demo","source_sha256":"` + shaA + `"}`,
			`{"action":"update","key":"demo","source_sha256":"` + shaA + `"}`,
			`{"action":"activate","key":""}`,
			`{"action":"activate","key":"hailuo"}`,
			`{"action":"activate","key":"   ","version":"1.0.0"}`,
			`{"action":"activate"}`,
			`{"action":"delete","key":"demo"}`,
			`{"action":"create","key":null}`,
			`{"action":"create","source_sha256":"` + shaA + `","extra":"x"}`,
		} {
			_, bindErr := BindVerificationOperation(VerificationOperation{
				Scope:   VerificationScopeTaskPluginWrite,
				Context: json.RawMessage(bad),
			})
			assert.ErrorIs(t, bindErr, ErrVerificationContextInvalid, "context=%s", bad)
		}
	})

	t.Run("adty.admin.voucher.issue", func(t *testing.T) {
		op := AdtyAdminVoucherIssueOperation("main_user", "25", 1, 0, 0)
		assert.JSONEq(t, `{"action":"issue","purpose":"main_user","amount_usd":"25","count":1}`, string(op.Context))
		b1, err := BindVerificationOperation(op)
		require.NoError(t, err)
		b2, err := BindVerificationOperation(VerificationOperation{
			Scope:   VerificationScopeAdtyAdminVoucherIssue,
			Context: json.RawMessage(`{"action":" ISSUE ","purpose":"MAIN_USER","amount_usd":"25.00","count":1}`),
		})
		require.NoError(t, err)
		assert.Equal(t, b1.ContextHash, b2.ContextHash)

		limBind, err := BindVerificationOperation(AdtyAdminVoucherLimitOperation("500"))
		require.NoError(t, err)
		assert.NotEqual(t, b1.ContextHash, limBind.ContextHash)

		freezeBind, err := BindVerificationOperation(AdtyAdminVoucherActionOperation("freeze", 7))
		require.NoError(t, err)
		cancelBind, err := BindVerificationOperation(AdtyAdminVoucherActionOperation("cancel", 7))
		require.NoError(t, err)
		assert.NotEqual(t, freezeBind.ContextHash, cancelBind.ContextHash)

		for _, bad := range []string{
			`{}`,
			`{"action":"issue"}`,
			`{"action":"cancel"}`,
			`{"action":"cancel","voucher_id":0}`,
			`{"action":"limit","limit_usd":"-1"}`,
			`{"action":"issue","purpose":"main_user","amount_usd":"25","count":1,"extra":1}`,
			`{"action":null}`,
		} {
			_, bindErr := BindVerificationOperation(VerificationOperation{
				Scope:   VerificationScopeAdtyAdminVoucherIssue,
				Context: json.RawMessage(bad),
			})
			assert.ErrorIs(t, bindErr, ErrVerificationContextInvalid, "context=%s", bad)
		}
	})

	t.Run("adty.admin.site.lifecycle", func(t *testing.T) {
		tiersOp := AdtyAdminSiteLifecycleOperation(0, "tiers_update")
		assert.JSONEq(t, `{"site_id":0,"action":"tiers_update"}`, string(tiersOp.Context))
		tiersBind, err := BindVerificationOperation(tiersOp)
		require.NoError(t, err)
		tiersOmitted, err := BindVerificationOperation(VerificationOperation{
			Scope:   VerificationScopeAdtyAdminSiteLifecycle,
			Context: json.RawMessage(`{"action":"tiers_update"}`),
		})
		require.NoError(t, err)
		assert.Equal(t, tiersBind.ContextHash, tiersOmitted.ContextHash)

		closeBind, err := BindVerificationOperation(AdtyAdminSiteLifecycleOperation(9, "close"))
		require.NoError(t, err)
		delBind, err := BindVerificationOperation(AdtyAdminSiteLifecycleOperation(9, "delete"))
		require.NoError(t, err)
		assert.NotEqual(t, closeBind.ContextHash, delBind.ContextHash)

		for _, bad := range []string{
			`{}`,
			`{"site_id":0,"action":"create"}`,
			`{"site_id":1,"action":"tiers_update"}`,
			`{"site_id":-1,"action":"tiers_update"}`,
			`{"site_id":0,"action":"close"}`,
			`{"site_id":0,"action":"delete"}`,
			`{"site_id":-2,"action":"delete"}`,
			`{"action":"close"}`,
			`{"site_id":null,"action":"tiers_update"}`,
			`{"site_id":9,"action":"pause"}`,
			`{"site_id":9,"action":"close","extra":true}`,
		} {
			_, bindErr := BindVerificationOperation(VerificationOperation{
				Scope:   VerificationScopeAdtyAdminSiteLifecycle,
				Context: json.RawMessage(bad),
			})
			assert.ErrorIs(t, bindErr, ErrVerificationContextInvalid, "context=%s", bad)
		}
	})

	t.Run("adty.admin.site_create", func(t *testing.T) {
		createOp := AdtyAdminSiteCreateOperation(AdtyAdminSiteCreateContext{
			OwnerUsername: "newowner1",
			Subdomain:     "ShopOne",
			RootDomain:    "SITES.EXAMPLE.COM",
			CostFactor:    "0.850000",
			TierCode:      "std",
			TierMode:      "AUTO",
			ReferrerCode:  "ref88",
			ReferrerRate:  "5.50",
		})
		b1, err := BindVerificationOperation(createOp)
		require.NoError(t, err)
		b2, err := BindVerificationOperation(VerificationOperation{
			Scope:   VerificationScopeAdtyAdminSiteCreate,
			Context: json.RawMessage(`{"owner_username":" newowner1 ","subdomain":"shopone","root_domain":"sites.example.com","cost_factor":"0.85","tier_code":"std","tier_mode":"auto","referrer_code":"REF88","referrer_rate":"5.5"}`),
		})
		require.NoError(t, err)
		assert.Equal(t, b1.ContextHash, b2.ContextHash)

		tampered, err := BindVerificationOperation(AdtyAdminSiteCreateOperation(AdtyAdminSiteCreateContext{
			OwnerUsername: "newowner1",
			Subdomain:     "shopone",
			RootDomain:    "sites.example.com",
			CostFactor:    "0.5",
			TierCode:      "std",
			TierMode:      "auto",
			ReferrerCode:  "REF88",
			ReferrerRate:  "5.5",
		}))
		require.NoError(t, err)
		assert.NotEqual(t, b1.ContextHash, tampered.ContextHash)
	})

	t.Run("adty.admin.reseller.settings_and_withdraw.settings", func(t *testing.T) {
		for _, tc := range []struct {
			scope string
			op    VerificationOperation
		}{
			{VerificationScopeAdtyAdminResellerSettings, AdtyAdminResellerSettingsOperation()},
			{VerificationScopeAdtyAdminWithdrawSettings, AdtyAdminWithdrawSettingsOperation()},
		} {
			assert.JSONEq(t, `{"action":"update"}`, string(tc.op.Context))
			b1, err := BindVerificationOperation(tc.op)
			require.NoError(t, err)
			b2, err := BindVerificationOperation(VerificationOperation{
				Scope:   tc.scope,
				Context: json.RawMessage(`{"action":" UPDATE "}`),
			})
			require.NoError(t, err)
			assert.Equal(t, b1.ContextHash, b2.ContextHash)

			for _, bad := range []string{`{}`, `{"action":"delete"}`, `{"action":"update","extra":1}`, `{"action":null}`} {
				_, bindErr := BindVerificationOperation(VerificationOperation{
					Scope:   tc.scope,
					Context: json.RawMessage(bad),
				})
				assert.ErrorIs(t, bindErr, ErrVerificationContextInvalid, "scope=%s context=%s", tc.scope, bad)
			}
		}
	})

	t.Run("adty.admin.bonus_method.write", func(t *testing.T) {
		mainOp := AdtyAdminBonusMethodWriteOperation(0, "main_rates")
		assert.JSONEq(t, `{"site_id":0,"action":"main_rates"}`, string(mainOp.Context))
		mainBind, err := BindVerificationOperation(mainOp)
		require.NoError(t, err)
		mainOmitted, err := BindVerificationOperation(VerificationOperation{
			Scope:   VerificationScopeAdtyAdminBonusMethodWrite,
			Context: json.RawMessage(`{"action":"MAIN_RATES"}`),
		})
		require.NoError(t, err)
		assert.Equal(t, mainBind.ContextHash, mainOmitted.ContextHash)

		fillBind, err := BindVerificationOperation(AdtyAdminBonusMethodWriteOperation(12, "margin_fill"))
		require.NoError(t, err)
		assert.NotEqual(t, mainBind.ContextHash, fillBind.ContextHash)

		for _, bad := range []string{
			`{}`,
			`{"site_id":5,"action":"main_rates"}`,
			`{"site_id":-1,"action":"main_rates"}`,
			`{"site_id":0,"action":"margin_fill"}`,
			`{"site_id":-3,"action":"margin_fill"}`,
			`{"action":"margin_fill"}`,
			`{"site_id":null,"action":"main_rates"}`,
			`{"site_id":12,"action":"other"}`,
			`{"site_id":12,"action":"margin_fill","extra":1}`,
		} {
			_, bindErr := BindVerificationOperation(VerificationOperation{
				Scope:   VerificationScopeAdtyAdminBonusMethodWrite,
				Context: json.RawMessage(bad),
			})
			assert.ErrorIs(t, bindErr, ErrVerificationContextInvalid, "context=%s", bad)
		}
	})

	// 2. Role isolation (Root-only), PAT prohibition, and Root email_code prohibition across all 6 scopes.
	rootPassHash, err := common.HashAccountPassword("Wave2RootPass!123")
	require.NoError(t, err)
	now := time.Now().Unix()
	rootUser := model.User{Username: "w2_root", Password: rootPassHash, Email: "w2root@example.com", Role: common.RoleRootUser, Status: common.UserStatusEnabled, AuthVersion: 1}
	adminUser := model.User{Username: "w2_admin", Password: rootPassHash, Email: "w2admin@example.com", Role: common.RoleAdminUser, Status: common.UserStatusEnabled, AuthVersion: 1}
	commonUser := model.User{Username: "w2_common", Password: rootPassHash, Email: "w2user@example.com", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, AuthVersion: 1}
	require.NoError(t, db.Create(&rootUser).Error)
	require.NoError(t, db.Create(&adminUser).Error)
	require.NoError(t, db.Create(&commonUser).Error)

	for _, u := range []model.User{rootUser, adminUser, commonUser} {
		require.NoError(t, db.Create(&model.UserSession{
			SID:             fmt.Sprintf("sess-u-%d", u.Id),
			UserID:          u.Id,
			Version:         1,
			UserAuthVersion: u.AuthVersion,
			Status:          model.UserSessionStatusActive,
			RefreshHash:     fmt.Sprintf("%064d", u.Id),
			LoginMethod:     "password",
			CreatedAt:       now,
			LastActiveAt:    now,
			ExpiresAt:       now + 3600,
		}).Error)
	}

	rootID := AuthIdentity{UserID: rootUser.Id, SessionID: fmt.Sprintf("sess-u-%d", rootUser.Id), UserAuthVersion: 1, SessionVersion: 1}
	adminID := AuthIdentity{UserID: adminUser.Id, SessionID: fmt.Sprintf("sess-u-%d", adminUser.Id), UserAuthVersion: 1, SessionVersion: 1}
	userID := AuthIdentity{UserID: commonUser.Id, SessionID: fmt.Sprintf("sess-u-%d", commonUser.Id), UserAuthVersion: 1, SessionVersion: 1}
	rootPAT := AuthIdentity{UserID: rootUser.Id, SessionID: model.AccessTokenSessionID(99), UserAuthVersion: 1, SessionVersion: 1}

	ops := []VerificationOperation{
		TaskPluginUploadOperation("create", fmt.Sprintf("%x", sha256.Sum256([]byte("plugin-root")))),
		AdtyAdminVoucherIssueOperation("main_user", "10", 1, 0, 0),
		AdtyAdminSiteLifecycleOperation(0, "tiers_update"),
		AdtyAdminSiteCreateOperation(AdtyAdminSiteCreateContext{OwnerUsername: "w2create"}),
		AdtyAdminPartnerLeadApproveOperation(AdtyAdminPartnerLeadApproveContext{LeadID: 1}),
		AdtyAdminResellerSettingsOperation(),
		AdtyAdminWithdrawSettingsOperation(),
		AdtyAdminBonusMethodWriteOperation(0, "main_rates"),
		AdtyAdminDataRetentionOperation(),
		AdtyAdminPricingPolicyOperation("model_pricing", 0),
	}
	for _, op := range ops {
		assert.True(t, isRootHighRiskVerificationScope(op.Scope), "scope %q must be Root high-risk", op.Scope)

		_, adminErr := GetVerificationRequirements(adminID, op.Scope)
		assert.ErrorIs(t, adminErr, ErrVerificationForbidden, "Admin must be forbidden on %q", op.Scope)
		_, userErr := GetVerificationRequirements(userID, op.Scope)
		assert.ErrorIs(t, userErr, ErrVerificationForbidden, "CommonUser must be forbidden on %q", op.Scope)

		_, patVerifyErr := VerifySecurityInput(rootPAT, VerificationInput{
			Method:   VerificationMethodPassword,
			Password: "Wave2RootPass!123",
			Scope:    op.Scope,
			Context:  op.Context,
		})
		assert.ErrorIs(t, patVerifyErr, ErrVerificationForbidden, "PAT must be rejected on VerifySecurityInput for %q", op.Scope)

		_, emailErr := VerifySecurityInput(rootID, VerificationInput{
			Method:  VerificationMethodEmailCode,
			Code:    "123456",
			Scope:   op.Scope,
			Context: op.Context,
		})
		assert.ErrorIs(t, emailErr, ErrProofMethod, "Root email_code must be rejected on %q", op.Scope)

		proof, err := VerifySecurityInput(rootID, VerificationInput{
			Method:   VerificationMethodPassword,
			Password: "Wave2RootPass!123",
			Scope:    op.Scope,
			Context:  op.Context,
		})
		require.NoError(t, err, "Root password step-up must succeed for %q", op.Scope)
		require.NotEmpty(t, proof.ProofToken)

		_, consumeErr := ConsumeOperationProof(proof.ProofToken, rootID, op)
		require.NoError(t, consumeErr, "First proof consumption must succeed for %q", op.Scope)

		_, replayErr := ConsumeOperationProof(proof.ProofToken, rootID, op)
		assert.ErrorIs(t, replayErr, ErrProofConsumed, "Replaying consumed proof must fail for %q", op.Scope)
	}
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

	// 2. A valid main hostname is unique. An old conflicting binding must
	// withdraw it altogether, never reclassify it as a tenant website.
	require.Len(t, manifest.CustomDomains, 1)
	assert.Equal(t, "adtyai.com", manifest.MainSiteHost)
	assert.Equal(t, manifest.MainSiteHost, manifest.CustomDomains[0].Hostname)
	assert.True(t, manifest.CustomDomains[0].IsMainSite)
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

	assert.Empty(t, manifest1.MainSiteHost)
	assert.NotEqual(t, manifest.Version, ver1)
	require.Len(t, manifest1.CustomDomains, 1)
	assert.Equal(t, "badcert.example.org", manifest1.CustomDomains[0].Hostname)
	assert.False(t, manifest1.CustomDomains[0].IsMainSite)
	assert.Equal(t, "passthrough_cf", manifest1.CustomDomains[0].Action, "corrupted cert must fall back to passthrough_cf")

	// Second call with ETag from manifest1 must converge to 304 (unchanged=true) without oscillating.
	manifest2, ver2, unchanged2, err := BuildAdtyEdgeManifestIfModified(context.Background(), now, fmt.Sprintf(`"%s"`, ver1))
	require.NoError(t, err)
	assert.True(t, unchanged2, "second manifest fetch with matching ETag must return 304 even with a corrupted cert row")
	assert.Nil(t, manifest2)
	assert.Equal(t, ver1, ver2)
}

func TestP111SiteOwnerCacheInvalidatedOnLifecycleChanges(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	require.NoError(t, db.AutoMigrate(
		&model.User{},
		&model.UserSession{},
		&model.Token{},
		&model.AdtySite{},
		&model.AdtySiteDomain{},
		&model.AdtySiteCustomer{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.AdtyAccount{},
		&model.AdtySiteEarningDaily{},
		&model.AdtySiteEarningEvent{},
		&model.AdtyTeam{},
		&model.AdtyTeamMember{},
		&model.AdtyTicket{},
		&model.AdtyTicketMessage{},
		&model.AdtyNotificationPublication{},
		&model.AdtySitePrice{},
		&model.AdtySiteStaff{},
		&model.AdtyVoucher{},
		&model.ReferralCommission{},
		&model.AdtyOutboxDelivery{},
		&model.AuditLog{},
		&model.AuditIntent{},
	))

	oldDB, oldLogDB := model.DB, model.LOG_DB
	oldRedis := common.RedisEnabled
	oldForce := adtySiteOwnerCacheForceTest.Swap(true)
	model.DB = db
	model.LOG_DB = db
	common.RedisEnabled = false
	InvalidateAdtySiteOwnerCache(0)
	InvalidateAdtySiteCache()
	t.Cleanup(func() {
		InvalidateAdtySiteOwnerCache(0)
		InvalidateAdtySiteCache()
		adtySiteOwnerCacheForceTest.Store(oldForce)
		model.DB = oldDB
		model.LOG_DB = oldLogDB
		common.RedisEnabled = oldRedis
		_ = sqlDB.Close()
	})

	owner := model.User{
		Username:    "p111_owner",
		Role:        common.RoleCommonUser,
		Status:      common.UserStatusEnabled,
		AuthVersion: 1,
	}
	require.NoError(t, db.Create(&owner).Error)

	// Warm negative cache before site exists.
	strictBefore, err := AdtyIsSiteOwnerStrict(owner.Id)
	require.NoError(t, err)
	assert.False(t, strictBefore)

	// Approve pending site -> must evict cached false so strict/active immediately read true.
	pendingSite := model.AdtySite{
		OwnerUserId: owner.Id,
		Subdomain:   "p111shop",
		RootDomain:  "sites.example.invalid",
		Status:      model.AdtySiteStatusPending,
	}
	require.NoError(t, db.Create(&pendingSite).Error)
	oldRS := *adty_setting.GetResellerSetting()
	t.Cleanup(func() {
		InvalidateAdtySiteCache()
		_ = oldRS
	})
	InvalidateAdtySiteOwnerCache(owner.Id)

	// Transition active site to hard-deleted via DeleteAdtySiteWithAudit -> cache must immediately become false.
	require.NoError(t, db.Model(&model.AdtySite{}).Where("id = ?", pendingSite.Id).Update("status", model.AdtySiteStatusActive).Error)
	InvalidateAdtySiteOwnerCache(owner.Id)
	strictActive, err := AdtyIsSiteOwnerStrict(owner.Id)
	require.NoError(t, err)
	assert.True(t, strictActive)
	activeNow, err := AdtyIsActiveSiteOwnerStrict(owner.Id)
	require.NoError(t, err)
	assert.True(t, activeNow)

	mode, _, err := DeleteAdtySiteWithAudit(pendingSite.Id, 1, "test hard delete cache invalidation")
	require.NoError(t, err)
	assert.Equal(t, "hard_deleted", mode)

	strictAfterDelete, err := AdtyIsSiteOwnerStrict(owner.Id)
	require.NoError(t, err)
	assert.False(t, strictAfterDelete, "owner cache must be invalidated immediately after site hard delete")
	activeAfterDelete, err := AdtyIsActiveSiteOwnerStrict(owner.Id)
	require.NoError(t, err)
	assert.False(t, activeAfterDelete, "active owner cache must be invalidated immediately after site hard delete")

	// Re-create active site, warm cache, and close immediately -> cache must immediately become false.
	closingSite := model.AdtySite{
		OwnerUserId: owner.Id,
		Subdomain:   "p111close",
		RootDomain:  "sites.example.invalid",
		Status:      model.AdtySiteStatusActive,
	}
	require.NoError(t, db.Create(&closingSite).Error)
	InvalidateAdtySiteOwnerCache(owner.Id)
	strictBeforeClose, err := AdtyIsSiteOwnerStrict(owner.Id)
	require.NoError(t, err)
	assert.True(t, strictBeforeClose)

	_, _, _, err = ScheduleAdtySiteCloseWithAudit(closingSite.Id, 1, AdtySiteClosePlan{Immediate: true, Reason: "test immediate close"})
	require.NoError(t, err)

	strictAfterClose, err := AdtyIsSiteOwnerStrict(owner.Id)
	require.NoError(t, err)
	assert.False(t, strictAfterClose, "owner cache must be invalidated immediately after site close")
	activeAfterClose, err := AdtyIsActiveSiteOwnerStrict(owner.Id)
	require.NoError(t, err)
	assert.False(t, activeAfterClose, "active owner cache must be invalidated immediately after site close")

	// rules/05 §3: a scheduled (non-immediate) close keeps at least 7 days of notice even
	// when an older stored setting says 0 days.
	require.NoError(t, config.UpdateConfigFromMap(config.GlobalConfig.Get(adty_setting.ResellerSettingModule), map[string]string{"close_notice_days": "0"}))
	t.Cleanup(func() {
		_ = config.UpdateConfigFromMap(config.GlobalConfig.Get(adty_setting.ResellerSettingModule), map[string]string{"close_notice_days": "7"})
	})
	noticeSite := model.AdtySite{OwnerUserId: owner.Id, Subdomain: "p111notice", RootDomain: "sites.example.invalid", Status: model.AdtySiteStatusActive}
	require.NoError(t, db.Create(&noticeSite).Error)
	before := time.Now().Unix()
	scheduled, _, _, err := ScheduleAdtySiteCloseWithAudit(noticeSite.Id, 1, AdtySiteClosePlan{Reason: "notice period check"})
	require.NoError(t, err)
	assert.GreaterOrEqual(t, scheduled.CloseExecuteAt, before+int64(adty_setting.MinCloseNoticeDays)*86400)
}

func TestP219SubsiteTwoFAIssuerTicketPrefixAndStatusCleanup(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.TwoFA{}, &model.UserSession{}, &model.AuthFlow{}, &model.AdtySite{}, &model.AdtySiteDomain{}))

	oldDB := model.DB
	oldSysName := common.SystemName
	oldSecret := common.SessionSecret
	oldRedis := common.RedisEnabled
	oldPassLogin := common.PasswordLoginEnabled
	model.DB = db
	common.SystemName = "MainPlatformSecretName"
	common.SessionSecret = "test-secret-twofa-issuer-p219"
	common.RedisEnabled = false
	common.PasswordLoginEnabled = true
	InvalidateAdtySiteCache()
	t.Cleanup(func() {
		model.DB = oldDB
		common.SystemName = oldSysName
		common.SessionSecret = oldSecret
		common.RedisEnabled = oldRedis
		common.PasswordLoginEnabled = oldPassLogin
		InvalidateAdtySiteCache()
		_ = sqlDB.Close()
	})

	brandJSON, err := common.Marshal(AdtySiteBrandInput{Name: "SubBrandCloud"})
	require.NoError(t, err)
	subSite := model.AdtySite{
		OwnerUserId: 900,
		Subdomain:   "subbrand",
		RootDomain:  "sites.example.invalid",
		Status:      model.AdtySiteStatusActive,
		Brand:       string(brandJSON),
	}
	require.NoError(t, db.Create(&subSite).Error)
	InvalidateAdtySiteCache()

	passHash, err := common.HashAccountPassword("SubsiteUserPass123!")
	require.NoError(t, err)
	subUser := model.User{
		Username:    "sub_alice",
		Password:    passHash,
		Role:        common.RoleCommonUser,
		Status:      common.UserStatusEnabled,
		SiteId:      subSite.Id,
		AuthVersion: 1,
	}
	require.NoError(t, db.Create(&subUser).Error)
	bundle, err := CreateLoginSessionOnSite(subUser.Id, subSite.Id, "password", "127.0.0.1", "twofa-test")
	require.NoError(t, err)
	subIdentity, _, err := ParseDashboardAccessToken(bundle.AccessToken)
	require.NoError(t, err)
	proof, err := VerifySecurityInput(subIdentity, VerificationInput{
		Method:   VerificationMethodPassword,
		Password: "SubsiteUserPass123!",
		Scope:    VerificationScopeTwoFASetup,
		SiteID:   subSite.Id,
	})
	require.NoError(t, err)
	authzProof, err := ConsumeOperationProofForSite(proof.ProofToken, subIdentity, VerificationOperation{Scope: VerificationScopeTwoFASetup}, subSite.Id)
	require.NoError(t, err)

	setup, err := StartTwoFASetup(subIdentity, authzProof)
	require.NoError(t, err)
	parsedURI, err := url.Parse(setup.QRCodeData)
	require.NoError(t, err)
	assert.Equal(t, "SubBrandCloud", parsedURI.Query().Get("issuer"))
	assert.NotContains(t, setup.QRCodeData, "MainPlatformSecretName")

	// Ticket number uses neutral TK prefix; search parser supports both TK and legacy ADTY prefixes.
	ticketNo := model.FormatAdtyTicketNo(42, time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC).Unix())
	assert.Equal(t, "TK2026-000042", ticketNo)
	assert.Equal(t, int64(42), parseAdtyTicketSearchID("TK2026-000042"))
	assert.Equal(t, int64(42), parseAdtyTicketSearchID("tk2026-000042"))
	assert.Equal(t, int64(97), parseAdtyTicketSearchID("ADTY2026-000097"))
	assert.Equal(t, int64(7), parseAdtyTicketSearchID("#7"))

	// P3-5: AdtyOverrideStatus must not inject retired OAuth / Passkey / Telegram OAuth keys.
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodGet, "/api/status", nil)
	c.Set(AdtySiteContextKey, &subSite)
	statusData := map[string]any{}
	AdtyOverrideStatus(c, statusData)
	assert.Equal(t, "SubBrandCloud", statusData["system_name"])
	for _, retiredKey := range []string{
		"github_oauth", "discord_oauth", "linuxdo_oauth", "telegram_oauth",
		"wechat_login", "oidc_enabled", "passkey_login", "passkey_rp_id",
		"passkey_rp_ids", "telegram_bot_name", "passkey_display_name", "custom_oauth_providers",
	} {
		_, exists := statusData[retiredKey]
		assert.False(t, exists, "retired key %q must not be injected into subsite /api/status", retiredKey)
	}
}
