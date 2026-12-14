package router

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/plugins"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The website domain must refuse every relay call with 403 api_domain_required
// before anything is forwarded. A plugin route hit with a method it does not
// declare goes through the engine's method-not-allowed handler instead of the
// route's own host guard, so that handler has to apply the same host rule: a
// 405 from the website domain would let anyone probe which plugin paths exist.
func TestPluginRouteWrongMethodOnWebsiteDomainIsRejectedLikeAnyRelayCall(t *testing.T) {
	gin.SetMode(gin.TestMode)
	_ = setupAdtyDocsBrandDB(t)

	prevServerAddress := system_setting.GetServerAddress()
	prevSiteSetting := *adty_setting.GetSiteSetting()
	system_setting.ServerAddress = "https://www.adtyai.test"
	require.NoError(t, config.UpdateConfigFromMap(config.GlobalConfig.Get("adty_site_setting"), map[string]string{
		"api_base_url": "https://api.adtyai.test",
	}))
	service.InvalidateAdtySiteCache()
	t.Cleanup(func() {
		system_setting.ServerAddress = prevServerAddress
		_ = config.UpdateConfigFromMap(config.GlobalConfig.Get("adty_site_setting"), map[string]string{
			"api_base_url": prevSiteSetting.APIBaseURL,
		})
		service.InvalidateAdtySiteCache()
	})

	outer := gin.New()
	SetApiRouter(outer)
	SetRelayRouter(outer)
	SetTaskPluginProtocolRouter(outer)
	SetVideoRouter(outer)
	SetTaskRouter(outer)
	SetAdtyWebRoutes(outer)

	reg := jsplugin.NewRegistry()
	source, err := plugins.Source("xai")
	require.NoError(t, err)
	_, err = reg.RegisterFactory(source, jsplugin.Options{Key: "xai"})
	require.NoError(t, err)
	builder := newPluginGenerationBuilder(outer.Routes(), nil, productionPluginRouteHandlers)
	require.NoError(t, reg.SetGenerationPreparer(builder.prepare))
	generation := reg.Generation()
	require.NotNil(t, generation)
	require.True(t, generation.MatchesRoute(http.MethodPost, "/xai/v1/videos/generations"))
	// GET would match the plugin's /v1/videos/:request_id wildcard; PUT and DELETE
	// are declared by no xai route, so they reach the method-not-allowed handler.
	require.False(t, generation.MatchesRoute(http.MethodPut, "/xai/v1/videos/generations"))
	require.False(t, generation.MatchesRoute(http.MethodDelete, "/xai/v1/videos/generations"))

	do := func(method, host string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "https://"+host+"/xai/v1/videos/generations", nil)
		req.Host = host
		rec := httptest.NewRecorder()
		generation.RuntimeHandler().ServeHTTP(rec, req)
		return rec
	}

	for _, method := range []string{http.MethodPut, http.MethodDelete, http.MethodOptions} {
		web := do(method, "www.adtyai.test")
		assert.Equal(t, http.StatusForbidden, web.Code, "%s on the website domain", method)
		assert.Contains(t, web.Body.String(), "api_domain_required", "%s on the website domain", method)
		assert.Empty(t, web.Header().Get("Allow"), "%s on the website domain must not reveal the allowed methods", method)
	}

	// On the API domain nothing changes: a wrong method is still a plain 405.
	api := do(http.MethodPut, "api.adtyai.test")
	assert.Equal(t, http.StatusMethodNotAllowed, api.Code)
	assert.Contains(t, api.Header().Get("Allow"), http.MethodPost)
	assert.Equal(t, http.StatusNoContent, do(http.MethodOptions, "api.adtyai.test").Code)
}
