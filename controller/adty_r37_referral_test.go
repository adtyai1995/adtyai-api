package controller

import (
	"math"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestMainReferralSettingsConflictReloadsCommittedFees(t *testing.T) {
	db, root := setupWave2ControlPlaneTestDB(t)
	require.NoError(t, model.SaveOptionsTx(db, map[string]string{
		adty_setting.ReferralKeyUSDTNetworkFees: `{"TRC20":"3","BEP20":"5"}`,
	}))
	const url = "/api/user/admin/referral/settings"
	stale := httptest.NewRecorder()
	put, _ := gin.CreateTestContext(stale)
	put.Request = httptest.NewRequest(http.MethodPut, url, strings.NewReader(`{"usdt_network_fee_changes":{"TRC20":"4"},"expected_usdt_network_fees":{"TRC20":"2"}}`))
	root.apply(put, root.issueProof(t, service.AdtyReferralAdminWriteOperation("settings.update", 0)))
	UpdateReferralSettings(put)
	require.Equal(t, http.StatusConflict, stale.Code, stale.Body.String())

	current := httptest.NewRecorder()
	get, _ := gin.CreateTestContext(current)
	get.Request = httptest.NewRequest(http.MethodGet, url, nil)
	root.apply(get, "")
	GetReferralSettings(get)
	require.Equal(t, http.StatusOK, current.Code, current.Body.String())
	var response struct {
		Success bool                         `json:"success"`
		Data    adty_setting.ReferralSetting `json:"data"`
	}
	require.NoError(t, common.Unmarshal(current.Body.Bytes(), &response))
	require.True(t, response.Success)
	require.Equal(t, common.USDTNetworkFees{"TRC20": "3", "BEP20": "5"}, response.Data.USDTNetworkFees)
}

type r37APIResponse struct {
	Success bool   `json:"success"`
	Message string `json:"message"`
}

func setupR37ControllerTestDB(t *testing.T) (*gorm.DB, model.User, model.User, model.ReferralAffiliate) {
	t.Helper()
	gin.SetMode(gin.TestMode)

	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)

	tables := []any{
		&model.Option{},
		&model.User{},
		&model.TwoFA{},
		&model.UserSession{},
		&model.AuthFlow{},
		&model.Log{},
		&model.AuditLog{},
		&model.AuditIntent{},
		&model.AdtySite{},
		&model.AdtySiteStaff{},
	}
	tables = append(tables, model.ReferralTables()...)
	require.NoError(t, db.AutoMigrate(tables...))

	oldDB := model.DB
	oldLogDB := model.LOG_DB
	oldRedis := common.RedisEnabled
	oldMemCache := common.MemoryCacheEnabled
	oldOptionMap := common.OptionMap
	oldSecret := common.SessionSecret

	common.RedisEnabled = false
	common.MemoryCacheEnabled = false
	if common.SessionSecret == "" {
		common.SessionSecret = "test-session-secret-r37-referral"
	}
	common.OptionMapRWMutex.Lock()
	common.OptionMap = map[string]string{}
	common.OptionMapRWMutex.Unlock()
	model.DB = db
	model.LOG_DB = db
	service.InitAdtyHooks()

	t.Cleanup(func() {
		model.DB = oldDB
		model.LOG_DB = oldLogDB
		common.RedisEnabled = oldRedis
		common.MemoryCacheEnabled = oldMemCache
		common.SessionSecret = oldSecret
		common.OptionMapRWMutex.Lock()
		common.OptionMap = oldOptionMap
		common.OptionMapRWMutex.Unlock()
		_ = sqlDB.Close()
	})

	passHash, err := common.HashAccountPassword("R37RootPass123!")
	require.NoError(t, err)
	admin := model.User{
		Username:    "r37_root_admin",
		DisplayName: "Root Admin",
		Password:    passHash,
		Role:        common.RoleRootUser,
		Status:      common.UserStatusEnabled,
		AuthVersion: 1,
	}
	require.NoError(t, db.Create(&admin).Error)
	now := time.Now().Unix()
	require.NoError(t, db.Create(&model.UserSession{
		SID:             "r37-root-sess",
		UserID:          admin.Id,
		Version:         1,
		UserAuthVersion: admin.AuthVersion,
		Status:          model.UserSessionStatusActive,
		RefreshHash:     strings.Repeat("a", 64),
		LoginMethod:     "password",
		CreatedAt:       now,
		LastActiveAt:    now,
		ExpiresAt:       now + 3600,
	}).Error)

	target := model.User{
		Username:    "r37_affiliate_user",
		DisplayName: "Affiliate User",
		Role:        common.RoleCommonUser,
		Status:      common.UserStatusEnabled,
	}
	require.NoError(t, db.Create(&target).Error)

	aff := model.ReferralAffiliate{
		UserId:             target.Id,
		InviteCode:         "R37MAIN01",
		Status:             model.ReferralAffiliateStatusApproved,
		AcquisitionEnabled: true,
		SettlementEnabled:  true,
		WithdrawalEnabled:  true,
	}
	require.NoError(t, db.Create(&aff).Error)

	acc := model.ReferralCommissionAccount{
		AffiliateId:        aff.Id,
		UserId:             target.Id,
		SettlementCurrency: "USD",
		AvailableAmount:    decimal.NewFromInt(100),
	}
	require.NoError(t, model.CreateReferralCommissionAccountTx(db, &acc))

	return db, admin, target, aff
}

func TestMainReferralProfilesKeepBalanceWhenHistoricalRefundNeedsReview(t *testing.T) {
	db, _, user, affiliate := setupR37ControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.AdtyOperatingPrincipalEvent{}, &model.AdtyTeam{}, &model.AdtyTeamMember{}, &model.AdtyCommissionOffset{}))
	enabledKey := "adty_referral_setting.enabled"
	enabledBefore := adty_setting.GetReferralSetting().Enabled
	t.Cleanup(func() {
		require.NoError(t, model.ApplyOptionValues(map[string]string{enabledKey: strconv.FormatBool(enabledBefore)}))
	})
	require.NoError(t, model.ApplyOptionValues(map[string]string{enabledKey: "true"}))
	require.NoError(t, db.Model(&affiliate).Update("rate_override", 10).Error)
	invitee := model.User{Username: "legacy_invitee", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&invitee).Error)
	require.NoError(t, db.Create(&model.ReferralBinding{AffiliateId: affiliate.Id, InviterUserId: user.Id, InviteeUserId: invitee.Id}).Error)
	for _, rate := range []int64{10, 20} {
		require.NoError(t, db.Create(&model.ReferralCommission{
			AffiliateId: affiliate.Id, AffiliateUserId: user.Id, InviteeUserId: invitee.Id, SourceType: model.ReferralSourceConsume,
			SourceTradeNo: strconv.FormatInt(rate, 10), Status: model.ReferralCommissionStatusAvailable,
			Rate: decimal.NewFromInt(rate), CommissionAmount: decimal.NewFromInt(rate),
		}).Error)
	}
	require.NoError(t, db.Create(&model.AdtyOperatingPrincipalEvent{
		EventType: model.AdtyPrincipalEventTypeConsume, UserId: invitee.Id, Direction: "refund", OperationKey: "old-refund",
		AmountUSD: decimal.NewFromInt(-1), Quota: -common.FixedQuotaPerUnit, CreatedAt: time.Now().Unix() - 10,
	}).Error)
	check := func(handler gin.HandlerFunc) {
		t.Helper()
		rec := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(rec)
		ctx.Request = httptest.NewRequest(http.MethodGet, "/", nil)
		ctx.Set("id", user.Id)
		ctx.Set("role", user.Role)
		handler(ctx)
		require.Equal(t, http.StatusOK, rec.Code)
		var result struct {
			Success bool
			Data    map[string]any
		}
		require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &result))
		require.True(t, result.Success, rec.Body.String())
		require.Equal(t, true, result.Data["pending_hour_needs_review"])
		require.NotContains(t, result.Data, "pending_hour_usd")
		require.Equal(t, "100", result.Data["withdrawable_amount"])
	}
	check(GetReferralProfile)
	require.NoError(t, db.Create(&model.AdtyTeam{LeaderUserId: user.Id, Name: "historical", Status: "active", Discount: decimal.NewFromInt(1)}).Error)
	check(GetHistoricalReferralProfile)
}

func TestMainReferralViewsUseCommittedWithdrawalFees(t *testing.T) {
	db, _, user, _ := setupR37ControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.AdtyOperatingPrincipalEvent{}, &model.AdtyTeam{}, &model.AdtyTeamMember{}, &model.AdtyCommissionOffset{}))
	before := adty_setting.GetReferralSetting()
	fees, err := common.Marshal(before.USDTNetworkFees)
	require.NoError(t, err)
	const enabled = "adty_referral_setting.enabled"
	t.Cleanup(func() {
		require.NoError(t, model.ApplyOptionValues(map[string]string{enabled: strconv.FormatBool(before.Enabled), adty_setting.ReferralKeyUSDTNetworkFees: string(fees)}))
	})
	require.NoError(t, model.ApplyOptionValues(map[string]string{enabled: "true", adty_setting.ReferralKeyUSDTNetworkFees: `{"TRC20":"21"}`}))
	// Another instance committed a fee change while this process still has the old schedule.
	require.NoError(t, model.SaveOptionsTx(db, map[string]string{adty_setting.ReferralKeyUSDTNetworkFees: `{"TRC20":"","BEP20":"2"}`}))
	check := func(t *testing.T, handler gin.HandlerFunc) {
		t.Helper()
		rec := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(rec)
		ctx.Request = httptest.NewRequest(http.MethodGet, "/", nil)
		ctx.Set("id", user.Id)
		ctx.Set("role", user.Role)
		handler(ctx)
		require.Equal(t, http.StatusOK, rec.Code)
		var response struct {
			Success bool
			Data    struct {
				Fees common.USDTNetworkFees `json:"usdt_network_fees"`
			}
		}
		require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &response))
		require.True(t, response.Success, rec.Body.String())
		require.Equal(t, common.USDTNetworkFees{"TRC20": "0", "BEP20": "2"}, response.Data.Fees)
	}
	t.Run("public", func(t *testing.T) { check(t, GetAdtyReferralPublicSettings) })
	t.Run("personal", func(t *testing.T) { check(t, GetReferralProfile) })
	require.NoError(t, db.Create(&model.AdtyTeam{LeaderUserId: user.Id, Name: "history", Status: "active", Discount: decimal.NewFromInt(1)}).Error)
	t.Run("historical", func(t *testing.T) { check(t, GetHistoricalReferralProfile) })
}

func invokeUpdateReferralAffiliate(t *testing.T, admin model.User, targetUserID int, rawBody string) (int, r37APIResponse) {
	t.Helper()
	auth := epayAdminRootAuth{
		user: admin,
		session: model.UserSession{
			SID:     "r37-root-sess",
			Version: 1,
		},
		identity: service.AuthIdentity{
			UserID:          admin.Id,
			SessionID:       "r37-root-sess",
			UserAuthVersion: max(admin.AuthVersion, 1),
			SessionVersion:  1,
		},
	}
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Params = gin.Params{{Key: "user_id", Value: strconv.Itoa(targetUserID)}}
	req := httptest.NewRequest(http.MethodPost, "/api/admin/referral/affiliates/"+strconv.Itoa(targetUserID), strings.NewReader(rawBody))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "r37-controller-test")
	req.RemoteAddr = "198.51.100.7:12345"
	c.Request = req
	auth.apply(c, auth.issueProof(t, service.AdtyReferralAdminWriteOperation("affiliate.update", int64(targetUserID))))
	c.Set("username", admin.Username)

	UpdateReferralAffiliate(c)

	var resp r37APIResponse
	require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &resp), "raw body: %s", rec.Body.String())
	return rec.Code, resp
}

func TestR37MainSiteUpdateReferralAffiliateRateOverrideAndClear(t *testing.T) {
	db, admin, target, aff := setupR37ControllerTestDB(t)

	// 1. Set a fractional custom rate override (0.2%) and a whole percentage (20%).
	for _, rateVal := range []float64{0.2, 20} {
		payload, err := common.Marshal(map[string]any{
			"action": "rate",
			"rate":   rateVal,
			"reason": "custom tier",
		})
		require.NoError(t, err)
		code, resp := invokeUpdateReferralAffiliate(t, admin, target.Id, string(payload))
		require.Equal(t, http.StatusOK, code)
		require.True(t, resp.Success, "message=%s", resp.Message)

		var reloaded model.ReferralAffiliate
		require.NoError(t, db.First(&reloaded, aff.Id).Error)
		require.NotNil(t, reloaded.RateOverride)
		assert.InDelta(t, rateVal, reloaded.RateOverride.InexactFloat64(), 1e-6)
	}

	// 2. Clear rate_override back to nil (SQL NULL in DB).
	code, resp := invokeUpdateReferralAffiliate(t, admin, target.Id, `{"action":"rate","rate":null,"reason":"restore default"}`)
	require.Equal(t, http.StatusOK, code)
	require.True(t, resp.Success, "message=%s", resp.Message)

	var reloaded model.ReferralAffiliate
	require.NoError(t, db.First(&reloaded, aff.Id).Error)
	assert.Nil(t, reloaded.RateOverride, "clearing rate must store NULL in DB")

	var isNull int
	require.NoError(t, db.Raw("SELECT CASE WHEN rate_override IS NULL THEN 1 ELSE 0 END FROM referral_affiliates WHERE id = ?", aff.Id).Scan(&isNull).Error)
	assert.Equal(t, 1, isNull, "rate_override column must be SQL NULL")

	// 3. Verify audit logs recorded non-empty OldValue and NewValue for all 3 updates.
	logs, _, err := model.ListReferralAdminAudits(db, model.ReferralAdminAuditFilter{AffiliateID: aff.Id}, 0, 50)
	require.NoError(t, err)
	require.Len(t, logs, 3)
	for i, j := 0, len(logs)-1; i < j; i, j = i+1, j-1 {
		logs[i], logs[j] = logs[j], logs[i]
	}

	for _, entry := range logs {
		assert.Equal(t, "rate", entry.Action)
		assert.Equal(t, target.Id, entry.TargetUserId)
		assert.Equal(t, admin.Id, entry.AdminUserId)
		assert.NotEmpty(t, strings.TrimSpace(entry.OldValue))
		assert.NotEmpty(t, strings.TrimSpace(entry.NewValue))
	}

	var clearOld map[string]any
	require.NoError(t, common.Unmarshal([]byte(logs[2].OldValue), &clearOld))
	assert.Equal(t, float64(20), clearOld["rate_override"])

	var clearNew map[string]any
	require.NoError(t, common.Unmarshal([]byte(logs[2].NewValue), &clearNew))
	assert.Nil(t, clearNew["rate"])
	assert.Equal(t, "restore default", logs[2].Reason)
}

func TestReferralAffiliateAdjustmentRequiresRoot(t *testing.T) {
	db, admin, target, aff := setupR37ControllerTestDB(t)
	admin.Role = common.RoleAdminUser
	require.NoError(t, db.Model(&admin).Update("role", admin.Role).Error)
	code, response := invokeUpdateReferralAffiliate(t, admin, target.Id,
		`{"action":"adjust","amount":"5","reason":"manual correction","idempotency_key":"root-only-adjust"}`)
	assert.Equal(t, http.StatusForbidden, code)
	assert.False(t, response.Success)
	account, err := model.FindReferralCommissionAccount(db, aff.Id)
	require.NoError(t, err)
	require.NotNil(t, account)
	assert.Equal(t, "100", account.AvailableAmount.String())

	// Other authorized affiliate controls remain available to an administrator.
	code, response = invokeUpdateReferralAffiliate(t, admin, target.Id, `{"action":"freeze_withdrawal","reason":"review"}`)
	assert.Equal(t, http.StatusOK, code)
	assert.True(t, response.Success, response.Message)
	admin.Role = common.RoleRootUser
	require.NoError(t, db.Model(&admin).Update("role", admin.Role).Error)
	code, response = invokeUpdateReferralAffiliate(t, admin, target.Id,
		`{"action":"adjust","amount":"5","reason":"manual correction","idempotency_key":"root-only-adjust"}`)
	assert.Equal(t, http.StatusOK, code)
	assert.True(t, response.Success, response.Message)
	account, err = model.FindReferralCommissionAccount(db, aff.Id)
	require.NoError(t, err)
	assert.Equal(t, "105", account.AvailableAmount.String())
}

func TestR37MainSiteUpdateReferralAffiliateRejectsInvalidRates(t *testing.T) {
	db, admin, target, aff := setupR37ControllerTestDB(t)

	// Seed an initial valid rate_override so we can confirm rejected calls leave DB untouched.
	seed := 12.5
	require.NoError(t, db.Model(&model.ReferralAffiliate{}).Where("id = ?", aff.Id).Update("rate_override", seed).Error)

	// Main-site affiliate rates are percentages in [0, 100]; negative, >100, and non-finite JSON tokens must fail.
	cases := []struct {
		name string
		body string
	}{
		{name: "negative", body: `{"action":"rate","rate":-0.1}`},
		{name: "negative large", body: `{"action":"rate","rate":-5}`},
		{name: "over 100", body: `{"action":"rate","rate":100.01}`},
		{name: "way over 100", body: `{"action":"rate","rate":150}`},
		{name: "NaN token", body: `{"action":"rate","rate":NaN}`},
		{name: "Infinity token", body: `{"action":"rate","rate":Infinity}`},
		{name: "NaN string", body: `{"action":"rate","rate":"NaN"}`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, resp := invokeUpdateReferralAffiliate(t, admin, target.Id, tc.body)
			assert.False(t, resp.Success, "expected invalid rate %s to fail", tc.name)
		})
	}

	// Verify DB rate_override remained unchanged and no audit log was written.
	var reloaded model.ReferralAffiliate
	require.NoError(t, db.First(&reloaded, aff.Id).Error)
	require.NotNil(t, reloaded.RateOverride)
	assert.InDelta(t, seed, reloaded.RateOverride.InexactFloat64(), 1e-6)

	_, auditCount, err := model.ListReferralAdminAudits(db, model.ReferralAdminAuditFilter{AffiliateID: aff.Id}, 0, 50)
	require.NoError(t, err)
	assert.Zero(t, auditCount)

	// Boundary values 0 and 100 must succeed.
	for _, valid := range []float64{0, 100} {
		require.False(t, math.IsNaN(valid))
		payload, err := common.Marshal(map[string]any{"action": "rate", "rate": valid})
		require.NoError(t, err)
		_, resp := invokeUpdateReferralAffiliate(t, admin, target.Id, string(payload))
		assert.True(t, resp.Success, "boundary rate %v should succeed: %s", valid, resp.Message)
	}
}

func TestR37MainSiteUpdateReferralAffiliateDisableRestoreAndFreezes(t *testing.T) {
	db, admin, target, aff := setupR37ControllerTestDB(t)

	// 1. disable -> restore
	_, resp := invokeUpdateReferralAffiliate(t, admin, target.Id, `{"action":"disable","reason":"policy breach"}`)
	require.True(t, resp.Success, resp.Message)

	var reloaded model.ReferralAffiliate
	require.NoError(t, db.First(&reloaded, aff.Id).Error)
	assert.Equal(t, model.ReferralAffiliateStatusDisabled, reloaded.Status)
	assert.Equal(t, admin.Id, reloaded.DisabledBy)
	assert.Greater(t, reloaded.DisabledAt, int64(0))

	_, resp = invokeUpdateReferralAffiliate(t, admin, target.Id, `{"action":"restore","reason":"appeal approved"}`)
	require.True(t, resp.Success, resp.Message)

	require.NoError(t, db.First(&reloaded, aff.Id).Error)
	assert.Equal(t, model.ReferralAffiliateStatusApproved, reloaded.Status)
	assert.Equal(t, 0, reloaded.DisabledBy)
	assert.Equal(t, int64(0), reloaded.DisabledAt)

	// 2. freeze_settlement -> restore_settlement (clearing BOTH risk_reason and risk_note)
	// Seed an automated risk_reason (e.g. batch_register) to confirm restore_settlement clears both columns.
	require.NoError(t, db.Model(&model.ReferralAffiliate{}).Where("id = ?", aff.Id).Update("risk_reason", model.ReferralRiskBatchRegister).Error)

	_, resp = invokeUpdateReferralAffiliate(t, admin, target.Id, `{"action":"freeze_settlement","reason":"manual risk freeze"}`)
	require.True(t, resp.Success, resp.Message)

	require.NoError(t, db.First(&reloaded, aff.Id).Error)
	assert.False(t, reloaded.SettlementEnabled)
	assert.Equal(t, model.ReferralRiskBatchRegister, reloaded.RiskReason)
	assert.Equal(t, "manual risk freeze", reloaded.RiskNote)

	_, resp = invokeUpdateReferralAffiliate(t, admin, target.Id, `{"action":"restore_settlement","reason":"risk cleared"}`)
	require.True(t, resp.Success, resp.Message)

	require.NoError(t, db.First(&reloaded, aff.Id).Error)
	assert.True(t, reloaded.SettlementEnabled)
	assert.Empty(t, reloaded.RiskReason, "restore_settlement must clear risk_reason")
	assert.Empty(t, reloaded.RiskNote, "restore_settlement must clear risk_note")

	// 3. freeze_withdrawal -> restore_withdrawal
	_, resp = invokeUpdateReferralAffiliate(t, admin, target.Id, `{"action":"freeze_withdrawal","reason":"payout audit"}`)
	require.True(t, resp.Success, resp.Message)

	require.NoError(t, db.First(&reloaded, aff.Id).Error)
	assert.False(t, reloaded.WithdrawalEnabled)

	_, resp = invokeUpdateReferralAffiliate(t, admin, target.Id, `{"action":"restore_withdrawal","reason":"audit passed"}`)
	require.True(t, resp.Success, resp.Message)

	require.NoError(t, db.First(&reloaded, aff.Id).Error)
	assert.True(t, reloaded.WithdrawalEnabled)

	// 4. Verify ReferralAdminAuditLog entries for all 6 actions have non-empty OldValue and NewValue.
	logs, _, err := model.ListReferralAdminAudits(db, model.ReferralAdminAuditFilter{AffiliateID: aff.Id}, 0, 50)
	require.NoError(t, err)
	for i, j := 0, len(logs)-1; i < j; i, j = i+1, j-1 {
		logs[i], logs[j] = logs[j], logs[i]
	}
	expectedActions := []string{
		"disable",
		"restore",
		"freeze_settlement",
		"restore_settlement",
		"freeze_withdrawal",
		"restore_withdrawal",
	}
	require.Len(t, logs, len(expectedActions))
	for i, wantAction := range expectedActions {
		assert.Equal(t, wantAction, logs[i].Action)
		assert.Equal(t, target.Id, logs[i].TargetUserId)
		assert.Equal(t, admin.Id, logs[i].AdminUserId)
		assert.NotEmpty(t, strings.TrimSpace(logs[i].OldValue), "action=%s old_value must not be empty", wantAction)
		assert.NotEmpty(t, strings.TrimSpace(logs[i].NewValue), "action=%s new_value must not be empty", wantAction)

		var oldMap, newMap map[string]any
		require.NoError(t, common.Unmarshal([]byte(logs[i].OldValue), &oldMap), "action=%s old_value must be valid JSON", wantAction)
		require.NoError(t, common.Unmarshal([]byte(logs[i].NewValue), &newMap), "action=%s new_value must be valid JSON", wantAction)
		assert.Equal(t, wantAction, newMap["action"])
	}
}
