package service

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestBillingSessionNeedsRefundIncludesPreConsumedQuota(t *testing.T) {
	// P1-6: unlimited token / TokenId=0 pre-consumes wallet quota while tokenConsumed stays 0.
	s := &BillingSession{
		preConsumedQuota: 1000,
		tokenConsumed:    0,
	}
	assert.True(t, s.NeedsRefund(), "preConsumedQuota > 0 must require refund even when tokenConsumed == 0")

	s.fundingSettled = true
	assert.False(t, s.NeedsRefund(), "fundingSettled session must not refund")

	s2 := &BillingSession{
		preConsumedQuota: 0,
		tokenConsumed:    500,
	}
	assert.True(t, s2.NeedsRefund())

	s3 := &BillingSession{
		preConsumedQuota: 0,
		tokenConsumed:    0,
	}
	assert.False(t, s3.NeedsRefund())
}

func TestMainSiteTeamKeyClearsSubsiteMarkersAndNilContextConsumeLog(t *testing.T) {
	dsn := "file:" + strings.ReplaceAll(t.Name(), "/", "_") + "?mode=memory&cache=shared"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)

	require.NoError(t, db.AutoMigrate(
		&model.AdtySite{},
		&model.AdtySitePrice{},
		&model.AdtyTeam{},
		&model.Token{},
	))

	oldDB := model.DB
	oldRedis := common.RedisEnabled
	oldMemCache := common.MemoryCacheEnabled
	model.DB = db
	common.RedisEnabled = false
	common.MemoryCacheEnabled = false
	t.Cleanup(func() {
		model.DB = oldDB
		common.RedisEnabled = oldRedis
		common.MemoryCacheEnabled = oldMemCache
		_ = sqlDB.Close()
	})

	// Create a main-site team (SiteId == 0) bound to token 88 for user 42.
	team := model.AdtyTeam{
		SiteId:   0,
		Name:     "main-team",
		Discount: decimal.RequireFromString("0.8"),
		Status:   model.AdtyTeamStatusActive,
	}
	require.NoError(t, db.Create(&team).Error)
	tok := model.Token{
		Id:            88,
		UserId:        42,
		Key:           "sk-team-test-88",
		Status:        common.TokenStatusEnabled,
		TeamId:        team.Id,
		TeamKeyStatus: model.AdtyTeamMemberActive,
	}
	require.NoError(t, db.Create(&tok).Error)

	// Simulate a subsite customer context that was pre-populated with subsite markers
	// before adtyApplyTeamProtocolPriceDecimal executes.
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	c.Set(string(constant.ContextKeyTokenId), 88)
	c.Set(AdtySiteIdContextKey, 7)
	c.Set(AdtySiteOwnerContextKey, 99)
	c.Set(AdtySiteCostFactorContextKey, 1.2)
	c.Set(AdtySiteMarkupContextKey, 1.5)
	subFactors := adtyDefaultPriceFactors("default", decimal.NewFromInt(1))
	subFactors.MainSite = false
	subFactors.SiteId = 7
	subFactors.SiteOwnerUserId = 99
	subFactors.CostFactor = decimal.RequireFromString("1.2")
	subFactors.SupplyPrice = decimal.RequireFromString("1.2")
	subFactors.SellPrice = decimal.RequireFromString("1.8")
	adtyRememberPriceFactors(c, subFactors)

	billed, storedK := adtyApplyTeamProtocolPriceDecimal(
		c,
		42,
		decimal.NewFromInt(1),
		decimal.RequireFromString("1.8"),
		decimal.RequireFromString("1.5"),
	)
	assert.True(t, billed.Equal(decimal.RequireFromString("0.8")), "main-site team discount should apply to main group ratio, got %s", billed)
	assert.True(t, storedK.Equal(decimal.NewFromInt(1)), "storedK should reset to 1, got %s", storedK)

	// D2-05: all 4 subsite context keys and block flag must be safely reset via c.Set
	// (never raw delete on c.Keys) and factors reset to main-site.
	assert.Equal(t, 0, c.GetInt(AdtySiteIdContextKey))
	assert.Equal(t, 0, c.GetInt(AdtySiteOwnerContextKey))
	assert.Equal(t, 0.0, c.GetFloat64(AdtySiteCostFactorContextKey))
	assert.Equal(t, 0.0, c.GetFloat64(AdtySiteMarkupContextKey))
	assert.False(t, AdtyTeamPriceBlocked(c))
	_, _, hasSiteMarkup := AdtySiteMarkupFromContext(c)
	assert.False(t, hasSiteMarkup)

	factors, ok := adtyPriceFactorsFromContext(c)
	require.True(t, ok)
	assert.True(t, factors.MainSite)
	assert.Equal(t, 0, factors.SiteId)
	assert.Equal(t, 0, factors.SiteOwnerUserId)
	assert.True(t, factors.TeamApplied)
	assert.True(t, factors.TeamPayRatio.Equal(decimal.RequireFromString("0.8")))
	assert.True(t, factors.SellPrice.Equal(decimal.NewFromInt(1)), "main-site base sell price should reset to groupRatio, not subsite sell price")

	// P2-1: nil gin.Context passed to adtyOnConsumeLog must not panic.
	assert.NotPanics(t, func() {
		adtyOnConsumeLog(nil, 42, &model.RecordConsumeLogParams{
			Quota: 100,
			Other: &model.LogOther{},
		})
	})

	// D2-05: pre-existing AdtyTeamPriceBlockedKey from a broken subsite must be
	// cleared when a main-site team key is applied (and AdtyApplySiteMarkupDecimal
	// skips subsite lookup altogether for main-site team keys).
	c2, _ := gin.CreateTestContext(httptest.NewRecorder())
	c2.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	c2.Set(string(constant.ContextKeyTokenId), 88)
	c2.Set(AdtyTeamPriceBlockedKey, true)
	c2.Set(AdtySiteIdContextKey, 7)
	billed2, k2 := AdtyApplySiteMarkupDecimal(c2, 42, "default", decimal.NewFromInt(1), "gpt-4o")
	assert.True(t, billed2.Equal(decimal.RequireFromString("0.8")))
	assert.True(t, k2.Equal(decimal.NewFromInt(1)))
	assert.False(t, AdtyTeamPriceBlocked(c2), "main-site team key must never stay blocked by prior subsite failure")
	assert.Equal(t, 0, c2.GetInt(AdtySiteIdContextKey))

	// D2-03: translation cost estimation evaluates billingexpr instead of 1x fallback.
	src := strings.Repeat("a", 4000)
	dst := strings.Repeat("b", 4000)
	costMini := calculateAdtyTranslationCostUSD("gpt-4.1-mini", src, dst)
	costFull := calculateAdtyTranslationCostUSD("gpt-4.1", src, dst)
	assert.True(t, costFull.Equal(costMini.Mul(decimal.NewFromInt(5))), "gpt-4.1 ($2/$8) must cost exactly 5x gpt-4.1-mini ($0.4/$1.6), got full=%s mini=%s", costFull, costMini)
}
