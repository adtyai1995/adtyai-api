package controller

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModeFR31_P2_01_AccountDeletionPasswordFallbackEnforcesSharedLoginLockout(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := setupEpayLifecycleTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.TwoFA{}))

	rawPassword := "CorrectPass!20261219"
	hash, err := common.HashAccountPassword(rawPassword)
	require.NoError(t, err)

	user := model.User{
		Id:       9601,
		Username: "r31_del_user",
		Password: hash,
		Email:    "", // triggers password_2fa_fallback
		Role:     common.RoleCommonUser,
		Status:   common.UserStatusEnabled,
	}
	require.NoError(t, db.Create(&user).Error)
	model.ClearAccountLoginFailures(user.Id, user.Username, user.Email, user.SiteId)
	t.Cleanup(func() {
		model.ClearAccountLoginFailures(user.Id, user.Username, user.Email, user.SiteId)
	})

	// 1. Wrong password attempts on verifyAccountDeletionConfirmation must accumulate
	// into the shared per-user login lockout until locked.
	for i := 0; i < 10 && !common.LoginLockedUser(user.Id); i++ {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodDelete, "/api/user/self", nil)
		ok := verifyAccountDeletionConfirmation(c, &user, accountDeletionRequestBody{
			Password: "WrongPassword!" + string(rune('A'+i)),
		}, nil)
		require.False(t, ok)
	}
	require.True(t, common.LoginLockedUser(user.Id), "repeated wrong passwords on account deletion fallback must trigger shared LoginLockedUser")

	// 2. While locked, even the correct password must be rejected with HTTP 429 SECURITY_PASSWORD_LOCKED.
	wLocked := httptest.NewRecorder()
	cLocked, _ := gin.CreateTestContext(wLocked)
	cLocked.Request = httptest.NewRequest(http.MethodDelete, "/api/user/self", nil)
	okLocked := verifyAccountDeletionConfirmation(cLocked, &user, accountDeletionRequestBody{
		Password: rawPassword,
	}, nil)
	assert.False(t, okLocked)
	assert.Equal(t, http.StatusTooManyRequests, wLocked.Code, wLocked.Body.String())
	assert.Contains(t, wLocked.Body.String(), "SECURITY_PASSWORD_LOCKED")
}

func TestModeFR31_P2_02_UpdateChannelTypeSwitchWithoutSettingEnforcesTaskPluginBindAndRejectsNon60_61PluginKey(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := setupEpayLifecycleTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Ability{}, &model.AuthzPolicy{}, &model.AdtyGroup{}, &model.AuditIntent{}, &model.AuditLog{}))

	if db.Where("id = ?", "default").First(&model.AdtyGroup{}).Error != nil {
		require.NoError(t, db.Create(&model.AdtyGroup{ID: "default"}).Error)
	}

	admin := model.User{Id: 9602, Username: "r31_subadmin", Role: common.RoleAdminUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&admin).Error)

	baseURL := "https://api.example.com"
	one := 1.0
	settingJSON := `{"task_plugin_key":"r31_dummy_plugin"}`
	ch60 := model.Channel{
		Id:                   961,
		Name:                 "GatewayBound60",
		Type:                 constant.ChannelTypeNewAPI,
		Status:               common.ChannelStatusEnabled,
		Key:                  "sk-test-961",
		BaseURL:              &baseURL,
		Models:               "gpt-4o",
		Group:                "default",
		ChannelSource:        model.ChannelSourceUpstreamRelay,
		SupplyCostMultiplier: &one,
		Setting:              &settingJSON,
	}
	require.NoError(t, db.Create(&ch60).Error)

	// 1. Sub-admin without task_plugin:bind switches type 60 -> type 1 omitting "setting": must be rejected with task_plugin.bind!
	w1 := httptest.NewRecorder()
	c1, _ := gin.CreateTestContext(w1)
	c1.Set("id", admin.Id)
	c1.Set("role", admin.Role)
	body1 := `{"id":961,"name":"GatewayBound60","type":1,"models":"gpt-4o","group":"default","channel_source":"upstream_relay","supply_cost_multiplier":1}`
	c1.Request = httptest.NewRequest(http.MethodPut, "/api/channel/", strings.NewReader(body1))
	c1.Request.Header.Set("Content-Type", "application/json")
	UpdateChannel(c1)
	assert.Contains(t, w1.Body.String(), "task_plugin.bind", "switching type 60 -> 1 without setting must require task_plugin.bind when plugin binding exists")

	// 2. Legacy type 1 row carrying dormant task_plugin_key switched 1 -> 60 omitting "setting" without task_plugin:bind: must be rejected with task_plugin.bind!
	ch1 := model.Channel{
		Id:                   962,
		Name:                 "DormantType1",
		Type:                 constant.ChannelTypeOpenAI,
		Status:               common.ChannelStatusEnabled,
		Key:                  "sk-test-962",
		BaseURL:              &baseURL,
		Models:               "gpt-4o",
		Group:                "default",
		ChannelSource:        model.ChannelSourceUpstreamRelay,
		SupplyCostMultiplier: &one,
		Setting:              &settingJSON,
	}
	require.NoError(t, db.Create(&ch1).Error)

	w2 := httptest.NewRecorder()
	c2, _ := gin.CreateTestContext(w2)
	c2.Set("id", admin.Id)
	c2.Set("role", admin.Role)
	body2 := `{"id":962,"name":"DormantType1","type":60,"models":"gpt-4o","group":"default","channel_source":"upstream_relay","supply_cost_multiplier":1}`
	c2.Request = httptest.NewRequest(http.MethodPut, "/api/channel/", strings.NewReader(body2))
	c2.Request.Header.Set("Content-Type", "application/json")
	UpdateChannel(c2)
	assert.Contains(t, w2.Body.String(), "task_plugin.bind", "switching type 1 -> 60 without setting must require task_plugin.bind when dormant plugin key would activate")

	// 3. validateChannel must reject task_plugin_key on non-60/61 channel types.
	invalidNonPlugin := ch1
	err := validateChannel(&invalidNonPlugin, false)
	require.Error(t, err, "non-60/61 channel carrying task_plugin_key must be rejected by validateChannel")
}

func TestModeFR31_P2_03_PutAdtySitePricingValidatesBodyAndActiveStatusBeforeConsumingSecurityProof(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := setupEpayLifecycleTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.AdtySite{}))
	require.NoError(t, db.Create(&model.User{
		Id: 9603, Username: "r31_owner_active", Role: common.RoleCommonUser, Status: common.UserStatusEnabled,
	}).Error)
	require.NoError(t, db.Create(&model.AdtySite{
		Id: 963, OwnerUserId: 9603, Subdomain: "s963", RootDomain: "adtyai-fz.top", Status: model.AdtySiteStatusActive,
	}).Error)
	require.NoError(t, db.Create(&model.User{
		Id: 9604, Username: "r31_owner_closing", Role: common.RoleCommonUser, Status: common.UserStatusEnabled,
	}).Error)
	require.NoError(t, db.Create(&model.AdtySite{
		Id: 964, OwnerUserId: 9604, Subdomain: "s964", RootDomain: "adtyai-fz.top", Status: model.AdtySiteStatusClosing,
	}).Error)

	cases := []struct {
		name    string
		ownerID int
		payload string
	}{
		{"malformed_json", 9603, `{"default_markup":`},
		{"model_markups_retired", 9603, `{"model_markups":{"gpt-4o":"1.2"}}`},
		{"clear_and_default_conflict", 9603, `{"clear_default":true,"default_markup":"1.5"}`},
		{"out_of_range_markup", 9603, `{"default_markup":"99"}`},
		{"reserved_group_markup", 9603, `{"group_markups":{"auto":"1.5"}}`},
		{"closing_site_rejected", 9604, `{"default_markup":"1.5"}`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Set("id", tc.ownerID)
			c.Set("role", common.RoleCommonUser)
			c.Request = httptest.NewRequest(http.MethodPut, "/api/adty/site/pricing", strings.NewReader(tc.payload))
			c.Request.Header.Set("Content-Type", "application/json")
			c.Request.Header.Set("X-Security-Proof", "unconsumed-bogus-proof")
			PutAdtySitePricingWithProof(c)

			var resp struct {
				Success bool   `json:"success"`
				Message string `json:"message"`
				Code    string `json:"code"`
			}
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp), w.Body.String())
			assert.False(t, resp.Success)
			assert.NotContains(t, resp.Code, "SECURITY_", "must fail validation before evaluating/burning X-Security-Proof: %s", w.Body.String())
			assert.NotContains(t, strings.ToLower(resp.Message), "verification", "must fail validation before evaluating/burning X-Security-Proof: %s", w.Body.String())
		})
	}
}

func TestModeFR31_P2_04_RootStepUpEndpointsValidateLocalParamsBeforeConsumingSecurityProof(t *testing.T) {
	_, root := setupWave2ControlPlaneTestDB(t)

	checkPreservesProof := func(name string, op service.VerificationOperation, method string, target string, params gin.Params, payload string, handler gin.HandlerFunc, wantMsg string) {
		t.Run(name, func(t *testing.T) {
			proof := root.issueProof(t, op)
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Params = params
			c.Request = httptest.NewRequest(method, target, strings.NewReader(payload))
			c.Request.Header.Set("Content-Type", "application/json")
			root.apply(c, proof)
			handler(c)

			assert.Contains(t, w.Body.String(), wantMsg)

			// Verify the issued single-use proof was NOT burned in auth_flows!
			var flow model.AuthFlow
			require.NoError(t, model.DB.Where("purpose = ?", model.AuthFlowPurposeSecurityProof).Order("id DESC").First(&flow).Error)
			assert.Nil(t, flow.ConsumedAt, "local 400 validation error must not consume single-use X-Security-Proof")
		})
	}

	checkPreservesProof("MissingPayoutReference", service.AdtySiteWithdrawalReviewOperation(1, "paid", 1, "", "", ""), http.MethodPost, "/api/adty/admin/site-withdrawals/1/paid", gin.Params{{Key: "id", Value: "1"}}, `{"attempt_number":1}`, PostAdtySiteWithdrawalPaid, "Enter the payout reference")
	checkPreservesProof("RegistrationTTLOverflow", service.AdtyAdminPricingPolicyOperation("team_registration_create", 0), http.MethodPost, "/api/adty/admin/team-registrations", nil, `{"ttl_seconds":9223372036854775807}`, PostAdtyMainTeamRegistration, "Invalid parameters")
	checkPreservesProof("MainTeamDiscount", service.AdtyAdminPricingPolicyOperation("team_create", 0), http.MethodPost, "/api/adty/admin/teams", nil, `{"leader_id":1,"name":"Test","discount":"1.01"}`, PostAdtyMainTeam, "Invalid parameters")
	checkPreservesProof("InvalidTelegramPurpose", service.AdtyNoticeOperation(service.AdtyNoticeActionTelegramSave, "test"), http.MethodPut, "/api/adty/admin/telegram/test", gin.Params{{Key: "purpose", Value: "test"}}, `{"token":"invalid"}`, PutAdtyAdminTelegram, service.ErrAdtyTelegramInvalid.Error())
	checkPreservesProof("InvalidTeam", service.AdtyAdminPricingPolicyOperation("team_create", 0), http.MethodPost, "/api/adty/admin/teams", nil, `{"leader_id":0,"name":"Test"}`, PostAdtyMainTeam, "Invalid")
	checkPreservesProof("InvalidPaymentScene", service.AdtyPaymentSceneUpdateOperation(1), http.MethodPut, "/api/adty/admin/payment-scenes", nil, `{"expected_version":1,"scenes":[{}]}`, PutAdtyPaymentScenes, "Invalid parameters")
	checkPreservesProof("InvalidSiteTier", service.AdtyAdminSiteLifecycleOperation(0, "tiers_update"), http.MethodPut, "/api/adty/admin/site-tiers", nil, `{"tiers":[{}]}`, PutAdtySiteTiers, "Invalid parameters")
	checkPreservesProof("TranslationLimits", service.AdtyNoticeOperation(service.AdtyNoticeActionTranslation, model.AdtyTranslationModeOwn), http.MethodPut, "/api/adty/admin/translation", nil, `{"mode":"independent","model_name":"test","max_chars":9999}`, PutAdtyTranslation, "Translation max characters")
	checkPreservesProof(
		"SiteWithdrawalRecall_EmptyReason",
		service.AdtySiteWithdrawalReviewOperation(1, "recall", 1, "", "", ""),
		http.MethodPost,
		"/api/adty/admin/site-withdrawals/1/recall",
		gin.Params{{Key: "id", Value: "1"}},
		`{"attempt_number":1,"reason":"   "}`,
		PostAdtySiteWithdrawalRecall,
		"Recall reason is required",
	)
	checkPreservesProof(
		"SiteWithdrawalReject_EmptyReason",
		service.AdtySiteWithdrawalReviewOperation(1, "reject", 0, "", "", ""),
		http.MethodPost,
		"/api/adty/admin/site-withdrawals/1/reject",
		gin.Params{{Key: "id", Value: "1"}},
		`{"reason":""}`,
		PostAdtySiteWithdrawalReject,
		"Reject reason is required",
	)
	checkPreservesProof(
		"ModelPricingPartial_EmptyChanges",
		service.AdtyAdminPricingPolicyOperation("model_pricing", 0),
		http.MethodPut,
		"/api/model_pricing",
		nil,
		`{"partial":true,"changes":[]}`,
		UpdateModelPricingConfig,
		"Select model pricing changes before saving",
	)
	checkPreservesProof(
		"ReferralSettings_OutOfRangeRate",
		service.AdtyReferralAdminWriteOperation("settings.update", 0),
		http.MethodPut,
		"/api/user/admin/referral/settings",
		nil,
		`{"default_rate":150}`,
		UpdateReferralSettings,
		"The rate must be between 0 and 100",
	)
}

func TestOwnerStaffRejectsInvalidRequestBeforeProof(t *testing.T) {
	for _, tc := range []struct {
		action string
		input  service.AdtyStaffInput
		status int
	}{
		{service.AdtySiteOwnerActionStaffUpdate, service.AdtyStaffInput{ExpectedVersion: 1, DisplayName: "Valid", Role: "unknown", Status: "enabled"}, http.StatusBadRequest},
		{service.AdtySiteOwnerActionStaffPassword, service.AdtyStaffInput{ExpectedVersion: 1, Password: strings.Repeat("p", 14)}, http.StatusBadRequest},
		{service.AdtySiteOwnerActionStaffDelete, service.AdtyStaffInput{}, http.StatusConflict},
	} {
		t.Run(tc.action, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPut, "/api/adty/site/staff/1", nil)
			assert.False(t, adtyRequireOwnerStaffProof(c, tc.action, 1, tc.input))
			assert.Equal(t, tc.status, w.Code)
			assert.NotContains(t, w.Body.String(), "SECURITY_PROOF")
		})
	}
}
