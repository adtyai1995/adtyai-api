package controller

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModeF_R18_01_OnlyRootCanDisableSiteOwner2FAOrClearSiteOwnerBindings(t *testing.T) {
	db := setupGuardsTestDB(t)
	require.NoError(t, db.AutoMigrate(
		&model.Option{}, &model.AuditIntent{}, &model.AuditLog{},
		&model.UserSession{}, &model.UserAccessToken{}, &model.AuthzPolicy{},
		&model.AuthFlow{}, &model.TwoFA{}, &model.AdtyNotificationPublication{},
		&model.AdtyTelegramBinding{},
	))
	oldSecret := common.SessionSecret
	common.SessionSecret = "round18-owner-sec-session-secret-0123456789"
	t.Cleanup(func() { common.SessionSecret = oldSecret })

	passHash, err := common.HashAccountPassword("Round18OwnerPass123!")
	require.NoError(t, err)
	now := time.Now().Unix()

	newActor := func(name string, role int) (model.User, string) {
		user := model.User{Username: name, Password: passHash, Role: role, Status: common.UserStatusEnabled, Group: "default", AuthVersion: 1}
		require.NoError(t, db.Create(&user).Error)
		sid := "sess-" + name
		require.NoError(t, db.Create(&model.UserSession{
			SID: sid, UserID: user.Id, Version: 1, UserAuthVersion: user.AuthVersion,
			Status: model.UserSessionStatusActive, RefreshHash: strings.Repeat("b", 64), LoginMethod: "password",
			CreatedAt: now, LastActiveAt: now, ExpiresAt: now + 3600,
		}).Error)
		return user, sid
	}
	root, rootSID := newActor("r18_sec_root", common.RoleRootUser)
	admin, adminSID := newActor("r18_sec_admin", common.RoleAdminUser)

	activeOwner := model.User{Username: "r18_act_owner", Password: passHash, Email: "act@example.test", TelegramId: "tg-act", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Group: "default", AuthVersion: 1}
	archivedOwner := model.User{Username: "r18_arc_owner", Password: passHash, Email: "arc@example.test", TelegramId: "tg-arc", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Group: "default", AuthVersion: 1}
	normalUser := model.User{Username: "r18_norm_user", Password: passHash, Email: "norm@example.test", TelegramId: "tg-norm", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Group: "default", AuthVersion: 1}
	for _, u := range []*model.User{&activeOwner, &archivedOwner, &normalUser} {
		require.NoError(t, db.Create(u).Error)
		require.NoError(t, db.Create(&model.TwoFA{UserId: u.Id, Secret: "JBSWY3DPEHPK3PXP", IsEnabled: true}).Error)
	}
	require.NoError(t, db.Create(&model.AdtySite{Id: 18101, OwnerUserId: activeOwner.Id, Subdomain: "r18act", Status: model.AdtySiteStatusActive}).Error)
	require.NoError(t, db.Create(&model.AdtySite{Id: 18102, OwnerUserId: archivedOwner.Id, Subdomain: "r18arc", Status: model.AdtySiteStatusClosed}).Error)

	issueProof := func(actor model.User, sid, scope string, ctxPayload any) string {
		raw, mErr := common.Marshal(ctxPayload)
		require.NoError(t, mErr)
		binding, bErr := service.BindVerificationOperation(service.VerificationOperation{Scope: scope, Context: raw})
		require.NoError(t, bErr)
		identity := service.AuthIdentity{UserID: actor.Id, SessionID: sid, UserAuthVersion: actor.AuthVersion, SessionVersion: 1}
		proof, cErr := service.CompleteSecurityVerification(identity, binding, service.VerificationMethodPassword)
		require.NoError(t, cErr)
		return proof.ProofToken
	}

	callDisable2FA := func(actor model.User, sid string, targetID int, withProof bool) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodDelete, "/api/user/"+strconv.Itoa(targetID)+"/2fa", nil)
		if withProof {
			c.Request.Header.Set("X-Security-Proof", issueProof(actor, sid, service.VerificationScopeAdminUserTwoFADisable, service.AdminUserContext{UserID: targetID}))
		}
		c.Params = gin.Params{{Key: "id", Value: strconv.Itoa(targetID)}}
		c.Set("id", actor.Id)
		c.Set("role", actor.Role)
		c.Set("session_id", sid)
		c.Set("auth_version", actor.AuthVersion)
		c.Set("session_version", int64(1))
		AdminDisable2FA(c)
		return rec
	}

	callClearBinding := func(actor model.User, sid string, targetID int, bindingType string, withProof bool) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodDelete, "/api/user/"+strconv.Itoa(targetID)+"/bindings/"+bindingType, nil)
		if withProof {
			c.Request.Header.Set("X-Security-Proof", issueProof(actor, sid, service.VerificationScopeAdminUserBindingClear, service.AdminUserBindingContext{UserID: targetID, BindingType: bindingType}))
		}
		c.Params = gin.Params{{Key: "id", Value: strconv.Itoa(targetID)}, {Key: "binding_type", Value: bindingType}}
		c.Set("id", actor.Id)
		c.Set("role", actor.Role)
		c.Set("session_id", sid)
		c.Set("auth_version", actor.AuthVersion)
		c.Set("session_version", int64(1))
		AdminClearUserBinding(c)
		return rec
	}

	// 1. Non-root admin is rejected with 403 ADTY_PERMISSION_DENIED for BOTH active and archived site owners
	// even without or with step-up proof, leaving 2FA and bindings intact.
	for _, owner := range []model.User{activeOwner, archivedOwner} {
		rec := callDisable2FA(admin, adminSID, owner.Id, true)
		assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
		var body map[string]any
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
		assert.Equal(t, AdtyPermissionDeniedCode, body["code"])

		for _, bt := range []string{"email", "telegram"} {
			recB := callClearBinding(admin, adminSID, owner.Id, bt, true)
			assert.Equal(t, http.StatusForbidden, recB.Code, recB.Body.String())
			var bodyB map[string]any
			require.NoError(t, json.Unmarshal(recB.Body.Bytes(), &bodyB))
			assert.Equal(t, AdtyPermissionDeniedCode, bodyB["code"])
		}

		enabled, err := model.IsTwoFAEnabled(owner.Id)
		require.NoError(t, err)
		assert.True(t, enabled, "site owner 2FA must remain enabled")
		var reloaded model.User
		require.NoError(t, db.First(&reloaded, owner.Id).Error)
		assert.NotEmpty(t, reloaded.Email)
		assert.NotEmpty(t, reloaded.TelegramId)

		// Direct model-layer transactional guard also blocks non-root admin role.
		assert.ErrorIs(t, model.DisableTwoFAWithAuthVersionForActorWithAudit(owner.Id, common.RoleAdminUser, false, nil, admin.Id), model.ErrSiteOwnerRootRequired)
		assert.ErrorIs(t, reloaded.ClearBindingForActorWithAudit("email", common.RoleAdminUser, false, nil), model.ErrSiteOwnerRootRequired)
	}

	// 2. Non-root admin CAN still disable 2FA and clear bindings on regular non-owner users.
	recNorm2FA := callDisable2FA(admin, adminSID, normalUser.Id, true)
	assert.Equal(t, http.StatusOK, recNorm2FA.Code, recNorm2FA.Body.String())
	recNormEmail := callClearBinding(admin, adminSID, normalUser.Id, "email", true)
	assert.Equal(t, http.StatusOK, recNormEmail.Code, recNormEmail.Body.String())

	// 3. Root CAN disable site owner 2FA and clear bindings, and both emit atomic in-site security notices.
	recRoot2FA := callDisable2FA(root, rootSID, activeOwner.Id, true)
	assert.Equal(t, http.StatusOK, recRoot2FA.Code, recRoot2FA.Body.String())
	recRootEmail := callClearBinding(root, rootSID, archivedOwner.Id, "email", true)
	assert.Equal(t, http.StatusOK, recRootEmail.Code, recRootEmail.Body.String())

	var notices []model.AdtyNotificationPublication
	require.NoError(t, db.Find(&notices).Error)
	seenBusiness := map[string]model.AdtyNotificationPublication{}
	for _, n := range notices {
		seenBusiness[n.Business] = n
	}
	require.Contains(t, seenBusiness, "security_2fa_reset")
	assert.Equal(t, "user:"+strconv.Itoa(activeOwner.Id), seenBusiness["security_2fa_reset"].TargetSiteName)
	assert.NotContains(t, seenBusiness["security_2fa_reset"].Content, root.Username)

	require.Contains(t, seenBusiness, "security_binding_cleared")
	assert.Equal(t, "user:"+strconv.Itoa(archivedOwner.Id), seenBusiness["security_binding_cleared"].TargetSiteName)
	assert.NotContains(t, seenBusiness["security_binding_cleared"].Content, root.Username)
}
