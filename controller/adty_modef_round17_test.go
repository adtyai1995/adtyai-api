package controller

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModeF_R17_05_ResponsesWSZeroOutputUpstreamDropAndTimeoutReleaseQuota(t *testing.T) {
	db := setupGuardsTestDB(t)
	require.NoError(t, db.AutoMigrate(
		&model.Token{}, &model.BillingOperation{}, &model.AdtyFundBatch{},
		&model.AdtyFundAllocation{}, &model.PaymentOrder{}, &model.AdtyOperatingPrincipalEvent{},
		&model.AdtyAnomalyDisposition{}, &model.Log{}, &model.Channel{}, &model.Ability{}, &model.Model{}, &model.Vendor{},
	))

	site := config.GlobalConfig.Get("adty_site_setting").(*adty_setting.SiteSetting)
	oldURL, oldBatch, oldErrors, oldTimeout := site.APIBaseURL, common.BatchUpdateEnabled, constant.ErrorLogEnabled, constant.StreamingTimeout
	t.Cleanup(func() {
		site.APIBaseURL, common.BatchUpdateEnabled, constant.ErrorLogEnabled, constant.StreamingTimeout = oldURL, oldBatch, oldErrors, oldTimeout
	})
	site.APIBaseURL, common.BatchUpdateEnabled, constant.ErrorLogEnabled = "https://api.r17ws.test", false, false

	const initialQuota = int64(10_000_000)
	user := model.User{Username: "r17_ws_user", Group: "default", Status: common.UserStatusEnabled, Quota: int(initialQuota)}
	require.NoError(t, db.Create(&user).Error)
	token := model.Token{UserId: user.Id, Key: "r17wskey", Status: common.TokenStatusEnabled, UnlimitedQuota: true, ExpiredTime: -1, Group: "default"}
	require.NoError(t, db.Create(&token).Error)
	require.NoError(t, model.CreateAdtyFundBatchesWithSiteTx(db, user.Id, model.AdtyFundBatchSiteID(0), "r17-ws-funds", initialQuota, 0))

	targets := make(chan *websocket.Conn, 4)
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if assert.NoError(t, err) {
			targets <- conn
		}
	}))
	t.Cleanup(upstream.Close)

	cost, setting := 1.0, `{"responses_websocket_enabled":true}`
	ch := model.Channel{
		Type:                 constant.ChannelTypeOpenAI,
		Name:                 "r17-local-ws",
		Key:                  "synthetic",
		BaseURL:              &upstream.URL,
		Setting:              &setting,
		Status:               common.ChannelStatusEnabled,
		Group:                "default",
		Models:               "gpt-4o",
		ChannelSource:        model.ChannelSourceOfficialPool,
		SupplyCostMultiplier: &cost,
	}
	require.NoError(t, db.Create(&ch).Error)
	require.NoError(t, ch.AddAbilities(db))
	t.Cleanup(func() { service.ClearChannelCooldown(ch.Id) })

	ended := make(chan struct{}, 4)
	engine := gin.New()
	engine.Use(func(c *gin.Context) { c.Next(); ended <- struct{}{} }, middleware.RequestId(), middleware.TokenAuth())
	engine.GET("/v1/responses", ResponsesWebSocket)
	gateway := httptest.NewServer(engine)
	t.Cleanup(gateway.Close)

	headers := http.Header{"Host": {"api.r17ws.test"}, "Authorization": {"Bearer " + token.Key}}
	createMsg := `{"type":"response.create","model":"gpt-4o","input":"a reasonably long prompt to verify zero-output upstream failure is not billed"}`

	runCase := func(t *testing.T, timeoutSec int, closeTarget bool, wantErrSubstr string) {
		t.Helper()
		constant.StreamingTimeout = timeoutSec
		client, resp, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(gateway.URL, "http")+"/v1/responses", headers)
		if resp != nil {
			defer resp.Body.Close()
		}
		require.NoError(t, err)
		t.Cleanup(func() { _ = client.Close() })
		require.NoError(t, client.SetReadDeadline(time.Now().Add(5*time.Second)))
		require.NoError(t, client.WriteMessage(websocket.TextMessage, []byte(createMsg)))

		var target *websocket.Conn
		select {
		case target = <-targets:
		case <-time.After(3 * time.Second):
			t.Fatal("missing upstream WS connection")
		}
		t.Cleanup(func() { _ = target.Close() })
		require.NoError(t, target.SetReadDeadline(time.Now().Add(5*time.Second)))
		_, _, err = target.ReadMessage()
		require.NoError(t, err)

		// Upstream accepts the turn with response.created, emits ZERO output, then drops or idles out.
		require.NoError(t, target.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.created","response":{"id":"resp_zero_out","status":"in_progress"}}`)))
		_, createdFrame, err := client.ReadMessage()
		require.NoError(t, err)
		assert.Contains(t, string(createdFrame), "response.created")

		if closeTarget {
			require.NoError(t, target.Close())
		}
		_, _, err = client.ReadMessage()
		require.ErrorContains(t, err, wantErrSubstr)
		_ = client.Close()
		select {
		case <-ended:
		case <-time.After(3 * time.Second):
			t.Fatal("responses WS handler did not exit")
		}

		var after model.User
		require.NoError(t, db.First(&after, user.Id).Error)
		assert.Equal(t, int(initialQuota), after.Quota, "zero-output upstream drop/timeout must release full reservation without billing")
	}

	t.Run("upstream drop after response.created with zero output releases full quota", func(t *testing.T) {
		runCase(t, 10, true, "upstream connection closed")
	})

	t.Run("upstream idle timeout after response.created with zero output releases full quota", func(t *testing.T) {
		runCase(t, 1, false, "upstream response timed out")
	})
}

func TestModeF_R17_07_TeamLedgerRedactsPlatformActorsOnOwnerAndLeaderViews(t *testing.T) {
	db := setupGuardsTestDB(t)
	gin.SetMode(gin.TestMode)

	root := model.User{Id: 17701, Username: "r17_secret_root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	admin := model.User{Id: 17702, Username: "r17_secret_admin", Role: common.RoleAdminUser, Status: common.UserStatusEnabled}
	owner := model.User{Id: 17703, Username: "r17_site_owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	leader := model.User{Id: 17704, Username: "r17_team_leader", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, SiteId: 17710}
	member := model.User{Id: 17705, Username: "r17_team_member", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, SiteId: 17710}
	for _, u := range []model.User{root, admin, owner, leader, member} {
		require.NoError(t, db.Create(&u).Error)
	}
	site := model.AdtySite{Id: 17710, OwnerUserId: owner.Id, Subdomain: "r17-team-redact", Status: model.AdtySiteStatusActive}
	require.NoError(t, db.Create(&site).Error)
	team := model.AdtyTeam{Id: 17720, Name: "R17 Team", LeaderUserId: leader.Id, SiteId: site.Id, Status: model.AdtyTeamStatusActive, SharedQuota: 500000}
	require.NoError(t, db.Create(&team).Error)
	require.NoError(t, db.Create(&model.AdtyTeamMember{TeamId: team.Id, UserId: leader.Id, Role: model.AdtyTeamRoleLeader}).Error)

	rows := []model.AdtyTeamLedger{
		{TeamId: team.Id, DeltaQuota: 500000, BalanceBefore: 0, BalanceAfter: 500000, Type: "topup", RefId: "TOP1", ActorUserId: leader.Id, IdempotencyKey: "r17:topup:1"},
		{TeamId: team.Id, DeltaQuota: -10000, BalanceBefore: 500000, BalanceAfter: 490000, Type: "spend", RefId: "REQ1", ActorUserId: member.Id, IdempotencyKey: "r17:spend:1"},
		{TeamId: team.Id, DeltaQuota: -50000, BalanceBefore: 490000, BalanceAfter: 440000, Type: "external_reversal", RefId: "REV1", ActorUserId: root.Id, IdempotencyKey: "r17:rev:1"},
		{TeamId: team.Id, DeltaQuota: -40000, BalanceBefore: 440000, BalanceAfter: 400000, Type: "manual_refund", RefId: "MR1", ActorUserId: admin.Id, IdempotencyKey: "r17:mr:1"},
		{TeamId: team.Id, DeltaQuota: 40000, BalanceBefore: 400000, BalanceAfter: 440000, Type: "refund_release", RefId: "RR1", ActorUserId: admin.Id, IdempotencyKey: "r17:rr:1"},
	}
	for i := range rows {
		require.NoError(t, model.CreateAdtyTeamLedgerTx(db, &rows[i]))
	}

	callLedger := func(t *testing.T, handler gin.HandlerFunc, userID, role int) map[string]adtyTeamLedgerResponse {
		t.Helper()
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, "/api/test/team/17720/ledgers?p=1&page_size=20", nil)
		c.Params = gin.Params{{Key: "id", Value: "17720"}}
		c.Set("id", userID)
		c.Set("role", role)
		handler(c)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		var resp struct {
			Success bool `json:"success"`
			Data    struct {
				Items []adtyTeamLedgerResponse `json:"items"`
			} `json:"data"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		require.True(t, resp.Success)
		byType := make(map[string]adtyTeamLedgerResponse, len(resp.Data.Items))
		for _, item := range resp.Data.Items {
			byType[item.Type] = item
		}
		return byType
	}

	// Owner and leader views must redact Root/Admin actor IDs and usernames on platform operations.
	for _, tc := range []struct {
		name    string
		handler gin.HandlerFunc
		uid     int
		role    int
	}{
		{"owner_view", GetAdtyOwnerSiteTeamLedger, owner.Id, common.RoleCommonUser},
		{"leader_view", GetAdtyTeamLedgers, leader.Id, common.RoleCommonUser},
	} {
		t.Run(tc.name, func(t *testing.T) {
			byType := callLedger(t, tc.handler, tc.uid, tc.role)
			assert.Equal(t, leader.Id, byType["topup"].ActorUserId)
			assert.Equal(t, leader.Username, byType["topup"].ActorUsername)
			assert.Equal(t, member.Id, byType["spend"].ActorUserId)
			assert.Equal(t, member.Username, byType["spend"].ActorUsername)

			for _, platformType := range []string{"external_reversal", "manual_refund", "refund_release"} {
				assert.Equal(t, 0, byType[platformType].ActorUserId, "%s must redact actor_user_id", platformType)
				assert.Empty(t, byType[platformType].ActorUsername, "%s must redact actor_username", platformType)
			}
		})
	}

	// Root admin view must retain platform operator attribution.
	t.Run("root_admin_view_preserves_operator", func(t *testing.T) {
		byType := callLedger(t, GetAdtyAdminTeamLedger, root.Id, common.RoleRootUser)
		assert.Equal(t, root.Id, byType["external_reversal"].ActorUserId)
		assert.Equal(t, root.Username, byType["external_reversal"].ActorUsername)
		assert.Equal(t, admin.Id, byType["manual_refund"].ActorUserId)
		assert.Equal(t, admin.Username, byType["manual_refund"].ActorUsername)
	})
}

func TestModeF_R17_08_OwnerPricingHistoryRedactsPlatformOperatorIdentity(t *testing.T) {
	db := setupGuardsTestDB(t)
	gin.SetMode(gin.TestMode)
	require.NoError(t, db.AutoMigrate(&model.AuditLog{}, &model.AuditIntent{}))

	root := model.User{Id: 17801, Username: "r17_price_root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	owner := model.User{Id: 17802, Username: "r17_price_owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&root).Error)
	require.NoError(t, db.Create(&owner).Error)
	site := model.AdtySite{Id: 17810, OwnerUserId: owner.Id, Subdomain: "r17-price-hist", Status: model.AdtySiteStatusActive}
	require.NoError(t, db.Create(&site).Error)

	now := time.Now().Unix()
	_, err := model.RecordAdtyPriceRevisionAuditTx(db, model.AdtyPriceRevision{
		SiteId:      site.Id,
		ActorId:     owner.Id,
		Group:       "vip",
		Kind:        "group",
		Action:      "set",
		Version:     1,
		Before:      "1.0",
		After:       "1.2",
		EffectiveAt: now - 10,
		CreatedAt:   now - 10,
	})
	require.NoError(t, err)
	_, err = model.RecordAdtyPriceRevisionAuditTx(db, model.AdtyPriceRevision{
		SiteId:      site.Id,
		ActorId:     root.Id,
		Group:       "vip",
		Kind:        "group",
		Action:      "disallowed_removed",
		Version:     2,
		Before:      "1.2",
		After:       "1.0",
		EffectiveAt: now,
		CreatedAt:   now,
	})
	require.NoError(t, err)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/adty/owner/pricing/history?p=1&page_size=20", nil)
	c.Set("id", owner.Id)
	c.Set("role", common.RoleCommonUser)
	GetAdtyOwnerPricingHistory(c)

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.NotContains(t, w.Body.String(), root.Username, "Root operator username must never leak to site owner pricing history")

	var resp struct {
		Success bool `json:"success"`
		Data    struct {
			Items []struct {
				Action        string `json:"action"`
				ActorId       int    `json:"actor_id"`
				ActorUsername string `json:"actor_username"`
			} `json:"items"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.True(t, resp.Success)
	require.Len(t, resp.Data.Items, 2)

	byAction := map[string]struct {
		ActorId       int
		ActorUsername string
	}{}
	for _, item := range resp.Data.Items {
		byAction[item.Action] = struct {
			ActorId       int
			ActorUsername string
		}{item.ActorId, item.ActorUsername}
	}
	assert.Equal(t, owner.Id, byAction["set"].ActorId)
	assert.Equal(t, owner.Username, byAction["set"].ActorUsername)
	assert.Equal(t, 0, byAction["disallowed_removed"].ActorId)
	assert.Empty(t, byAction["disallowed_removed"].ActorUsername)
}
