package service

import (
	"math"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestModeF_R25_03_IDNHostCanonicalizationBlocksPlatformAndSelfBypass(t *testing.T) {
	for _, raw := range []string{
		"www.adtyai。com",
		"www.adtyai．com",
		"www.adtyai｡com",
		"www.adtyai.com。",
		"www.ａｄｔｙａｉ.com",
		"www.adtyai%E3%80%82com",
	} {
		host, ok := AdtyCanonicalURLHost(raw)
		require.True(t, ok, "raw=%q", raw)
		assert.Equal(t, "www.adtyai.com", host, "raw=%q", raw)
		assert.True(t, AdtyIsPlatformOrSiteDomainHost(raw), "raw=%q should match platform domain", raw)
		assert.Error(t, ValidateAdtyHomePageContent("https://"+raw+"/"), "raw=%q should be rejected", raw)
	}

	// Malformed double trailing dot fails closed.
	_, ok := AdtyCanonicalURLHost("www.adtyai.com..")
	assert.False(t, ok)
	assert.True(t, AdtyIsPlatformOrSiteDomainHost("www.adtyai.com.."))
	assert.Error(t, ValidateAdtyHomePageContent("https://www.adtyai.com../"))

	// Valid external HTTPS hosts and legitimate IDN hosts remain allowed.
	ext, ok := AdtyCanonicalURLHost("docs.example.com:443")
	require.True(t, ok)
	assert.Equal(t, "docs.example.com", ext)
	assert.NoError(t, ValidateAdtyHomePageContent("https://docs.example.com/"))

	idnHost, ok := AdtyCanonicalURLHost("docs.例え.jp")
	require.True(t, ok)
	assert.Equal(t, "docs.xn--r8jz45g.jp", idnHost)
}

func TestModeF_R25_04_TeamPaginationOverflowReturnsEmpty(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.AdtyTeam{}, &model.PaymentOrder{}, &model.AdtyBalanceLedger{}))
	origDB := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = origDB })

	team := model.AdtyTeam{LeaderUserId: 101, Name: "r25-team", Status: model.AdtyTeamStatusActive}
	require.NoError(t, db.Create(&team).Error)
	order := model.PaymentOrder{
		TradeNo: "r25-team-order-1",
		UserId:  101,
		TeamId:  team.Id,
		Status:  common.TopUpStatusSuccess,
	}
	require.NoError(t, db.Create(&order).Error)
	ledger := model.AdtyBalanceLedger{
		OwnerType:  model.AdtyBalanceOwnerTeam,
		OwnerId:    team.Id,
		Type:       model.AdtyLedgerTypeTopUp,
		RefId:      "r25-team-order-1",
		DeltaQuota: 1000,
	}
	require.NoError(t, db.Create(&ledger).Error)

	// Both negative-wrap (922337203685477581*20) and small-positive-wrap (922337203685477582*20) must return empty.
	for _, hugePage := range []int{922337203685477581, 922337203685477582} {
		topups, total, err := ListAdtyTeamTopupsPage(101, team.Id, "", hugePage, 20)
		require.NoError(t, err)
		assert.Equal(t, int64(1), total)
		assert.Empty(t, topups, "hugePage=%d must not wrap to page 1", hugePage)

		ledgers, lTotal, err := ListAdtyTeamLedgersForLeader(101, team.Id, hugePage, 20)
		require.NoError(t, err)
		assert.Equal(t, int64(1), lTotal)
		assert.Empty(t, ledgers, "hugePage=%d must not wrap to page 1", hugePage)
	}
}

func TestModeF_R25_05_LogMaxRangeDaysBounded(t *testing.T) {
	assert.Error(t, operation_setting.ValidateLogMaxRangeDays("0"))
	assert.Error(t, operation_setting.ValidateLogMaxRangeDays("-10"))
	assert.Error(t, operation_setting.ValidateLogMaxRangeDays("36501"))
	assert.Error(t, operation_setting.ValidateLogMaxRangeDays("9223372036854775807"))
	assert.NoError(t, operation_setting.ValidateLogMaxRangeDays("1"))
	assert.NoError(t, operation_setting.ValidateLogMaxRangeDays("36500"))

	overflowSetting := &operation_setting.LogSetting{MaxRangeDays: math.MaxInt}
	assert.Equal(t, int64(operation_setting.MaxLogRangeDays)*86400, overflowSetting.MaxRangeSeconds())
	assert.Greater(t, overflowSetting.MaxRangeSeconds(), int64(0))

	zeroSetting := &operation_setting.LogSetting{MaxRangeDays: 0}
	assert.Equal(t, int64(86400), zeroSetting.MaxRangeSeconds())
}

func TestModeF_R25_08_CountRequestTokenCountsPreTokenizedArrays(t *testing.T) {
	gin.SetMode(gin.TestMode)

	var embReq dto.EmbeddingRequest
	require.NoError(t, common.Unmarshal([]byte(`{"model":"text-embedding-3-large","input":[[101,102,103],[201,202]]}`), &embReq))
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/embeddings", nil)
	common.SetContextKey(c, constant.ContextKeyOriginalModel, "text-embedding-3-large")
	tokens, err := CountRequestToken(c, embReq.GetTokenCountMeta(), &relaycommon.RelayInfo{RelayFormat: types.RelayFormatEmbedding})
	require.NoError(t, err)
	assert.Equal(t, 5, tokens)

	var compReq dto.GeneralOpenAIRequest
	require.NoError(t, common.Unmarshal([]byte(`{"model":"gpt-3.5-turbo-instruct","prompt":[10,20,30,40,50,60]}`), &compReq))
	rec2 := httptest.NewRecorder()
	c2, _ := gin.CreateTestContext(rec2)
	c2.Request = httptest.NewRequest(http.MethodPost, "/v1/completions", nil)
	common.SetContextKey(c2, constant.ContextKeyOriginalModel, "gpt-3.5-turbo-instruct")
	compTokens, err := CountRequestToken(c2, compReq.GetTokenCountMeta(), &relaycommon.RelayInfo{RelayFormat: types.RelayFormatOpenAI})
	require.NoError(t, err)
	assert.GreaterOrEqual(t, compTokens, 6)
}
