package service

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModeF_R16_03_ViolationFeeErrorDoesNotCooldownChannel(t *testing.T) {
	for _, status := range []int{http.StatusForbidden, http.StatusTooManyRequests, http.StatusInternalServerError} {
		rawErr := types.WithOpenAIError(types.OpenAIError{
			Message: "Content violates usage guidelines",
			Type:    "permission_error",
			Code:    "content_policy_violation",
		}, status)
		normalized := NormalizeViolationFeeError(rawErr)
		assert.Equal(t, types.ErrorCodeViolationFeeGrokCSAM, normalized.GetErrorCode())
		assert.False(t, ShouldCooldownChannelOnError(nil, normalized),
			"violation-fee error (HTTP %d) must never put healthy channel into cooldown", status)
	}
}

func TestModeF_R16_05_VoidSiteInviteWithRestoredOffsetClearsRefundableAllowance(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.User{},
		&model.Option{},
		&model.AdtySite{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.AdtyCommissionOffset{},
		&model.AdtyAnomalyDisposition{},
		&model.ReferralCommission{},
		&model.AuditIntent{},
		&model.AuditLog{},
	)

	root := model.User{Id: 16501, Username: "r16_5_root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	owner := model.User{Id: 16502, Username: "r16_5_owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	inviter := model.User{Id: 16503, Username: "r16_5_inviter", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, SiteId: 16510}
	invitee := model.User{Id: 16504, Username: "r16_5_invitee", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, SiteId: 16510}
	for _, u := range []model.User{root, owner, inviter, invitee} {
		require.NoError(t, db.Create(&u).Error)
	}

	site := model.AdtySite{Id: 16510, Subdomain: "r16-5-site", OwnerUserId: owner.Id, Status: model.AdtySiteStatusClosed, ClosedAt: time.Now().Unix() - 3600}
	require.NoError(t, db.Create(&site).Error)
	require.NoError(t, ensureAdtySiteWalletsTx(db, site.Id))
	require.NoError(t, db.Model(&model.AdtySiteWallet{}).
		Where("site_id = ? AND kind = ?", site.Id, model.AdtySiteWalletEarnings).
		Updates(map[string]any{"balance": decimal.NewFromInt(10), "frozen_usd": decimal.NewFromInt(10)}).Error)

	// C2: AmountUSD=$20, already had $10 netted against inviter's debt (ClawedUSD=$10, OffsetAppliedUSD=$10,
	// CoveredUSD=$10, EarningsHoldUSD=$10, RefundableCommissionUSD=$20).
	ref20 := decimal.NewFromInt(20)
	comm := model.ReferralCommission{
		ProgramKind:             model.ReferralProgramSiteInvite,
		SiteId:                  site.Id,
		AffiliateUserId:         inviter.Id,
		InviteeUserId:           invitee.Id,
		SourceType:              fundedSiteInviteSource,
		SourceTradeNo:           "r16-5-c2",
		BaseAmount:              decimal.NewFromInt(200),
		Rate:                    decimal.RequireFromString("0.10"),
		CommissionAmount:        decimal.NewFromInt(20),
		CoveredUSD:              decimal.NewFromInt(10),
		EarningsHoldUSD:         decimal.NewFromInt(10),
		ClawedUSD:               decimal.NewFromInt(10),
		OffsetAppliedUSD:        decimal.NewFromInt(10),
		RefundableCommissionUSD: &ref20,
		Status:                  model.AdtySiteCommissionCovered,
	}
	require.NoError(t, db.Create(&comm).Error)

	require.NoError(t, VoidClosedSiteInviteCommissionForActor(int64(comm.Id), root.Id, common.RoleRootUser, false, "void after offset", "", ""))

	var after model.ReferralCommission
	require.NoError(t, db.First(&after, comm.Id).Error)
	assert.Equal(t, model.AdtySiteCommissionClawedBack, after.Status)
	assert.True(t, after.OffsetAppliedUSD.IsZero())
	require.NotNil(t, after.RefundableCommissionUSD)
	assert.True(t, after.RefundableCommissionUSD.IsZero(),
		"voiding covered commission after restoring $10 OffsetAppliedUSD must reduce refundable_commission_usd to 0, got %s", after.RefundableCommissionUSD)

	var off model.AdtyCommissionOffset
	require.NoError(t, db.Where("scope = ? AND owner_key = ?", model.AdtyCommissionOffsetScopeSiteInvite, fmt.Sprintf("sinv:%d:%d:0", site.Id, inviter.Id)).First(&off).Error)
	assert.Equal(t, "10", off.PendingNegativeUSD.String())
}

func TestModeF_R16_06_07_AuditLogIsolationForSubsiteCustomerAndNonRootAdmin(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.User{},
		&model.AuditIntent{},
		&model.AuditLog{},
	)
	oldLogDB := model.LOG_DB
	model.LOG_DB = db
	t.Cleanup(func() { model.LOG_DB = oldLogDB })

	cust := model.User{Id: 16601, Username: "r16_sub_cust", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, SiteId: 77}
	mainUser := model.User{Id: 16602, Username: "r16_main_user", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, SiteId: 0}
	require.NoError(t, db.Create(&cust).Error)
	require.NoError(t, db.Create(&mainUser).Error)

	// 1. New gift guarantee audit record must NOT be attributed to customer (ActorRole=0, UserId=0).
	entry, err := appendAdtyGiftOfficialAuditTx(db, cust.Id, 77, "T-GIFT-NEW", "adty.gift.reserve", "", nil, map[string]any{
		"source": "earning+margin", "earning": "1.23", "margin": "8.77",
	})
	require.NoError(t, err)
	require.NotNil(t, entry)
	assert.Equal(t, 0, entry.UserId)
	assert.Equal(t, 0, entry.ActorRole)
	require.NoError(t, db.Create(entry).Error)

	// 2. Historical gift row (legacy customer user_id + actor_role=1) and voucher redeem row with source_kind.
	site77 := 77
	site0 := 0
	require.NoError(t, db.Create(&model.AuditLog{
		EventId: "evt-hist-gift", UserId: cust.Id, Username: cust.Username, ActorRole: common.RoleCommonUser,
		Category: model.AuditCategoryOperation, Action: "adty.gift.reserve", ObjectType: "gift", ObjectId: "T-GIFT-OLD",
		SiteId: &site77, AfterValue: `{"source":"earning+margin","earning":"0.50","margin":"4.50"}`, Success: true, CreatedAt: 100,
	}).Error)
	require.NoError(t, db.Create(&model.AuditLog{
		EventId: "evt-sub-voucher", UserId: cust.Id, Username: cust.Username, ActorRole: common.RoleCommonUser,
		Category: model.AuditCategoryOperation, Action: "adty.voucher.redeem", ObjectType: "voucher", ObjectId: "55",
		SiteId: &site77, AfterValue: `{"voucher_id":55,"amount_usd":"10","source_kind":"margin","redeemer_id":16601}`, Success: true, CreatedAt: 101,
	}).Error)
	require.NoError(t, db.Create(&model.AuditLog{
		EventId: "evt-main-op", UserId: mainUser.Id, Username: mainUser.Username, ActorRole: common.RoleCommonUser,
		Category: model.AuditCategoryOperation, Action: "adty.voucher.redeem", ObjectType: "voucher", ObjectId: "56",
		SiteId: &site0, AfterValue: `{"voucher_id":56,"amount_usd":"5","source_kind":"platform"}`, Success: true, CreatedAt: 102,
	}).Error)

	// R16-06: Customer self view MUST NOT see any gift records and MUST have source_kind stripped from voucher redeem.
	selfLogs, _, err := model.GetAuditLogs(model.AuditLogFilter{SelfView: true, UserId: cust.Id, Category: model.AuditCategoryOperation}, 0, 50, common.RoleCommonUser)
	require.NoError(t, err)
	require.Len(t, selfLogs, 1)
	assert.Equal(t, "evt-sub-voucher", selfLogs[0].EventId)
	assert.NotContains(t, selfLogs[0].AfterValue, "source_kind", "customer self audit must not leak owner source_kind")
	assert.Contains(t, selfLogs[0].AfterValue, `"voucher_id":55`)

	// R16-07: Non-Root Admin (/api/audit) MUST NOT see site_id > 0 records, only site_id = 0 / NULL.
	adminLogs, _, err := model.GetAuditLogs(model.AuditLogFilter{SelfView: false, Category: model.AuditCategoryOperation}, 0, 50, common.RoleAdminUser)
	require.NoError(t, err)
	require.Len(t, adminLogs, 1)
	assert.Equal(t, "evt-main-op", adminLogs[0].EventId)

	// Root still sees all 4 records including site_id > 0 and source_kind.
	rootLogs, _, err := model.GetAuditLogs(model.AuditLogFilter{SelfView: false, Category: model.AuditCategoryOperation}, 0, 50, common.RoleRootUser)
	require.NoError(t, err)
	assert.Len(t, rootLogs, 4)
}

func TestModeF_R16_08_CodexRefreshPersistsRotatedTokenAfterCallerCancel(t *testing.T) {
	db := setupB2ServiceTestDB(t, &model.Channel{})
	oldKeyBytes, err := common.Marshal(CodexOAuthKey{
		Type:         "codex",
		AccessToken:  "old-access",
		RefreshToken: "old-single-use-refresh",
	})
	require.NoError(t, err)
	ch := model.Channel{
		Id:     16801,
		Type:   constant.ChannelTypeCodex,
		Name:   "codex-r16",
		Status: common.ChannelStatusEnabled,
		Key:    string(oldKeyBytes),
	}
	require.NoError(t, db.Create(&ch).Error)

	callerCtx, cancelCaller := context.WithCancel(context.Background())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Simulate caller disconnecting / deadline expiring right as the single-use
		// upstream OAuth exchange completes and returns the rotated refresh_token.
		cancelCaller()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"new-access-r16","refresh_token":"new-rotated-refresh-r16","expires_in":3600}`))
	}))
	defer srv.Close()

	codexOAuthTokenURLMu.Lock()
	prevURL := codexOAuthTokenURL
	codexOAuthTokenURL = srv.URL
	codexOAuthTokenURLMu.Unlock()
	t.Cleanup(func() {
		codexOAuthTokenURLMu.Lock()
		codexOAuthTokenURL = prevURL
		codexOAuthTokenURLMu.Unlock()
	})

	oauthKey, updatedCh, err := RefreshCodexChannelCredential(callerCtx, ch.Id, CodexCredentialRefreshOptions{ResetCaches: false})
	require.NoError(t, err, "rotated single-use refresh_token must be persisted even if caller context cancels mid-exchange")
	require.NotNil(t, oauthKey)
	require.NotNil(t, updatedCh)
	assert.Equal(t, "new-rotated-refresh-r16", oauthKey.RefreshToken)

	var persisted model.Channel
	require.NoError(t, db.First(&persisted, ch.Id).Error)
	assert.Contains(t, persisted.Key, "new-rotated-refresh-r16", "DB must hold rotated refresh_token")
}
