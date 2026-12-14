package service

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupTopUpVerificationTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := "file:" + strings.ReplaceAll(t.Name(), "/", "_") + "?mode=memory&cache=shared"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)

	require.NoError(t, db.AutoMigrate(
		&model.User{},
		&model.TwoFA{},
		&model.UserSession{},
		&model.AuthFlow{},
	))

	oldDB := model.DB
	oldRedis := common.RedisEnabled
	oldMemCache := common.MemoryCacheEnabled
	oldSecret := common.SessionSecret

	common.RedisEnabled = false
	common.MemoryCacheEnabled = false
	if common.SessionSecret == "" {
		common.SessionSecret = "test-session-secret-for-verification"
	}
	model.DB = db

	t.Cleanup(func() {
		model.DB = oldDB
		common.RedisEnabled = oldRedis
		common.MemoryCacheEnabled = oldMemCache
		common.SessionSecret = oldSecret
		_ = sqlDB.Close()
	})
	return db
}

func TestAdtyGiftFulfillmentReviewScopeBinding(t *testing.T) {
	oldSecret := common.SessionSecret
	if common.SessionSecret == "" {
		common.SessionSecret = "test-session-secret-for-binding"
	}
	t.Cleanup(func() { common.SessionSecret = oldSecret })

	opApprove := AdtyGiftFulfillmentReviewOperation(42, "approve", "")
	bindingFromBuilder, err := BindVerificationOperation(opApprove)
	require.NoError(t, err)
	assert.Equal(t, VerificationScopeAdtyGiftFulfillmentReview, bindingFromBuilder.Scope)
	assert.NotEmpty(t, bindingFromBuilder.ContextHash)

	bindingOmittedNote, err := BindVerificationOperation(VerificationOperation{
		Scope:   VerificationScopeAdtyGiftFulfillmentReview,
		Context: json.RawMessage(`{"id":42,"action":"approve"}`),
	})
	require.NoError(t, err)
	assert.Equal(t, bindingFromBuilder.ContextHash, bindingOmittedNote.ContextHash)

	bindingNormalizedApprove, err := BindVerificationOperation(VerificationOperation{
		Scope:   VerificationScopeAdtyGiftFulfillmentReview,
		Context: json.RawMessage(`{"id":42,"action":" APPROVE ","note":"   "}`),
	})
	require.NoError(t, err)
	assert.Equal(t, bindingFromBuilder.ContextHash, bindingNormalizedApprove.ContextHash)

	opReject := AdtyGiftFulfillmentReviewOperation(42, "reject", "manual review failed")
	bindingRejectBuilder, err := BindVerificationOperation(opReject)
	require.NoError(t, err)

	bindingRejectRaw, err := BindVerificationOperation(VerificationOperation{
		Scope:   VerificationScopeAdtyGiftFulfillmentReview,
		Context: json.RawMessage(`{"id":42,"action":" ReJeCt ","note":"  manual review failed  "}`),
	})
	require.NoError(t, err)
	assert.Equal(t, bindingRejectBuilder.ContextHash, bindingRejectRaw.ContextHash)
	assert.NotEqual(t, bindingFromBuilder.ContextHash, bindingRejectBuilder.ContextHash)

	bindingDifferentID, err := BindVerificationOperation(AdtyGiftFulfillmentReviewOperation(43, "approve", ""))
	require.NoError(t, err)
	assert.NotEqual(t, bindingFromBuilder.ContextHash, bindingDifferentID.ContextHash)

	bindingDifferentNote, err := BindVerificationOperation(AdtyGiftFulfillmentReviewOperation(42, "reject", "other reason"))
	require.NoError(t, err)
	assert.NotEqual(t, bindingRejectBuilder.ContextHash, bindingDifferentNote.ContextHash)

	invalidContexts := []struct {
		name string
		raw  string
	}{
		{name: "empty_object", raw: `{}`},
		{name: "zero_id", raw: `{"id":0,"action":"approve"}`},
		{name: "negative_id", raw: `{"id":-1,"action":"approve"}`},
		{name: "missing_action", raw: `{"id":42}`},
		{name: "invalid_action", raw: `{"id":42,"action":"cancel"}`},
		{name: "extra_field", raw: `{"id":42,"action":"approve","extra":"nope"}`},
		{name: "note_too_long", raw: `{"id":42,"action":"reject","note":"` + strings.Repeat("a", adtyTopUpTextMaxLen+1) + `"}`},
	}
	for _, tc := range invalidContexts {
		t.Run(tc.name, func(t *testing.T) {
			_, bindErr := BindVerificationOperation(VerificationOperation{
				Scope:   VerificationScopeAdtyGiftFulfillmentReview,
				Context: json.RawMessage(tc.raw),
			})
			assert.ErrorIs(t, bindErr, ErrVerificationContextInvalid)
		})
	}
}

func TestSettlementHoldProofBindsSelectedCauseAndReason(t *testing.T) {
	first, err := BindVerificationOperation(AdtyAdminSettlementHoldOperation(42, AdtySettlementHoldRelease{HoldCode: model.AdtyHoldLegacyManual, Reason: "verified accounts"}))
	require.NoError(t, err)
	for _, release := range []AdtySettlementHoldRelease{
		{HoldCode: model.AdtyHoldOperatingShortfall, Reason: "verified accounts"},
		{HoldCode: model.AdtyHoldLegacyManual, Reason: "different reason"},
	} {
		other, err := BindVerificationOperation(AdtyAdminSettlementHoldOperation(42, release))
		require.NoError(t, err)
		assert.NotEqual(t, first.ContextHash, other.ContextHash)
	}
	_, err = BindVerificationOperation(AdtyAdminSettlementHoldOperation(42, AdtySettlementHoldRelease{HoldCode: model.AdtyHoldLegacyManual}))
	require.Error(t, err)
}

func TestAdtyGiftFulfillmentReviewRootOnlyAndAccessTokenScope(t *testing.T) {
	db := setupTopUpVerificationTestDB(t)

	scope, listed := AccessTokenVerificationScope(VerificationScopeAdtyGiftFulfillmentReview)
	assert.True(t, listed)
	assert.Empty(t, scope)

	rootPassHash, err := common.HashAccountPassword("RootReviewPass123!")
	require.NoError(t, err)
	rootUser := model.User{Username: "gf_root", Password: rootPassHash, Role: common.RoleRootUser, Status: common.UserStatusEnabled, AuthVersion: 1}
	adminUser := model.User{Username: "gf_admin", Role: common.RoleAdminUser, Status: common.UserStatusEnabled, AuthVersion: 1}
	commonUser := model.User{Username: "gf_user", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, AuthVersion: 1}
	require.NoError(t, db.Create(&rootUser).Error)
	require.NoError(t, db.Create(&adminUser).Error)
	require.NoError(t, db.Create(&commonUser).Error)

	rootID := AuthIdentity{UserID: rootUser.Id, SessionID: "sess-root", UserAuthVersion: 1, SessionVersion: 1}
	rootPAT := rootID
	rootPAT.SessionID = model.AccessTokenSessionID(42)
	_, err = GetVerificationRequirements(rootPAT, VerificationScopeAdtyGiftFulfillmentReview)
	assert.ErrorIs(t, err, ErrVerificationForbidden)
	adminID := AuthIdentity{UserID: adminUser.Id, SessionID: "sess-admin", UserAuthVersion: 1, SessionVersion: 1}
	userID := AuthIdentity{UserID: commonUser.Id, SessionID: "sess-user", UserAuthVersion: 1, SessionVersion: 1}

	assert.False(t, adtyTopUpVerificationForbidden(rootID, common.RoleRootUser, VerificationScopeAdtyGiftFulfillmentReview))
	assert.True(t, adtyTopUpVerificationForbidden(adminID, common.RoleAdminUser, VerificationScopeAdtyGiftFulfillmentReview))
	assert.True(t, adtyTopUpVerificationForbidden(userID, common.RoleCommonUser, VerificationScopeAdtyGiftFulfillmentReview))

	reqs, err := GetVerificationRequirements(rootID, VerificationScopeAdtyGiftFulfillmentReview)
	require.NoError(t, err)
	require.NotEmpty(t, reqs.Methods)
	foundPassword := false
	for _, opt := range reqs.Methods {
		assert.NotEqual(t, "root_exempt", opt.Method)
		if opt.Method == VerificationMethodPassword && opt.Available {
			foundPassword = true
		}
	}
	assert.True(t, foundPassword, "root must authenticate with password or 2FA instead of root_exempt")

	_, err = VerifySecurityInput(rootID, VerificationInput{
		Method:  "root_exempt",
		Scope:   VerificationScopeAdtyGiftFulfillmentReview,
		Context: json.RawMessage(`{"id":1,"action":"reject","note":""}`),
	})
	assert.ErrorIs(t, err, ErrProofMethod)

	_, err = GetVerificationRequirements(adminID, VerificationScopeAdtyGiftFulfillmentReview)
	assert.ErrorIs(t, err, ErrVerificationForbidden)

	_, err = GetVerificationRequirements(userID, VerificationScopeAdtyGiftFulfillmentReview)
	assert.ErrorIs(t, err, ErrVerificationForbidden)
}

func TestAdtyEpayChannelWriteAndStatusScopesValidateContext(t *testing.T) {
	oldSecret := common.SessionSecret
	if common.SessionSecret == "" {
		common.SessionSecret = "test-session-secret-epay-write"
	}
	t.Cleanup(func() { common.SessionSecret = oldSecret })

	// Create requires channel_id == 0.
	createBind, err := BindVerificationOperation(AdtyEpayChannelWriteOperation(0, "create"))
	require.NoError(t, err)
	assert.Equal(t, VerificationScopeAdtyEpayChannelWrite, createBind.Scope)
	_, err = BindVerificationOperation(AdtyEpayChannelWriteOperation(5, "create"))
	assert.ErrorIs(t, err, ErrVerificationContextInvalid)

	// update, delete, replace, and revoke require channel_id > 0 (status has its own scope).
	for _, action := range []string{"update", "delete", "replace", "revoke"} {
		t.Run("action_"+action, func(t *testing.T) {
			b, bindErr := BindVerificationOperation(AdtyEpayChannelWriteOperation(7, action))
			require.NoError(t, bindErr)
			assert.NotEmpty(t, b.ContextHash)

			rawBind, rawErr := BindVerificationOperation(VerificationOperation{
				Scope:   VerificationScopeAdtyEpayChannelWrite,
				Context: json.RawMessage(`{"channel_id":7,"action":" ` + strings.ToUpper(action) + ` "}`),
			})
			require.NoError(t, rawErr)
			assert.Equal(t, b.ContextHash, rawBind.ContextHash)

			_, zeroErr := BindVerificationOperation(AdtyEpayChannelWriteOperation(0, action))
			assert.ErrorIs(t, zeroErr, ErrVerificationContextInvalid)
			_, negErr := BindVerificationOperation(AdtyEpayChannelWriteOperation(-1, action))
			assert.ErrorIs(t, negErr, ErrVerificationContextInvalid)
		})
	}

	// Dedicated adty.epay.channel.status binds channel_id > 0 and valid status.
	for _, status := range []string{"enabled", "disabled", "maintenance"} {
		b, bindErr := BindVerificationOperation(AdtyEpayChannelStatusOperation(7, status))
		require.NoError(t, bindErr)
		assert.Equal(t, VerificationScopeAdtyEpayChannelStatus, b.Scope)
		assert.NotEmpty(t, b.ContextHash)
	}
	_, badStatusErr := BindVerificationOperation(AdtyEpayChannelStatusOperation(7, "unknown"))
	assert.ErrorIs(t, badStatusErr, ErrVerificationContextInvalid)
	_, zeroStatusErr := BindVerificationOperation(AdtyEpayChannelStatusOperation(0, "enabled"))
	assert.ErrorIs(t, zeroStatusErr, ErrVerificationContextInvalid)

	for _, raw := range []string{
		`{}`,
		`{"channel_id":7,"action":"status"}`,
		`{"channel_id":7,"action":"unknown"}`,
		`{"channel_id":7,"action":"update","extra":true}`,
	} {
		_, badErr := BindVerificationOperation(VerificationOperation{
			Scope:   VerificationScopeAdtyEpayChannelWrite,
			Context: json.RawMessage(raw),
		})
		assert.ErrorIs(t, badErr, ErrVerificationContextInvalid)
	}
}
