package i18n

import (
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
)

type stubUserLanguage string

func (s stubUserLanguage) GetLanguage() string { return string(s) }

func TestIsSupportedRejectsUnsupportedLanguages(t *testing.T) {
	require.NoError(t, Init())
	assert.True(t, IsSupported("zh"))
	assert.True(t, IsSupported("zh-CN"))
	assert.True(t, IsSupported("zh_CN"))
	assert.True(t, IsSupported("zhCN"))
	assert.True(t, IsSupported("zh-Hans-CN"))
	assert.True(t, IsSupported("en"))
	assert.True(t, IsSupported("en-US"))
	assert.False(t, IsSupported("zh-TW"))
	assert.False(t, IsSupported("fr"))
	assert.False(t, IsSupported("ja"))
	assert.False(t, IsSupported("de-DE"))
	assert.False(t, IsSupported(""))
}

func TestCatalogParityAndMessageKeys(t *testing.T) {
	require.NoError(t, Init())
	cat := catalogs.Load()
	require.NotNil(t, cat)

	enPack := (*cat)[LangEn]
	zhPack := (*cat)[LangZhCN]
	require.NotEmpty(t, enPack)
	require.Equal(t, len(enPack), len(zhPack), "en and zh-CN catalogs must contain identical key counts")
	for key := range enPack {
		_, ok := zhPack[key]
		assert.True(t, ok, "zh-CN missing key %q", key)
	}

	allKeys := []string{
		MsgDatabaseError, MsgAuthUserBanned, MsgTokenGetInfoFailed, MsgTokenInvalid,
		MsgTokenNotProvided, MsgTokenStatusUnavailable, MsgAuthClientIPUnresolved,
		MsgAuthTokenIPNotAllowed, MsgAuthTokenGroupForbidden, MsgAuthSiteGroupForbidden,
		MsgAuthTokenGroupDeprecated, MsgAuthChannelSelectForbidden, MsgRateLimitReached,
		MsgRateLimitTotalReached, MsgDistributorInvalidRequest, MsgDistributorInvalidChannelId,
		MsgDistributorChannelDisabled, MsgDistributorTokenNoModelAccess,
		MsgDistributorTokenModelForbidden, MsgDistributorModelShelved,
		MsgDistributorGroupModelForbidden, MsgDistributorModelNameRequired,
		MsgDistributorGetChannelFailed, MsgDistributorNoAvailableChannel,
		MsgDistributorNoAvailableChannelTaskPlugin, MsgDistributorInvalidParseModel,
		MsgQuotaUserInsufficient, MsgQuotaPreConsumeInsufficient,
		MsgRelayModelPriceNotConfigured, MsgRelayModelPriceNotConfiguredAdmin,
		MsgRelayTaskUsagePriceUnsupported, MsgRelaySharedTaskPriceNeedsOverride,
		MsgRelayTaskChannelDisabled, MsgRelayGroupSaturated, MsgRelayGroupUpstreamSaturated,
		MsgRelayRetryGetChannelFailed, MsgRelayRetryNoAvailableChannel,
		MsgUserDefaultTokenName, MsgSecurityEventPasswordUpdated,
		MsgSecurityEventEmailChangeRequested, MsgSecurityEventEmailChanged,
		MsgSecurityEventEmailConfirmed, MsgNotifyQuotaLowTitle, MsgNotifyQuotaLowBark,
		MsgNotifyQuotaLowGotify, MsgNotifyQuotaLowEmail, MsgChannelNotifyDisabledSubject,
		MsgChannelNotifyDisabledContent, MsgChannelNotifyEnabledSubject,
		MsgChannelNotifyEnabledContent, MsgChannelTestCompletedSubject,
		MsgChannelTestCompletedContent, MsgChannelResponseTimeExceeded,
		MsgChannelUpstreamUpdateNotifySubject, MsgChannelUpstreamUpdateSummary,
		MsgChannelUpstreamUpdateChangedChannels, MsgChannelUpstreamUpdateMoreChannels,
		MsgChannelUpstreamUpdateAddedModels, MsgChannelUpstreamUpdateRemovedModels,
		MsgChannelUpstreamUpdateFailedChannels, MsgChannelUpstreamUpdateMoreOmitted,
		MsgAdtyAPIKeySiteMismatch, MsgAdtyRelayHostDisallowed,
		MsgAdtyEpayMaintenanceSubject, MsgAdtyEpayMaintenanceBody,
		MsgAdtyLimitRPM, MsgAdtyLimitTPM, MsgAdtyLimitConcurrency, MsgAdtyLimitUnavailable,
	}
	assert.Len(t, allKeys, len(enPack), "every key in locales/*.json should have a constant in keys.go")
	for _, key := range allKeys {
		assert.Contains(t, enPack, key)
		assert.Contains(t, zhPack, key)
		assert.NotEmpty(t, enPack[key].raw)
		assert.NotEmpty(t, zhPack[key].raw)
	}
}

func TestTranslateTemplatesAndFallbacks(t *testing.T) {
	require.NoError(t, Init())

	cases := []struct {
		name string
		lang string
		key  string
		args map[string]any
		want string
	}{
		{
			name: "plain english",
			lang: "en",
			key:  MsgTokenInvalid,
			want: "Invalid token",
		},
		{
			name: "plain chinese",
			lang: "zh-CN",
			key:  MsgTokenInvalid,
			want: "无效的令牌",
		},
		{
			name: "chinese variant coerces to zh-CN",
			lang: "zh-TW",
			key:  MsgAdtyLimitRPM,
			want: "这个账号本分钟的请求数已达上限，请稍后再试。",
		},
		{
			name: "unsupported language coerces to en",
			lang: "fr-FR",
			key:  MsgAdtyLimitRPM,
			want: "Too many requests this minute for this account. Try again shortly.",
		},
		{
			name: "single placeholder en",
			lang: "en",
			key:  MsgAuthTokenGroupForbidden,
			args: map[string]any{"Group": "vip"},
			want: "No permission to access group vip",
		},
		{
			name: "single placeholder zh",
			lang: "zh",
			key:  MsgAuthTokenGroupForbidden,
			args: map[string]any{"Group": "vip"},
			want: "无权访问 vip 分组",
		},
		{
			name: "multi placeholder with quotes and int id",
			lang: "en",
			key:  MsgChannelNotifyDisabledContent,
			args: map[string]any{"Name": "openai-1", "Id": 42, "Reason": "quota exhausted"},
			want: `Channel "openai-1" (#42) has been disabled. Reason: quota exhausted`,
		},
		{
			name: "multi placeholder zh summary",
			lang: "zh-CN",
			key:  MsgChannelUpstreamUpdateSummary,
			args: map[string]any{"Checked": 5, "Changed": 2, "Added": 3, "Removed": 1, "AutoAdded": 2, "Failed": 0},
			want: "上游模型巡检摘要：检测渠道 5 个，发现变更 2 个，新增 3 个，删除 1 个，自动同步新增 2 个，失败 0 个。",
		},
		{
			name: "adty epay maintenance body",
			lang: "en",
			key:  MsgAdtyEpayMaintenanceBody,
			args: map[string]any{"Name": "alipay", "Count": 3},
			want: "Payment channel alipay had 3 unpaid orders in a row and was moved to maintenance. Check the channel, then enable it again in Payment channels.",
		},
		{
			name: "unknown key never leaks message id en",
			lang: "en",
			key:  "unknown.secret.key",
			want: fallbackTranslationEn,
		},
		{
			name: "unknown key never leaks message id zh",
			lang: "zh-CN",
			key:  "unknown.secret.key",
			want: fallbackTranslationZhCN,
		},
		{
			name: "missing template key triggers safe fallback instead of no value",
			lang: "en",
			key:  MsgChannelNotifyDisabledContent,
			args: map[string]any{"Name": "openai-1"},
			want: fallbackTranslationEn,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got string
			if tc.args != nil {
				got = Translate(tc.lang, tc.key, tc.args)
			} else {
				got = Translate(tc.lang, tc.key)
			}
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestStatedLangAndNormalization(t *testing.T) {
	require.NoError(t, Init())
	gin.SetMode(gin.TestMode)

	assert.Equal(t, "", StatedLang(nil))
	assert.Equal(t, LangZhCN, ParseAcceptLanguage("zh-CN,zh;q=0.9,en;q=0.8"))
	assert.Equal(t, LangEn, ParseAcceptLanguage("en-US;q=0.9"))
	assert.Equal(t, "", ParseAcceptLanguage("*"))
	assert.Equal(t, "", ParseAcceptLanguage(""))
	assert.Equal(t, "zhCN", OfficialPreferenceLanguage("zh-TW"))
	assert.Equal(t, LangEn, OfficialPreferenceLanguage("ja"))
	assert.Equal(t, []string{LangZhCN, LangEn}, SupportedLanguages())

	// Priority: user setting > lazy loader > context key > Accept-Language
	SetUserLangLoader(func(userId int) string {
		if userId == 7 {
			return "zh-CN"
		}
		return ""
	})
	t.Cleanup(func() { SetUserLangLoader(nil) })

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Accept-Language", "en-US")
	c.Request = req

	assert.Equal(t, LangEn, StatedLang(c))

	c.Set(string(constant.ContextKeyLanguage), "zh")
	assert.Equal(t, LangZhCN, StatedLang(c))

	c.Set("id", 7)
	c.Set(string(constant.ContextKeyLanguage), "en")
	assert.Equal(t, LangZhCN, StatedLang(c))

	common.SetContextKey(c, constant.ContextKeyUserSetting, stubUserLanguage("en"))
	assert.Equal(t, LangEn, StatedLang(c))
	assert.Equal(t, "Invalid token", T(c, MsgTokenInvalid))
	assert.Equal(t, "Invalid token", common.TranslateMessage(c, MsgTokenInvalid))
}

func TestTranslateConcurrentSafety(t *testing.T) {
	require.NoError(t, Init())

	var wg sync.WaitGroup
	for i := range 16 {
		wg.Go(func() {
			lang := LangEn
			if i%2 == 0 {
				lang = LangZhCN
			}
			got := Translate(lang, MsgDistributorTokenModelForbidden, map[string]any{"Model": "gpt-5"})
			assert.Contains(t, got, "gpt-5")
		})
	}
	wg.Wait()
}
