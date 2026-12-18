package controller

import (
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
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModeF_R15_02_ResponsesWSPostCreatedFailureChargesViolationFee(t *testing.T) {
	db := setupGuardsTestDB(t)
	require.NoError(t, db.AutoMigrate(
		&model.Token{},
		&model.BillingOperation{},
		&model.AdtyFundBatch{},
		&model.AdtyFundAllocation{},
		&model.PaymentOrder{},
		&model.AdtyOperatingPrincipalEvent{},
		&model.AdtyAnomalyDisposition{},
		&model.Log{},
	))

	site := config.GlobalConfig.Get("adty_site_setting").(*adty_setting.SiteSetting)
	grokCfg := config.GlobalConfig.Get("grok").(*model_setting.GrokSettings)
	oldURL, oldBatch, oldErrors := site.APIBaseURL, common.BatchUpdateEnabled, constant.ErrorLogEnabled
	oldEnabled, oldAmount := grokCfg.ViolationDeductionEnabled, grokCfg.ViolationDeductionAmount
	t.Cleanup(func() {
		site.APIBaseURL, common.BatchUpdateEnabled, constant.ErrorLogEnabled = oldURL, oldBatch, oldErrors
		grokCfg.ViolationDeductionEnabled, grokCfg.ViolationDeductionAmount = oldEnabled, oldAmount
	})
	site.APIBaseURL, common.BatchUpdateEnabled, constant.ErrorLogEnabled = "https://api.ws-r15.test", false, false
	grokCfg.ViolationDeductionEnabled = true
	grokCfg.ViolationDeductionAmount = 2.0

	const initialQuota = 10_000_000
	user := model.User{Username: "ws_r15_user", Group: "default", Status: common.UserStatusEnabled, Quota: initialQuota}
	require.NoError(t, db.Create(&user).Error)
	token := model.Token{UserId: user.Id, Key: "syntheticwsr15", Status: common.TokenStatusEnabled, UnlimitedQuota: true, ExpiredTime: -1, Group: "default"}
	require.NoError(t, db.Create(&token).Error)
	require.NoError(t, model.CreateAdtyFundBatchesWithSiteTx(db, user.Id, model.AdtyFundBatchSiteID(0), "ws-r15-funds", initialQuota, 0))

	targets := make(chan *websocket.Conn, 1)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if assert.NoError(t, err) {
			targets <- conn
		}
	}))
	t.Cleanup(upstream.Close)

	cost, chSetting := 1.0, `{"responses_websocket_enabled":true}`
	ch := model.Channel{
		Type: constant.ChannelTypeOpenAI, Name: "local-ws-r15", Key: "synthetic",
		BaseURL: &upstream.URL, Setting: &chSetting, Status: common.ChannelStatusEnabled,
		Group: "default", Models: "gpt-4o", ChannelSource: model.ChannelSourceOfficialPool, SupplyCostMultiplier: &cost,
	}
	require.NoError(t, db.Create(&ch).Error)
	require.NoError(t, ch.AddAbilities(db))
	t.Cleanup(func() { service.ClearChannelCooldown(ch.Id) })

	engine := gin.New()
	done := make(chan struct{}, 1)
	engine.Use(func(c *gin.Context) { c.Next(); done <- struct{}{} }, middleware.RequestId(), middleware.TokenAuth())
	engine.GET("/v1/responses", ResponsesWebSocket)
	gateway := httptest.NewServer(engine)
	t.Cleanup(gateway.Close)

	headers := http.Header{"Host": {"api.ws-r15.test"}, "Authorization": {"Bearer " + token.Key}}
	client, resp, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(gateway.URL, "http")+"/v1/responses", headers)
	if resp != nil {
		defer resp.Body.Close()
	}
	require.NoError(t, err)
	t.Cleanup(func() { _ = client.Close() })
	require.NoError(t, client.SetReadDeadline(time.Now().Add(10*time.Second)))

	require.NoError(t, client.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.create","model":"gpt-4o","input":"hello"}`)))
	var target *websocket.Conn
	select {
	case target = <-targets:
	case <-time.After(5 * time.Second):
		t.Fatal("missing upstream websocket connection")
	}
	t.Cleanup(func() { _ = target.Close() })
	require.NoError(t, target.SetReadDeadline(time.Now().Add(10*time.Second)))

	_, _, err = target.ReadMessage()
	require.NoError(t, err)

	// Send response.created first (accepted = true), then response.failed with Grok violation marker.
	createdFrame := `{"type":"response.created","response":{"id":"resp_ws_v1","status":"in_progress"}}`
	failedFrame := `{"type":"response.failed","response":{"id":"resp_ws_v1","status":"failed","error":{"type":"invalid_request_error","code":"content_policy_violation","message":"Content violates usage guidelines"}}}`
	require.NoError(t, target.WriteMessage(websocket.TextMessage, []byte(createdFrame)))
	_, gotCreated, err := client.ReadMessage()
	require.NoError(t, err)
	require.JSONEq(t, createdFrame, string(gotCreated))

	require.NoError(t, target.WriteMessage(websocket.TextMessage, []byte(failedFrame)))
	_, gotFailed, err := client.ReadMessage()
	require.NoError(t, err)
	require.JSONEq(t, failedFrame, string(gotFailed))

	require.NoError(t, client.Close())
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("responses websocket handler did not exit")
	}

	var updatedUser model.User
	require.NoError(t, db.First(&updatedUser, user.Id).Error)
	expectedFee := int(2 * common.FixedQuotaPerUnit)
	assert.Equal(t, initialQuota-expectedFee, updatedUser.Quota,
		"post-response.created response.failed with Grok violation marker must deduct violation fee")
}
