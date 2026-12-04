package service

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	appdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupW1AHardeningTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := "file:" + strings.ReplaceAll(t.Name(), "/", "_") + "?mode=memory&cache=shared"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)

	require.NoError(t, db.AutoMigrate(
		&model.User{},
		&model.TwoFA{},
		&model.UserSession{},
		&model.AuthFlow{},
		&model.UserAccessToken{},
	))

	oldDB := model.DB
	oldRedis := common.RedisEnabled
	oldMemCache := common.MemoryCacheEnabled
	oldSecret := common.SessionSecret

	common.RedisEnabled = false
	common.MemoryCacheEnabled = false
	if common.SessionSecret == "" {
		common.SessionSecret = "test-session-secret-w1a-hardening"
	}
	model.DB = db

	t.Cleanup(func() {
		model.DB = oldDB
		common.RedisEnabled = oldRedis
		common.MemoryCacheEnabled = oldMemCache
		common.SessionSecret = oldSecret
		_ = sqlDB.Close()
	})
	return db
}

func TestRootPATDisablesRootExemptAndPolicyRunsFirst(t *testing.T) {
	db := setupW1AHardeningTestDB(t)

	rootUser := model.User{
		Username:    "w1a_root",
		Password:    "hashed-password-placeholder",
		Email:       "w1a-root@example.com",
		Role:        common.RoleRootUser,
		Status:      common.UserStatusEnabled,
		AuthVersion: 1,
	}
	require.NoError(t, db.Create(&rootUser).Error)

	pat := model.UserAccessToken{
		UserId:       rootUser.Id,
		Name:         "root-pat",
		TokenHash:    "w1a-root-pat-hash-001",
		TokenHint:    "0001",
		Scopes:       `["user:write","account_security:write","channel:secret_view","adty_finance:manual_credit"]`,
		ScopeVersion: model.AccessTokenScopeVersion,
		CreatedAt:    time.Now().Unix(),
	}
	require.NoError(t, db.Create(&pat).Error)

	browserID := AuthIdentity{
		UserID:          rootUser.Id,
		SessionID:       "sess-browser-root",
		UserAuthVersion: rootUser.AuthVersion,
		SessionVersion:  1,
	}
	patID := AuthIdentity{
		UserID:          rootUser.Id,
		SessionID:       model.AccessTokenSessionID(pat.Id),
		UserAuthVersion: rootUser.AuthVersion,
		SessionVersion:  model.AccessTokenSessionVersion,
	}

	// B1-P0-01: Root no longer has root_exempt bypass; even browser Root sessions
	// must complete password/2FA step-up verification on sensitive operations.
	for _, scope := range []string{
		VerificationScopeAdminUserUpdate,
		VerificationScopeAdtyGiftFulfillmentReview,
		VerificationScopeAdtyAdminVoucherIssue,
		VerificationScopeChannelKeyRead,
	} {
		reqs, err := GetVerificationRequirements(browserID, scope)
		require.NoError(t, err, "scope=%s", scope)
		require.NotEmpty(t, reqs.Methods, "scope=%s", scope)
		for _, opt := range reqs.Methods {
			assert.NotEqual(t, "root_exempt", opt.Method, "scope=%s", scope)
		}
	}

	// VerifySecurityInput MUST reject root_exempt even for a Root browser session.
	_, err := VerifySecurityInput(browserID, VerificationInput{
		Method:  "root_exempt",
		Scope:   VerificationScopeAdminUserUpdate,
		Context: json.RawMessage(`{"user_id":1}`),
	})
	assert.ErrorIs(t, err, ErrProofMethod)

	// Policy and preconditions run properly for Root browser sessions.
	_, err = GetVerificationRequirements(browserID, VerificationScopeTwoFADisable)
	assert.ErrorIs(t, err, model.ErrTwoFANotEnabled)

	_, err = GetVerificationRequirements(browserID, VerificationScopePasswordSet)
	assert.ErrorIs(t, err, ErrVerificationForbidden)

	_, err = GetVerificationRequirements(browserID, VerificationScopeAccountDelete)
	assert.ErrorIs(t, err, ErrVerificationForbidden)

	_, err = GetVerificationRequirements(browserID, "unknown.invalid.scope")
	assert.ErrorIs(t, err, ErrProofScope)

	// G.14 #6: PATs (including Root PATs) are strictly forbidden from all step-up
	// verification scopes and operations; browser sessions are required.
	for _, scope := range []string{
		VerificationScopeAdminUserUpdate,
		VerificationScopeAdtyGiftFulfillmentReview,
		VerificationScopeChannelKeyRead,
		VerificationScopeAPIKeyRead,
	} {
		_, err := GetVerificationRequirements(patID, scope)
		assert.ErrorIs(t, err, ErrVerificationForbidden, "scope=%s", scope)
	}

	// VerifySecurityInput MUST reject any request from a Root PAT (including root_exempt).
	_, err = VerifySecurityInput(patID, VerificationInput{
		Method:  "root_exempt",
		Scope:   VerificationScopeAdminUserUpdate,
		Context: json.RawMessage(`{"user_id":1}`),
	})
	assert.ErrorIs(t, err, ErrVerificationForbidden)

	// G.14 #2/#6: Root password step-up is exempt from site PasswordLoginEnabled=false.
	oldPwdLogin := common.GetPasswordLoginEnabled()
	common.PasswordLoginEnabled = false
	t.Cleanup(func() { common.PasswordLoginEnabled = oldPwdLogin })
	reqsNoPwdLogin, err := GetVerificationRequirements(browserID, VerificationScopeAdminUserUpdate)
	require.NoError(t, err)
	require.Len(t, reqsNoPwdLogin.Methods, 1)
	assert.Equal(t, VerificationMethodPassword, reqsNoPwdLogin.Methods[0].Method)
	assert.True(t, reqsNoPwdLogin.Methods[0].Available)

	// G.14 #2/#6: Once Root enables 2FA, high-risk step-up MUST require 2FA only
	// and forbid downgrading to password or email_code.
	require.NoError(t, db.Create(&model.TwoFA{
		UserId:    rootUser.Id,
		Secret:    "JBSWY3DPEHPK3PXP",
		IsEnabled: true,
	}).Error)
	reqsWith2FA, err := GetVerificationRequirements(browserID, VerificationScopeAdminUserUpdate)
	require.NoError(t, err)
	require.Len(t, reqsWith2FA.Methods, 1)
	assert.Equal(t, VerificationMethodTwoFA, reqsWith2FA.Methods[0].Method)
	assert.True(t, reqsWith2FA.Methods[0].Available)
	_, err = RequireVerificationMethod(browserID, VerificationScopeAdminUserUpdate, VerificationMethodPassword)
	assert.ErrorIs(t, err, ErrProofMethod)
}

func TestTruncateAuthMetadataValidUTF8AndNoNul(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		maxBytes int
		want     string
	}{
		{name: "chinese_boundary", input: "你好世界测试", maxBytes: 7, want: "你好"},
		{name: "emoji_excluded_when_split", input: "ab😀cd", maxBytes: 5, want: "ab"},
		{name: "emoji_exact_fit", input: "ab😀cd", maxBytes: 6, want: "ab😀"},
		{name: "strip_nul_bytes", input: "abc\x00def", maxBytes: 10, want: "abcdef"},
		{name: "strip_invalid_utf8", input: "ok\xff\xfeend", maxBytes: 10, want: "okend"},
		{name: "zero_limit", input: "hello", maxBytes: 0, want: ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := truncateAuthMetadata(tc.input, tc.maxBytes)
			assert.Equal(t, tc.want, got)
			assert.LessOrEqual(t, len(got), tc.maxBytes)
			assert.True(t, utf8.ValidString(got))
			assert.NotContains(t, got, "\x00")
		})
	}
}

func TestRefreshSessionRejectsGraceWindowTokenReplay(t *testing.T) {
	db := setupW1AHardeningTestDB(t)

	user := model.User{
		Username:    "w1a_refresh_user",
		Role:        common.RoleCommonUser,
		Status:      common.UserStatusEnabled,
		AuthVersion: 1,
	}
	require.NoError(t, db.Create(&user).Error)

	bundle1, err := CreateLoginSession(user.Id, "password", "127.0.0.1", "测试客户端😀")
	require.NoError(t, err)
	require.NotEmpty(t, bundle1.RefreshToken)

	bundle2, _, err := RefreshLoginSession(bundle1.RefreshToken, bundle1.Session.SID, "127.0.0.1", "测试客户端😀")
	require.NoError(t, err)
	require.NotEmpty(t, bundle2.RefreshToken)
	assert.NotEqual(t, bundle1.RefreshToken, bundle2.RefreshToken)

	// Replaying the old refresh token inside the grace window MUST NOT disclose
	// the new refresh token or mint an access token; it returns ErrRefreshRace.
	replayed, _, err := RefreshLoginSession(bundle1.RefreshToken, bundle1.Session.SID, "127.0.0.1", "测试客户端😀")
	assert.ErrorIs(t, err, ErrRefreshRace)
	assert.Nil(t, replayed)

	// The rotated token remains valid (concurrent tab race did not revoke the session).
	bundle3, _, err := RefreshLoginSession(bundle2.RefreshToken, bundle2.Session.SID, "127.0.0.1", "测试客户端😀")
	require.NoError(t, err)
	assert.NotEqual(t, bundle2.RefreshToken, bundle3.RefreshToken)
}

func TestBase64ContextCacheKeyFullHashAvoidsPrefixCollision(t *testing.T) {
	prefix := strings.Repeat("A", 160)
	key1 := getBase64ContextCacheKey(prefix+"1111", "image/png")
	key2 := getBase64ContextCacheKey(prefix+"2222", "image/png")
	key3 := getBase64ContextCacheKey(prefix+"1111", "image/jpeg")

	assert.NotEqual(t, key1, key2)
	assert.NotEqual(t, key1, key3)
	assert.Equal(t, key1, getBase64ContextCacheKey(prefix+"1111", "image/png"))
}

func TestSensitiveWordReplaceUTF8AndOverlappingWords(t *testing.T) {
	oldWords := setting.SensitiveWordsToString()
	t.Cleanup(func() { setting.SensitiveWordsFromString(oldWords) })

	// Overlapping Chinese words must not panic and must merge cleanly.
	setting.SensitiveWordsFromString("敏感\n感词\nTest")
	found, words, replaced := SensitiveWordReplace("你好敏感词和TEST结束", false)
	assert.True(t, found)
	assert.NotEmpty(t, words)
	assert.Equal(t, "你好**###**和**###**结束", replaced)

	// Empty / whitespace-only dictionary returns nil AC automaton without panicking.
	setting.SensitiveWordsFromString("   \n\t")
	found, words, replaced = SensitiveWordReplace("正常中文内容", false)
	assert.False(t, found)
	assert.Nil(t, words)
	assert.Equal(t, "正常中文内容", replaced)
}

func TestBillingSafeFloatToDecimalAndEdgeCases(t *testing.T) {
	for _, bad := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		d, ok := safeDecimalFromFiniteFloat(bad)
		assert.False(t, ok)
		assert.True(t, d.IsZero())

		fee, clamp := calcViolationFeeQuotaChecked(bad, decimal.NewFromInt(1))
		assert.Zero(t, fee)
		assert.Nil(t, clamp)
	}

	// cc = max(cc-cc12h, 0) prevents negative cache-write tokens when split5m < cc12h.
	params := BuildTieredTokenParams(&dto.Usage{
		PromptTokens:                100,
		ClaudeCacheCreation1hTokens: 80,
		PromptTokensDetails: dto.InputTokenDetails{
			CacheWriteTokens: 100,
			CacheWriteTokensDetails: &dto.CacheWriteTokenDetails{
				TTL12hTokens: 50,
			},
		},
	}, false, map[string]bool{"cc": true, "cc12h": true, "cc1h": true})
	assert.GreaterOrEqual(t, params.CC, float64(0))
	assert.Equal(t, float64(50), params.CC12h)

	// resolveBillingSiteID follows explicit fallback > context site ID.
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Set(AdtySiteIdContextKey, 7)
	assert.Equal(t, 7, resolveBillingSiteID(c))
	assert.Equal(t, 15, resolveBillingSiteID(c, 0, 15))
}

func TestNotifyLimitConcurrencyAndDurationFallback(t *testing.T) {
	oldMin := constant.NotificationLimitDurationMinute
	oldCount := constant.NotifyLimitCount
	oldRedis := common.RedisEnabled
	t.Cleanup(func() {
		constant.NotificationLimitDurationMinute = oldMin
		constant.NotifyLimitCount = oldCount
		common.RedisEnabled = oldRedis
		notifyLimitMu.Lock()
		delete(notifyLimitStore, "884422:w1a_limit_test")
		notifyLimitMu.Unlock()
	})

	constant.NotificationLimitDurationMinute = 0
	assert.Equal(t, time.Hour, getDuration())

	constant.NotificationLimitDurationMinute = -5
	assert.Equal(t, time.Hour, getDuration())

	common.RedisEnabled = false
	constant.NotifyLimitCount = 5
	var allowed atomic.Int32
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			ok, err := CheckNotificationLimit(884422, "w1a_limit_test")
			if err == nil && ok {
				allowed.Add(1)
			}
		})
	}
	wg.Wait()
	assert.Equal(t, int32(5), allowed.Load())
}

func TestInvalidNotificationEmailIsPermanentError(t *testing.T) {
	oldRedis := common.RedisEnabled
	oldCount := constant.NotifyLimitCount
	t.Cleanup(func() {
		common.RedisEnabled = oldRedis
		constant.NotifyLimitCount = oldCount
		notifyLimitMu.Lock()
		delete(notifyLimitStore, "884423:quota_exceed")
		notifyLimitMu.Unlock()
	})
	common.RedisEnabled = false
	constant.NotifyLimitCount = 10

	err := NotifyUser(884423, "bad-email-no-domain", appdto.UserSetting{
		NotifyType: appdto.NotifyTypeEmail,
	}, appdto.NewNotify(appdto.NotifyTypeQuotaExceed, "Low quota", "Balance low", nil))
	require.Error(t, err)
	assert.True(t, errors.Is(err, ErrInvalidNotificationEmail))
	assert.True(t, isPermanentWatcherDeliveryError(err))
}

func TestIOCopyBytesGracefullyFiltersHopByHopAndPreservesMultiValueHeaders(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)

	src := &http.Response{
		StatusCode: http.StatusCreated,
		Header: http.Header{
			"Connection":        []string{"keep-alive, X-Custom-Hop"},
			"Transfer-Encoding": []string{"chunked"},
			"X-Custom-Hop":      []string{"drop-me"},
			"X-Empty-Slice":     []string{},
			"Set-Cookie":        []string{"a=1", "b=2"},
			common.RequestIdKey: []string{"upstream-req-42"},
			"Content-Type":      []string{"application/json"},
		},
	}

	IOCopyBytesGracefully(c, src, []byte(`{"ok":true}`))

	assert.Equal(t, http.StatusCreated, rec.Code)
	assert.Empty(t, rec.Header().Get("Connection"))
	assert.Empty(t, rec.Header().Get("Transfer-Encoding"))
	assert.Empty(t, rec.Header().Get("X-Custom-Hop"))
	assert.Empty(t, rec.Header().Get(common.RequestIdKey))
	assert.Equal(t, "upstream-req-42", c.GetString(common.UpstreamRequestIdKey))
	assert.Equal(t, []string{"a=1", "b=2"}, rec.Header().Values("Set-Cookie"))
	assert.Equal(t, "11", rec.Header().Get("Content-Length"))
	assert.Equal(t, `{"ok":true}`, rec.Body.String())
}

func TestGetSSRFProtectedHTTPClientNeverReturnsNil(t *testing.T) {
	httpClientMu.Lock()
	oldHTTP := httpClient
	oldSSRF := ssrfProtectedHTTPClient
	httpClient = nil
	ssrfProtectedHTTPClient = nil
	httpClientMu.Unlock()

	t.Cleanup(func() {
		httpClientMu.Lock()
		httpClient = oldHTTP
		ssrfProtectedHTTPClient = oldSSRF
		httpClientMu.Unlock()
	})

	client := GetSSRFProtectedHTTPClient()
	assert.NotNil(t, client)
	assert.Same(t, client, GetSSRFProtectedHTTPClient())
}

func TestNormalizeImageContentTypeAndCodexOAuthStatusCheck(t *testing.T) {
	assert.Equal(t, "image/png", normalizeImageContentType("Image/PNG; charset=binary"))
	assert.Equal(t, "application/octet-stream", normalizeImageContentType("APPLICATION/OCTET-STREAM; name=pic.png"))
	assert.Equal(t, "", normalizeImageContentType("   "))

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte("<html>502 Bad Gateway</html>"))
	}))
	defer srv.Close()

	_, err := refreshCodexOAuthToken(context.Background(), srv.Client(), srv.URL, "client-id", "rt-secret")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "status=502")
}

func TestTaskArtifactAccessRejectsNulBytes(t *testing.T) {
	oldSecret := common.CryptoSecret
	common.CryptoSecret = "test-crypto-secret-w1a"
	t.Cleanup(func() { common.CryptoSecret = oldSecret })

	_, err := IssueTaskArtifactAccess("task\x00one", "key")
	assert.ErrorIs(t, err, ErrTaskArtifactAccessInvalid)

	_, err = IssueTaskArtifactAccess("task", "key\x00one")
	assert.ErrorIs(t, err, ErrTaskArtifactAccessInvalid)

	token, err := IssueTaskArtifactAccess("task-1", "artifact-1")
	require.NoError(t, err)
	assert.True(t, VerifyTaskArtifactAccess(token, "task-1", "artifact-1"))
	assert.False(t, VerifyTaskArtifactAccess(token, "task-1\x00x", "artifact-1"))
	assert.False(t, VerifyTaskArtifactAccess(token, "task-1", "artifact-1\x00x"))

	_, err = BuildTaskArtifactContentURL("task\x00one", "artifact-1")
	assert.ErrorIs(t, err, ErrTaskArtifactAccessInvalid)
}

// rules/01 §3.1: a proof is bound to the exact admin action. An edit proof cannot
// authorize a password reset, and a quota proof only covers one exact change.
func TestAdminUserProofBindsAction(t *testing.T) {
	bind := func(scope, context string) VerificationBinding {
		t.Helper()
		binding, err := BindVerificationOperation(VerificationOperation{Scope: scope, Context: json.RawMessage(context)})
		require.NoError(t, err, context)
		return binding
	}
	edit := bind(VerificationScopeAdminUserUpdate, `{"user_id":42}`)
	reset := bind(VerificationScopeAdminUserUpdate, `{"user_id":42,"action":"password_reset"}`)
	assert.NotEqual(t, edit.ContextHash, reset.ContextHash)

	quota := bind(VerificationScopeAdminUserQuota, `{"user_id":42,"mode":"add","value":500000,"idempotency_key":"k1"}`)
	for _, other := range []string{
		`{"user_id":42,"mode":"add","value":50000000,"idempotency_key":"k1"}`,
		`{"user_id":42,"mode":"override","value":500000,"idempotency_key":"k1"}`,
		`{"user_id":42,"mode":"add","value":500000,"idempotency_key":"k2"}`,
	} {
		assert.NotEqual(t, quota.ContextHash, bind(VerificationScopeAdminUserQuota, other).ContextHash, other)
	}
	for _, invalid := range []string{
		`{"user_id":42}`,
		`{"user_id":42,"action":"delete"}`,
		`{"user_id":42,"mode":"grant","value":1,"idempotency_key":"k1"}`,
		`{"user_id":42,"mode":"add","value":1,"idempotency_key":""}`,
	} {
		scope := VerificationScopeAdminUserQuota
		if strings.Contains(invalid, "action") {
			scope = VerificationScopeAdminUserUpdate
		}
		_, err := BindVerificationOperation(VerificationOperation{Scope: scope, Context: json.RawMessage(invalid)})
		assert.ErrorIs(t, err, ErrVerificationContextInvalid, invalid)
	}
}
