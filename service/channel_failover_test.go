package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newFailoverJSONContext(t *testing.T, path string, body string) *gin.Context {
	t.Helper()
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	c.Request = req
	t.Cleanup(func() {
		common.CleanupBodyStorage(c)
	})
	return c
}

func withFakeCooldownClock(t *testing.T, start time.Time) *time.Time {
	t.Helper()
	now := start
	origNow := channelCooldownNow
	channelCooldownNow = func() time.Time { return now }
	ResetChannelCooldowns()
	t.Cleanup(func() {
		ResetChannelCooldowns()
		channelCooldownNow = origNow
	})
	return &now
}

func setupFailoverChannelCache(t *testing.T, channels ...*model.Channel) {
	t.Helper()
	db := setupAdtyServiceTestDB(t, &model.Channel{}, &model.Ability{})
	for _, ch := range channels {
		require.NoError(t, db.Create(ch).Error)
		require.NoError(t, ch.AddAbilities(db))
	}
	common.MemoryCacheEnabled = true
	require.NoError(t, model.InitChannelCache())
	t.Cleanup(func() {
		_ = db.Where("1 = 1").Delete(&model.Channel{}).Error
		_ = model.InitChannelCache()
	})
}

func TestDecideRelayRetryCodexTraceAllowsRetry(t *testing.T) {
	withTestRedisDisabled(t)
	// Clone and restore the default setting so cache state is isolated.
	setTestChannelAffinitySetting(t, *operation_setting.GetChannelAffinitySetting())

	const modelName = "gpt-5.3-codex"
	const group = "default"
	const body = `{"model":"gpt-5.3-codex","prompt_cache_key":"codex-session-retry-1"}`

	// Seed an existing affinity binding so we verify retry behavior even after
	// an affinity hit + MarkChannelAffinityUsed under the built-in prefer rule.
	seedCtx := newFailoverJSONContext(t, "/v1/responses", body)
	_, found := GetPreferredChannelByAffinity(seedCtx, modelName, group)
	assert.False(t, found)
	assert.Equal(t, "codex cli trace", RequestPolicy(seedCtx).RuleName)
	assert.Equal(t, "prefer", RequestPolicy(seedCtx).SessionMode)
	RecordChannelAffinity(seedCtx, 22)

	cases := []struct {
		name string
		err  *types.NewAPIError
	}{
		{
			name: "upstream 503",
			err: types.WithOpenAIError(types.OpenAIError{
				Message: "upstream service unavailable",
				Type:    "upstream_error",
				Code:    "service_unavailable",
			}, http.StatusServiceUnavailable),
		},
		{
			name: "upstream 400",
			err: types.WithOpenAIError(types.OpenAIError{
				Message: "upstream bad request",
				Type:    "invalid_request_error",
				Code:    "invalid_request",
			}, http.StatusBadRequest),
		},
		{
			name: "ErrorCodeBadResponseBody",
			err:  types.NewErrorWithStatusCode(errors.New("malformed upstream json"), types.ErrorCodeBadResponseBody, http.StatusBadGateway),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := newFailoverJSONContext(t, "/v1/responses", body)
			chID, hit := GetPreferredChannelByAffinity(c, modelName, group)
			require.True(t, hit)
			require.Equal(t, 22, chID)
			MarkChannelAffinityUsed(c, group, chID)

			assert.Equal(t, "codex cli trace", RequestPolicy(c).RuleName)
			assert.Equal(t, "prefer", RequestPolicy(c).SessionMode)
			assert.False(t, ShouldSkipRetryAfterChannelAffinityFailure(c))

			decision := DecideRelayRetry(c, tc.err, true)
			assert.Equal(t, "retry", decision.Action)
		})
	}
}

func TestDecideRelayRetryUsesChannelBudgetForTimeouts(t *testing.T) {
	for _, statusCode := range []int{http.StatusGatewayTimeout, 524} {
		t.Run(fmt.Sprintf("status_%d", statusCode), func(t *testing.T) {
			c := newAffinityTestContext("/v1/responses", "", "")
			errTimeout := types.WithOpenAIError(types.OpenAIError{
				Message: "gateway timeout", Type: "upstream_error", Code: "timeout",
			}, statusCode)
			for range 5 {
				assert.Equal(t, "retry", DecideRelayRetry(c, errTimeout, true).Action)
			}
			assert.Equal(t, "stop", DecideRelayRetry(c, errTimeout, false).Action)
		})
	}
}
func TestDecideRelayRetryStopsOnClientCancelAndLocalSkipRetry(t *testing.T) {
	t.Run("ErrorCodeRequestCancelled", func(t *testing.T) {
		c := newAffinityTestContext("/v1/responses", "", "")
		errCancel := types.NewErrorWithStatusCode(context.Canceled, types.ErrorCodeRequestCancelled, 499)
		decision := DecideRelayRetry(c, errCancel, true)
		assert.Equal(t, "stop", decision.Action)
		assert.Equal(t, "client_cancelled", decision.Reason)
	})

	t.Run("cancelled request context", func(t *testing.T) {
		c := newAffinityTestContext("/v1/responses", "", "")
		reqCtx, cancel := context.WithCancel(c.Request.Context())
		cancel()
		c.Request = c.Request.WithContext(reqCtx)

		err503 := types.WithOpenAIError(types.OpenAIError{Message: "unavailable"}, http.StatusServiceUnavailable)
		decision := DecideRelayRetry(c, err503, true)
		assert.Equal(t, "stop", decision.Action)
		assert.Equal(t, "client_cancelled", decision.Reason)
	})

	t.Run("ErrOptionWithSkipRetry local rejection", func(t *testing.T) {
		c := newAffinityTestContext("/v1/responses", "", "")
		errLocal := types.NewErrorWithStatusCode(
			errors.New("local request rejected"),
			types.ErrorCodeInvalidRequest,
			http.StatusBadRequest,
			types.ErrOptionWithSkipRetry(),
		)
		decision := DecideRelayRetry(c, errLocal, true)
		assert.Equal(t, "stop", decision.Action)
		assert.Equal(t, "non_retryable_error", decision.Reason)
	})
}

func TestDecideRelayRetryUsesOtherChannelsForChannelErrorsMarkedSkipRetry(t *testing.T) {
	c := newAffinityTestContext("/v1/responses", "", "")
	err := types.NewError(errors.New("invalid channel parameter override"), types.ErrorCodeChannelParamOverrideInvalid, types.ErrOptionWithSkipRetry())

	require.True(t, types.IsChannelError(err))
	require.True(t, types.IsSkipRetryError(err))

	decision := DecideRelayRetry(c, err, true)
	assert.Equal(t, "retry", decision.Action)
	assert.Equal(t, "channel_error", decision.Reason)

	decision = DecideRelayRetry(c, err, false)
	assert.Equal(t, "stop", decision.Action)
	assert.Equal(t, "channel_retry_rounds_exhausted", decision.Reason)
}

func TestDecideRelayRetryStopsOnInsufficientUpstreamBalanceExcept429(t *testing.T) {
	for _, test := range []struct {
		name       string
		statusCode int
		wantAction string
	}{
		{name: "balance exhausted with payment required", statusCode: http.StatusPaymentRequired, wantAction: "stop"},
		{name: "balance exhausted with 500", statusCode: http.StatusInternalServerError, wantAction: "stop"},
		{name: "balance exhausted with 429", statusCode: http.StatusTooManyRequests, wantAction: "retry"},
	} {
		t.Run(test.name, func(t *testing.T) {
			c := newAffinityTestContext("/v1/chat/completions", "", "")
			err := types.WithOpenAIError(types.OpenAIError{
				Message: "insufficient balance",
				Type:    "upstream_error",
				Code:    "insufficient_balance",
			}, test.statusCode)
			decision := DecideRelayRetry(c, err, true)
			assert.Equal(t, test.wantAction, decision.Action)
		})
	}
}

func TestDecideRelayRetryDistinguishesLocalAndUpstreamFailures(t *testing.T) {
	for _, test := range []struct {
		name string
		err  *types.NewAPIError
		want string
	}{
		{"local billing failure", types.NewError(errors.New("pricing unavailable"), types.ErrorCodeModelPriceError), "stop"},
		{"upstream error with HTTP 200", types.WithOpenAIError(types.OpenAIError{Message: "provider failed", Type: "upstream_error"}, http.StatusOK), "retry"},
		{"Chinese balance failure", types.WithOpenAIError(types.OpenAIError{Message: "账户余额不足", Type: "upstream_error"}, http.StatusForbidden), "stop"},
		{"Chinese balance failure with 429", types.WithOpenAIError(types.OpenAIError{Message: "账户余额不足", Type: "upstream_error"}, http.StatusTooManyRequests), "retry"},
		{"daily quota is not balance", types.WithOpenAIError(types.OpenAIError{Message: "daily quota exceeded", Type: "upstream_error", Code: "quota_exceeded"}, http.StatusForbidden), "retry"},
	} {
		t.Run(test.name, func(t *testing.T) {
			c := newAffinityTestContext("/v1/chat/completions", "", "")
			assert.Equal(t, test.want, DecideRelayRetry(c, test.err, true).Action)
		})
	}
}

func TestChannelRetryPlanUsesCurrentCredentials(t *testing.T) {
	cost := 0.5
	setupFailoverChannelCache(t, &model.Channel{Id: 1, Name: "channel", Key: "old-key", Status: common.ChannelStatusEnabled, Group: "default", Models: "gpt-5", ChannelSource: model.ChannelSourceOfficialPool, SupplyCostMultiplier: &cost})
	candidates, err := model.SelectSatisfiedChannels("default", "gpt-5", nil)
	require.NoError(t, err)
	plan := newChannelRetryPlan(candidates)
	plan.Start(1)
	updated, err := model.CacheGetChannel(1)
	require.NoError(t, err)
	updated.Key = "new-key"
	model.CacheUpdateChannel(updated)
	channel, ok := plan.NextChannel()
	require.True(t, ok)
	assert.Equal(t, "new-key", channel.Key)
}

func TestDecideRelayRetryStrictSessionBehavior(t *testing.T) {
	withTestRedisDisabled(t)

	setTestChannelAffinitySetting(t, operation_setting.ChannelAffinitySetting{
		Enabled:                true,
		SessionMode:            "prefer",
		SwitchOnSuccess:        true,
		FailureCooldownSeconds: 30,
		MaxEntries:             100,
		DefaultTTLSeconds:      600,
		Rules: []operation_setting.ChannelAffinityRule{
			{
				Name:              "strict_rule",
				ModelRegex:        []string{"^gpt-.*$"},
				PathRegex:         []string{"^/v1/responses$"},
				KeySources:        []operation_setting.ChannelAffinityKeySource{{Type: "request_header", Key: "X-Strict-Session"}},
				SessionMode:       "strict",
				IncludeRuleName:   true,
				IncludeUsingGroup: true,
			},
		},
	})

	err503 := types.WithOpenAIError(types.OpenAIError{
		Message: "upstream unavailable",
		Type:    "upstream_error",
		Code:    "service_unavailable",
	}, http.StatusServiceUnavailable)

	// 1. First request misses cache (MarkChannelAffinityUsed is NOT called):
	// strict rule must still allow failover retry to establish a healthy session.
	cMiss := newAffinityTestContext("/v1/responses", "X-Strict-Session", "strict-sess-1")
	_, found := GetPreferredChannelByAffinity(cMiss, "gpt-5", "default")
	require.False(t, found)
	assert.Equal(t, "strict", RequestPolicy(cMiss).SessionMode)
	assert.False(t, ShouldSkipRetryAfterChannelAffinityFailure(cMiss))

	dMiss := DecideRelayRetry(cMiss, err503, true)
	assert.Equal(t, "retry", dMiss.Action)

	// Bind session to channel #22.
	RecordChannelAffinity(cMiss, 22)

	// 2. Subsequent request hits cached binding and marks affinity used:
	// strict rule must stop channel switching with reason "strict_session".
	cHit := newAffinityTestContext("/v1/responses", "X-Strict-Session", "strict-sess-1")
	chID, found := GetPreferredChannelByAffinity(cHit, "gpt-5", "default")
	require.True(t, found)
	require.Equal(t, 22, chID)
	MarkChannelAffinityUsed(cHit, "default", chID)
	assert.True(t, ShouldSkipRetryAfterChannelAffinityFailure(cHit))

	dHit := DecideRelayRetry(cHit, err503, true)
	assert.Equal(t, "stop", dHit.Action)
	assert.Equal(t, "strict_session", dHit.Reason)
}

func TestChannelCooldownTriggerAndExpiry(t *testing.T) {
	setTestChannelAffinitySetting(t, *operation_setting.GetChannelAffinitySetting())
	baseTime := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

	triggerCases := []struct {
		name string
		err  *types.NewAPIError
	}{
		{
			name: "status 503",
			err:  types.WithOpenAIError(types.OpenAIError{Message: "503"}, http.StatusServiceUnavailable),
		},
		{
			name: "status 502",
			err:  types.WithOpenAIError(types.OpenAIError{Message: "502"}, http.StatusBadGateway),
		},
		{
			name: "status 429",
			err:  types.WithOpenAIError(types.OpenAIError{Message: "429"}, http.StatusTooManyRequests),
		},
		{
			name: "status 401",
			err:  types.WithOpenAIError(types.OpenAIError{Message: "401"}, http.StatusUnauthorized),
		},
		{
			name: "status 403",
			err:  types.WithOpenAIError(types.OpenAIError{Message: "403"}, http.StatusForbidden),
		},
		{
			name: "status 408",
			err:  types.WithOpenAIError(types.OpenAIError{Message: "408"}, http.StatusRequestTimeout),
		},
		{
			name: "status 504",
			err:  types.WithOpenAIError(types.OpenAIError{Message: "504"}, http.StatusGatewayTimeout),
		},
		{
			name: "transport error",
			err:  types.NewError(errors.New("dial tcp timeout"), types.ErrorCodeDoRequestFailed),
		},
		{
			name: "channel error",
			err:  types.NewError(errors.New("invalid channel key"), types.ErrorCodeChannelInvalidKey),
		},
	}

	for i, tc := range triggerCases {
		t.Run(tc.name, func(t *testing.T) {
			now := withFakeCooldownClock(t, baseTime)
			c := newAffinityTestContext("/v1/responses", "", "")
			channelID := 100 + i

			assert.True(t, ShouldCooldownChannelOnError(c, tc.err))
			RecordChannelFailureCooldown(c, channelID, tc.err)

			assert.True(t, IsChannelCoolingDown(channelID))
			cooling := GetCoolingChannelIDs()
			require.Contains(t, cooling, channelID)

			// Still cooling at +29s.
			*now = baseTime.Add(29 * time.Second)
			assert.True(t, IsChannelCoolingDown(channelID))

			// Automatically expires at +30s.
			*now = baseTime.Add(30 * time.Second)
			assert.False(t, IsChannelCoolingDown(channelID))
			assert.NotContains(t, GetCoolingChannelIDs(), channelID)
		})
	}
}

func TestChannelCooldownDoesNotTriggerOnBadRequestLocalOrCancel(t *testing.T) {
	setTestChannelAffinitySetting(t, *operation_setting.GetChannelAffinitySetting())
	_ = withFakeCooldownClock(t, time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC))

	t.Run("upstream 400", func(t *testing.T) {
		c := newAffinityTestContext("/v1/responses", "", "")
		err400 := types.WithOpenAIError(types.OpenAIError{
			Message: "invalid schema",
			Type:    "invalid_request_error",
			Code:    "invalid_request",
		}, http.StatusBadRequest)
		assert.False(t, ShouldCooldownChannelOnError(c, err400))
		RecordChannelFailureCooldown(c, 201, err400)
		assert.False(t, IsChannelCoolingDown(201))
	})

	t.Run("local error", func(t *testing.T) {
		c := newAffinityTestContext("/v1/responses", "", "")
		errLocal := types.NewError(errors.New("json marshal failed"), types.ErrorCodeJsonMarshalFailed)
		assert.Equal(t, "local", RelayErrorSource(errLocal))
		assert.False(t, ShouldCooldownChannelOnError(c, errLocal))
		RecordChannelFailureCooldown(c, 202, errLocal)
		assert.False(t, IsChannelCoolingDown(202))
	})

	t.Run("client cancel error code", func(t *testing.T) {
		c := newAffinityTestContext("/v1/responses", "", "")
		errCancel := types.NewErrorWithStatusCode(context.Canceled, types.ErrorCodeRequestCancelled, 499)
		assert.False(t, ShouldCooldownChannelOnError(c, errCancel))
		RecordChannelFailureCooldown(c, 203, errCancel)
		assert.False(t, IsChannelCoolingDown(203))
	})

	t.Run("client cancelled request context", func(t *testing.T) {
		c := newAffinityTestContext("/v1/responses", "", "")
		reqCtx, cancel := context.WithCancel(c.Request.Context())
		cancel()
		c.Request = c.Request.WithContext(reqCtx)

		err503 := types.WithOpenAIError(types.OpenAIError{Message: "503"}, http.StatusServiceUnavailable)
		assert.False(t, ShouldCooldownChannelOnError(c, err503))
		RecordChannelFailureCooldown(c, 204, err503)
		assert.False(t, IsChannelCoolingDown(204))
	})
}

func TestChannelCooldownClearAndDisable(t *testing.T) {
	baseTime := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

	t.Run("ClearChannelCooldown restores health immediately", func(t *testing.T) {
		setTestChannelAffinitySetting(t, *operation_setting.GetChannelAffinitySetting())
		now := withFakeCooldownClock(t, baseTime)
		c := newAffinityTestContext("/v1/responses", "", "")

		err503 := types.WithOpenAIError(types.OpenAIError{Message: "503"}, http.StatusServiceUnavailable)
		RecordChannelFailureCooldown(c, 301, err503)
		require.True(t, IsChannelCoolingDown(301))

		*now = baseTime.Add(5 * time.Second)
		ClearChannelCooldown(301)
		assert.False(t, IsChannelCoolingDown(301))
		assert.NotContains(t, GetCoolingChannelIDs(), 301)
	})

	t.Run("FailureCooldownSeconds zero disables cooldown", func(t *testing.T) {
		setting := *operation_setting.GetChannelAffinitySetting()
		setting.FailureCooldownSeconds = 30
		setTestChannelAffinitySetting(t, setting)
		_ = withFakeCooldownClock(t, baseTime)
		c := newAffinityTestContext("/v1/responses", "", "")

		err503 := types.WithOpenAIError(types.OpenAIError{Message: "503"}, http.StatusServiceUnavailable)
		RecordChannelFailureCooldown(c, 302, err503)
		require.True(t, IsChannelCoolingDown(302))

		// Dynamically set FailureCooldownSeconds to 0 -> existing and new cooldowns are inactive.
		raw := config.GlobalConfig.Get("channel_affinity_setting").(*operation_setting.ChannelAffinitySetting)
		config.WithWriteLock(func() {
			raw.FailureCooldownSeconds = 0
		})
		assert.Equal(t, time.Duration(0), ChannelFailureCooldownDuration())
		assert.False(t, IsChannelCoolingDown(302))
		assert.Nil(t, GetCoolingChannelIDs())

		RecordChannelFailureCooldown(c, 303, err503)
		assert.False(t, IsChannelCoolingDown(303))
		assert.Nil(t, GetCoolingChannelIDs())
	})
}

func TestSelectChannelForRequestAffinityCooldownUsesSupplyCost(t *testing.T) {
	withTestRedisDisabled(t)
	setTestChannelAffinitySetting(t, *operation_setting.GetChannelAffinitySetting())
	_ = withFakeCooldownClock(t, time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC))

	const modelName = "gpt-5.3-codex"
	const group = "default"
	const body = `{"model":"gpt-5.3-codex","prompt_cache_key":"codex-failover-integ-1"}`

	costs := []float64{0.2, 0.3, 0.4, 0.1}
	setupFailoverChannelCache(t,
		&model.Channel{
			Id: 22, Name: "ch-22-affinity", Status: common.ChannelStatusEnabled, Group: group, Models: modelName,
			ChannelSource: model.ChannelSourceOfficialPool, SupplyCostMultiplier: &costs[0],
		},
		&model.Channel{
			Id: 23, Name: "ch-23-next-cost", Status: common.ChannelStatusEnabled, Group: group, Models: modelName,
			ChannelSource: model.ChannelSourceOfficialPool, SupplyCostMultiplier: &costs[1],
		},
		&model.Channel{
			Id: 24, Name: "ch-24-higher-cost", Status: common.ChannelStatusEnabled, Group: group, Models: modelName,
			ChannelSource: model.ChannelSourceOfficialPool, SupplyCostMultiplier: &costs[2],
		},
		&model.Channel{
			Id: 25, Name: "ch-25-upstream", Status: common.ChannelStatusEnabled, Group: group, Models: modelName,
			ChannelSource: model.ChannelSourceUpstreamRelay, SupplyCostMultiplier: &costs[3],
		},
	)

	// Bind session affinity to channel #22 under built-in codex cli trace (prefer mode).
	bindCtx := newFailoverJSONContext(t, "/v1/responses", body)
	_, found := GetPreferredChannelByAffinity(bindCtx, modelName, group)
	require.False(t, found)
	RecordChannelAffinity(bindCtx, 22)

	// Sanity check: while #22 is healthy, affinity selects #22 without failover switch flag.
	healthyCtx := newFailoverJSONContext(t, "/v1/responses", body)
	chHealthy, selectedGroup, selErr := SelectChannelForRequest(healthyCtx, modelName, &RetryParam{
		Ctx:         healthyCtx,
		TokenGroup:  group,
		ModelName:   modelName,
		RequestPath: "/v1/responses",
	})
	require.Nil(t, selErr)
	require.NotNil(t, chHealthy)
	assert.Equal(t, 22, chHealthy.Id)
	assert.Equal(t, group, selectedGroup)
	assert.False(t, IsChannelFailoverSwitched(healthyCtx))

	// Put #22 into 30s cooldown via upstream 503.
	err503 := types.WithOpenAIError(types.OpenAIError{Message: "503"}, http.StatusServiceUnavailable)
	RecordChannelFailureCooldown(healthyCtx, 22, err503)
	require.True(t, IsChannelCoolingDown(22))

	// The affinity channel is cooling, so the lowest-cost healthy official-pool channel wins.
	for range 10 {
		reqCtx := newFailoverJSONContext(t, "/v1/responses", body)
		ch, gotGroup, err := SelectChannelForRequest(reqCtx, modelName, &RetryParam{
			Ctx:         reqCtx,
			TokenGroup:  group,
			ModelName:   modelName,
			RequestPath: "/v1/responses",
		})
		require.Nil(t, err)
		require.NotNil(t, ch)
		assert.Equal(t, 23, ch.Id)
		assert.Equal(t, group, gotGroup)
		assert.True(t, IsChannelFailoverSwitched(reqCtx))
	}
}

func TestPinnedChannelRejectsMissingRoutingConfiguration(t *testing.T) {
	for _, source := range []dto.ChannelPinSource{dto.PinSourceToken, dto.PinSourceOriginTask} {
		for _, missing := range []string{"source", "cost"} {
			t.Run(string(source)+"/"+missing, func(t *testing.T) {
				withTestRedisDisabled(t)
				cost := 0.5
				channel := &model.Channel{Id: 1, Name: "legacy", Key: "key", Status: common.ChannelStatusEnabled, Group: "default", Models: "gpt-5", ChannelSource: model.ChannelSourceOfficialPool, SupplyCostMultiplier: &cost}
				if missing == "source" {
					channel.ChannelSource = ""
				} else {
					channel.SupplyCostMultiplier = nil
				}
				setupFailoverChannelCache(t, channel)
				request := newAffinityTestContext("/v1/responses", "", "")
				GetChannelConstraints(request).AddPin(dto.ChannelPin{ChannelId: 1, Source: source})
				selected, _, selectionErr := SelectChannelForRequest(request, "gpt-5", &RetryParam{Ctx: request, TokenGroup: "default", ModelName: "gpt-5"})
				assert.Nil(t, selected)
				require.NotNil(t, selectionErr)
				if source == dto.PinSourceOriginTask {
					assert.Equal(t, "origin_task_channel_disabled", selectionErr.Message)
				} else {
					assert.Equal(t, http.StatusServiceUnavailable, selectionErr.StatusCode)
					assert.NotEmpty(t, selectionErr.MessageID)
				}
			})
		}
	}
}

func TestAffinityRejectsMissingRoutingConfiguration(t *testing.T) {
	for _, mode := range []string{"prefer", "strict"} {
		for _, missing := range []string{"source", "cost"} {
			t.Run(mode+"/"+missing, func(t *testing.T) {
				withTestRedisDisabled(t)
				setTestChannelAffinitySetting(t, operation_setting.ChannelAffinitySetting{
					Enabled: true, SessionMode: mode, MaxEntries: 100, DefaultTTLSeconds: 600,
					Rules: []operation_setting.ChannelAffinityRule{{
						Name: "routing-required", ModelRegex: []string{"^gpt-.*$"}, PathRegex: []string{"^/v1/responses$"},
						KeySources:  []operation_setting.ChannelAffinityKeySource{{Type: "request_header", Key: "X-Routing-Session"}},
						SessionMode: mode, IncludeRuleName: true, IncludeUsingGroup: true,
					}},
				})
				cost := 0.5
				legacy := &model.Channel{Id: 1, Name: "legacy", Key: "key", Status: common.ChannelStatusEnabled, Group: "default", Models: "gpt-5", ChannelSource: model.ChannelSourceOfficialPool, SupplyCostMultiplier: &cost}
				if missing == "source" {
					legacy.ChannelSource = ""
				} else {
					legacy.SupplyCostMultiplier = nil
				}
				setupFailoverChannelCache(t, legacy, &model.Channel{Id: 2, Name: "valid", Key: "key", Status: common.ChannelStatusEnabled, Group: "default", Models: "gpt-5", ChannelSource: model.ChannelSourceOfficialPool, SupplyCostMultiplier: &cost})
				seed := newAffinityTestContext("/v1/responses", "X-Routing-Session", "routing-session")
				_, found := GetPreferredChannelByAffinity(seed, "gpt-5", "default")
				require.False(t, found)
				RecordChannelAffinity(seed, 1)
				request := newAffinityTestContext("/v1/responses", "X-Routing-Session", "routing-session")
				channel, _, selectionErr := SelectChannelForRequest(request, "gpt-5", &RetryParam{Ctx: request, TokenGroup: "default", ModelName: "gpt-5", UseCostRetryPlan: true})
				if mode == "strict" {
					require.Nil(t, channel)
					require.NotNil(t, selectionErr)
					assert.Equal(t, "strict_session_binding_unavailable", selectionErr.Message)
				} else {
					require.Nil(t, selectionErr)
					require.NotNil(t, channel)
					assert.Equal(t, 2, channel.Id)
				}
			})
		}
	}
}

func TestCacheGetRandomSatisfiedChannelExcludesFailedChannelAndUsesSupplyCost(t *testing.T) {
	withTestRedisDisabled(t)
	setTestChannelAffinitySetting(t, *operation_setting.GetChannelAffinitySetting())
	_ = withFakeCooldownClock(t, time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC))

	const modelName = "gpt-5.3-codex"
	const group = "default"

	costs := []float64{0.1, 0.2, 0.3, 0.01}
	setupFailoverChannelCache(t,
		&model.Channel{
			Id: 22, Name: "ch-22-failed", Status: common.ChannelStatusEnabled, Group: group, Models: modelName,
			ChannelSource: model.ChannelSourceOfficialPool, SupplyCostMultiplier: &costs[0],
		},
		&model.Channel{
			Id: 23, Name: "ch-23-next-cost", Status: common.ChannelStatusEnabled, Group: group, Models: modelName,
			ChannelSource: model.ChannelSourceOfficialPool, SupplyCostMultiplier: &costs[1],
		},
		&model.Channel{
			Id: 24, Name: "ch-24-higher-cost", Status: common.ChannelStatusEnabled, Group: group, Models: modelName,
			ChannelSource: model.ChannelSourceOfficialPool, SupplyCostMultiplier: &costs[2],
		},
		&model.Channel{
			Id: 25, Name: "ch-25-upstream", Status: common.ChannelStatusEnabled, Group: group, Models: modelName,
			ChannelSource: model.ChannelSourceUpstreamRelay, SupplyCostMultiplier: &costs[3],
		},
	)

	c := newAffinityTestContext("/v1/responses", "", "")
	MarkChannelFailedForRequest(c, 22)

	// Legacy task submission selection still avoids every channel already failed in this request.
	for range 20 {
		retry := 1
		ch, selectedGroup, err := CacheGetRandomSatisfiedChannel(&RetryParam{
			Ctx:        c,
			TokenGroup: group,
			ModelName:  modelName,
			Retry:      &retry,
		})
		require.NoError(t, err)
		require.NotNil(t, ch)
		assert.NotEqual(t, 22, ch.Id)
		assert.Equal(t, 23, ch.Id)
		assert.Equal(t, group, selectedGroup)
	}

	// Mark #23 failed too -> drains remaining same-tier healthy channel #24.
	MarkChannelFailedForRequest(c, 23)
	retry := 2
	ch, _, err := CacheGetRandomSatisfiedChannel(&RetryParam{
		Ctx:        c,
		TokenGroup: group,
		ModelName:  modelName,
		Retry:      &retry,
	})
	require.NoError(t, err)
	require.NotNil(t, ch)
	assert.Equal(t, 24, ch.Id)

	// Mark #24 failed -> falls back to upstream relay channel #25.
	MarkChannelFailedForRequest(c, 24)
	retry = 3
	ch, _, err = CacheGetRandomSatisfiedChannel(&RetryParam{
		Ctx:        c,
		TokenGroup: group,
		ModelName:  modelName,
		Retry:      &retry,
	})
	require.NoError(t, err)
	require.NotNil(t, ch)
	assert.Equal(t, 25, ch.Id)
}

func TestChannelRetryPlanRechecksCurrentFilters(t *testing.T) {
	for _, tc := range []struct {
		name              string
		includeFallback   bool
		checkAvailability bool
		wantRetries       []int
	}{
		{name: "filters next channel without availability check", includeFallback: true, wantRetries: []int{33, 31, 33, 31, 33}},
		{name: "filters availability check through three rounds", includeFallback: true, checkAvailability: true, wantRetries: []int{33, 31, 33, 31, 33}},
		{name: "reports no retry when remaining channels are filtered out", checkAvailability: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withTestRedisDisabled(t)
			setTestChannelAffinitySetting(t, *operation_setting.GetChannelAffinitySetting())

			const modelName = "gpt-5"
			const group = "default"
			const pluginKey = "endpoint-plugin"
			costs := []float64{0.1, 0.2, 0.3}
			initial := &model.Channel{
				Id: 31, Type: constant.ChannelTypeOpenAI, Name: "initial ordinary channel", Status: common.ChannelStatusEnabled, Group: group, Models: modelName,
				ChannelSource: model.ChannelSourceOfficialPool, SupplyCostMultiplier: &costs[0],
			}
			plugin := &model.Channel{
				Id: 32, Type: constant.ChannelTypeTaskPlugin, Name: "endpoint plugin channel", Status: common.ChannelStatusEnabled, Group: group, Models: modelName,
				ChannelSource: model.ChannelSourceOfficialPool, SupplyCostMultiplier: &costs[1],
			}
			plugin.SetSetting(dto.ChannelSettings{TaskPluginKey: pluginKey})
			channels := []*model.Channel{initial, plugin}
			if tc.includeFallback {
				channels = append(channels, &model.Channel{
					Id: 33, Type: constant.ChannelTypeOpenAI, Name: "ordinary fallback channel", Status: common.ChannelStatusEnabled, Group: group, Models: modelName,
					ChannelSource: model.ChannelSourceOfficialPool, SupplyCostMultiplier: &costs[2],
				})
			}
			setupFailoverChannelCache(t, channels...)

			ctx := newAffinityTestContext("/v1/chat/completions", "", "")
			constraints := GetChannelConstraints(ctx)
			constraints.AddFilter(dto.ChannelFilter{
				Kind: dto.FilterTaskPluginEndpoint, TaskPluginKeys: []string{pluginKey},
				TaskPluginChannelTypes: []int{constant.ChannelTypeTaskPlugin},
			})
			attempt := 0
			retry := &RetryParam{
				Ctx: ctx, TokenGroup: group, ModelName: modelName, Retry: &attempt, UseCostRetryPlan: true,
			}

			selected, _, selectionErr := SelectChannelForRequest(ctx, modelName, retry)
			require.Nil(t, selectionErr)
			require.NotNil(t, selected)
			assert.Equal(t, initial.Id, selected.Id)

			constraints.Filters[0].TaskPluginRelayOnly = true
			if !tc.includeFallback {
				// Only filtered plugin candidates remain, including in rounds two and three.
				model.CacheUpdateChannelStatus(initial.Id, common.ChannelStatusManuallyDisabled)
			}
			for _, wantID := range tc.wantRetries {
				retry.IncreaseRetry()
				if tc.checkAvailability {
					require.True(t, retry.HasAvailableChannelRetry())
				}
				selected, _, selectionErr = SelectChannelForRequest(ctx, modelName, retry)
				require.Nil(t, selectionErr)
				require.NotNil(t, selected)
				assert.Equal(t, wantID, selected.Id)
			}
			retry.IncreaseRetry()
			if tc.checkAvailability {
				assert.False(t, retry.HasAvailableChannelRetry())
			}
			selected, _, selectionErr = SelectChannelForRequest(ctx, modelName, retry)
			require.Nil(t, selected)
			require.NotNil(t, selectionErr)
			assert.True(t, selectionErr.NoAvailableChannel)
		})
	}
}

func TestChannelRetryPlanSkipsDisabledCandidates(t *testing.T) {
	for _, status := range []int{common.ChannelStatusAutoDisabled, common.ChannelStatusManuallyDisabled} {
		for _, disabledID := range []int{1, 2, 3} {
			t.Run(fmt.Sprintf("status_%d_channel_%d", status, disabledID), func(t *testing.T) {
				costs := []float64{0.1, 0.2, 0.3}
				setupFailoverChannelCache(t,
					&model.Channel{Id: 1, Name: "low cost", Key: "key-1", Status: common.ChannelStatusEnabled, Group: "default", Models: "gpt-5", ChannelSource: model.ChannelSourceOfficialPool, SupplyCostMultiplier: &costs[0]},
					&model.Channel{Id: 2, Name: "middle cost", Key: "key-2", Status: common.ChannelStatusEnabled, Group: "default", Models: "gpt-5", ChannelSource: model.ChannelSourceOfficialPool, SupplyCostMultiplier: &costs[1]},
					&model.Channel{Id: 3, Name: "high cost", Key: "key-3", Status: common.ChannelStatusEnabled, Group: "default", Models: "gpt-5", ChannelSource: model.ChannelSourceOfficialPool, SupplyCostMultiplier: &costs[2]},
				)
				candidates, err := model.SelectSatisfiedChannels("default", "gpt-5", nil)
				require.NoError(t, err)
				plan := newChannelRetryPlan(candidates)
				plan.Start(2)

				// Status may change after the request's candidate order has been frozen.
				model.CacheUpdateChannelStatus(disabledID, status)

				var attempts []int
				for plan.HasNext() {
					channel, ok := plan.NextChannel()
					require.True(t, ok)
					attempts = append(attempts, channel.Id)
				}
				expected := map[int][]int{
					1: {3, 2, 3, 2, 3},
					2: {1, 3, 1, 3, 1, 3},
					3: {1, 1, 2, 1, 2},
				}[disabledID]
				assert.Equal(t, expected, attempts)
				assert.NotContains(t, attempts, disabledID, "disabled channels are skipped and do not consume an upstream attempt")
			})
		}
	}
}

func TestAsyncTaskRetryParamLimitsPartiallyConsumedPlanToOneRound(t *testing.T) {
	c := newAffinityTestContext("/v1/videos", "", "")
	plan := NewChannelRetryPlan([]int{10, 20, 30}, 20)
	plan.StartRounds(20, 3)
	consumedBeforeSubmission, ok := plan.Next()
	require.True(t, ok)
	assert.Equal(t, 10, consumedBeforeSubmission, "middleware may consume an unusable setup candidate before task submission starts")
	c.Set(ginKeyChannelRetryPlan, plan)

	attempt := 1
	retry := &RetryParam{
		Ctx: c, TokenGroup: "default", ModelName: "gpt-5", Retry: &attempt,
		UseCostRetryPlan: true, RetryRounds: 1,
	}

	var attempted []int
	for range 3 {
		channel, _, err := CacheGetRandomSatisfiedChannel(retry)
		require.NoError(t, err)
		if channel == nil {
			break
		}
		attempted = append(attempted, channel.Id)
		attempt++
	}

	assert.Equal(t, []int{30}, attempted, "async task retries must stop after the first plan pass even when middleware already consumed an earlier candidate")
}

func TestRetryAfterChannelSetupFailureSkipsEveryQueuedOccurrence(t *testing.T) {
	withFakeCooldownClock(t, time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC))
	c := newAffinityTestContext("/v1/chat/completions", "", "")
	plan := NewChannelRetryPlan([]int{10, 20, 30}, 20)
	plan.StartRounds(20, 3)
	c.Set(ginKeyChannelRetryPlan, plan)

	attempt := 0
	retry := &RetryParam{
		Ctx: c, TokenGroup: "default", ModelName: "gpt-5", Retry: &attempt,
		UseCostRetryPlan: true,
	}
	setupErr := types.NewError(errors.New("no enabled keys"), types.ErrorCodeChannelNoAvailableKey)

	ok := RetryAfterChannelSetupFailure(c, &model.Channel{Id: 20}, setupErr, retry)
	require.True(t, ok)
	assert.True(t, IsChannelFailoverSwitched(c))
	assert.True(t, IsChannelCoolingDown(20), "a channel setup error must cool the failed channel for subsequent requests")
	retry.IncreaseRetry()
	channel, group, selectErr := SelectChannelForRequest(c, retry.ModelName, retry)
	require.Nil(t, selectErr)
	require.NotNil(t, channel)
	assert.Equal(t, 10, channel.Id)
	assert.Equal(t, "default", group)

	ok = RetryAfterChannelSetupFailure(c, channel, setupErr, retry)
	require.True(t, ok)
	retry.IncreaseRetry()
	channel, _, selectErr = SelectChannelForRequest(c, retry.ModelName, retry)
	require.Nil(t, selectErr)
	require.NotNil(t, channel)
	assert.Equal(t, 30, channel.Id)

	ok = RetryAfterChannelSetupFailure(c, channel, setupErr, retry)
	assert.False(t, ok)
	assert.False(t, retry.HasAvailableChannelRetry(), "a channel with no enabled keys must not reappear in later retry rounds")
}
