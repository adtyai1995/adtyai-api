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
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestModeF_R17_06_PrepareTaskPluginEndpointMultiPluginOriginTaskAndDecodedState(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Task{}, &model.Channel{}))

	prevDB := model.DB
	prevCache := common.MemoryCacheEnabled
	prevRedis := common.RedisEnabled
	model.DB = db
	common.MemoryCacheEnabled = false
	common.RedisEnabled = false
	t.Cleanup(func() {
		model.DB = prevDB
		common.MemoryCacheEnabled = prevCache
		common.RedisEnabled = prevRedis
		if sqlDB, sqlErr := db.DB(); sqlErr == nil {
			_ = sqlDB.Close()
		}
	})

	const srcAlpha = `export const meta={apiVersion:1,key:"multi-alpha",name:"Multi Alpha",version:"1.0.0",author:{name:"Test"},models:["shared-video-r17"],fetchMode:"per_task",protocols:["openai_video"]};
export const protocols={openai_video:{decodeRequest:(req)=>{
	const body=(req.body&&req.body.value)||req.body||{};
	const out={kind:"submit",model:"shared-video-r17",action:"alpha_action",requestBody:{provider:"alpha",prompt:body.prompt||""}};
	if(body.remix_id){out.originTaskIds=[body.remix_id];}
	return out;
},render:(ctx,task)=>task.data}};
export function buildSubmitRequest(ctx){return {url:ctx.baseUrl+"/alpha",method:"POST"};}
export function parseSubmitResponse(){return {taskId:"a1"};}
export function buildQueryRequest(ctx){return {url:ctx.baseUrl+"/alpha",method:"GET"};}
export function parseTaskResult(){return {status:"SUCCESS"};}
export function listArtifacts(){return [];}
export function buildContentRequest(ctx){return {url:ctx.baseUrl+"/alpha/c"};}`

	const srcBeta = `export const meta={apiVersion:1,key:"multi-beta",name:"Multi Beta",version:"1.0.0",author:{name:"Test"},models:["shared-video-r17"],fetchMode:"per_task",protocols:["openai_video"]};
export const protocols={openai_video:{decodeRequest:(req)=>{
	const body=(req.body&&req.body.value)||req.body||{};
	const out={kind:"submit",model:"shared-video-r17",action:"beta_action",requestBody:{provider:"beta",prompt:body.prompt||""}};
	if(body.remix_id){out.originTaskIds=[body.remix_id];}
	return out;
},render:(ctx,task)=>task.data}};
export function buildSubmitRequest(ctx){return {url:ctx.baseUrl+"/beta",method:"POST"};}
export function parseSubmitResponse(){return {taskId:"b1"};}
export function buildQueryRequest(ctx){return {url:ctx.baseUrl+"/beta",method:"GET"};}
export function parseTaskResult(){return {status:"SUCCESS"};}
export function listArtifacts(){return [];}
export function buildContentRequest(ctx){return {url:ctx.baseUrl+"/beta/c"};}`

	reg := pluginruntime.NewRegistry()
	pluginAlpha, err := reg.Register(srcAlpha, pluginruntime.Options{Key: "multi-alpha"})
	require.NoError(t, err)
	pluginBeta, err := reg.Register(srcBeta, pluginruntime.Options{Key: "multi-beta"})
	require.NoError(t, err)
	gen := reg.Generation()

	user := &model.User{Id: 17610, Username: "r17_multi_user", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(user).Error)
	chBeta := &model.Channel{
		Id:      17611,
		Name:    "beta-ch",
		Type:    constant.ChannelTypeTaskPlugin,
		Key:     "sk-beta",
		Status:  common.ChannelStatusEnabled,
		Setting: common.GetPointer(`{"task_plugin_key":"multi-beta"}`),
	}
	require.NoError(t, db.Create(chBeta).Error)
	originTask := &model.Task{
		TaskID:    "task_beta_origin_1",
		UserId:    user.Id,
		ChannelId: chBeta.Id,
		Platform:  constant.TaskPlatform("multi-beta"),
		Status:    model.TaskStatusSuccess,
	}
	require.NoError(t, db.Create(originTask).Error)

	protoDef, ok := pluginruntime.HostProtocol("openai_video")
	require.True(t, ok)
	var op pluginruntime.HostProtocolOperation
	foundOp := false
	for _, item := range protoDef.Operations {
		if item.Name == "create" {
			op = item
			foundOp = true
			break
		}
	}
	require.True(t, foundOp)
	candAlpha := pluginruntime.ProtocolBinding{Plugin: pluginAlpha, Protocol: "openai_video", Operation: op, Model: "shared-video-r17"}
	candBeta := pluginruntime.ProtocolBinding{Plugin: pluginBeta, Protocol: "openai_video", Operation: op, Model: "shared-video-r17"}

	t.Run("non-origin request retains per-candidate decoded state and switches on channel select", func(t *testing.T) {
		engine := gin.New()
		var capturedRequest any
		var capturedAction string
		var capturedPlugin string
		engine.POST("/v1/videos", func(c *gin.Context) {
			common.SetContextKey(c, constant.ContextKeyUserId, user.Id)
			c.Set(pluginruntime.ContextKeyPinnedEndpoint, pluginruntime.PinnedEndpoint{
				Generation: gen,
				Plugin:     pluginAlpha,
				Protocol:   "openai_video",
				Operation:  op,
				Model:      "shared-video-r17",
				Candidates: []pluginruntime.ProtocolBinding{candAlpha, candBeta},
			})
			c.Next()
		}, PrepareTaskPluginEndpoint(), func(c *gin.Context) {
			require.Nil(t, service.SetupContextForSelectedChannel(c, chBeta, "shared-video-r17"))
			capturedRequest = c.MustGet("task_request")
			capturedAction = c.GetString("task_action")
			capturedPlugin = c.GetString("expected_task_plugin_key")
			c.Status(http.StatusOK)
		})

		req := httptest.NewRequest(http.MethodPost, "/v1/videos", bytes.NewBufferString(`{"model":"shared-video-r17","prompt":"hello"}`))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, req)

		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		assert.Equal(t, "multi-beta", capturedPlugin)
		assert.Equal(t, "beta_action", capturedAction)
		assert.Equal(t, map[string]any{"provider": "beta", "prompt": "hello"}, capturedRequest)
	})

	t.Run("originTaskIds owned by accepted[1] matches multi-beta instead of 400 mismatch against accepted[0]", func(t *testing.T) {
		engine := gin.New()
		var capturedPinned pluginruntime.PinnedEndpoint
		var capturedRequest any
		var capturedAction string
		var capturedPins int
		engine.POST("/v1/videos", func(c *gin.Context) {
			common.SetContextKey(c, constant.ContextKeyUserId, user.Id)
			c.Set(pluginruntime.ContextKeyPinnedEndpoint, pluginruntime.PinnedEndpoint{
				Generation: gen,
				Plugin:     pluginAlpha,
				Protocol:   "openai_video",
				Operation:  op,
				Model:      "shared-video-r17",
				Candidates: []pluginruntime.ProtocolBinding{candAlpha, candBeta},
			})
			c.Next()
		}, PrepareTaskPluginEndpoint(), func(c *gin.Context) {
			capturedPinned = c.MustGet(pluginruntime.ContextKeyPinnedEndpoint).(pluginruntime.PinnedEndpoint)
			capturedRequest = c.MustGet("task_request")
			capturedAction = c.GetString("task_action")
			capturedPins = len(service.GetChannelConstraints(c).Pins)
			c.Status(http.StatusOK)
		})

		req := httptest.NewRequest(http.MethodPost, "/v1/videos", bytes.NewBufferString(`{"model":"shared-video-r17","prompt":"remix","remix_id":"task_beta_origin_1"}`))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, req)

		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.Len(t, capturedPinned.Candidates, 1)
		assert.Equal(t, "multi-beta", capturedPinned.Plugin.Meta.Key)
		assert.Equal(t, "beta_action", capturedAction)
		assert.Equal(t, map[string]any{"provider": "beta", "prompt": "remix"}, capturedRequest)
		assert.Equal(t, 1, capturedPins, "origin task channel must be pinned")
	})
}
