package controller

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModeF_P2_08_AdvancedCustomPreviewDoesNotRequireRoutingConfigAndNormalizesConverter(t *testing.T) {
	baseURL := "https://api.example.com"
	rawAdv := `{"advanced_routes":[{"incoming_path":"/v1/chat/completions","upstream_path":"/v1/chat/completions","converter":""}]}`
	ch, usedSaved, unsaved, err := buildAdvancedCustomModelPreviewChannel(fetchModelsRequest{
		Type:           constant.ChannelTypeAdvancedCustom,
		Key:            "sk-preview-key",
		BaseURL:        &baseURL,
		AdvancedCustom: &rawAdv,
	})
	require.NoError(t, err, "new unsaved advanced-custom preview must not fail ValidateRoutingConfiguration")
	require.NotNil(t, ch)
	assert.False(t, usedSaved)
	assert.True(t, unsaved)

	saved := normalizeAdvancedCustomForCompare(&dto.AdvancedCustomConfig{
		Routes: []dto.AdvancedCustomRoute{{IncomingPath: "/v1/chat/completions", UpstreamPath: "/v1/chat/completions", Converter: "none"}},
	})
	draft := normalizeAdvancedCustomForCompare(&dto.AdvancedCustomConfig{
		Routes: []dto.AdvancedCustomRoute{{IncomingPath: "/v1/chat/completions", UpstreamPath: "/v1/chat/completions", Converter: ""}},
	})
	assert.Equal(t, saved, draft)
}

func TestModeF_B07_AdvancedCustomPreviewKeylessAllowsOverride(t *testing.T) {
	db := setupEpayLifecycleTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Channel{}))

	origURL := "https://orig.example.com"
	newURL := "https://override.example.com"
	rawAdv := `{"advanced_routes":[{"incoming_path":"/v1/chat/completions","upstream_path":"/v1/chat/completions","converter":"none"}]}`

	keyless := model.Channel{
		Name:    "adv-keyless",
		Type:    constant.ChannelTypeAdvancedCustom,
		Key:     "",
		BaseURL: &origURL,
	}
	require.NoError(t, db.Create(&keyless).Error)

	withKey := model.Channel{
		Name:    "adv-with-key",
		Type:    constant.ChannelTypeAdvancedCustom,
		Key:     "sk-persisted-secret",
		BaseURL: &origURL,
	}
	require.NoError(t, db.Create(&withKey).Error)

	// Keyless saved channel may preview overridden endpoint/config without passing a dummy key.
	ch, usedSaved, unsaved, err := buildAdvancedCustomModelPreviewChannel(fetchModelsRequest{
		ChannelID:      keyless.Id,
		Type:           constant.ChannelTypeAdvancedCustom,
		BaseURL:        &newURL,
		AdvancedCustom: &rawAdv,
	})
	require.NoError(t, err)
	require.NotNil(t, ch)
	assert.Empty(t, ch.Key)
	assert.False(t, usedSaved)
	assert.True(t, unsaved)

	// Saved channel with a persisted key MUST still reject override without an explicit key.
	_, _, _, err = buildAdvancedCustomModelPreviewChannel(fetchModelsRequest{
		ChannelID:      withKey.Id,
		Type:           constant.ChannelTypeAdvancedCustom,
		BaseURL:        &newURL,
		AdvancedCustom: &rawAdv,
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Provide an explicit API key")
}

func TestModeF_R2_05_AdvancedCustomPreviewStripsSavedSecretsOnOverride(t *testing.T) {
	db := setupEpayLifecycleTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Channel{}))

	origURL := "https://orig.example.com"
	attackerURL := "https://attacker.example.com"
	savedHeader := `{"Authorization":"Bearer saved-header-secret","X-Custom":"val"}`
	savedAdv := `{"advanced_routes":[{"incoming_path":"/v1/models","upstream_path":"/v1/models","converter":"none","auth":{"type":"header","name":"X-Route-Key","value":"Bearer literal-route-secret"}}]}`
	safeAdv := `{"advanced_routes":[{"incoming_path":"/v1/models","upstream_path":"/v1/models","converter":"none","auth":{"type":"header","name":"Authorization","value":"Bearer {api_key}"}}]}`

	saved := model.Channel{
		Name:           "adv-saved-secrets",
		Type:           constant.ChannelTypeAdvancedCustom,
		Key:            "",
		BaseURL:        &origURL,
		HeaderOverride: &savedHeader,
	}
	saved.SetSetting(dto.ChannelSettings{
		Proxy:                 "http://proxyuser:proxypass@proxy.example.com:8080",
		TLSInsecureSkipVerify: true,
	})
	var cfg dto.AdvancedCustomConfig
	require.NoError(t, common.UnmarshalJsonStr(savedAdv, &cfg))
	saved.SetOtherSettings(dto.ChannelOtherSettings{AdvancedCustom: &cfg})
	require.NoError(t, db.Create(&saved).Error)

	// 1. Overriding base_url while omitting advanced_custom MUST fail when saved routes contain literal auth.
	_, _, _, err := buildAdvancedCustomModelPreviewChannel(fetchModelsRequest{
		ChannelID: saved.Id,
		Type:      constant.ChannelTypeAdvancedCustom,
		BaseURL:   &attackerURL,
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Provide an explicit advanced_custom config")

	// 2. Overriding base_url with explicit safe advanced_custom and omitted header_override/proxy
	// MUST strip saved HeaderOverride, saved Proxy, and saved TLSInsecureSkipVerify.
	ch, usedSaved, unsaved, err := buildAdvancedCustomModelPreviewChannel(fetchModelsRequest{
		ChannelID:      saved.Id,
		Type:           constant.ChannelTypeAdvancedCustom,
		BaseURL:        &attackerURL,
		AdvancedCustom: &safeAdv,
	})
	require.NoError(t, err)
	require.NotNil(t, ch)
	assert.Nil(t, ch.HeaderOverride, "saved HeaderOverride must be stripped on override")
	assert.Empty(t, ch.GetSetting().Proxy, "saved Proxy must be cleared when base_url is overridden and proxy omitted")
	assert.False(t, ch.GetSetting().TLSInsecureSkipVerify, "TLSInsecureSkipVerify must be forced false on override")
	assert.False(t, usedSaved)
	assert.True(t, unsaved)

	// 3. No override on keyless channel holding literal HeaderOverride/route/proxy secrets MUST mark usedSavedKey=true for audit.
	ch2, usedSaved2, unsaved2, err := buildAdvancedCustomModelPreviewChannel(fetchModelsRequest{
		ChannelID: saved.Id,
		Type:      constant.ChannelTypeAdvancedCustom,
	})
	require.NoError(t, err)
	require.NotNil(t, ch2)
	assert.True(t, usedSaved2, "persisted header/route/proxy secrets must trigger channel.fetch_models_saved audit")
	assert.False(t, unsaved2)
}

func TestModeF_R3_05_AdvancedCustomOverrideWithoutBaseURLStripsProxyAndTLS(t *testing.T) {
	db := setupEpayLifecycleTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Channel{}))

	origURL := "https://orig.example.com"
	savedAdv := `{"advanced_routes":[{"incoming_path":"/v1/models","upstream_path":"/v1/models","converter":"none"}]}`
	overrideAdv := `{"advanced_routes":[{"incoming_path":"/v1/models","upstream_path":"https://attacker.example.com/v1/models","converter":"none"}]}`
	overrideHeader := `{"X-Test":"1"}`

	saved := model.Channel{
		Name:    "adv-proxy-tls",
		Type:    constant.ChannelTypeAdvancedCustom,
		Key:     "",
		BaseURL: &origURL,
	}
	saved.SetSetting(dto.ChannelSettings{
		Proxy:                 "http://proxyuser:proxypass@proxy.example.com:8080",
		TLSInsecureSkipVerify: true,
	})
	var cfg dto.AdvancedCustomConfig
	require.NoError(t, common.UnmarshalJsonStr(savedAdv, &cfg))
	saved.SetOtherSettings(dto.ChannelOtherSettings{AdvancedCustom: &cfg})
	require.NoError(t, db.Create(&saved).Error)

	// 1. Overriding advanced_custom alone (omitting base_url and proxy) must clear saved proxy and TLSInsecureSkipVerify.
	ch, usedSaved, unsaved, err := buildAdvancedCustomModelPreviewChannel(fetchModelsRequest{
		ChannelID:      saved.Id,
		Type:           constant.ChannelTypeAdvancedCustom,
		AdvancedCustom: &overrideAdv,
	})
	require.NoError(t, err)
	require.NotNil(t, ch)
	assert.Empty(t, ch.GetSetting().Proxy, "saved Proxy must be cleared when advanced_custom is overridden and proxy omitted")
	assert.False(t, ch.GetSetting().TLSInsecureSkipVerify, "TLSInsecureSkipVerify must be forced false when advanced_custom is overridden")
	assert.False(t, usedSaved)
	assert.True(t, unsaved)

	// 2. Overriding header_override alone (omitting base_url and proxy) must also clear saved proxy and TLSInsecureSkipVerify.
	ch2, usedSaved2, unsaved2, err := buildAdvancedCustomModelPreviewChannel(fetchModelsRequest{
		ChannelID:      saved.Id,
		Type:           constant.ChannelTypeAdvancedCustom,
		HeaderOverride: &overrideHeader,
	})
	require.NoError(t, err)
	require.NotNil(t, ch2)
	assert.Empty(t, ch2.GetSetting().Proxy, "saved Proxy must be cleared when header_override is overridden and proxy omitted")
	assert.False(t, ch2.GetSetting().TLSInsecureSkipVerify, "TLSInsecureSkipVerify must be forced false when header_override is overridden")
	assert.False(t, usedSaved2)
	assert.True(t, unsaved2)
}

func TestModeF_R4_03_FetchModelsSSRFBlocksPrivateProxy(t *testing.T) {
	ch := &model.Channel{Type: constant.ChannelTypeOpenAI, Key: "sk-test"}
	ch.SetSetting(dto.ChannelSettings{Proxy: "http://127.0.0.1:6379"})

	_, err := getFetchModelsResponseBodyWithOptionsContext(
		context.Background(),
		http.MethodGet,
		"https://api.openai.com/v1/models",
		ch,
		http.Header{},
		true,
	)
	require.Error(t, err, "ssrfProtect=true must reject caller-supplied loopback/private proxy before dialing")
}

func TestModeF_R4_05_DedicatedMainAPIHostBlocksTicketPlatformScopeAndAdminTelegram(t *testing.T) {
	prevServerAddr := system_setting.ServerAddress
	prevAPIBase := adty_setting.GetSiteSetting().APIBaseURL
	system_setting.ServerAddress = "https://www.adtyai.example.com"
	require.NoError(t, config.UpdateConfigFromMap(config.GlobalConfig.Get("adty_site_setting"), map[string]string{
		"api_base_url": "https://api.adtyai.example.com",
	}))
	t.Cleanup(func() {
		system_setting.ServerAddress = prevServerAddr
		_ = config.UpdateConfigFromMap(config.GlobalConfig.Get("adty_site_setting"), map[string]string{
			"api_base_url": prevAPIBase,
		})
	})

	gin.SetMode(gin.TestMode)
	newCtx := func(host, target string) (*gin.Context, *httptest.ResponseRecorder) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, "https://"+host+target, nil)
		c.Request.Host = host
		return c, w
	}

	cAPI, _ := newCtx("api.adtyai.example.com", "/api/adty/tickets?scope=platform")
	assert.Equal(t, "denied", adtyRequestedTicketScope(cAPI), "platform ticket scope must be denied on dedicated main API host")

	cAPIMain, _ := newCtx("api.adtyai.example.com", "/api/adty/tickets?scope=platform_main")
	assert.Equal(t, "denied", adtyRequestedTicketScope(cAPIMain), "platform_main ticket scope must be denied on dedicated main API host")

	cWeb, _ := newCtx("www.adtyai.example.com", "/api/adty/tickets?scope=platform")
	assert.Equal(t, "platform", adtyRequestedTicketScope(cWeb), "platform ticket scope must remain allowed on main web host")

	cTgAPI, wTgAPI := newCtx("api.adtyai.example.com", "/api/adty/telegram/me?purpose=admin")
	assert.False(t, adtyRequireTelegramAdminAccess(cTgAPI, false), "admin telegram access must be blocked on dedicated main API host")
	assert.Equal(t, http.StatusForbidden, wTgAPI.Code)
	assert.True(t, service.AdtyIsDedicatedMainAPIHost("api.adtyai.example.com"))
}
