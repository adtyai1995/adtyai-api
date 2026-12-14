package controller

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTokenUsageRefreshesCachedAmountsFromDurableBalance(t *testing.T) {
	db := setupGuardsTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Token{}))
	cache := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: cache.Addr()})
	oldRedis, oldClient, oldSecret := common.RedisEnabled, common.RDB, common.SessionSecret
	common.RedisEnabled, common.RDB, common.SessionSecret = true, client, "synthetic-usage-cache-secret"
	t.Cleanup(func() {
		common.RedisEnabled, common.RDB, common.SessionSecret = oldRedis, oldClient, oldSecret
		assert.NoError(t, client.Close())
	})
	token := model.Token{UserId: 100, Key: "syntheticusagekey", Name: "usage", Status: common.TokenStatusEnabled, RemainQuota: 1000, UsedQuota: 100, ExpiredTime: -1}
	require.NoError(t, db.Create(&token).Error)
	cached, err := model.GetTokenByKey(token.Key, false)
	require.NoError(t, err)
	require.Equal(t, 1000, cached.RemainQuota)
	require.NoError(t, db.Model(&model.Token{}).Where("id = ?", token.Id).Updates(map[string]any{"remain_quota": 900, "used_quota": 200, "quota_pending": -20}).Error)
	stale, err := model.GetTokenByKey(token.Key, false)
	require.NoError(t, err)
	require.Equal(t, 1000, stale.RemainQuota, "the fixture must exercise a real cached amount")
	for _, fromContext := range []bool{true, false} {
		t.Run(map[bool]string{true: "authenticated_snapshot", false: "key_lookup"}[fromContext], func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodGet, "/api/usage/token/", nil)
			c.Request.Header.Set("Authorization", "Bearer sk-"+token.Key)
			if fromContext {
				c.Set("token_obj", stale)
			}
			GetTokenUsage(c)
			var response struct {
				Code bool `json:"code"`
				Data struct {
					Available int `json:"total_available"`
					Used      int `json:"total_used"`
					Granted   int `json:"total_granted"`
				} `json:"data"`
			}
			require.NoError(t, common.Unmarshal(w.Body.Bytes(), &response))
			require.True(t, response.Code, w.Body.String())
			assert.Equal(t, 880, response.Data.Available)
			assert.Equal(t, 220, response.Data.Used)
			assert.Equal(t, 1100, response.Data.Granted)
		})
	}
}
