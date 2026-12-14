package router

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestWave1B1AccessTokenSessionOnlyHardening(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	api := engine.Group("/api")
	SetAdtyRouter(api)

	sessionOnlyRoutes := []string{
		"POST /api/adty/admin/task-billing-reviews/resolve",
		"POST /api/adty/admin/fund-anomalies/dispositions/:id/review",
		"POST /api/adty/admin/groups",
		"PUT /api/adty/admin/groups/:id",
		"DELETE /api/adty/admin/groups/:id",
		"POST /api/adty/admin/groups/:id/migrate",
		"POST /api/adty/admin/teams",
		"POST /api/adty/admin/team-registrations",
		"POST /api/adty/admin/team-registrations/:id/revoke",
		"PUT /api/adty/admin/site-referral/batch-policy",
		"POST /api/adty/admin/sites/:id/close-mail",
		"POST /api/adty/admin/partner-leads/:id/reject",
		"POST /api/adty/admin/hourly-settlement/run",
		"PUT /api/adty/admin/sites/:id",
		"POST /api/adty/admin/sites/:id/settlement/resume",
		"POST /api/user/admin/finance/payment-orphans/:id/credit",
		"POST /api/user/admin/finance/payment-orphans/:id/resolve",
		"POST /api/user/admin/finance/site-earning-reviews/resolve",
		"POST /api/adty/admin/topup/:trade_no/query",
		"POST /api/adty/admin/topup/:trade_no/complete",
		"POST /api/oauth/email/bind/start",
		"POST /api/oauth/email/bind/resend",
		"POST /api/oauth/email/bind",
		"POST /api/user/2fa/setup",
		"POST /api/user/2fa/enable",
		"POST /api/user/2fa/disable",
		"POST /api/user/2fa/backup_codes",
		"POST /api/adty/site/close",
		"POST /api/adty/site/wallets/earning-to-margin",
		"POST /api/adty/site/commission-withdrawals/:id/review",
		"POST /api/adty/site/commission-withdrawals/:id/paid",
		"PUT /api/adty/site/teams/:id/discount",
		"PUT /api/adty/site/teams/:id/pricing",
		"PUT /api/adty/admin/teams/:id/pricing",
		"POST /api/adty/site/teams",
		"POST /api/adty/site/team-registrations",
		"POST /api/adty/site/team-registrations/:id/revoke",
		"PUT /api/adty/site/referral",
		"PUT /api/adty/site/referral/enabled",
		"POST /api/adty/site/referral/affiliates/:user_id/update",
		"POST /api/adty/site/referral/commissions/:id/release",
		"POST /api/adty/site/referral/commissions/:id/void",
		"POST /api/adty/site/referral/invites",
		"POST /api/adty/site/referral/cover-pending",
	}
	for _, key := range sessionOnlyRoutes {
		rule, ok := middleware.AccessTokenRouteRule(key)
		require.True(t, ok, "route rule missing for %s", key)
		require.Equal(t, "session", rule.Kind(), "route %s must be session-only", key)
	}

	// Read endpoints for anomaly dispositions remain accessible via option:read PAT.
	readRule, ok := middleware.AccessTokenRouteRule("GET /api/adty/admin/fund-anomalies/dispositions")
	require.True(t, ok)
	require.Equal(t, "scope", readRule.Kind())
	require.Equal(t, "option:read", readRule.Scope())
}

func TestWave1B1SecurityBoundaryOptionKeysAndStepUpBindings(t *testing.T) {
	boundaryKeys := []string{
		"SelfUseModeEnabled",
		"HomePageContent",
		"tool_price_setting.prices",
		"quota_setting.pre_consume_multiplier",
		"quota_setting.enable_free_model_pre_consume",
		"adty_epay_setting.timeout_seconds",
		"adty_topup_setting.max_pending_orders",
		"adty_bepusdt.enabled",
		"adty_bepusdt.secret",
		"adty_site_setting.tawk_property_id",
		"adty_site_setting.tawk_widget_id",
		"adty_site_setting.api_base_url",
	}
	for _, k := range boundaryKeys {
		require.True(t, service.IsSecurityBoundaryOptionKey(k), "expected %s to be a security boundary option key", k)
	}

	ops := []service.VerificationOperation{
		service.AdtyAdminPricingPolicyOperation("anomaly_disposition_review", 42),
		service.AdtyAdminPricingPolicyOperation("group_create", 0),
		service.AdtyAdminPricingPolicyOperation("group_update", 0),
		service.AdtyAdminPricingPolicyOperation("group_delete", 0),
		service.AdtyAdminPricingPolicyOperation("group_migrate", 0),
		service.AdtyAdminPricingPolicyOperation("team_create", 0),
		service.AdtyAdminPricingPolicyOperation("team_registration_create", 0),
		service.AdtyAdminPricingPolicyOperation("team_registration_revoke", 9),
		service.AdtyAdminPricingPolicyOperation("site_referral_batch_policy", 0),
		service.AdtyAdminPricingPolicyOperation("partner_lead_reject", 7),
		service.AdtyAdminSiteLifecycleOperation(11, "close_mail_resolve"),
		service.AdtyAdminSiteLifecycleOperation(0, "hourly_settlement_run"),
		service.AdtyAdminSiteLifecycleOperation(11, "settlement_resume"),
		service.AdtyAdminSiteAdjustOperation(11, "adjust"),
		service.AdtySiteOwnerOperation(service.AdtySiteOwnerActionSiteClose, 11),
		service.AdtySiteOwnerOperation(service.AdtySiteOwnerActionEarningToMargin, 11),
		service.AdtySiteOwnerOperation(service.AdtySiteOwnerActionCommissionWithdrawReview, 12),
		service.AdtySiteOwnerOperation(service.AdtySiteOwnerActionCommissionWithdrawPaid, 12),
		service.AdtySiteOwnerOperation(service.AdtySiteOwnerActionTeamDiscount, 13),
		service.AdtySiteOwnerOperation(service.AdtySiteOwnerActionTeamManage, 11),
		service.AdtySiteOwnerOperation(service.AdtySiteOwnerActionReferralConfig, 11),
		service.AdtySiteOwnerOperation(service.AdtySiteOwnerActionCommissionRelease, 14),
		service.AdtySiteOwnerOperation(service.AdtySiteOwnerActionCommissionVoid, 14),
	}
	for _, op := range ops {
		binding, err := service.BindVerificationOperation(op)
		require.NoError(t, err, "operation %s (%s) must bind cleanly", op.Scope, string(op.Context))
		require.NotEmpty(t, binding.Scope)
	}
}

func TestWave1B1TwoFARebindAndMustChangePasswordServerGate(t *testing.T) {
	db := setupAuthMatrixTestDB(t)

	u := &model.User{
		Username:            "root_rebind_test",
		Password:            "hashed",
		DisplayName:         "Root",
		Role:                common.RoleRootUser,
		Status:              common.UserStatusEnabled,
		AuthVersion:         1,
		TwoFARebindRequired: true,
	}
	require.NoError(t, db.Create(u).Error)

	self, err := model.GetSelfUserById(u.Id)
	require.NoError(t, err)
	require.True(t, self.TwoFARebindRequired)
	require.False(t, self.MustChangePassword)

	bundle, err := service.CreateLoginSessionOnSite(u.Id, 0, "password", "127.0.0.1", "test-agent")
	require.NoError(t, err)

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/api/adty/admin/groups", middleware.RootAuth(), func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"success": true})
	})
	r.POST("/api/user/2fa/setup", middleware.UserAuth(), func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"success": true})
	})
	r.POST("/api/user/2fa/enable", middleware.UserAuth(), func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"success": true})
	})

	// Business control-plane route MUST be blocked with 403 TWOFA_REBIND_REQUIRED.
	req := httptest.NewRequest(http.MethodGet, "/api/adty/admin/groups", nil)
	req.Header.Set("Authorization", "Bearer "+bundle.AccessToken)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusForbidden, w.Code)
	var body map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	require.Equal(t, "TWOFA_REBIND_REQUIRED", body["code"])

	// Self-rescue 2FA setup & enable MUST be allowed through authHelper.
	for _, path := range []string{"/api/user/2fa/setup", "/api/user/2fa/enable"} {
		req2 := httptest.NewRequest(http.MethodPost, path, nil)
		req2.Header.Set("Authorization", "Bearer "+bundle.AccessToken)
		w2 := httptest.NewRecorder()
		r.ServeHTTP(w2, req2)
		require.Equal(t, http.StatusOK, w2.Code, "expected %s to pass twofa_rebind_required gate", path)
	}
}
