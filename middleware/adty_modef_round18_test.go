package middleware

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	pluginruntime "github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestModeF_R18_02_SharedTaskPluginEndpointStrictAffinityNotBypassed(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Ability{}, &model.AdtyGroup{}))

	prevDB := model.DB
	prevRedis := common.RedisEnabled
	prevMemCache := common.MemoryCacheEnabled
	prevRegistry := pluginruntime.DefaultRegistry
	model.DB = db
	common.RedisEnabled = false
	common.MemoryCacheEnabled = true

	affCfg := config.GlobalConfig.Get("channel_affinity_setting").(*operation_setting.ChannelAffinitySetting)
	prevAff := *affCfg
	t.Cleanup(func() {
		*affCfg = prevAff
		_, _ = service.ClearChannelAffinityCacheAll()
		pluginruntime.DefaultRegistry = prevRegistry
		model.DB = prevDB
		common.RedisEnabled = prevRedis
		common.MemoryCacheEnabled = prevMemCache
		if sqlDB, sqlErr := db.DB(); sqlErr == nil {
			_ = sqlDB.Close()
		}
	})

	*affCfg = operation_setting.ChannelAffinitySetting{
		Enabled:               true,
		SessionMode:           "strict",
		KeepOnChannelDisabled: false,
		MaxEntries:            100,
		DefaultTTLSeconds:     600,
		Rules: []operation_setting.ChannelAffinityRule{{
			Name:              "strict-shared-video",
			ModelRegex:        []string{"^shared-aff-r18$"},
			PathRegex:         []string{"^/v1/videos$"},
			KeySources:        []operation_setting.ChannelAffinityKeySource{{Type: "request_header", Key: "X-R18-Session"}},
			SessionMode:       "strict",
			IncludeRuleName:   true,
			IncludeUsingGroup: true,
		}},
	}
	_, _ = service.ClearChannelAffinityCacheAll()

	const pluginSrc = `export const meta={apiVersion:1,key:"aff-plugin-r18",name:"Aff Plugin R18",version:"1.0.0",author:{name:"Test"},models:["shared-aff-r18"],fetchMode:"per_task",protocols:["openai_video"]};
export const protocols={openai_video:{decodeRequest:(req)=>({kind:"submit",model:"shared-aff-r18",requestBody:{ok:true}}),render:(ctx,task)=>task.data}};
export function buildSubmitRequest(ctx){return {url:ctx.baseUrl+"/v",method:"POST"};}
export function parseSubmitResponse(){return {taskId:"t1"};}
export function buildQueryRequest(ctx){return {url:ctx.baseUrl+"/v",method:"GET"};}
export function parseTaskResult(){return {status:"SUCCESS"};}
export function listArtifacts(){return [];}
export function buildContentRequest(ctx){return {url:ctx.baseUrl+"/c"};}`

	reg := pluginruntime.NewRegistry()
	_, err = reg.Register(pluginSrc, pluginruntime.Options{Key: "aff-plugin-r18"})
	require.NoError(t, err)
	pluginruntime.DefaultRegistry = reg

	cost := 1.0
	setting := `{"task_plugin_key":"aff-plugin-r18"}`
	ch1 := model.Channel{
		Id:                   18201,
		Name:                 "strict-bound-disabled",
		Type:                 constant.ChannelTypeTaskPlugin,
		Key:                  "sk-1",
		Status:               common.ChannelStatusManuallyDisabled,
		Group:                "default",
		Models:               "shared-aff-r18",
		Setting:              &setting,
		ChannelSource:        model.ChannelSourceOfficialPool,
		SupplyCostMultiplier: &cost,
	}
	ch2 := model.Channel{
		Id:                   18202,
		Name:                 "other-enabled-channel",
		Type:                 constant.ChannelTypeTaskPlugin,
		Key:                  "sk-2",
		Status:               common.ChannelStatusEnabled,
		Group:                "default",
		Models:               "shared-aff-r18",
		Setting:              &setting,
		ChannelSource:        model.ChannelSourceOfficialPool,
		SupplyCostMultiplier: &cost,
	}
	require.NoError(t, db.Create(&ch1).Error)
	require.NoError(t, db.Create(&ch2).Error)
	require.NoError(t, ch2.AddAbilities(db))
	model.InitChannelCache()

	// Seed strict session affinity bound to disabled channel 18201.
	seedRec := httptest.NewRecorder()
	seedCtx, _ := gin.CreateTestContext(seedRec)
	seedCtx.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", nil)
	seedCtx.Request.Header.Set("X-R18-Session", "sess-strict-1")
	_, found := service.GetPreferredChannelByAffinity(seedCtx, "shared-aff-r18", "default")
	require.False(t, found)
	service.RecordChannelAffinity(seedCtx, ch1.Id)

	// Send request through RouteTaskPluginEndpoint -> PrepareTaskPluginEndpoint -> Distribute.
	// It MUST deterministically fail with 503 strict_session_binding_unavailable instead of
	// evicting the affinity during the pre-routing probe and silently routing to ch2!
	reachedHandler := false
	engine := gin.New()
	engine.POST("/v1/videos", func(c *gin.Context) {
		common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
		common.SetContextKey(c, constant.ContextKeyTokenGroup, "default")
		common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
		c.Next()
	}, RouteTaskPluginEndpoint(), PrepareTaskPluginEndpoint(), Distribute(), func(c *gin.Context) {
		reachedHandler = true
		c.Status(http.StatusOK)
	})

	req := httptest.NewRequest(http.MethodPost, "/v1/videos", bytes.NewBufferString(`{"model":"shared-aff-r18","prompt":"hello"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-R18-Session", "sess-strict-1")
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)

	assert.False(t, reachedHandler, "strict session bound to disabled channel must never fail over to ch2")
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "strict_session_binding_unavailable")
}
