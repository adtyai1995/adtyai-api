package controller

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModeF_R13_01_TeamOrderTraceReturnsWalletAndFunds(t *testing.T) {
	db := setupTopUpAdminTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.AdtyFundBatch{}, &model.AdtyFundAllocation{}, &model.BillingOperation{}))

	now := time.Now().Unix()
	const teamID = int64(1301)
	const tradeNo = "TEAM-TOPUP-R13-01"
	const opKey = "req:team-billing-r13-01"

	// 1. Team topup balance ledger uses ref_type="team", owner_type="team", owner_id=teamID, user_id=0.
	require.NoError(t, model.CreateAdtyTeamLedgerTx(db, &model.AdtyTeamLedger{
		TeamId:        teamID,
		Type:          "topup",
		RefId:         tradeNo,
		DeltaQuota:    500000,
		BalanceBefore: 0,
		BalanceAfter:  500000,
		ActorUserId:   1310,
		CreatedAt:     now,
	}))

	topupOrder := rechargeAuditOrder{
		TradeNo:  tradeNo,
		UserId:   1310,
		TeamId:   teamID,
		Business: model.AdtyBusinessTeamTopup,
	}
	q, proj, ok := adtyOrderTraceQuery("wallet", topupOrder, nil, false, false)
	require.True(t, ok)
	var walletEntries []adtyOrderTraceEntry
	require.NoError(t, q.Select(proj).Scan(&walletEntries).Error)
	require.Len(t, walletEntries, 1, "team topup section=wallet must return team ledger row")
	assert.Equal(t, tradeNo, walletEntries[0].Reference)
	require.NotNil(t, walletEntries[0].DeltaQuota)
	assert.Equal(t, int64(500000), *walletEntries[0].DeltaQuota)

	// 2. Team billing fund allocation uses owner_type="team", owner_id=teamID, user_id=0, kind="", source="", held=12000, settled=2000.
	batch := model.AdtyFundBatch{
		OwnerType: model.AdtyBalanceOwnerTeam,
		OwnerId:   teamID,
		UserId:    0,
		Kind:      model.AdtyFundBatchKindPrincipal,
		Source:    tradeNo,
		Original:  500000,
		Remaining: 490000,
		Status:    model.AdtyFundBatchStatusActive,
		CreatedAt: now,
	}
	require.NoError(t, db.Create(&batch).Error)
	alloc := model.AdtyFundAllocation{
		OwnerType:   model.AdtyBalanceOwnerTeam,
		OwnerId:     teamID,
		UserId:      0,
		BatchId:     batch.Id,
		OperationId: opKey,
		Seq:         1,
		Held:        12000,
		Settled:     2000,
		CreatedAt:   now,
	}
	require.NoError(t, db.Create(&alloc).Error)

	billingOrder := rechargeAuditOrder{
		SourceType: "billing",
		Reference:  opKey,
		UserId:     1311,
		TeamId:     teamID,
	}
	fq, fproj, fok := adtyUnifiedOrderTraceQuery("funds", billingOrder)
	require.True(t, fok)
	var fundEntries []adtyOrderTraceEntry
	require.NoError(t, fq.Select(fproj).Order("created_at DESC, reference DESC").Scan(&fundEntries).Error)
	require.Len(t, fundEntries, 1, "team billing section=funds must return team allocation row")
	assert.Equal(t, model.AdtyFundBatchKindPrincipal, fundEntries[0].Kind)
	assert.Equal(t, tradeNo, fundEntries[0].Reference)
	require.NotNil(t, fundEntries[0].DeltaQuota)
	assert.Equal(t, int64(10000), *fundEntries[0].DeltaQuota, "team billing allocation delta_quota must reflect held - settled")
}

func TestModeF_R13_03_SubsiteBonusAuditDoesNotFabricateTargetUserID(t *testing.T) {
	db := setupTopUpAdminTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Option{}, &model.AuditIntent{}))
	common.OptionMapRWMutex.Lock()
	prevOptMap := common.OptionMap
	common.OptionMap = map[string]string{}
	common.OptionMapRWMutex.Unlock()
	t.Cleanup(func() {
		common.OptionMapRWMutex.Lock()
		common.OptionMap = prevOptMap
		common.OptionMapRWMutex.Unlock()
	})
	gin.SetMode(gin.TestMode)

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPut, "/api/adty/owner/bonus", nil)
	c.Set("id", 9001)
	c.Set("username", "owner_r13")
	c.Set("role", common.RoleCommonUser)

	const siteID = 42
	ok := saveAdtyBonusMethodOption(
		c,
		siteID,
		"adty_test.bonus_r13",
		"adty.site.bonus.update",
		map[string]any{"site_id": siteID},
		func(current string) any { return current },
		map[string]any{"enabled": true},
		func(string) (string, error) { return `{"enabled":true}`, nil },
	)
	require.True(t, ok)

	var intents []model.AuditIntent
	require.NoError(t, db.Find(&intents).Error)
	require.Len(t, intents, 1)

	var ev model.AuditLog
	require.NoError(t, json.Unmarshal([]byte(intents[0].Payload), &ev))
	rawOther, err := json.Marshal(ev.Other)
	require.NoError(t, err)
	var other map[string]any
	require.NoError(t, json.Unmarshal(rawOther, &other))
	op, _ := other["op"].(map[string]any)
	params, _ := op["params"].(map[string]any)
	assert.NotContains(t, params, "target_user_id", "subsite bonus audit must never set target_user_id to siteID")
	assert.EqualValues(t, siteID, params["site_id"])
}
