package service

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestModeF_R17_01_ForfeitRejectsOrderScopedReviewingAnomaly(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.User{},
		&model.AdtySite{},
		&model.AdtyAccount{},
		&model.AdtyAnomalyDisposition{},
		&model.AdtyFundBatch{},
		&model.PaymentOrder{},
		&model.ReferralCommission{},
	)

	site := model.AdtySite{Id: 17301, OwnerUserId: 17300, Subdomain: "r17-forfeit-site", Status: model.AdtySiteStatusActive}
	user := model.User{Id: 17302, Username: "r17_forfeit_cust", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, SiteId: site.Id, Quota: 500000}
	require.NoError(t, db.Create(&site).Error)
	require.NoError(t, db.Create(&user).Error)
	opWallet := model.AdtyAccount{
		Domain:  model.AdtyAccountDomainSiteOwner,
		SiteId:  site.Id,
		Kind:    model.AdtySiteWalletOperating,
		Balance: decimal.NewFromInt(10),
	}
	require.NoError(t, db.Create(&opWallet).Error)
	order := model.PaymentOrder{
		TradeNo:     "ORD-R17-FORFEIT-1",
		UserId:      user.Id,
		SiteId:      site.Id,
		Provider:    model.PaymentProviderAdtyEpay,
		Status:      common.TopUpStatusSuccess,
		FaceUSD:     decimal.NewFromInt(1),
		CreditQuota: 500000,
		CreatedAt:   time.Now().Unix(),
	}
	require.NoError(t, db.Create(&order).Error)
	sid := site.Id
	batch := model.AdtyFundBatch{
		UserId:    user.Id,
		SiteId:    &sid,
		Kind:      model.AdtyFundBatchKindPrincipal,
		Source:    order.TradeNo,
		Original:  500000,
		Remaining: 500000,
		Status:    model.AdtyFundBatchStatusActive,
	}
	require.NoError(t, db.Create(&batch).Error)
	anom := model.AdtyAnomalyDisposition{
		Kind:     "external_reversal_shortfall",
		Ref:      "order:r17-forfeit-1",
		Status:   "reviewing",
		OrderRef: order.TradeNo,
	}
	require.NoError(t, db.Create(&anom).Error)

	err := db.Transaction(func(tx *gorm.DB) error {
		return forfeitUserAssetsServiceTx(tx, user.Id)
	})
	assert.ErrorIs(t, err, model.ErrAdtyFundWriteRestricted)

	var afterBatch model.AdtyFundBatch
	require.NoError(t, db.First(&afterBatch, batch.Id).Error)
	assert.Equal(t, int64(500000), afterBatch.Remaining, "blocked forfeit must leave fund batch untouched")
	var afterWallet model.AdtyAccount
	require.NoError(t, db.First(&afterWallet, opWallet.Id).Error)
	assert.True(t, afterWallet.Balance.Equal(decimal.NewFromInt(10)), "blocked forfeit must leave site operating wallet untouched")
}

func TestModeF_R17_06_SetupContextSwitchesPerCandidateDecodedState(t *testing.T) {
	gin.SetMode(gin.TestMode)
	reg := jsplugin.NewRegistry()
	srcA := `export const meta={apiVersion:1,key:"shared-a",name:"Shared A",version:"1.0.0",author:{name:"Test"},models:["shared-vid"],fetchMode:"per_task",protocols:["openai_video"]};
export const protocols={openai_video:{decodeRequest:(req)=>({kind:"submit",model:req.model,action:"act_a",requestBody:{vendor:"a"}}),render:(ctx,task)=>task.data}};
export function buildSubmitRequest(ctx){return {url:ctx.baseUrl+"/a",method:"POST"};}
export function parseSubmitResponse(){return {taskId:"a1"};}
export function buildQueryRequest(ctx){return {url:ctx.baseUrl+"/a",method:"GET"};}
export function parseTaskResult(){return {status:"SUCCESS"};}
export function listArtifacts(){return [];}
export function buildContentRequest(ctx){return {url:ctx.baseUrl+"/a/c"};}`
	srcB := `export const meta={apiVersion:1,key:"shared-b",name:"Shared B",version:"1.0.0",author:{name:"Test"},models:["shared-vid"],fetchMode:"per_task",protocols:["openai_video"]};
export const protocols={openai_video:{decodeRequest:(req)=>({kind:"submit",model:req.model,requestBody:{vendor:"b"}}),render:(ctx,task)=>task.data}};
export function buildSubmitRequest(ctx){return {url:ctx.baseUrl+"/b",method:"POST"};}
export function parseSubmitResponse(){return {taskId:"b1"};}
export function buildQueryRequest(ctx){return {url:ctx.baseUrl+"/b",method:"GET"};}
export function parseTaskResult(){return {status:"SUCCESS"};}
export function listArtifacts(){return [];}
export function buildContentRequest(ctx){return {url:ctx.baseUrl+"/b/c"};}`

	pluginA, err := reg.Register(srcA, jsplugin.Options{Key: "shared-a"})
	require.NoError(t, err)
	pluginB, err := reg.Register(srcB, jsplugin.Options{Key: "shared-b"})
	require.NoError(t, err)
	gen := reg.Generation()

	opCreate := jsplugin.HostProtocolOperation{Name: "create"}
	candA := jsplugin.ProtocolBinding{Plugin: pluginA, Protocol: "openai_video", Operation: opCreate, Model: "shared-vid"}
	candB := jsplugin.ProtocolBinding{Plugin: pluginB, Protocol: "openai_video", Operation: opCreate, Model: "shared-vid"}

	baseRoute := jsplugin.RouteRequestContext{Path: "/v1/videos", Method: http.MethodPost, RequestBody: map[string]any{"model": "shared-vid"}}
	pinned := jsplugin.PinnedEndpoint{
		Generation: gen,
		Plugin:     pluginA,
		Protocol:   "openai_video",
		Operation:  opCreate,
		Model:      "shared-vid",
		Candidates: []jsplugin.ProtocolBinding{candA, candB},
		DecodedByPlugin: map[string]jsplugin.DecodedProtocolCandidate{
			"shared-a": {
				Protocol:        "openai_video",
				Operation:       opCreate,
				ProtocolContext: jsplugin.ProtocolRequestContext{RouteRequestContext: baseRoute, Protocol: "openai_video", Operation: "create", Model: "shared-vid"},
				HasRequestBody:  true,
				RequestBody:     map[string]any{"vendor": "a"},
				RequestBodyText: json.RawMessage(`{"vendor":"a"}`),
				Action:          "act_a",
			},
			"shared-b": {
				Protocol:        "openai_video",
				Operation:       opCreate,
				ProtocolContext: jsplugin.ProtocolRequestContext{RouteRequestContext: baseRoute, Protocol: "openai_video", Operation: "create", Model: "shared-vid"},
				HasRequestBody:  true,
				RequestBody:     map[string]any{"vendor": "b"},
				RequestBodyText: nil,
				Action:          "",
			},
		},
	}

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", nil)
	ApplyPinnedEndpointCandidate(c, pinned, candA)

	assert.Equal(t, "act_a", c.GetString("task_action"))
	assert.Equal(t, map[string]any{"vendor": "a"}, c.MustGet("task_request"))
	_, hasTextA := c.Get(jsplugin.ContextKeyRequestBodyText)
	assert.True(t, hasTextA)

	// Selecting channel bound to shared-b must switch task_request/routeRequest and clear stale action/bodyText.
	chB := &model.Channel{
		Id:      17601,
		Name:    "ch-shared-b",
		Type:    constant.ChannelTypeTaskPlugin,
		Key:     "sk-test",
		Status:  common.ChannelStatusEnabled,
		Setting: common.GetPointer(`{"task_plugin_key":"shared-b"}`),
	}
	apiErr := SetupContextForSelectedChannel(c, chB, "shared-vid")
	require.Nil(t, apiErr)
	assert.Equal(t, "shared-b", c.GetString("expected_task_plugin_key"))
	assert.Equal(t, map[string]any{"vendor": "b"}, c.MustGet("task_request"))
	assert.Equal(t, "", c.GetString("task_action"), "stale action from candidate A must be cleared when switching to candidate B")
	_, hasTextB := c.Get(jsplugin.ContextKeyRequestBodyText)
	assert.False(t, hasTextB, "stale requestBodyText from candidate A must be cleared when candidate B omits it")
	routeCtx, ok := c.MustGet(jsplugin.ContextKeyRouteRequest).(jsplugin.RouteRequestContext)
	require.True(t, ok)
	assert.Equal(t, map[string]any{"vendor": "b"}, routeCtx.RequestBody)

	// Switching back to shared-a restores candidate A's decoded state.
	chA := &model.Channel{
		Id:      17602,
		Name:    "ch-shared-a",
		Type:    constant.ChannelTypeTaskPlugin,
		Key:     "sk-test",
		Status:  common.ChannelStatusEnabled,
		Setting: common.GetPointer(`{"task_plugin_key":"shared-a"}`),
	}
	apiErr = SetupContextForSelectedChannel(c, chA, "shared-vid")
	require.Nil(t, apiErr)
	assert.Equal(t, "shared-a", c.GetString("expected_task_plugin_key"))
	assert.Equal(t, "act_a", c.GetString("task_action"))
	assert.Equal(t, map[string]any{"vendor": "a"}, c.MustGet("task_request"))
	_, hasTextRestored := c.Get(jsplugin.ContextKeyRequestBodyText)
	assert.True(t, hasTextRestored)
}
