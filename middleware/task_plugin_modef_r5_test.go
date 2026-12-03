package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	pluginruntime "github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/plugins"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupTaskPluginQueryTestEnv(t *testing.T) *pluginruntime.RoutingGeneration {
	t.Helper()
	gin.SetMode(gin.TestMode)

	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Task{}))

	prevDB := model.DB
	prevSecret := common.CryptoSecret
	prevServerAddr := system_setting.ServerAddress
	prevSiteSetting := adty_setting.GetSiteSetting()

	model.DB = db
	common.CryptoSecret = "modef-r5-test-secret-0123456789abcdef"
	system_setting.ServerAddress = "https://www.example.test"
	if cfg := config.GlobalConfig.Get("adty_site_setting"); cfg != nil {
		require.NoError(t, config.UpdateConfigFromMap(cfg, map[string]string{"api_base_url": "https://api.example.test"}))
	}

	t.Cleanup(func() {
		model.DB = prevDB
		common.CryptoSecret = prevSecret
		system_setting.ServerAddress = prevServerAddr
		if cfg := config.GlobalConfig.Get("adty_site_setting"); cfg != nil {
			_ = config.UpdateConfigFromMap(cfg, map[string]string{"api_base_url": prevSiteSetting.APIBaseURL})
		}
		if sqlDB, sqlErr := db.DB(); sqlErr == nil {
			_ = sqlDB.Close()
		}
	})

	reg := pluginruntime.NewRegistry()
	for _, key := range []string{"hailuo", "kling", "xai"} {
		source, srcErr := plugins.Source(key)
		require.NoError(t, srcErr)
		_, regErr := reg.RegisterFactory(source, pluginruntime.Options{Key: key})
		require.NoError(t, regErr)
	}
	return reg.Generation()
}

func runPinnedQueryRoute(
	t *testing.T,
	gen *pluginruntime.RoutingGeneration,
	method, declaredPath, rawURL string,
	userID int,
	ginPath string,
) *httptest.ResponseRecorder {
	t.Helper()
	binding, ok := gen.LookupDeclaredRoute(method, declaredPath)
	require.True(t, ok, "lookup route %s %s", method, declaredPath)

	engine := gin.New()
	engine.Handle(method, ginPath, func(c *gin.Context) {
		common.SetContextKey(c, constant.ContextKeyUserId, userID)
		c.Set(pluginruntime.ContextKeyPinnedPlugin, pluginruntime.PinnedPlugin{
			Generation: gen,
			Plugin:     binding.Plugin,
		})
		c.Set(pluginruntime.ContextKeyPinnedRoute, pluginruntime.PinnedRoute{
			Generation: gen,
			Plugin:     binding.Plugin,
			Route:      binding.Route,
		})
		c.Next()
	}, PrepareTaskPluginRoute())

	req := httptest.NewRequest(method, rawURL, nil)
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	return rec
}

func TestModeF_R5_P1_01_QueryParamTaskIDAndPositionalParams(t *testing.T) {
	gen := setupTaskPluginQueryTestEnv(t)

	user := &model.User{Username: "u1", Password: "x", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, model.DB.Create(user).Error)

	klingTask := &model.Task{
		TaskID:   "kling4-task-001",
		Platform: constant.TaskPlatform("kling"),
		UserId:   user.Id,
		Status:   model.TaskStatusSuccess,
		Action:   "text_to_video",
		Data:     []byte(`{"code":0,"message":"","data":[{"id":"upstream-k1","status":"succeeded"}]}`),
	}
	require.NoError(t, klingTask.Insert())

	hailuoTask := &model.Task{
		TaskID:   "hailuo-task-001",
		Platform: constant.TaskPlatform("hailuo"),
		UserId:   user.Id,
		Status:   model.TaskStatusSuccess,
		Action:   "text_to_video",
		Data:     []byte(`{"task_id":"upstream-h1","status":"Success","file_id":"upstream-file-1","base_resp":{"status_code":0,"status_msg":"success"}}`),
	}
	require.NoError(t, hailuoTask.Insert())

	xaiTask := &model.Task{
		TaskID:   "xai-req-001",
		Platform: constant.TaskPlatform("xai"),
		UserId:   user.Id,
		Status:   model.TaskStatusInProgress,
		Action:   "text_to_video",
		Data:     []byte(`{"request_id":"upstream-x1","status":"pending"}`),
	}
	require.NoError(t, xaiTask.Insert())

	// 1. Kling 4.0 query-param task_ids
	rec := runPinnedQueryRoute(t, gen, http.MethodGet, "/kling/tasks", "/kling/tasks?task_ids=kling4-task-001", user.Id, "/kling/tasks")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var klingBody map[string]any
	require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &klingBody))
	klingItems, ok := klingBody["data"].([]any)
	require.True(t, ok)
	require.Len(t, klingItems, 1)
	assert.Equal(t, "kling4-task-001", klingItems[0].(map[string]any)["id"])

	// Missing and multi-value query params return 400.
	recMissing := runPinnedQueryRoute(t, gen, http.MethodGet, "/kling/tasks", "/kling/tasks", user.Id, "/kling/tasks")
	assert.Equal(t, http.StatusBadRequest, recMissing.Code)
	recMulti := runPinnedQueryRoute(t, gen, http.MethodGet, "/kling/tasks", "/kling/tasks?task_ids=a&task_ids=b", user.Id, "/kling/tasks")
	assert.Equal(t, http.StatusBadRequest, recMulti.Code)

	// 2. Hailuo v1 query-param task_id
	recHailuo := runPinnedQueryRoute(t, gen, http.MethodGet, "/hailuo/v1/query/video_generation", "/hailuo/v1/query/video_generation?task_id=hailuo-task-001", user.Id, "/hailuo/v1/query/video_generation")
	require.Equal(t, http.StatusOK, recHailuo.Code, recHailuo.Body.String())
	var hailuoBody map[string]any
	require.NoError(t, common.Unmarshal(recHailuo.Body.Bytes(), &hailuoBody))
	assert.Equal(t, "hailuo-task-001", hailuoBody["task_id"])
	assert.Equal(t, "hailuo-task-001", hailuoBody["file_id"])

	// 3. Positional wildcard :s3 (as generated by RouteGroups()) maps back to request_id for xAI.
	recXAI := runPinnedQueryRoute(t, gen, http.MethodGet, "/xai/v1/videos/:request_id", "/xai/v1/videos/xai-req-001", user.Id, "/xai/v1/videos/:s3")
	require.Equal(t, http.StatusOK, recXAI.Code, recXAI.Body.String())
}

func TestModeF_R5_P2_01_HailuoFileRetrieveReceivesProjectedArtifacts(t *testing.T) {
	gen := setupTaskPluginQueryTestEnv(t)

	user := &model.User{Username: "u2", Password: "x", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, model.DB.Create(user).Error)

	task := &model.Task{
		TaskID:   "hailuo-file-001",
		Platform: constant.TaskPlatform("hailuo"),
		UserId:   user.Id,
		Status:   model.TaskStatusSuccess,
		Action:   "text_to_video",
		Data:     []byte(`{"task_id":"upstream-h2","status":"Success","file_id":"upstream-file-2","base_resp":{"status_code":0,"status_msg":"success"}}`),
	}
	require.NoError(t, task.Insert())

	rec := runPinnedQueryRoute(t, gen, http.MethodGet, "/hailuo/v1/files/retrieve", "/hailuo/v1/files/retrieve?file_id=hailuo-file-001", user.Id, "/hailuo/v1/files/retrieve")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var body map[string]any
	require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &body))
	fileObj, ok := body["file"].(map[string]any)
	require.True(t, ok, "expected file object in response: %s", rec.Body.String())
	assert.Equal(t, "hailuo-file-001", fileObj["file_id"])
	downloadURL, _ := fileObj["download_url"].(string)
	assert.Contains(t, downloadURL, "https://api.example.test/v1/tasks/hailuo-file-001/artifacts/video/content?access=")
}
