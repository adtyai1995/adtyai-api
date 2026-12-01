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

func int64Ptr(v int64) *int64 { return &v }
func uintPtr(v uint) *uint    { return &v }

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

			decision := DecideRelayRetry(c, tc.err, 3)
			assert.Equal(t, "retry", decision.Action)
		})
	}
}

func TestDecideRelayRetryAmbiguousTimeoutLimit(t *testing.T) {
	for _, statusCode := range []int{http.StatusGatewayTimeout, 524} {
		t.Run(fmt.Sprintf("status_%d", statusCode), func(t *testing.T) {
			c := newAffinityTestContext("/v1/responses", "", "")
			errTimeout := types.WithOpenAIError(types.OpenAIError{
				Message: "gateway timeout",
				Type:    "upstream_error",
				Code:    "timeout",
			}, statusCode)

			d1 := DecideRelayRetry(c, errTimeout, 5)
			assert.Equal(t, "retry", d1.Action)
			assert.Equal(t, 1, RequestPolicy(c).TimeoutRetries)

			d2 := DecideRelayRetry(c, errTimeout, 4)
			assert.Equal(t, "retry", d2.Action)
			assert.Equal(t, 2, RequestPolicy(c).TimeoutRetries)

			d3 := DecideRelayRetry(c, errTimeout, 3)
			assert.Equal(t, "stop", d3.Action)
			assert.Equal(t, "timeout_retry_limit", d3.Reason)
		})
	}

	// Mixed 504 + 524 share the same per-request timeout switch budget of 2.
	cMixed := newAffinityTestContext("/v1/responses", "", "")
	err504 := types.WithOpenAIError(types.OpenAIError{Message: "504"}, http.StatusGatewayTimeout)
	err524 := types.WithOpenAIError(types.OpenAIError{Message: "524"}, 524)

	assert.Equal(t, "retry", DecideRelayRetry(cMixed, err504, 5).Action)
	assert.Equal(t, "retry", DecideRelayRetry(cMixed, err524, 4).Action)
	d3 := DecideRelayRetry(cMixed, err504, 3)
	assert.Equal(t, "stop", d3.Action)
	assert.Equal(t, "timeout_retry_limit", d3.Reason)
}

func TestDecideRelayRetryStopsOnClientCancelAndLocalSkipRetry(t *testing.T) {
	t.Run("ErrorCodeRequestCancelled", func(t *testing.T) {
		c := newAffinityTestContext("/v1/responses", "", "")
		errCancel := types.NewErrorWithStatusCode(context.Canceled, types.ErrorCodeRequestCancelled, 499)
		decision := DecideRelayRetry(c, errCancel, 3)
		assert.Equal(t, "stop", decision.Action)
		assert.Equal(t, "client_cancelled", decision.Reason)
	})

	t.Run("cancelled request context", func(t *testing.T) {
		c := newAffinityTestContext("/v1/responses", "", "")
		reqCtx, cancel := context.WithCancel(c.Request.Context())
		cancel()
		c.Request = c.Request.WithContext(reqCtx)

		err503 := types.WithOpenAIError(types.OpenAIError{Message: "unavailable"}, http.StatusServiceUnavailable)
		decision := DecideRelayRetry(c, err503, 3)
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
		decision := DecideRelayRetry(c, errLocal, 3)
		assert.Equal(t, "stop", decision.Action)
		assert.Equal(t, "non_retryable_error", decision.Reason)
	})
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

	dMiss := DecideRelayRetry(cMiss, err503, 3)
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

	dHit := DecideRelayRetry(cHit, err503, 3)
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

func TestSelectChannelForRequestAffinityCooldownAndStrategyAFailover(t *testing.T) {
	withTestRedisDisabled(t)
	setTestChannelAffinitySetting(t, *operation_setting.GetChannelAffinitySetting())
	_ = withFakeCooldownClock(t, time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC))

	const modelName = "gpt-5.3-codex"
	const group = "default"
	const body = `{"model":"gpt-5.3-codex","prompt_cache_key":"codex-failover-integ-1"}`

	setupFailoverChannelCache(t,
		&model.Channel{
			Id:       22,
			Name:     "ch-22-affinity",
			Status:   common.ChannelStatusEnabled,
			Group:    group,
			Models:   modelName,
			Priority: int64Ptr(10),
			Weight:   uintPtr(100),
		},
		&model.Channel{
			Id:       23,
			Name:     "ch-23-top-healthy",
			Status:   common.ChannelStatusEnabled,
			Group:    group,
			Models:   modelName,
			Priority: int64Ptr(10),
			Weight:   uintPtr(80),
		},
		&model.Channel{
			Id:       24,
			Name:     "ch-24-low-weight",
			Status:   common.ChannelStatusEnabled,
			Group:    group,
			Models:   modelName,
			Priority: int64Ptr(10),
			Weight:   uintPtr(20),
		},
		&model.Channel{
			Id:       25,
			Name:     "ch-25-lower-priority",
			Status:   common.ChannelStatusEnabled,
			Group:    group,
			Models:   modelName,
			Priority: int64Ptr(5),
			Weight:   uintPtr(200),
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

	// Repeat across multiple requests to verify deterministic Strategy A selection
	// (highest-weight healthy channel in the same priority tier = #23).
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

func TestCacheGetRandomSatisfiedChannelExcludesFailedChannelAndPicksMaxWeight(t *testing.T) {
	withTestRedisDisabled(t)
	setTestChannelAffinitySetting(t, *operation_setting.GetChannelAffinitySetting())
	_ = withFakeCooldownClock(t, time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC))

	const modelName = "gpt-5.3-codex"
	const group = "default"

	setupFailoverChannelCache(t,
		&model.Channel{
			Id:       22,
			Name:     "ch-22-failed",
			Status:   common.ChannelStatusEnabled,
			Group:    group,
			Models:   modelName,
			Priority: int64Ptr(10),
			Weight:   uintPtr(100),
		},
		&model.Channel{
			Id:       23,
			Name:     "ch-23-next-max-weight",
			Status:   common.ChannelStatusEnabled,
			Group:    group,
			Models:   modelName,
			Priority: int64Ptr(10),
			Weight:   uintPtr(80),
		},
		&model.Channel{
			Id:       24,
			Name:     "ch-24-smaller-weight",
			Status:   common.ChannelStatusEnabled,
			Group:    group,
			Models:   modelName,
			Priority: int64Ptr(10),
			Weight:   uintPtr(20),
		},
		&model.Channel{
			Id:       25,
			Name:     "ch-25-lower-priority",
			Status:   common.ChannelStatusEnabled,
			Group:    group,
			Models:   modelName,
			Priority: int64Ptr(5),
			Weight:   uintPtr(200),
		},
	)

	c := newAffinityTestContext("/v1/responses", "", "")
	MarkChannelFailedForRequest(c, 22)

	// Even when #22 has the highest weight and is not cooling down, once marked
	// failed in this request it must never be selected again; Strategy A picks #23.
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

	// Mark #24 failed -> falls back to lower-priority tier channel #25.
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
