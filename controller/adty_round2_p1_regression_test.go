package controller

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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
