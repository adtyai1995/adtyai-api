package controller

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModeFR28_P2_01_ChannelResourceCatalogOmitsSecretView(t *testing.T) {
	catalog := authz.Catalog()
	foundChannel := false
	for _, res := range catalog {
		if res.Resource != authz.ResourceChannel {
			continue
		}
		foundChannel = true
		for _, act := range res.Actions {
			assert.NotEqual(t, "secret_view", act.Action, "channel:secret_view must not remain registered in authz catalog")
		}
	}
	require.True(t, foundChannel)
}

func TestModeFR28_P2_02_RegistrationEnforcesLockedSiteLegalConsentAndRouteCarriesLegalDocs(t *testing.T) {
	db := setupEpayLifecycleTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.AdtySite{}, &model.AdtySiteDomain{}, &model.AuditIntent{}, &model.AuditLog{}))

	site := model.AdtySite{
		Id:          901,
		OwnerUserId: 9101,
		Subdomain:   "legal901",
		RootDomain:  "adtyai-fz.top",
		Status:      model.AdtySiteStatusActive,
		LegalDocs:   `{"user_agreement":{"zh-CN":"最新分站协议"},"privacy_policy":{"zh-CN":"最新隐私政策"}}`,
	}
	require.NoError(t, db.Create(&site).Error)

	// Transactional check must reject accepted=false when locked site has legal terms,
	// even if caller had an earlier stale view without legal docs.
	_, err := service.AdtyValidateAndAppendLegalConsentTx(db, "203.0.113.9", 9102, &site, false, "register")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Accept the current terms first")

	// Corrupted legal_docs JSON must fail closed even when accepted=false.
	corruptSite := site
	corruptSite.LegalDocs = `{corrupted`
	_, err = service.AdtyValidateAndAppendLegalConsentTx(db, "203.0.113.9", 9102, &corruptSite, false, "register")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unreadable")
}

func TestModeFR28_P2_03_MalformedJSONRejectedBeforeSecurityProofCheck(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := setupEpayLifecycleTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.AdtySite{}))
	require.NoError(t, db.Create(&model.User{
		Id: 9201, Username: "r28_root_9201", Role: common.RoleRootUser, Status: common.UserStatusEnabled,
	}).Error)
	require.NoError(t, db.Create(&model.User{
		Id: 9202, Username: "r28_owner_9202", Role: common.RoleCommonUser, Status: common.UserStatusEnabled,
	}).Error)
	require.NoError(t, db.Create(&model.AdtySite{
		Id: 902, OwnerUserId: 9202, Subdomain: "s902", RootDomain: "adtyai-fz.top", Status: model.AdtySiteStatusActive,
	}).Error)

	checkMalformed := func(name string, method string, params gin.Params, userID int, role int, handler gin.HandlerFunc) {
		t.Run(name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Set("id", userID)
			c.Set("role", role)
			c.Params = params
			c.Request = httptest.NewRequest(method, "/", strings.NewReader(`{"broken_json"`))
			c.Request.Header.Set("X-Security-Proof", "unconsumed-proof-token")
			handler(c)
			var resp struct {
				Success bool   `json:"success"`
				Message string `json:"message"`
			}
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
			assert.False(t, resp.Success)
			assert.Equal(t, "Invalid parameters", resp.Message, "malformed JSON must fail with Invalid parameters before evaluating X-Security-Proof")
		})
	}

	checkMalformed("DeleteAdtyAdminSite", http.MethodDelete, gin.Params{{Key: "id", Value: "902"}}, 9201, common.RoleRootUser, DeleteAdtyAdminSite)
	checkMalformed("CreditPaymentOrphan", http.MethodPost, gin.Params{{Key: "id", Value: "1"}}, 9201, common.RoleRootUser, CreditPaymentOrphan)
	checkMalformed("OwnerSiteWithdrawalReview", http.MethodPost, gin.Params{{Key: "id", Value: "1"}}, 9202, common.RoleCommonUser, PostAdtyOwnerSiteInviteWithdrawalReview)
	checkMalformed("OwnerSiteWithdrawalPaid", http.MethodPost, gin.Params{{Key: "id", Value: "1"}}, 9202, common.RoleCommonUser, PostAdtyOwnerSiteInviteWithdrawalPaid)
}

func TestModeFR28_P2_04_BEpusdtTerminalOrderWithoutCheckoutDetailsReturnsStatusInvalid(t *testing.T) {
	db := setupEpayLifecycleTestDB(t)
	now := time.Now().Unix()
	for _, st := range []string{model.TopUpStatusCanceled, common.TopUpStatusFailed, model.TopUpStatusReplaced} {
		tradeNo := "EPU_R28_P204_" + st
		require.NoError(t, db.Create(&model.PaymentOrder{
			TradeNo:     tradeNo,
			UserId:      9301,
			Provider:    model.PaymentProviderAdtyBEpusdt,
			Method:      "usdt.trc20",
			Status:      st,
			FaceUSD:     decimal.NewFromInt(10),
			PayAmount:   decimal.NewFromInt(10),
			PayCurrency: "USDT",
			CreatedAt:   now - 30,
			ExpireAt:    now + 600,
		}).Error)
		facts := model.AdtyPaymentFacts{
			Provider:       model.PaymentProviderAdtyBEpusdt,
			GatewayTradeId: "GW_LATE_9301",
			PayAddress:     "TAddrLate9301",
			TxHash:         "0xlate9301",
			PaidAmount:     decimal.RequireFromString("10.01"),
			FiatAmount:     decimal.NewFromInt(10),
		}
		err := service.VerifyBEpusdtCallbackMethod(context.Background(), tradeNo, &facts)
		assert.ErrorIs(t, err, model.ErrTopUpStatusInvalid, "status=%s without checkout details must map to ErrTopUpStatusInvalid", st)
		assert.True(t, bepusdtPermanentError(err))
	}
}

func TestModeFR28_P2_05_RechargeAuditQueryEscapesWildcardsHandlesAllAndTeamFilter(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := setupEpayLifecycleTestDB(t)
	now := time.Now().Unix()

	require.NoError(t, db.Create(&model.User{Id: 9401, Username: "alice_100%real", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}).Error)
	require.NoError(t, db.Create(&model.User{Id: 9402, Username: "aliceX100Yreal", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}).Error)
	require.NoError(t, db.Create(&model.PaymentOrder{
		TradeNo: "ORD_PCT_1", UserId: 9401, TeamId: 77, SiteId: 0,
		Provider: model.PaymentProviderAdtyBEpusdt, Method: "usdt.trc20",
		Status: common.TopUpStatusSuccess, FaceUSD: decimal.NewFromInt(15), CreatedAt: now,
	}).Error)
	require.NoError(t, db.Create(&model.PaymentOrder{
		TradeNo: "ORD_OTHER_2", UserId: 9402, TeamId: 0, SiteId: 0,
		Provider: model.PaymentProviderAdtyEpay, Method: "alipay",
		Status: common.TopUpStatusSuccess, FaceUSD: decimal.NewFromInt(25), CreatedAt: now,
	}).Error)

	// 1. Wildcard % and _ in keyword + provider=all + method=all + team_id=77
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Set("id", 1)
	c.Set("role", common.RoleRootUser)
	c.Request = httptest.NewRequest(http.MethodGet, "/?keyword=100%25&provider=all&method=all&team_id=77", nil)
	q, ok := rechargeAuditQuery(c, nil)
	require.True(t, ok, w.Body.String())
	var count int64
	require.NoError(t, q.Count(&count).Error)
	assert.Equal(t, int64(1), count, "escaped wildcard + provider=all + team_id=77 must match only ORD_PCT_1")

	// 2. Negative channel_id / team_id / bad timestamp rejected
	for _, rawQuery := range []string{"channel_id=-1", "user_id=-2", "team_id=-1", "start_timestamp=bad", "end_timestamp=-5"} {
		w2 := httptest.NewRecorder()
		c2, _ := gin.CreateTestContext(w2)
		c2.Set("id", 1)
		c2.Set("role", common.RoleRootUser)
		c2.Request = httptest.NewRequest(http.MethodGet, "/?"+rawQuery, nil)
		_, ok2 := rechargeAuditQuery(c2, nil)
		assert.False(t, ok2, "query %s must be rejected", rawQuery)
	}
}
