package controller

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModeF_P2_04_RatioConfigRejectedOnSubsite(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/ratio_config", nil)
	c.Set(service.AdtySiteContextKey, &model.AdtySite{Id: 42, Subdomain: "sub"})
	GetRatioConfig(c)
	assert.Equal(t, http.StatusNotFound, rec.Code)
}

func TestModeF_P2_03_AdminDisable2FAAndClearBindingPersistAtomicAuditIntent(t *testing.T) {
	db := setupEpayLifecycleTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.TwoFA{}, &model.UserAccessToken{}, &model.AuditIntent{}))

	root := model.User{Id: 700, Username: "audit_root", Role: common.RoleRootUser, Status: common.UserStatusEnabled, AuthVersion: 1}
	target := model.User{Id: 701, Username: "audit_target", Email: "t@example.com", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, AuthVersion: 1}
	require.NoError(t, db.Create(&root).Error)
	require.NoError(t, db.Create(&target).Error)
	require.NoError(t, db.Create(&model.TwoFA{UserId: target.Id, Secret: "sealed", IsEnabled: true}).Error)

	// 1. DisableTwoFAWithAuthVersionForActorWithAudit writes AuditIntent atomically.
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodDelete, "/api/user/701/2fa", nil)
	c.Set("id", root.Id)
	c.Set("role", common.RoleRootUser)
	ev2fa := prepareManageAudit(c, target.Id, "user.2fa_disable", map[string]any{"username": target.Username})
	require.NoError(t, model.DisableTwoFAWithAuthVersionForActorWithAudit(target.Id, common.RoleRootUser, false, &ev2fa, root.Id))
	var cnt int64
	require.NoError(t, db.Model(&model.AuditIntent{}).Where("event_id = ?", ev2fa.EventId).Count(&cnt).Error)
	assert.Equal(t, int64(1), cnt)

	// 2. ClearBindingForActorWithAudit writes AuditIntent atomically.
	c2, _ := gin.CreateTestContext(httptest.NewRecorder())
	c2.Request = httptest.NewRequest(http.MethodDelete, "/api/user/701/bindings/email", nil)
	c2.Set("id", root.Id)
	c2.Set("role", common.RoleRootUser)
	evBind := prepareManageAudit(c2, target.Id, "user.binding_clear", map[string]any{"bindingType": "email", "username": target.Username})
	require.NoError(t, target.ClearBindingForActorWithAudit("email", common.RoleRootUser, false, &evBind))
	cnt = 0
	require.NoError(t, db.Model(&model.AuditIntent{}).Where("event_id = ?", evBind.EventId).Count(&cnt).Error)
	assert.Equal(t, int64(1), cnt)
}

func TestModeF_P2_06_StatelessOptionValidationRunsBeforeStepUpProof(t *testing.T) {
	gin.SetMode(gin.TestMode)
	setupEpayLifecycleTestDB(t)

	// Invalid TaskPublicAddress (bad scheme) must return validation error WITHOUT
	// requiring/consuming a Step-Up proof (i.e. NOT 403 step_up_required).
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPut, "/api/option/", strings.NewReader(`{"key":"TaskPublicAddress","value":"ftp://invalid.example"}`))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set("id", 1)
	c.Set("role", common.RoleRootUser)
	UpdateOption(c)
	assert.NotEqual(t, http.StatusForbidden, w.Code, "stateless URL validation must reject before Step-Up proof consumption")
}
