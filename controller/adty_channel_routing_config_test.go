package controller

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestUpstreamModelUpdatesAfterRoutingColumnsRemoved(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	oldDB := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = oldDB; _ = sqlDB.Close() })
	require.NoError(t, db.AutoMigrate(&model.Channel{}))
	channel := model.Channel{Name: "models", Key: "key", Models: "gpt-5", Group: "default", Status: common.ChannelStatusEnabled}
	require.NoError(t, db.Create(&channel).Error)
	t.Run("manual_batch", func(t *testing.T) {
		channels, err := findEnabledChannelsAfterID(0, 10)
		require.NoError(t, err)
		require.Len(t, channels, 1)
		assert.Equal(t, channel.Id, channels[0].Id)
	})
	t.Run("scheduled_scan", func(t *testing.T) {
		_, err := runChannelUpstreamModelUpdateTaskOnce(context.Background(), false, false, nil)
		require.NoError(t, err)
	})
}

func TestValidateChannelRequiresExplicitRoutingConfiguration(t *testing.T) {
	for _, isAdd := range []bool{true, false} {
		channel := model.Channel{Type: constant.ChannelTypeOpenAI, Key: "test-key", Group: "default"}
		require.Error(t, validateChannel(&channel, isAdd))
		cost := 0.75
		channel.SupplyCostMultiplier = &cost
		require.Error(t, validateChannel(&channel, isAdd))
		channel.ChannelSource = model.ChannelSourceOfficialPool
		require.NoError(t, validateChannel(&channel, isAdd))
	}
}

func TestUpdateChannelRejectsMissingRoutingFieldsBeforeDatabaseRead(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, body := range []string{
		`{"id":1,"name":"renamed"}`,
		`{"id":1,"channel_source":"official_pool"}`,
		`{"id":1,"supply_cost_multiplier":0.75}`,
	} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPut, "/api/channel/", strings.NewReader(body))
		c.Request.Header.Set("Content-Type", "application/json")
		UpdateChannel(c)
		var response struct {
			Success bool `json:"success"`
		}
		require.NoError(t, common.Unmarshal(w.Body.Bytes(), &response))
		assert.False(t, response.Success)
	}
}
