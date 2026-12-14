package controller

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestRound2P1_05_AdminUserWriteRoutesRequireSessionAndStepUpUnconditionally(t *testing.T) {
	db := setupGuardsTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Option{}, &model.AuditIntent{}, &model.AuditLog{}))

	root := model.User{Username: "r2_u_root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	target := model.User{Username: "r2_u_target", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Group: "default"}
	require.NoError(t, db.Create(&root).Error)
	require.NoError(t, db.Create(&target).Error)

	// 1. All 6 admin user write routes must declare session-only PAT rules.
	for _, key := range []string{
		"POST /api/user/",
		"PUT /api/user/",
		"DELETE /api/user/:id",
		"DELETE /api/user/:id/2fa",
		"DELETE /api/user/:id/bindings/:binding_type",
		"POST /api/user/manage",
	} {
		rule, ok := middleware.AccessTokenRouteRule(key)
		require.True(t, ok, "route rule %s must exist", key)
		assert.Equal(t, "session", rule.Kind(), "route %s must require browser session and reject PATs", key)
	}

	// 2. CreateUser rejects PAT even when creating a RoleCommonUser, and requires step-up proof for browser session.
	createBody := `{"username":"new_common_u","password":"Password123!","role":1}`
	recPAT := httptest.NewRecorder()
	cPAT, _ := gin.CreateTestContext(recPAT)
	cPAT.Request = httptest.NewRequest(http.MethodPost, "/api/user/", bytes.NewBufferString(createBody))
	cPAT.Request.Header.Set("Content-Type", "application/json")
	cPAT.Set("id", root.Id)
	cPAT.Set("role", root.Role)
	cPAT.Set("use_access_token", true)
	CreateUser(cPAT)
	assert.Equal(t, http.StatusForbidden, recPAT.Code)

	recNoProof := httptest.NewRecorder()
	cNoProof, _ := gin.CreateTestContext(recNoProof)
	cNoProof.Request = httptest.NewRequest(http.MethodPost, "/api/user/", bytes.NewBufferString(createBody))
	cNoProof.Request.Header.Set("Content-Type", "application/json")
	cNoProof.Set("id", root.Id)
	cNoProof.Set("role", root.Role)
	CreateUser(cNoProof)
	assert.NotEqual(t, http.StatusOK, recNoProof.Code)
	assert.Contains(t, recNoProof.Body.String(), "SECURITY_PROOF")

	// 3. UpdateUser rejects PAT and requires step-up proof even for display_name-only edits on common user.
	updateBody := `{"id":` + strconv.Itoa(target.Id) + `,"username":"r2_u_target","display_name":"Edited"}`
	recUpdPAT := httptest.NewRecorder()
	cUpdPAT, _ := gin.CreateTestContext(recUpdPAT)
	cUpdPAT.Request = httptest.NewRequest(http.MethodPut, "/api/user/", bytes.NewBufferString(updateBody))
	cUpdPAT.Request.Header.Set("Content-Type", "application/json")
	cUpdPAT.Set("id", root.Id)
	cUpdPAT.Set("role", root.Role)
	cUpdPAT.Set("use_access_token", true)
	UpdateUser(cUpdPAT)
	assert.Equal(t, http.StatusForbidden, recUpdPAT.Code)

	recUpdNoProof := httptest.NewRecorder()
	cUpdNoProof, _ := gin.CreateTestContext(recUpdNoProof)
	cUpdNoProof.Request = httptest.NewRequest(http.MethodPut, "/api/user/", bytes.NewBufferString(updateBody))
	cUpdNoProof.Request.Header.Set("Content-Type", "application/json")
	cUpdNoProof.Set("id", root.Id)
	cUpdNoProof.Set("role", root.Role)
	UpdateUser(cUpdNoProof)
	assert.NotEqual(t, http.StatusOK, recUpdNoProof.Code)
	assert.Contains(t, recUpdNoProof.Body.String(), "SECURITY_PROOF")

	// 4. rules/01 §6: a site staff identity keeps the 15-character minimum on the
	// admin edit and reset paths; the request is refused before step-up.
	staff := model.User{Username: "r2_u_staff", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Group: "default", StaffSiteId: 7}
	require.NoError(t, db.Create(&staff).Error)
	for _, tc := range []struct {
		method, path, body string
		handler            gin.HandlerFunc
	}{
		{http.MethodPut, "/api/user/", `{"id":` + strconv.Itoa(staff.Id) + `,"username":"r2_u_staff","password":"Short123!"}`, UpdateUser},
		{http.MethodPost, "/api/user/" + strconv.Itoa(staff.Id) + "/reset-password", `{"password":"Short123!"}`, AdminResetUserPassword},
		{http.MethodPost, "/api/user/" + strconv.Itoa(staff.Id) + "/reset-password", `{"random":true,"length":12}`, AdminResetUserPassword},
	} {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(tc.method, tc.path, bytes.NewBufferString(tc.body))
		c.Request.Header.Set("Content-Type", "application/json")
		c.Params = gin.Params{{Key: "id", Value: strconv.Itoa(staff.Id)}}
		c.Set("id", root.Id)
		c.Set("role", root.Role)
		tc.handler(c)
		assert.Contains(t, rec.Body.String(), "Staff passwords must contain between 15 and 128 characters.", tc.body)
		assert.NotContains(t, rec.Body.String(), "SECURITY_PROOF", tc.body)
	}
}

// 站长（含已归档站长）的密码只有 Root 能重置；普通管理员即使持有有效的二次验证也一律被拒，
// Root 重置成功后站长会收到不含明文密码的站内通知。
func TestRound2P1_OnlyRootResetsSiteOwnerPassword(t *testing.T) {
	db := setupGuardsTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Option{}, &model.AuditIntent{}, &model.AuditLog{},
		&model.UserSession{}, &model.UserAccessToken{}, &model.AuthzPolicy{}, &model.AuthFlow{}, &model.TwoFA{}, &model.AdtyNotificationPublication{}))
	oldSecret := common.SessionSecret
	common.SessionSecret = "round2-owner-password-session-secret-0123456789"
	t.Cleanup(func() { common.SessionSecret = oldSecret })

	passHash, err := common.HashAccountPassword("Round2OwnerPass123!")
	require.NoError(t, err)
	now := time.Now().Unix()
	newActor := func(name string, role int) (model.User, string) {
		user := model.User{Username: name, Password: passHash, Role: role, Status: common.UserStatusEnabled, Group: "default", AuthVersion: 1}
		require.NoError(t, db.Create(&user).Error)
		sid := "sess-" + name
		require.NoError(t, db.Create(&model.UserSession{
			SID: sid, UserID: user.Id, Version: 1, UserAuthVersion: user.AuthVersion,
			Status: model.UserSessionStatusActive, RefreshHash: strings.Repeat("a", 64), LoginMethod: "password",
			CreatedAt: now, LastActiveAt: now, ExpiresAt: now + 3600,
		}).Error)
		return user, sid
	}
	root, rootSID := newActor("r2_pw_root", common.RoleRootUser)
	admin, adminSID := newActor("r2_pw_admin", common.RoleAdminUser)
	activeOwner := model.User{Username: "r2_pw_owner", Password: passHash, Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Group: "default", AuthVersion: 1}
	archivedOwner := model.User{Username: "r2_pw_archived", Password: passHash, Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Group: "default", AuthVersion: 1}
	customer := model.User{Username: "r2_pw_customer", Password: passHash, Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Group: "default", AuthVersion: 1}
	for _, u := range []*model.User{&activeOwner, &archivedOwner, &customer} {
		require.NoError(t, db.Create(u).Error)
	}
	require.NoError(t, db.Create(&model.AdtySite{Id: 7101, OwnerUserId: activeOwner.Id, Subdomain: "r2pwact", Status: model.AdtySiteStatusActive}).Error)
	require.NoError(t, db.Create(&model.AdtySite{Id: 7102, OwnerUserId: archivedOwner.Id, Subdomain: "r2pwarc", Status: model.AdtySiteStatusClosed}).Error)

	// call 先按真实绑定拿到一次性二次验证凭据，再调用处理函数。
	call := func(actor model.User, sid string, targetID int, resetPassword bool, body string) (*httptest.ResponseRecorder, map[string]any) {
		action := ""
		handler, method, path := gin.HandlerFunc(UpdateUser), http.MethodPut, "/api/user/"
		if resetPassword {
			action = service.AdminUserPasswordResetAction
			handler, method, path = AdminResetUserPassword, http.MethodPost, "/api/user/"+strconv.Itoa(targetID)+"/reset-password"
		}
		payload, err := common.Marshal(service.AdminUserContext{UserID: targetID, Action: action})
		require.NoError(t, err)
		binding, err := service.BindVerificationOperation(service.VerificationOperation{Scope: service.VerificationScopeAdminUserUpdate, Context: payload})
		require.NoError(t, err)
		identity := service.AuthIdentity{UserID: actor.Id, SessionID: sid, UserAuthVersion: actor.AuthVersion, SessionVersion: 1}
		proof, err := service.CompleteSecurityVerification(identity, binding, service.VerificationMethodPassword)
		require.NoError(t, err)

		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(method, path, bytes.NewBufferString(body))
		c.Request.Header.Set("Content-Type", "application/json")
		c.Request.Header.Set("X-Security-Proof", proof.ProofToken)
		c.Params = gin.Params{{Key: "id", Value: strconv.Itoa(targetID)}}
		c.Set("id", actor.Id)
		c.Set("role", actor.Role)
		c.Set("session_id", sid)
		c.Set("auth_version", actor.AuthVersion)
		c.Set("session_version", int64(1))
		handler(c)
		var resp map[string]any
		require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &resp))
		return rec, resp
	}
	passwordOf := func(id int) string {
		var u model.User
		require.NoError(t, db.Select("password").First(&u, id).Error)
		return u.Password
	}
	noticesOf := func(id int) []model.AdtyNotificationPublication {
		var rows []model.AdtyNotificationPublication
		require.NoError(t, db.Where("audience = ? AND target_site_name = ?", "user", "user:"+strconv.Itoa(id)).Find(&rows).Error)
		return rows
	}
	updateBody := func(u model.User, extra string) string {
		return `{"id":` + strconv.Itoa(u.Id) + `,"username":"` + u.Username + `"` + extra + `}`
	}

	// 1. 普通管理员重置站长密码（在营、已归档），或经 UpdateUser 带 password 改密：一律 403，密码不变，没有通知。
	for _, owner := range []model.User{activeOwner, archivedOwner} {
		before := passwordOf(owner.Id)
		rec, resp := call(admin, adminSID, owner.Id, true, `{"random":true,"length":16}`)
		assert.Equal(t, http.StatusForbidden, rec.Code, owner.Username)
		assert.Equal(t, AdtyPermissionDeniedCode, resp["code"], owner.Username)
		assert.NotContains(t, rec.Body.String(), "generated_password", owner.Username)

		rec, resp = call(admin, adminSID, owner.Id, false, updateBody(owner, `,"password":"Round2NewOwnerPass456!"`))
		assert.Equal(t, http.StatusForbidden, rec.Code, owner.Username)
		assert.Equal(t, AdtyPermissionDeniedCode, resp["code"], owner.Username)

		assert.Equal(t, before, passwordOf(owner.Id), owner.Username)
		assert.Empty(t, noticesOf(owner.Id), owner.Username)
	}

	// 2. 不改密码的资料编辑不受影响；普通客户的密码仍可由管理员重置，且不产生站长通知。
	rec, resp := call(admin, adminSID, activeOwner.Id, false, updateBody(activeOwner, `,"display_name":"Owner Edited"`))
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, true, resp["success"])
	rec, resp = call(admin, adminSID, customer.Id, true, `{"random":true,"length":16}`)
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, true, resp["success"])
	assert.Empty(t, noticesOf(customer.Id))

	// 3. Root 仍可重置站长（在营、已归档）密码，站长各收到一条不含明文密码的通知。
	for _, owner := range []model.User{activeOwner, archivedOwner} {
		before := passwordOf(owner.Id)
		rec, resp := call(root, rootSID, owner.Id, true, `{"random":true,"length":16}`)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		data, _ := resp["data"].(map[string]any)
		generated, _ := data["generated_password"].(string)
		require.NotEmpty(t, generated)
		assert.NotEqual(t, before, passwordOf(owner.Id), owner.Username)

		notices := noticesOf(owner.Id)
		require.Len(t, notices, 1, owner.Username)
		assert.Equal(t, "security_password_reset", notices[0].Business)
		assert.NotContains(t, notices[0].Title+notices[0].Content, generated)
	}

	// 4. Root 经 UpdateUser 带 password 改站长密码同样通知站长。
	before := passwordOf(archivedOwner.Id)
	rec, resp = call(root, rootSID, archivedOwner.Id, false, updateBody(archivedOwner, `,"password":"Round2RootSetPass789!"`))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, true, resp["success"])
	assert.NotEqual(t, before, passwordOf(archivedOwner.Id))
	assert.Len(t, noticesOf(archivedOwner.Id), 2)
}

func TestPG18AdminPasswordResetReportsCommittedRecovery(t *testing.T) {
	for _, failRevocation := range []bool{false, true} {
		t.Run(strconv.FormatBool(failRevocation), func(t *testing.T) {
			db := setupTopUpAdminTestDB(t, true)
			require.NoError(t, db.AutoMigrate(&model.Option{}, &model.UserAccessToken{}, &model.AuthzPolicy{}, &model.AdtyTeamMember{}))
			auth := seedEpayAdminRootAuth(t, db)
			oldPassword, err := common.HashAccountPassword("OldCustomerPassword123!")
			require.NoError(t, err)
			user := model.User{Id: 100, Username: "password-recovery-target", Password: oldPassword, Role: common.RoleCommonUser, Status: common.UserStatusEnabled, AuthVersion: 1}
			require.NoError(t, db.Create(&user).Error)
			payload, err := common.Marshal(service.AdminUserContext{UserID: user.Id, Action: service.AdminUserPasswordResetAction})
			require.NoError(t, err)
			proof := auth.issueProof(t, service.VerificationOperation{Scope: service.VerificationScopeAdminUserUpdate, Context: payload})
			faults := 0
			if failRevocation {
				const callback = "test:password_reset_session_recovery"
				require.NoError(t, db.Callback().Query().Before("gorm:query").Register(callback, func(tx *gorm.DB) {
					if _, ok := tx.Statement.Dest.(*[]model.UserSession); ok {
						faults++
						_ = tx.AddError(errors.New("synthetic session revocation unavailable"))
					}
				}))
				t.Cleanup(func() { assert.NoError(t, db.Callback().Query().Remove(callback)) })
			}
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/api/user/100/reset-password", strings.NewReader(`{"password":"NewCustomerPassword456!"}`))
			c.Params = gin.Params{{Key: "id", Value: "100"}}
			auth.apply(c, proof)
			AdminResetUserPassword(c)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			var response struct {
				Success            bool     `json:"success"`
				Committed          bool     `json:"committed"`
				RecoveryRequired   bool     `json:"recovery_required"`
				PostCommitWarnings []string `json:"post_commit_warnings"`
				Data               struct {
					UserID            int    `json:"user_id"`
					GeneratedPassword string `json:"generated_password"`
				} `json:"data"`
			}
			require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &response))
			require.True(t, response.Success, rec.Body.String())
			assert.True(t, response.Committed)
			assert.Equal(t, failRevocation, response.RecoveryRequired)
			assert.Equal(t, user.Id, response.Data.UserID)
			assert.Empty(t, response.Data.GeneratedPassword)
			if failRevocation {
				assert.Positive(t, faults)
				assert.Contains(t, response.PostCommitWarnings, "session_revoke_failed")
			} else {
				assert.Empty(t, response.PostCommitWarnings)
			}
			require.NoError(t, db.First(&user, user.Id).Error)
			assert.NotEqual(t, oldPassword, user.Password, "the password was committed despite recovery failure")
			assert.EqualValues(t, 2, user.AuthVersion)
			assert.Contains(t, rec.Header().Get("Cache-Control"), "no-store")
		})
	}
}

func TestRound2P1_07_08_MidjourneyTerminalStatusIrreversible(t *testing.T) {
	db := setupGuardsTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Task{}))

	// Seed a Midjourney task whose status is already SUCCESS even with incomplete progress string.
	mj := &model.Midjourney{
		UserId: 1, ChannelId: 1, MjId: "mj_terminal_ok",
		Status: "SUCCESS", Progress: "50%", Quota: 1000,
	}
	require.NoError(t, mj.Insert())

	// GetAllUnFinishTasks and HasUnfinishedMidjourneyTasks MUST exclude SUCCESS/FAILURE rows.
	assert.Empty(t, model.GetAllUnFinishTasks())
	assert.False(t, model.HasUnfinishedMidjourneyTasks())

	// UpdateWithStatus MUST refuse to overwrite terminal SUCCESS back to FAILURE.
	mj.Status = "FAILURE"
	mj.Progress = "100%"
	won, err := mj.UpdateWithStatus("SUCCESS")
	require.NoError(t, err)
	assert.False(t, won, "terminal SUCCESS Midjourney task must never transition to FAILURE")

	var persisted model.Task
	require.NoError(t, db.Where("platform = ? AND task_id = ?", constant.TaskPlatformMidjourney, "mj_terminal_ok").First(&persisted).Error)
	assert.Equal(t, model.TaskStatus("SUCCESS"), persisted.Status)
}

// An administrator who is not Root cannot delete a user that still has assets;
// the answer is a translatable message, not the generic failure.
func TestDeleteUserBlockErrorNamesRootForRemainingAssets(t *testing.T) {
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodDelete, "/api/user/1", nil)

	assert.True(t, writeUserDeleteBlockError(c, model.ErrUserDeleteAssetsRequireRoot))
	assert.Contains(t, rec.Body.String(), model.ErrUserDeleteAssetsRequireRoot.Error())
	assert.NotContains(t, rec.Body.String(), model.ErrUserDeleteAssetsRequireWaiver.Error())
}
