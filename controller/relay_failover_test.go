package controller

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRelayCostFailoverThroughDistributor(t *testing.T) {
	for _, tc := range []struct {
		name string

		kinds    []string
		requests []string
		attempts int
	}{
		{name: "malformed_operations_never_reach_upstream", kinds: []string{"malformed"}, attempts: 3},
		{name: "zero_async_retries_do_not_truncate_sync_rounds", kinds: []string{"503", "503", "503"}, requests: []string{"1", "0", "2", "1", "0", "2", "1", "0", "2"}, attempts: 9},
		{name: "configuration_errors_do_not_send_requests", kinds: []string{"503", "config"}, requests: []string{"0", "0", "0"}, attempts: 6},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := setupGuardsTestDB(t)
			require.NoError(t, db.AutoMigrate(&model.Token{}, &model.BillingOperation{}, &model.AdtyFundBatch{}, &model.AdtyFundAllocation{}, &model.PaymentOrder{}, &model.AdtyOperatingPrincipalEvent{}, &model.AdtyAnomalyDisposition{}))
			oldRetries, oldErrors, oldBatch := common.RetryTimes, constant.ErrorLogEnabled, common.BatchUpdateEnabled
			common.RetryTimes, constant.ErrorLogEnabled, common.BatchUpdateEnabled = 0, false, false
			t.Cleanup(func() {
				common.RetryTimes, constant.ErrorLogEnabled, common.BatchUpdateEnabled = oldRetries, oldErrors, oldBatch
			})
			user := model.User{Username: "failover_user", Status: common.UserStatusEnabled, Quota: 10_000_000}
			require.NoError(t, db.Create(&user).Error)
			token := model.Token{UserId: user.Id, Key: "synthetic-failover-key", Status: common.TokenStatusEnabled, UnlimitedQuota: true, Group: "default"}
			require.NoError(t, db.Create(&token).Error)
			require.NoError(t, model.CreateAdtyFundBatchesWithSiteTx(db, user.Id, model.AdtyFundBatchSiteID(0), "failover-funds", 10_000_000, 0))
			var mu sync.Mutex
			var requests []string
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				index := strings.Split(strings.TrimPrefix(r.URL.Path, "/"), "/")[0]
				mu.Lock()
				requests = append(requests, index)
				mu.Unlock()
				i, err := strconv.Atoi(index)
				if err != nil || i < 0 || i >= len(tc.kinds) {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				status, _ := strconv.Atoi(tc.kinds[i])
				if status == 0 {
					status = http.StatusInternalServerError
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(status)
				_, _ = w.Write([]byte(`{"error":{"message":"synthetic upstream rejection","type":"upstream_error"}}`))
			}))
			t.Cleanup(upstream.Close)
			channels := make([]model.Channel, len(tc.kinds))
			for i, kind := range tc.kinds {
				base, cost := upstream.URL+"/"+strconv.Itoa(i), float64(len(tc.kinds)-i)
				channels[i] = model.Channel{Type: constant.ChannelTypeOpenAI, Name: "failover_" + strconv.Itoa(i), Key: "synthetic-upstream-key", BaseURL: &base, Status: common.ChannelStatusEnabled, Group: "default", Models: "gpt-4o", ChannelSource: model.ChannelSourceOfficialPool, SupplyCostMultiplier: &cost}
				if i == 2 {
					channels[i].ChannelSource = model.ChannelSourceUpstreamRelay
				}
				if kind == "config" {
					override := `{"operations":[{"mode":"unknown","path":"x"}]}`
					channels[i].ParamOverride = &override
				}
				if kind == "malformed" {
					override := `{"operations":[{"mode":"delete","path":"messages"},{"mode":"return_error","value":"blocked"},{"path":"secret"}]}`
					channels[i].ParamOverride = &override
				}
				require.NoError(t, db.Create(&channels[i]).Error)
				require.NoError(t, db.Create(&model.Ability{Group: "default", Model: "gpt-4o", ChannelId: channels[i].Id, Enabled: true}).Error)
				t.Cleanup(func() { service.ClearChannelCooldown(channels[i].Id) })
			}
			service.InitHttpClient()
			w := httptest.NewRecorder()
			engine := gin.New()
			req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"gpt-4o","messages":[{"role":"user","content":"hello"}],"max_tokens":1}`))
			req.Header.Set("Content-Type", "application/json")
			engine.POST("/v1/chat/completions", func(c *gin.Context) {
				common.SetContextKey(c, constant.ContextKeyUserId, user.Id)
				common.SetContextKey(c, constant.ContextKeyTokenId, token.Id)
				common.SetContextKey(c, constant.ContextKeyTokenUnlimited, true)
				common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
				common.SetContextKey(c, constant.ContextKeyTokenGroup, "default")
				common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
				common.SetContextKey(c, constant.ContextKeyOriginalModel, "gpt-4o")
			}, middleware.Distribute(), func(c *gin.Context) {
				defer common.CleanupBodyStorage(c)
				Relay(c, types.RelayFormatOpenAI)
				assert.Equal(t, tc.attempts, service.RequestPolicy(c).Attempts)
			})
			engine.ServeHTTP(w, req)
			mu.Lock()
			defer mu.Unlock()
			assert.Equal(t, tc.requests, requests, w.Body.String())
		})
	}
}
