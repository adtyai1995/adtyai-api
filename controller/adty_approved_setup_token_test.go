package controller

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestApprovedFirstSetupRequiresDeploymentToken(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Option{}, &model.Setup{}))
	prior := model.DB
	model.DB = db
	setSetupCompletedFlag(false, nil)
	t.Cleanup(func() { model.DB = prior; setSetupCompletedFlag(false, nil); sqlDB, _ := db.DB(); _ = sqlDB.Close() })
	const token = "setup-test-only-0123456789-abcdefgh"
	t.Setenv("ADTY_SETUP_TOKEN", token)
	post := func(supplied string) bool {
		body, marshalErr := common.Marshal(map[string]any{"username": "first-setup-root", "password": "StrongSetupPassword123!", "confirmPassword": "StrongSetupPassword123!", "setup_token": supplied})
		require.NoError(t, marshalErr)
		recorder := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(recorder)
		ctx.Request = httptest.NewRequest(http.MethodPost, "/api/setup", strings.NewReader(string(body)))
		ctx.Request.Header.Set("Content-Type", "application/json")
		PostSetup(ctx)
		var result struct {
			Success bool `json:"success"`
		}
		require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &result))
		return result.Success
	}
	require.False(t, post(""), "an anonymous first visitor cannot claim Root")
	require.False(t, post("wrong"))
	require.False(t, model.RootUserExists())
	require.True(t, post(token))
	require.False(t, post(token), "the installation token is spent once setup completes")
}
