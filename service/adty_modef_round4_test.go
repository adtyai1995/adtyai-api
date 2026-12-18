package service

import (
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/adty_setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModeF_R4_01_VoidedSitePartnerCommissionPreservesClawedUSDReversalCap(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.AdtySite{},
		&model.AdtySiteWallet{},
		&model.AdtySiteWalletLedger{},
		&model.AdtySiteEarningEvent{},
		&model.ReferralCommission{},
		&model.AdtyCommissionOffset{},
	)

	parent := model.AdtySite{Id: 9801, Subdomain: "r4-partner-parent", OwnerUserId: 98011, Status: model.AdtySiteStatusActive}
	child := model.AdtySite{Id: 9802, Subdomain: "r4-partner-child", OwnerUserId: 98012, Status: model.AdtySiteStatusActive}
	require.NoError(t, db.Create(&parent).Error)
	require.NoError(t, db.Create(&child).Error)

	// C2 earned $10, had $6 absorbed via cross-hour clawback (ClawedUSD=6, CreditedUSD=0, OffsetAppliedUSD=0),
	// then Root voided the remaining unreleased $4 -> Status=void, RefundableCommissionUSD=6.
	initialRef := decimal.NewFromInt(10)
	comm := model.ReferralCommission{
		ProgramKind:             model.ReferralProgramSitePartner,
		SiteId:                  parent.Id,
		ReferredSiteId:          child.Id,
		AffiliateUserId:         parent.OwnerUserId,
		SourceType:              "partner_hourly",
		SourceTradeNo:           "2026-12-18T01:9801:9802",
		HourSlot:                "2026-12-18T01",
		BaseAmount:              decimal.NewFromInt(100),
		Rate:                    decimal.NewFromInt(10),
		CommissionAmount:        decimal.NewFromInt(10),
		ClawedUSD:               decimal.NewFromInt(6),
		RefundableCommissionUSD: &initialRef,
		Status:                  model.ReferralCommissionStatusPending,
	}
	require.NoError(t, db.Create(&comm).Error)

	saleOp := "request:r4-partner-sale-1"
	zero := decimal.Zero
	saleEvent := model.AdtySiteEarningEvent{
		SiteId:       child.Id,
		UserId:       98099,
		OperationKey: saleOp,
		HourSlot:     "2026-12-18T01",
		Quota:        50_000_000,
		Projected:    true,
		PartnerAccounting: model.AdtyJSONObject[model.AdtyPartnerEventAccounting]{
			Data: &model.AdtyPartnerEventAccounting{
				Version: 1,
				Settled: true,
				Basis: &model.AdtyPartnerSpendBasis{
					CommissionID:     comm.Id,
					Quota:            50_000_000,
					EligibleQuota:    50_000_000,
					SupplyUSD:        decimal.NewFromInt(100),
					GrossUSD:         decimal.NewFromInt(10),
					RatePercent:      decimal.NewFromInt(10),
					PostedSupplyUSD:  decimal.NewFromInt(100),
					PostedGrossUSD:   decimal.NewFromInt(10),
					ReversedGrossUSD: &zero,
				},
			},
		},
	}
	require.NoError(t, db.Create(&saleEvent).Error)

	voided, err := voidPendingPartnerCommissionRowTx(db, comm)
	require.NoError(t, err)
	assert.True(t, voided.Equal(decimal.NewFromInt(4)), "only unreleased $4 must be cancelled, got %s", voided)

	var reloadedComm model.ReferralCommission
	require.NoError(t, db.First(&reloadedComm, comm.Id).Error)
	assert.Equal(t, model.ReferralCommissionStatusVoid, reloadedComm.Status)
	require.NotNil(t, reloadedComm.RefundableCommissionUSD)
	assert.True(t, reloadedComm.RefundableCommissionUSD.Equal(decimal.NewFromInt(6)))

	var reloadedSale model.AdtySiteEarningEvent
	require.NoError(t, db.Where("operation_key = ?", saleOp).First(&reloadedSale).Error)

	// Sub-check A: Verified provider external reversal (applyPartnerConsumeReversalTx) must recover full $6, not $0.
	gross, supply, err := applyPartnerConsumeReversalTx(db, &reloadedSale, &reloadedComm, model.ReferralReversalVerifiedProvider, 50_000_000, 0)
	require.NoError(t, err)
	assert.True(t, gross.Equal(decimal.NewFromInt(6)), "voided partner commission with ClawedUSD=6 must reverse full $6, got %s", gross)
	assert.True(t, supply.Equal(decimal.NewFromInt(100)), "expected full $100 supply reversal, got %s", supply)
	require.NotNil(t, reloadedComm.RefundableCommissionUSD)
	assert.True(t, reloadedComm.RefundableCommissionUSD.IsZero())
}

func TestModeF_R4_05_DedicatedMainAPIHostBlocksPlatformAdminWorkspaces(t *testing.T) {
	db := setupB2ServiceTestDB(t,
		&model.User{},
		&model.AdtySite{},
		&model.AdtySiteStaff{},
		&model.AdtyTeam{},
		&model.AdtyTeamMember{},
		&model.AdtyWithdrawal{},
		&model.AdtyAnomalyDisposition{},
		&model.AdtyPartnerLead{},
		&model.ReferralCommission{},
		&model.PaymentOrphanEvent{},
		&model.AdtyNotificationPublication{},
		&model.AdtyUserInboxState{},
		&model.AdtyTicket{},
		&model.AdtyTodoItem{},
		&model.AuditLog{},
		&model.AuditIntent{},
	)

	prevServerAddr := system_setting.ServerAddress
	prevAPIBase := adty_setting.GetSiteSetting().APIBaseURL
	system_setting.ServerAddress = "https://www.adtyai.example.com"
	require.NoError(t, config.UpdateConfigFromMap(config.GlobalConfig.Get("adty_site_setting"), map[string]string{
		"api_base_url": "https://api.adtyai.example.com",
	}))
	t.Cleanup(func() {
		system_setting.ServerAddress = prevServerAddr
		_ = config.UpdateConfigFromMap(config.GlobalConfig.Get("adty_site_setting"), map[string]string{
			"api_base_url": prevAPIBase,
		})
	})

	root := model.User{Id: 9811, Username: "r4_host_root", Password: "x", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&root).Error)
	require.NoError(t, db.Create(&model.AdtyAnomalyDisposition{
		Kind:   AdtyAnomalyBalanceLedgerGap,
		Ref:    "r4-host-anom-1",
		Status: "open",
	}).Error)
	require.NoError(t, db.Create(&model.AdtyNotificationPublication{
		NoticeKind:     model.AdtyNoticeKindWatcher,
		UserId:         root.Id,
		NotifyType:     adtyNotifyTypeEpayMaintenance,
		ReadKey:        "watcher:r4-host-epay-1",
		WatcherEventId: "r4-host-epay-1",
		Title:          "Epay maintenance",
		Content:        "Epay channel alert",
		Status:         "published",
		CreatedAt:      time.Now().Unix(),
	}).Error)
	require.NoError(t, db.Create(&AdtyTodoItem{
		UserId:    root.Id,
		Key:       "watcher:r4-host-epay-1",
		Title:     "Epay maintenance",
		Status:    AdtyTodoStatusPending,
		CreatedAt: time.Now().Unix(),
	}).Error)

	gin.SetMode(gin.TestMode)
	makeCtx := func(host string) *gin.Context {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest("GET", "https://"+host+"/api/adty/badges", nil)
		c.Request.Host = host
		return c
	}

	webCtx := makeCtx("www.adtyai.example.com")
	apiCtx := makeCtx("api.adtyai.example.com")

	assert.True(t, AdtyPlatformAdminHostAllowed(webCtx))
	assert.False(t, AdtyPlatformAdminHostAllowed(apiCtx))

	webBadges, err := CollectAdtySidebarBadgesForRequest(webCtx, root.Id)
	require.NoError(t, err)
	assert.Equal(t, int64(1), webBadges[AdtyBadgeFundAnomaliesOpen], "main web host must expose platform admin badges")

	apiBadges, err := CollectAdtySidebarBadgesForRequest(apiCtx, root.Id)
	require.NoError(t, err)
	_, hasAnomalyBadge := apiBadges[AdtyBadgeFundAnomaliesOpen]
	assert.False(t, hasAnomalyBadge, "dedicated main API host must omit platform admin badges")
	_, hasSiteWdBadge := apiBadges[AdtyBadgeSiteWithdrawalsPending]
	assert.False(t, hasSiteWdBadge, "dedicated main API host must omit site withdrawal admin badge")

	webInbox, err := GetAdtyNotificationInboxForRequest(webCtx, root.Id, 0, 0)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, len(webInbox.Announcements), 1, "main web host must show watcher notice")

	apiInbox, err := GetAdtyNotificationInboxForRequest(apiCtx, root.Id, 0, 0)
	require.NoError(t, err)
	assert.Empty(t, apiInbox.Announcements, "dedicated main API host must omit platform watcher notices")

	webTodos, err := ListAdtyTodosForRequestPaged(webCtx, root.Id, false, 20, 0)
	require.NoError(t, err)
	assert.Len(t, webTodos, 1, "main web host must show watcher todo")

	apiTodos, err := ListAdtyTodosForRequestPaged(apiCtx, root.Id, false, 20, 0)
	require.NoError(t, err)
	assert.Empty(t, apiTodos, "dedicated main API host must omit watcher todos")

	_, err = CompleteAdtyTodoFromRequest(apiCtx, root.Id, "watcher:r4-host-epay-1")
	require.Error(t, err, "dedicated main API host must reject transitioning platform watcher todo")

	completed, err := CompleteAdtyTodoFromRequest(webCtx, root.Id, "watcher:r4-host-epay-1")
	require.NoError(t, err, "main web host must allow transitioning platform watcher todo")
	assert.Equal(t, AdtyTodoStatusCompleted, completed.Status)
}
