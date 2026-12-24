package controller

import (
	"math"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupRound24ControllerDB(t *testing.T) *gorm.DB {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.Option{}, &model.Model{}, &model.Vendor{}, &model.Channel{}, &model.Ability{}))

	origDB := model.DB
	model.DB = db
	t.Cleanup(func() {
		model.DB = origDB
		model.InvalidateCatalogModelShelfCache()
	})
	model.InvalidateCatalogModelShelfCache()
	return db
}

func TestModeF_R24_01_PrefillGroupIgnoresClientIDAndGuardsOverflow(t *testing.T) {
	setupRound24ControllerDB(t)

	doJSON := func(method, target, body string, handler gin.HandlerFunc, params gin.Params) (int, map[string]any) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(method, target, strings.NewReader(body))
		c.Request.Header.Set("Content-Type", "application/json")
		c.Params = params
		handler(c)
		var out map[string]any
		require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &out))
		return rec.Code, out
	}

	// 1. Client-supplied positive, duplicate, negative, and MaxInt64 IDs are all ignored.
	cases := []struct {
		name     string
		clientID int64
		wantID   int
	}{
		{name: "r24-pg-1", clientID: 999, wantID: 1},
		{name: "r24-pg-2", clientID: 1, wantID: 2},
		{name: "r24-pg-3", clientID: math.MaxInt64, wantID: 3},
		{name: "r24-pg-4", clientID: -5, wantID: 4},
	}
	for _, tc := range cases {
		body := `{"id":` + strconv.FormatInt(tc.clientID, 10) + `,"name":"` + tc.name + `","type":"endpoint","items":[]}`
		code, resp := doJSON(http.MethodPost, "/api/prefill_group/", body, CreatePrefillGroup, nil)
		require.Equal(t, http.StatusOK, code)
		require.Equal(t, true, resp["success"], "unexpected response: %v", resp)
		data, ok := resp["data"].(map[string]any)
		require.True(t, ok)
		assert.Equal(t, float64(tc.wantID), data["id"])
	}

	// Verify stored IDs are strictly unique and monotonically assigned.
	groups, err := model.GetAllPrefillGroups("")
	require.NoError(t, err)
	require.Len(t, groups, 4)
	seen := map[int]bool{}
	for _, g := range groups {
		assert.Greater(t, g.Id, 0)
		assert.False(t, seen[g.Id], "duplicate prefill group id %d", g.Id)
		seen[g.Id] = true
	}

	// 2. Update/Delete reject non-positive IDs.
	for _, badID := range []string{"0", "-1"} {
		_, upd := doJSON(http.MethodPut, "/api/prefill_group/", `{"id":`+badID+`,"name":"bad","type":"endpoint"}`, UpdatePrefillGroup, nil)
		assert.Equal(t, false, upd["success"])

		_, del := doJSON(http.MethodDelete, "/api/prefill_group/"+badID, "", DeletePrefillGroup, gin.Params{{Key: "id", Value: badID}})
		assert.Equal(t, false, del["success"])
	}

	// 3. Direct model.Insert also ignores caller-provided ID.
	direct := &model.PrefillGroup{Id: 1, Name: "r24-pg-direct", Type: "endpoint"}
	require.NoError(t, direct.Insert())
	assert.Equal(t, 5, direct.Id)
}

func TestModeF_R24_02_CreateModelMetaIgnoresClientIDAndRejectsNegativeUpdate(t *testing.T) {
	db := setupRound24ControllerDB(t)

	doRootJSON := func(method, target, body string, handler gin.HandlerFunc) (int, map[string]any) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(method, target, strings.NewReader(body))
		c.Request.Header.Set("Content-Type", "application/json")
		c.Set("id", 1)
		c.Set("role", common.RoleRootUser)
		handler(c)
		var out map[string]any
		require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &out))
		return rec.Code, out
	}

	// 1. Negative ID on CreateModelMeta must be ignored and auto-assigned positive ID.
	code, resp := doRootJSON(http.MethodPost, "/api/models/", `{"id":-1,"model_name":"r24-neg-model","status":1}`, CreateModelMeta)
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, true, resp["success"], "unexpected response: %v", resp)
	data, ok := resp["data"].(map[string]any)
	require.True(t, ok)
	createdID := int(data["id"].(float64))
	assert.Greater(t, createdID, 0)

	// Confirm the created model is deletable via DeleteModelMetadata (would fail if id <= 0).
	delRes, err := model.DeleteModelMetadata([]int{createdID}, model.ModelDeleteOptions{})
	require.NoError(t, err)
	assert.Equal(t, 1, delRes.DeletedCount)

	// 2. Arbitrary high ID on CreateModelMeta must not be honored.
	code2, resp2 := doRootJSON(http.MethodPost, "/api/models/", `{"id":99999,"model_name":"r24-high-model","status":1}`, CreateModelMeta)
	require.Equal(t, http.StatusOK, code2)
	require.Equal(t, true, resp2["success"])
	data2, ok := resp2["data"].(map[string]any)
	require.True(t, ok)
	assert.NotEqual(t, float64(99999), data2["id"])
	assert.Greater(t, int(data2["id"].(float64)), 0)

	// 3. UpdateModelMeta rejects non-positive IDs.
	for _, badID := range []string{"0", "-1"} {
		_, upd := doRootJSON(http.MethodPut, "/api/models/", `{"id":`+badID+`,"model_name":"r24-bad-upd","status":1}`, UpdateModelMeta)
		assert.Equal(t, false, upd["success"])
	}

	// 4. Direct Model.Insert also zeroes pre-populated ID and Model.Update rejects id <= 0.
	direct := &model.Model{Id: -7, ModelName: "r24-direct-neg", Status: 1}
	require.NoError(t, direct.Insert())
	assert.Greater(t, direct.Id, 0)
	var stored model.Model
	require.NoError(t, db.First(&stored, direct.Id).Error)
	assert.Equal(t, "r24-direct-neg", stored.ModelName)

	negUpd := &model.Model{Id: -3, ModelName: "r24-neg-upd", Status: 1}
	assert.ErrorIs(t, negUpd.Update(), gorm.ErrRecordNotFound)
}
