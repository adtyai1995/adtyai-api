package router

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRound5P0_02_P1_01_P2_09_OptionBypassSecurityBoundaryAndAuthzCatalog(t *testing.T) {
	gin.SetMode(gin.TestMode)

	// R5-P0-02: Generic PUT /api/option/ must reject model pricing and request policy options.
	for _, body := range []string{
		`{"key":"billing_setting.billing_expr","value":"{\"gpt-4o\":\"0\"}"}`,
		`{"key":"billing_setting.billing_mode","value":"{}"}`,
		`{"key":"CheckSensitiveEnabled","value":"false"}`,
		`{"key":"channel_affinity_setting.enabled","value":"false"}`,
		`{"key":"RetryTimes","value":"0"}`,
	} {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPut, "/api/option/", bytes.NewBufferString(body))
		c.Request.Header.Set("Content-Type", "application/json")
		c.Set("id", 1)
		c.Set("role", common.RoleRootUser)
		controller.UpdateOption(c)
		assert.Equal(t, http.StatusBadRequest, rec.Code, "generic PUT /api/option/ must reject %s", body)
	}

	// R5-P1-01: Billing/financial boundary options must require step-up proof.
	for _, k := range []string{
		"GroupRatio",
		"adty_group_model_allow",
		"QuotaForNewUser",
		"PreConsumedQuota",
		"Price",
		"USDExchangeRate",
		"MinTopUp",
		"grok.violation_deduction_enabled",
		"grok.violation_deduction_amount",
	} {
		assert.True(t, service.IsSecurityBoundaryOptionKey(k), "expected %s to require step-up", k)
	}
	for _, key := range []string{"TopupGroupRatio", "GroupGroupRatio", "group_ratio_setting.group_group_ratio"} {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPut, "/api/option/", bytes.NewBufferString(`{"key":"`+key+`","value":"{}"}`))
		c.Request.Header.Set("Content-Type", "application/json")
		c.Set("id", 1)
		c.Set("role", common.RoleRootUser)
		controller.UpdateOption(c)
		assert.Equal(t, http.StatusBadRequest, rec.Code)
	}

	// R5-P2-09: Root-only adty_site:create and adty_site:settings must not appear in authz catalog.
	authz.AdtyRegisterResources()
	cat := authz.Catalog()
	for _, res := range cat {
		if res.Resource != authz.ResourceAdtySite {
			continue
		}
		for _, act := range res.Actions {
			assert.NotEqual(t, authz.ActionCreate, act.Action, "adty_site:create must not be exposed to sub-admins")
			assert.NotEqual(t, authz.ActionSettings, act.Action, "adty_site:settings must not be exposed to sub-admins")
		}
	}

	// R5-P1-08: settlement_resume binds under Root-only adty.admin.site.lifecycle, NOT adty.admin.site.adjust.
	_, err := service.BindVerificationOperation(service.AdtyAdminSiteAdjustOperation(11, "settlement_resume"))
	require.Error(t, err)
	binding, err := service.BindVerificationOperation(service.AdtyAdminSiteLifecycleOperation(11, "settlement_resume"))
	require.NoError(t, err)
	assert.Equal(t, service.VerificationScopeAdtyAdminSiteLifecycle, binding.Scope)
}
