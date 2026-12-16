package controller

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	taskdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTaskSubmissionInheritsOnlyOnePassFromDistributor(t *testing.T) {
	for _, tc := range []struct {
		name          string
		disabledKeyID int
		coolingID     int
		retryTimes    int
		want          []int
	}{
		{name: "each candidate submitted once", want: []int{10, 20, 30}},
		{name: "setup failure between submissions", disabledKeyID: 20, want: []int{10, 30}},
		{name: "setup failure before first submission", disabledKeyID: 10, want: []int{20, 30}},
		{name: "inherits middleware selection despite cooldown", disabledKeyID: 10, coolingID: 20, want: []int{20, 30}},
		{name: "setup failure does not consume submission budget", disabledKeyID: 20, retryTimes: 1, want: []int{10, 30}},
		{name: "exhausted setup candidate preserves upstream error", disabledKeyID: 30, want: []int{10, 20}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := setupGuardsTestDB(t)
			previousRetries, previousErrorLog := common.RetryTimes, constant.ErrorLogEnabled
			common.RetryTimes, constant.ErrorLogEnabled = 5, false
			if tc.retryTimes != 0 {
				common.RetryTimes = tc.retryTimes
			}
			service.ResetChannelCooldowns()
			t.Cleanup(func() {
				common.RetryTimes, constant.ErrorLogEnabled = previousRetries, previousErrorLog
				service.ResetChannelCooldowns()
			})
			zero := 0
			for i, id := range []int{10, 20, 30} {
				cost := float64(i + 1)
				channel := &model.Channel{
					Id: id, Type: constant.ChannelTypeOpenAI, Name: "task-candidate", Key: "test-key", AutoBan: &zero,
					Status: common.ChannelStatusEnabled, Group: "default", Models: "gpt-5",
					ChannelSource: model.ChannelSourceOfficialPool, SupplyCostMultiplier: &cost,
				}
				if id == tc.disabledKeyID {
					channel.ChannelInfo = model.ChannelInfo{IsMultiKey: true, MultiKeyStatusList: map[int]int{0: common.ChannelStatusManuallyDisabled}}
				}
				require.NoError(t, db.Create(channel).Error)
				require.NoError(t, channel.AddAbilities(db))
			}

			var submitted []int
			engine := gin.New()
			engine.POST("/v1/chat/completions", func(c *gin.Context) {
				common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
				if tc.coolingID != 0 {
					service.RecordChannelFailureCooldown(c, tc.coolingID, types.NewErrorWithStatusCode(errors.New("upstream failure"), types.ErrorCodeBadResponseStatusCode, http.StatusBadGateway))
					require.True(t, service.IsChannelCoolingDown(tc.coolingID))
				}
			}, middleware.Distribute(), func(c *gin.Context) {
				defer common.CleanupBodyStorage(c)
				info := &relaycommon.RelayInfo{
					ChannelMeta: &relaycommon.ChannelMeta{}, TokenGroup: "default", UsingGroup: "default", OriginModelName: "gpt-5",
					TaskRelayInfo: &relaycommon.TaskRelayInfo{},
				}
				outcome, err := executeTaskSubmissionWith(c, info, func(c *gin.Context, _ *relaycommon.RelayInfo) (*relay.TaskSubmitResult, *taskdto.TaskError) {
					submitted = append(submitted, c.GetInt("channel_id"))
					return nil, &taskdto.TaskError{Code: "upstream_rejected", Message: "explicit rejection", StatusCode: http.StatusBadGateway}
				})
				assert.Nil(t, outcome)
				require.NotNil(t, err)
				assert.Equal(t, "upstream_rejected", err.Code)
				c.Status(http.StatusBadGateway)
			})
			req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"gpt-5"}`))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			engine.ServeHTTP(rec, req)
			require.Equal(t, http.StatusBadGateway, rec.Code, rec.Body.String())
			assert.Equal(t, tc.want, submitted)
		})
	}
}

func TestDecideTaskRetryLocalErrorTakesPrecedenceOverStatusCodes(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", nil)

	for _, tc := range []struct {
		name       string
		statusCode int
		localError bool
		wantAction string
		wantReason string
	}{
		{name: "local 429 stops without retry", statusCode: http.StatusTooManyRequests, localError: true, wantAction: "stop", wantReason: "local_rejection"},
		{name: "local 307 stops without retry", statusCode: http.StatusTemporaryRedirect, localError: true, wantAction: "stop", wantReason: "local_rejection"},
		{name: "local 500 stops without retry", statusCode: http.StatusInternalServerError, localError: true, wantAction: "stop", wantReason: "local_rejection"},
		{name: "local 502 stops without retry", statusCode: http.StatusBadGateway, localError: true, wantAction: "stop", wantReason: "local_rejection"},
		{name: "local 503 stops without retry", statusCode: http.StatusServiceUnavailable, localError: true, wantAction: "stop", wantReason: "local_rejection"},
		{name: "local 504 stops as local_rejection", statusCode: http.StatusGatewayTimeout, localError: true, wantAction: "stop", wantReason: "local_rejection"},
		{name: "local 400 stops as local_rejection", statusCode: http.StatusBadRequest, localError: true, wantAction: "stop", wantReason: "local_rejection"},
		{name: "upstream 429 retries", statusCode: http.StatusTooManyRequests, localError: false, wantAction: "retry", wantReason: "retry_status_matched"},
		{name: "upstream 307 retries", statusCode: http.StatusTemporaryRedirect, localError: false, wantAction: "retry", wantReason: "retry_status_matched"},
		{name: "upstream 502 retries", statusCode: http.StatusBadGateway, localError: false, wantAction: "retry", wantReason: "retry_status_matched"},
		{name: "upstream 504 stops as ambiguous timeout", statusCode: http.StatusGatewayTimeout, localError: false, wantAction: "stop", wantReason: "system_retry_exclusion"},
		{name: "upstream 524 stops as ambiguous timeout", statusCode: 524, localError: false, wantAction: "stop", wantReason: "system_retry_exclusion"},
		{name: "upstream 400 stops as status_not_retryable", statusCode: http.StatusBadRequest, localError: false, wantAction: "stop", wantReason: "status_not_retryable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			decision := decideTaskRetry(c, &taskdto.TaskError{
				Code:       "test_err",
				Message:    "test",
				StatusCode: tc.statusCode,
				LocalError: tc.localError,
			}, 3, false)
			assert.Equal(t, tc.wantAction, decision.Action)
			assert.Equal(t, tc.wantReason, decision.Reason)
			assert.Equal(t, "system", decision.Source)
		})
	}
}
