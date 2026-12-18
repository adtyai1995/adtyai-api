package service

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestModeF_R23_04_05_RevalidateRealtimeTurnAccessGuards(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(
		&model.User{},
		&model.Token{},
		&model.Model{},
		&model.AdtySite{},
		&model.AdtyTeam{},
		&model.AdtyTeamMember{},
		&model.AdtyFundBatch{},
		&model.AdtyFundAllocation{},
		&model.AdtyAnomalyDisposition{},
	))

	origDB := model.DB
	model.DB = db
	t.Cleanup(func() {
		model.DB = origDB
		model.InvalidateCatalogModelShelfCache()
	})
	model.InvalidateCatalogModelShelfCache()

	origRedis := common.RedisEnabled
	common.RedisEnabled = false
	t.Cleanup(func() { common.RedisEnabled = origRedis })

	user := model.User{Username: "r23_rt_user", Status: common.UserStatusEnabled, Quota: 1_000_000, Group: "default"}
	require.NoError(t, db.Create(&user).Error)

	allowIPs := "203.0.113.10/32"
	tok := model.Token{
		UserId:             user.Id,
		Key:                common.GetUUID(),
		Status:             common.TokenStatusEnabled,
		UnlimitedQuota:     true,
		ExpiredTime:        -1,
		Group:              "default",
		ModelLimitsEnabled: true,
		ModelLimits:        "gpt-realtime",
		AllowIps:           &allowIPs,
	}
	require.NoError(t, db.Create(&tok).Error)

	catalogModel := model.Model{ModelName: "gpt-realtime", Status: 1}
	require.NoError(t, db.Create(&catalogModel).Error)
	model.InvalidateCatalogModelShelfCache()

	makeCtx := func(remoteAddr string) *gin.Context {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		req := httptest.NewRequest(http.MethodGet, "/v1/realtime?model=gpt-realtime", nil)
		req.RemoteAddr = remoteAddr
		c.Request = req
		return c
	}

	info := &relaycommon.RelayInfo{
		UserId:           user.Id,
		TokenId:          tok.Id,
		OriginModelName:  "gpt-realtime",
		UsingGroup:       "default",
		BillingPayerKind: model.BillingPayerPersonal,
	}

	// Baseline allowed.
	require.NoError(t, RevalidateRealtimeTurnAccess(makeCtx("203.0.113.10:5555"), info))

	// R23-05a: Shelved catalog model denied mid-session.
	require.NoError(t, db.Model(&catalogModel).Update("status", 0).Error)
	model.InvalidateCatalogModelShelfCache()
	require.ErrorContains(t, RevalidateRealtimeTurnAccess(makeCtx("203.0.113.10:5555"), info), "shelved")
	require.NoError(t, db.Model(&catalogModel).Update("status", 1).Error)
	model.InvalidateCatalogModelShelfCache()

	// R23-05b: Removed from token model_limits denied mid-session.
	require.NoError(t, db.Model(&tok).Update("model_limits", "gpt-4o").Error)
	require.ErrorContains(t, RevalidateRealtimeTurnAccess(makeCtx("203.0.113.10:5555"), info), "not allowed to use model")
	require.NoError(t, db.Model(&tok).Update("model_limits", "gpt-realtime").Error)

	// R23-05c: Client IP outside updated token allow_ips denied mid-session.
	require.ErrorContains(t, RevalidateRealtimeTurnAccess(makeCtx("198.51.100.2:4444"), info), "client IP is not allowed")

	// R23-04: Reviewing fund anomaly on user blocks turn BEFORE forwarding upstream.
	anomaly := model.AdtyAnomalyDisposition{
		Ref:       "r23-rt-user-anom",
		Kind:      "balance_ledger_gap",
		Status:    "reviewing",
		AccountId: user.Id,
	}
	require.NoError(t, db.Create(&anomaly).Error)
	require.ErrorIs(t, RevalidateRealtimeTurnAccess(makeCtx("203.0.113.10:5555"), info), model.ErrAdtyFundWriteRestricted)

	// Resolved anomaly restores access.
	require.NoError(t, db.Model(&anomaly).Update("status", "resolved").Error)
	require.NoError(t, RevalidateRealtimeTurnAccess(makeCtx("203.0.113.10:5555"), info))
}
